package fsservice

import (
	"context"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Journal reserves (storage step S4a, commit A5; design 5.3 "At S4 and S5",
// docs/design/Storage-core-S4-plan.md 2.1, decisions P3 and P16). Nothing
// trims the journal before S6, so its history limits fill for good: the
// replay frames and bytes (Apply.MaxFrames, Apply.MaxBytes), the segment
// bytes and count (Segment.Recovery.Limits) and the applied operations
// (Storage.Limits.Operations). A reopen refuses a journal over any of them,
// so a frame must never be journaled past one. Before a batch of frames is
// appended, its frames, bytes, rotations and effects are added to what the
// writer and the store hold now and checked against its tier:
//
//   - growing client commands (anything that adds a name, an object, a
//     byte of logical size, and every write) stop at 7/8 of each limit and
//     at Segments - max(2, Segments/8);
//   - freeing client commands (unlink, rmdir, setattr, truncate that does
//     not grow) stop at 15/16 and at Segments - 1;
//   - frames the service writes itself (pins, releases, reclaims) may use
//     the limit, less what the next start appends (its OPEN, and a SEAL).
//
// The refused command gets NoSpace before anything is journaled; the
// volume keeps serving and always reopens. Pins have the last tier so a
// reopened full volume can still look up and read its files after the
// client reserve is used (acceptance 12 step 7).

type journalTier uint8

const (
	serviceTier journalTier = iota
	freeingTier
	growingTier
)

// startMargin is what a start may append: a SEAL and an OPEN.
const (
	startFrames = segment.RotationFrames
	startBytes  = segment.RotationBytes
)

// within reports whether used+add fits the tier's share of limit.
func (t journalTier) within(used, add, limit int64) bool {
	switch t {
	case growingTier:
		limit -= limit / 8
	case freeingTier:
		limit -= limit / 16
	}
	return add <= limit-used
}

// segmentsFor is the tier's share of the segment count.
func (t journalTier) segmentsFor(limit int) int {
	switch t {
	case growingTier:
		return limit - max(2, limit/8)
	case freeingTier:
		return limit - 1
	}
	return limit
}

// admitJournal checks a batch of payloads, as journalProtected would append
// them, against the tier's share of every journal history limit.
func (s *Service) admitJournal(ctx context.Context, tier journalTier, id fsapi.UUID, payloads []any) error {
	frames, bytes, effects := int64(0), int64(0), int64(0)
	for _, p := range payloads {
		n, err := s.encodedSize(id, p)
		if err != nil {
			return err
		}
		frames, bytes, effects = frames+1, bytes+n, effects+1
		if _, ok := p.(record.Mutation); ok {
			// Its COMMIT: a reference to the mutation frame (sized by the
			// current tip's, same stream), the authority and one
			// dependency, with room to spare.
			c, err := s.encodedSize(id, record.Commit{Mutation: s.selection.Through, Authority: s.config.Authority, Dependencies: []fsapi.Position{s.selection.Through.Position}})
			if err != nil {
				return err
			}
			frames, bytes = frames+1, bytes+c+256
		}
	}
	u := s.writer.Usage()
	rotations := int64(0)
	if bytes > u.Left {
		rotations = 1 + (bytes-u.Left)/max(1, u.SegmentBytes-segment.RotationBytes)
	}
	frames += rotations * segment.RotationFrames
	bytes += rotations * segment.RotationBytes
	if tier == serviceTier {
		frames += startFrames
		bytes += startBytes
	}
	totals, err := s.applied.Store.Totals(ctx)
	if err != nil {
		return err
	}
	operations := s.config.Storage.Limits.Operations
	if operations == 0 {
		operations = 16384
	}
	if !tier.within(u.Frames, frames, int64(s.config.Apply.MaxFrames)) || !tier.within(u.Bytes, bytes, s.config.Apply.MaxBytes) ||
		!tier.within(u.Bytes, bytes, u.BytesLimit) || u.Segments+int(rotations) > tier.segmentsFor(u.SegmentsLimit) ||
		!tier.within(int64(totals.Receipts), effects, int64(operations)) {
		return fsapi.NoSpace // journal history limit: nothing trims it before S6
	}
	return nil
}

// encodedSize is the frame size of one payload, with a sequence as large as
// any the stream can reach.
func (s *Service) encodedSize(id fsapi.UUID, p any) (int64, error) {
	h := s.header(id)
	h.Sequence = 1 << 62
	raw, err := record.Encode(record.Record{Header: h, Payload: p})
	if err != nil {
		return 0, err
	}
	return int64(len(raw)), nil
}

// mutationTier classifies a planned client mutation: freeing when it is an
// unlink, rmdir, setattr or truncate that creates nothing, adds no name and
// grows no object; growing otherwise (every write adds payload history).
func mutationTier(c fsapi.Command, p *plan) journalTier {
	switch c.Operation {
	case fsapi.Unlink, fsapi.Rmdir, fsapi.Setattr, fsapi.Truncate:
	default:
		return growingTier
	}
	if len(p.created) != 0 || len(p.newNames) != 0 {
		return growingTier
	}
	for id, o := range p.objects {
		if old, ok := p.original[id]; ok && o.Attr.Size > old.Attr.Size {
			return growingTier
		}
	}
	return freeingTier
}

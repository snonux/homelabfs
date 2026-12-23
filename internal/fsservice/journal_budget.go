package fsservice

import (
	"context"
	"errors"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/storage"
)

// Journal reserves (storage step S4a, commit A5; design 5.3 "At S4 and S5",
// docs/design/Storage-core-S4-plan.md 2.1, decisions P3 and P16; task 2c5).
// With Trim off nothing trims the journal, so its history limits fill for
// good (with Trim on history_pace.go keeps the history far below them):
// the replay frames and bytes (Apply.MaxFrames, Apply.MaxBytes), the segment
// bytes and count (Segment.Recovery.Limits) and the applied operations
// (Storage.Limits.Operations). A reopen refuses a journal over any of them,
// so a frame must never be journaled past one. Before a batch of frames is
// appended, its frames, bytes, rotations and effects are added to what the
// writer and the store hold now, plus what is owed, and checked against its
// tier. Each tier leaves the next one a share of every limit:
//
//   - growing client commands (anything that adds a name, an object, a
//     byte of logical size, and every write) stop at 7/8 of each limit and
//     at Segments - max(3, Segments/8);
//   - freeing client commands that remove nothing (setattr, truncate to the
//     same size) stop at 15/16 and at Segments - 2;
//   - pins (the first lookup or open of an object) stop at 31/32 and at
//     Segments - 1; a read-only open then goes without one, so a full volume
//     can still be read (task xc5, referenced);
//   - removing client commands (unlink, rmdir, truncate to smaller) may use
//     the limit: reads never take the last share from them;
//   - releases and reclaims may use the limit; they were charged before.
//
// No tier comes closer to a frame or byte limit than one rotation (a SEAL
// and an OPEN), which the first append after a start may need.
//
// Owed (task 2c5) is what the service must still append for what it already
// admitted: the release of every active pin, and the reclaim of every orphan
// this serving generation made. Without it a clean stop's releases (1024 on
// the NFS front end) used the whole share of the freeing commands, and a
// volume full of empty files refused every remove.
//
// The refused command gets NoSpace before anything is journaled; the
// volume keeps serving and always reopens.
//
// The same answer comes while the writer is not ready (segment.Writer.Ready): a
// start on a dataset that is still full serves reads, and takes writes once
// there is room.
//
// Three parts are extra caution: they only make admission stricter, and no
// test tells them from their absence (review 2c5-1 N2). They are the rotation
// margin in within, the segment steps of segmentsFor (3, 2 and 1 where 2 and
// 1 were), and owed.largest in admitJournal's count of rotations.

type journalTier uint8

const (
	serviceTier journalTier = iota // releases, reclaims: owed, charged before
	removingTier
	pinTier
	freeingTier
	growingTier
)

// startMargin is what the first append after a start may add: a SEAL and
// an OPEN.
const (
	startFrames = segment.RotationFrames
	startBytes  = segment.RotationBytes
)

// within reports whether used+add fits the tier's share of limit, less at
// least margin.
func (t journalTier) within(used, add, limit, margin int64) bool {
	return add <= t.upTo(limit, margin)-used
}

// upTo is how much of limit the tier may use: its share, less at least
// margin.
func (t journalTier) upTo(limit, margin int64) int64 {
	share := int64(0)
	switch t {
	case growingTier:
		share = limit / 8
	case freeingTier:
		share = limit / 16
	case pinTier:
		share = limit / 32
	}
	return limit - max(share, margin)
}

// operationsLimit is Storage.Limits.Operations or its default.
func (s *Service) operationsLimit() int64 {
	if n := s.config.Storage.Limits.Operations; n != 0 {
		return int64(n)
	}
	return 16384
}

// segmentsFor is the tier's share of the segment count.
func (t journalTier) segmentsFor(limit int) int {
	switch t {
	case growingTier:
		return limit - max(3, limit/8)
	case freeingTier:
		return limit - 2
	case pinTier:
		return limit - 1
	}
	return limit
}

// journalCost is what a set of payloads adds to the journal and the store.
type journalCost struct{ frames, bytes, effects, largest int64 }

func (c *journalCost) add(count, size int64) {
	c.frames += count
	c.bytes += count * size
	c.effects += count
	if count > 0 {
		c.largest = max(c.largest, size)
	}
}

// admitJournal checks a batch of payloads, as journalProtected would append
// them, against the tier's share of every journal history limit. later are
// the frames the command makes the service owe; they are charged with it.
// sealed: the segment will be closed before the batch (history_pace.go).
func (s *Service) admitJournal(ctx context.Context, tier journalTier, id fsapi.UUID, payloads, later []any, sealed bool) error {
	if errors.Is(s.writer.Ready(ctx), segment.ErrNotReady) {
		return fsapi.NoSpace
	}
	var cost, owed journalCost
	for _, p := range payloads {
		n, err := s.encodedSize(id, p)
		if err != nil {
			return err
		}
		cost.add(1, n)
		if _, ok := p.(record.Mutation); ok {
			// Its COMMIT: a reference to the mutation frame (sized by the
			// current tip's, same stream), the authority and one
			// dependency, with room to spare.
			c, err := s.encodedSize(id, record.Commit{Mutation: s.selection.Through, Authority: s.config.Authority, Dependencies: []fsapi.Position{s.selection.Through.Position}})
			if err != nil {
				return err
			}
			cost.frames, cost.bytes = cost.frames+1, cost.bytes+c+256
		}
	}
	if tier != serviceTier {
		var err error
		if owed, err = s.owed(id, later); err != nil {
			return err
		}
	}
	u := s.writer.Usage()
	if sealed {
		u.Left = 0
	}
	frames, bytes, effects := cost.frames+owed.frames, cost.bytes+owed.bytes, cost.effects+owed.effects
	rotations := int64(0)
	if bytes > u.Left {
		// An owed frame that no longer fits leaves less than its own size
		// unused at the end of a segment.
		rotations = 1 + (bytes-u.Left)/max(1, u.SegmentBytes-segment.RotationBytes-owed.largest)
	}
	frames += rotations * segment.RotationFrames
	bytes += rotations * segment.RotationBytes
	totals, err := s.applied.Store.Totals(ctx)
	if err != nil {
		return err
	}
	if !tier.within(u.Frames, frames, int64(s.config.Apply.MaxFrames), startFrames) || !tier.within(u.Bytes, bytes, s.config.Apply.MaxBytes, startBytes) ||
		!tier.within(u.Bytes, bytes, u.BytesLimit, startBytes) || u.Segments+int(rotations) > tier.segmentsFor(u.SegmentsLimit) ||
		!tier.within(int64(totals.Receipts), effects, s.operationsLimit(), 0) {
		return fsapi.NoSpace // journal history limit: only a trim makes room (Storage.Trim)
	}
	return nil
}

// owed is what the service must still append: one release per active pin of
// this serving generation, the reclaims of its orphans, and later.
func (s *Service) owed(id fsapi.UUID, later []any) (journalCost, error) {
	var c journalCost
	if held := s.heldPins(); held > 0 {
		release, err := s.encodedSize(id, s.releaseOf(id, s.config.Storage.Root))
		if err != nil {
			return c, err
		}
		c.add(int64(held), release)
	}
	for _, size := range s.orphans {
		c.add(1, size)
	}
	for _, p := range later {
		n, err := s.encodedSize(id, p)
		if err != nil {
			return c, err
		}
		c.add(1, n)
	}
	return c, nil
}

// releaseOf is the release of a pin whose last reference ended.
func (s *Service) releaseOf(pin fsapi.UUID, object fsapi.ObjectID) record.HandleRelease {
	return record.HandleRelease{Pin: pin, Object: object, ServingGeneration: s.config.Workspace.ID, Incarnation: s.config.Authority.OwnerIncarnation, Reason: 1}
}

// pinOf is the pin of an object's first reference.
func (s *Service) pinOf(pin fsapi.UUID, object fsapi.ObjectID) record.HandlePin {
	return record.HandlePin{Pin: pin, Object: object, ServingGeneration: s.config.Workspace.ID, Incarnation: s.config.Authority.OwnerIncarnation, Reasons: 5}
}

// laterFrames lists what a planned client mutation makes the service append
// after it: a created object's pin and that pin's release, and the reclaim
// of every object it leaves without a name. The second result is the size
// of each of those reclaims, kept in s.orphans until the reclaim.
func (s *Service) laterFrames(op fsapi.UUID, p *plan) ([]any, map[fsapi.ObjectID]int64, error) {
	var later []any
	for id := range p.created {
		later = append(later, s.pinOf(op, id), s.releaseOf(op, id))
	}
	if s.config.Reclamation == nil {
		return later, nil, nil // nothing is ever reclaimed
	}
	sizes := map[fsapi.ObjectID]int64{}
	for id, o := range p.changed {
		if !orphaned(p.before[id], o) {
			continue
		}
		// A copy: syncWindow compacts s.releases in place after a trim, before
		// these are charged. The size then counts citations the trim dropped.
		releases := append([]record.FrameRef(nil), s.releases[id]...)
		if life := s.lifetimes[id]; life != nil && !life.unpinned {
			// It will also cite the release of the pin held now.
			releases = append(releases, s.selection.Through)
		}
		reclaim := record.Reclaim{Object: id, ExpectedObjectRevision: o.Attr.Revision, ExpectedLedgerRevision: o.LedgerRevision, Retention: s.selection.Through, PinsReleased: releases}
		n, fits, err := s.reclaimSize(op, reclaim)
		if err != nil {
			return nil, nil, err
		}
		if !fits {
			continue // its reclaim is shortened and not owed (shortReclaim)
		}
		later = append(later, reclaim)
		sizes[id] = n
	}
	return later, sizes, nil
}

// oweCitation makes the owed reclaim of an orphan, if id is one, larger by the
// release of the pin about to be journaled for it: it had none when it lost
// its name, or that one was released since. It comes before the pin, so the
// pin is admitted with it; undo is for a pin that was refused. A reclaim that
// would no longer fit a segment is not made larger: it is appended with a
// shorter list, which nothing is charged for (shortReclaim).
func (s *Service) oweCitation(op fsapi.UUID, id fsapi.ObjectID) (undo func(), err error) {
	before, owed := s.orphans[id]
	if !owed {
		return func() {}, nil
	}
	// Only the difference counts, so any valid revisions do.
	reclaim := record.Reclaim{Object: id, ExpectedObjectRevision: 1, ExpectedLedgerRevision: 1, Retention: s.selection.Through}
	without, err := s.encodedSize(op, reclaim)
	if err != nil {
		return nil, err
	}
	reclaim.PinsReleased = []record.FrameRef{s.selection.Through}
	with, err := s.encodedSize(op, reclaim)
	if err != nil {
		return nil, err
	}
	if size := before + with - without; size+segment.RotationBytes <= s.writer.Usage().SegmentBytes {
		s.owe(map[fsapi.ObjectID]int64{id: size})
	}
	return func() { s.owe(map[fsapi.ObjectID]int64{id: before}) }, nil
}

// reclaimSize is the frame size of a reclaim. fits is false when no frame can
// hold it: it cites more releases than an array takes, or is larger than a
// segment. Such a reclaim is shortened (shortReclaim), and losing the
// object's last name must not depend on its room. Every other encoding error
// is returned.
func (s *Service) reclaimSize(op fsapi.UUID, r record.Reclaim) (size int64, fits bool, err error) {
	if len(r.PinsReleased) > record.MaxArray {
		return 0, false, nil
	}
	if size, err = s.encodedSize(op, r); err != nil {
		return 0, false, err
	}
	return size, size+segment.RotationBytes <= s.writer.Usage().SegmentBytes, nil
}

func orphaned(before, after storage.Object) bool {
	return before.Attr.Nlink != 0 && after.Attr.Nlink == 0 && len(after.References) == 0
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

// mutationTier classifies a planned client mutation. A write adds payload
// history, and a command that creates an object, adds a name or grows an
// object is growing. An unlink, an rmdir and a truncate to smaller are
// removing: each takes away something a growing command added, so the last
// share cannot be used up by commands that make no room. A setattr and a
// truncate to the same size are freeing only in that they grow nothing.
func mutationTier(c fsapi.Command, p *plan) journalTier {
	switch c.Operation {
	case fsapi.Unlink, fsapi.Rmdir, fsapi.Setattr, fsapi.Truncate:
	default:
		return growingTier
	}
	if len(p.created) != 0 || len(p.newNames) != 0 {
		return growingTier
	}
	shrinks := false
	for id, o := range p.objects {
		old, ok := p.original[id]
		if ok && o.Attr.Size > old.Attr.Size {
			return growingTier
		}
		shrinks = shrinks || ok && o.Attr.Size < old.Attr.Size
	}
	if c.Operation == fsapi.Unlink || c.Operation == fsapi.Rmdir || shrinks {
		return removingTier
	}
	return freeingTier
}

// payloadTier is the tier of frames the service writes itself.
func payloadTier(payloads []any) journalTier {
	tier := serviceTier
	for _, p := range payloads {
		switch p.(type) {
		case record.Mutation:
			return growingTier
		case record.HandlePin:
			tier = pinTier
		}
	}
	return tier
}

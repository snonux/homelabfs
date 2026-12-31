package normalnode

// The frames that the pair of a takeover lacks (step S2, task ad5, T8b). A report has only the ends of the reporter's own
// journals. The decision needs their frames at both nodes, and those of A's journals, of which each node of the pair
// has its own copy. Both come over the messages of S2 and go into the copies of the receiver, by its rules.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

var (
	// errCopyConflict: the copy here has other bytes at a place. One of the two disks is of another history.
	errCopyConflict = errors.New("normalnode: a copy here has other bytes at that place")
	// errFirstReleased: a copy cannot begin in the middle. What a trim released is only in a checkpoint.
	errFirstReleased = errors.New("normalnode: the first frames of this journal were released, and the asker has none of it")
)

// ingester puts a frame into the copy of its stream (receiver.Receiver.Ingest).
type ingester func(ctx context.Context, from record.UUID, frame []byte) (receiver.Reply, error)

// holdings are the ends of the copies here, what the closure checkpoint covers, and how much there is of each journal.
func (r *nodeReport) holdings(ctx context.Context) (h record.ReportHoldings, err error) {
	if err := r.lookForSources(ctx, &h); err != nil {
		return h, err
	}
	for stream, src := range r.memory().sources {
		if stream.Origin == r.self.Node {
			continue
		}
		last, err := src.LastFrame(ctx)
		if err != nil {
			return h, fmt.Errorf("%w: journal %s: %w", ErrReportDisk, stream.Journal, err)
		}
		if last != nil {
			h.Copies = append(h.Copies, *last)
		}
	}
	h.Start, err = r.agreedStart()
	return h, err
}

// lookForSources reads the disk again and notes each journal and copy that can be read whole. One that cannot is an
// error: whoever compares would take it for one that this node lacks. h, if there is one, gets the checkpoint and the sizes.
func (r *nodeReport) lookForSources(ctx context.Context, h *record.ReportHoldings) error {
	d := r.look(ctx)
	if err := errors.Join(d.hangs, d.unknown, d.checkpointErr); err != nil || d.busy {
		return fmt.Errorf("%w: %w", ErrReportDisk, errors.Join(err, stillLooks(d.busy)))
	}
	m := r.memory()
	m.sources = map[record.OriginStream]*segment.OriginSource{}
	for _, s := range d.streams {
		if !s.stream.Journal.Valid() {
			continue
		}
		// The end of an own journal can be cut, which the report judged, and then what the copies had to have is not known.
		if s.src == nil || !onlyErrors(s.err, errOwnUnknown) && (s.stream.Origin != r.self.Node || !onlyErrors(s.err, errOwnCut)) {
			return fmt.Errorf("%w: journal %s of node %s: %w", ErrReportDisk, s.stream.Journal, s.stream.Origin, s.err)
		}
		m.sources[s.stream] = s.src
	}
	if h != nil {
		var err error
		if h.Began, err = r.began(ctx, d.streams); err != nil {
			return fmt.Errorf("%w: what was set aside of the copies: %w", ErrReportDisk, err)
		}
		h.Work, h.Most = d.works(), uint64(r.mostWork())
		for _, s := range d.streams {
			if s.workEnd != nil && s.stream.Origin != r.self.Node {
				h.WorkEnds = append(h.WorkEnds, *s.workEnd)
			}
		}
		if d.checkpoint != nil {
			h.Selected, h.Checkpoint = d.checkpoint.slot, d.checkpoint.sources
		}
	}
	return nil
}

// began gives, for each copy, the last frame of which only the beginning is here: at its end, or where an open put it. A seal behind which
// the copy ends is as good as an empty beginning of the next frame. What a recovery wrote is no work, and one that does not show its kind is
// given beside the last one that does.
func (r *nodeReport) began(ctx context.Context, streams []planStream) (out []record.BegunFrame, err error) {
	copies := map[record.OriginStream]*segment.OriginSource{}
	var all []record.BegunFrame
	for _, s := range streams {
		if s.src == nil || s.stream.Origin == r.self.Node {
			continue
		}
		copies[s.stream] = s.src
		next, sealed, err := s.src.SealedFor(ctx)
		if err != nil {
			return nil, err
		}
		if sealed || s.begun != nil && s.begun.Seal {
			all = append(all, record.BegunFrame{Stream: s.stream, Sequence: next})
		}
		if s.begun != nil && !s.begun.Seal {
			all = append(all, record.Begun(s.stream, s.begun.Sequence, s.begun.Bytes))
		}
	}
	aside, err := receiver.BegunAside(ctx, r.journals.backend, r.authority, r.self.Node, func(s record.OriginStream) *segment.OriginSource { return copies[s] })
	if err != nil {
		return nil, err
	}
	return lastBegun(append(all, aside...)), nil
}

// lastBegun leaves of each stream the last frame with a kind and the last one without. One without a kind that is there with it, too, is
// no other frame.
func lastBegun(all []record.BegunFrame) (out []record.BegunFrame) {
	slices.SortFunc(all, func(x, y record.BegunFrame) int {
		return cmp.Or(compareStreams(x.Stream, y.Stream), cmp.Compare(y.Sequence, x.Sequence), cmp.Compare(y.Kind, x.Kind))
	})
	var known record.BegunFrame
	for _, f := range all {
		if f.Kind != 0 {
			known = f
		} else if known.Stream == f.Stream && known.Sequence == f.Sequence {
			continue
		}
		alike := func(o record.BegunFrame) bool { return o.Stream == f.Stream && (o.Kind == 0) == (f.Kind == 0) }
		if !segment.RecoveryKind(f.Kind) && !slices.ContainsFunc(out, alike) {
			out = append(out, f)
		}
	}
	return out
}

// readFrames gives the frames of stream behind after and up to through, as many as go at once.
func (r *nodeReport) readFrames(ctx context.Context, stream record.OriginStream, after *record.NormalRef, through uint64) (out [][]byte, err error) {
	src := r.memory().sources[stream]
	if src == nil || src.Next() <= through {
		if err := r.lookForSources(ctx, nil); err != nil {
			return nil, err
		}
		if src = r.memory().sources[stream]; src == nil || src.Next() <= through {
			return nil, fmt.Errorf("normalnode: this node has no frame %d of journal %s", through, stream.Journal)
		}
	}
	at, err := src.Cursor(ctx, after)
	if errors.Is(err, segment.ErrCorrupt) { // it is there, and it is not the one that the asker has
		return nil, fmt.Errorf("%w: journal %s, frame %d: %w", errCopyConflict, stream.Journal, after.Sequence, err)
	}
	if err != nil {
		return nil, err
	}
	for size, most := 0, cmp.Or(r.batch, frameBatch); size < most; {
		raw, ref, err := at.Next(ctx)
		if errors.Is(err, io.EOF) || err == nil && ref.Sequence > through {
			break
		}
		if err != nil {
			return nil, err
		}
		if after == nil && len(out) == 0 && ref.Sequence > 1 {
			return nil, errFirstReleased
		}
		out, size = append(out, raw), size+4+len(raw) // each goes with its length before it
	}
	return out, nil
}

// storeFrames puts frames of one stream of another node into the copy, each synced. They are held against the stream
// first, so that nothing of a batch that is wrong is written; the receiver has the last word on each.
func (r *nodeReport) storeFrames(ctx context.Context, stream record.OriginStream, frames [][]byte) error {
	var before uint64
	for i, raw := range frames {
		ref, err := record.NormalReference(raw)
		if err == nil {
			_, err = record.DecodeNormal(raw)
		}
		if err != nil || ref.Stream != stream || i > 0 && ref.Sequence != before+1 {
			return errors.Join(fmt.Errorf("normalnode: frame %d of what came does not belong to journal %s", i+1, stream.Journal), err)
		}
		before = ref.Sequence
	}
	ingest, err := r.copies(ctx)
	if err != nil {
		return err
	}
	r.memory().parts.holds, r.memory().kept = nil, nil // a word from before the other's set was here says too little
	for _, raw := range frames {
		got, err := ingest(ctx, stream.Origin, raw)
		if errors.Is(err, receiver.ErrReleased) {
			continue // the copy had it, and let it go
		}
		if err != nil {
			return err
		}
		switch got.Action {
		case receiver.Appended, receiver.Duplicate:
		case receiver.Conflict:
			return fmt.Errorf("%w: journal %s", errCopyConflict, stream.Journal)
		case receiver.Blocked:
			return errors.New("normalnode: this node has no room for the frames that it lacks")
		default:
			return fmt.Errorf("normalnode: the copy of journal %s goes on at frame %d", stream.Journal, got.HoleAt)
		}
	}
	return nil
}

// openCopies is the receiver of a node that has none open, as it installed nothing. It confirms nothing in the own
// journal, which takes only reports. It stays open for this launch: an open reads every copy whole.
func (r *nodeReport) openCopies(ctx context.Context) (ingester, error) {
	if m := r.memory(); m.receiver != nil {
		return m.receiver.Ingest, nil
	}
	own, err := r.journals.Journal(ctx, r.own())
	if err != nil {
		return nil, err
	}
	journals, unknown := r.journals.earlierSources(ctx, r.authority, r.self.Node, r.current)
	var earlier []*segment.OriginSource
	for _, j := range journals {
		earlier = append(earlier, j.OriginSource)
	}
	rcv, err := receiver.Open(ctx, receiver.Config{Backend: r.journals.backend, Self: r.self, Authority: r.authority, Volume: r.authority.Volumes[0].Volume,
		Own: own.OriginSource, OwnStream: own.Stream(), OwnLimits: r.journals.limits, CopyLimits: r.journals.limits, Earlier: earlier, EarlierUnknown: unknown != nil,
		Covered: func(ctx context.Context, s record.OriginStream) (*record.NormalRef, error) {
			return coveredBy(ctx, r.journals.backend, r.authority, s)
		},
		Readback: &r.journals.installed, Room: r.room, Permitted: func() bool { return false }})
	if err != nil {
		return nil, err
	}
	r.memory().receiver = rcv
	return rcv.Ingest, nil
}

package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

// SnapshotEvidence supplies what A cannot derive itself. Streams returns the
// verified durable prefix of every other stream in the closure's obligation
// inventory, and gets a cut without A's own frames, which are read after it:
// it may open the gate; Meta the checkpoint's artifacts for the joined view; Publish
// makes the encoded manifest durable under its digest. The checkpoint producer
// (checkpoint.go) is one.
type SnapshotEvidence interface {
	Streams(ctx context.Context, cut SnapshotCut) ([]ckpt.Stream, error)
	Meta(ctx context.Context, view ckpt.View) (ckpt.Meta, error)
	Publish(ctx context.Context, digest record.Hash, manifest []byte) error
}

// SnapshotCapturer captures the closure of one install at its closed gate.
func (r *Replication) SnapshotCapturer(generation uint64, e SnapshotEvidence) barrier.Capturer {
	return r.capturer(r.SnapshotGate(generation), e)
}

// capturer is SnapshotCapturer for the owner of gate.
func (r *Replication) capturer(gate SnapshotGate, e SnapshotEvidence) barrier.Capturer {
	return barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, id record.UUID) (ckpt.View, ckpt.Meta, error) {
		cut, own, err := gate.cut(ctx, id)
		if err != nil {
			return ckpt.View{}, ckpt.Meta{}, err
		}
		others, err := e.Streams(ctx, cut)
		if err != nil {
			return ckpt.View{}, ckpt.Meta{}, err
		}
		if cut.Own, err = own(ctx); err != nil {
			return ckpt.View{}, ckpt.Meta{}, err
		}
		view, err := cut.View(others)
		if err != nil {
			return ckpt.View{}, ckpt.Meta{}, err
		}
		meta, err := e.Meta(ctx, view)
		return view, meta, err
	}}
}

// maxSnapshotOwnBytes bounds what a capture reads of A's own stream into
// memory; a longer stream fails the capture.
const maxSnapshotOwnBytes = 256 << 20

// SnapshotCut is what A itself knows of its closure at the closed gate: its
// authority, its newest published cut, its own durable stream and, for every
// origin stream behind that cut, how far its origin asserted it durable. A
// holds the other origins' frames in RAM only, and a capture never reads
// RAM-only frames: their durable copies come from the caller.
type SnapshotCut struct {
	Authority record.NormalAuthority
	Cut       record.SelectedRef
	Own       ckpt.Stream
	Covered   []record.SourceCoverage
}

// SnapshotCut reads the cut for the install generation. The barrier's hold
// must be in place, otherwise it fails. While A's Machine still has work, it waits
// as long as ctx lives.
func (r *Replication) SnapshotCut(ctx context.Context, generation uint64, id record.UUID) (SnapshotCut, error) {
	out, own, err := r.SnapshotGate(generation).cut(ctx, id)
	if err != nil {
		return SnapshotCut{}, err
	}
	out.Own, err = own(ctx)
	return out, err
}

// cut is SnapshotCut under the hold of the gate's owner, from memory alone: own
// reads A's stream up to the cut. Its durable frames never change, so the gate
// may be open again by then. A Sync can come at the closed gate, after the drain; the
// cut waits for it as long as the owner holds the gate.
func (s SnapshotGate) cut(ctx context.Context, id record.UUID) (_ SnapshotCut, own func(context.Context) (ckpt.Stream, error), err error) {
	r, generation := s.r, s.generation
	cl, err := r.snapshotClosure(generation, id)
	if err != nil {
		return SnapshotCut{}, nil, err
	}
	in, ok := r.SnapshotInstalled()
	if !ok || in.Generation != generation {
		return SnapshotCut{}, nil, ErrSnapshotAuthority
	}
	out := SnapshotCut{Authority: in.Authority, Own: ckpt.Stream{Stream: cl.serial.Stream()}}
	var next uint64
	busy := true
	take := func(context.Context) error {
		if !r.snapshot.held(s.owner) {
			return errors.New("normalnode: snapshot cut outside a closed gate")
		}
		if busy = !cl.machine.Quiescent(); busy {
			return nil // a Sync came after the drain
		}
		if cl.gaveRun() {
			return errCutRuns
		}
		if out.Cut, ok = cl.published.Newest(); !ok {
			return errNothingPublished
		}
		out.Covered, next = cl.machine.Coverage(), cl.serial.Next()
		return nil
	}
	for busy {
		if err := cl.serial.Sequence(ctx, take); err != nil {
			return SnapshotCut{}, nil, err
		}
		if !busy {
			break
		}
		select {
		case <-ctx.Done():
			return SnapshotCut{}, nil, fmt.Errorf("normalnode: a Sync holds up the snapshot cut: %w", ctx.Err())
		case <-time.After(drainPoll):
		}
	}
	return out, func(ctx context.Context) (ckpt.Stream, error) {
		stream := out.Own
		var err error
		stream.Anchor, stream.Frames, err = readOwn(ctx, cl.source.source, next)
		return stream, err
	}, nil
}

// readOwn reads the durable frames of A's stream below next. Every appended
// frame is synced before its sequence is taken, so all of them are durable.
func readOwn(ctx context.Context, source any, next uint64) (uint64, [][]byte, error) {
	s, ok := source.(interface {
		Cursor(context.Context, *record.NormalRef) (*segment.OriginCursor, error)
	})
	if !ok {
		return 0, nil, errors.New("normalnode: A's journal cannot be read back")
	}
	cursor, err := s.Cursor(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	var anchor uint64
	var frames [][]byte
	for size := 0; ; {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		raw, ref, err := cursor.Next(ctx)
		if err != nil {
			return 0, nil, fmt.Errorf("normalnode: A's stream below %d: %w", next, err)
		}
		if anchor == 0 {
			anchor = ref.Sequence
		}
		if size += len(raw); size > maxSnapshotOwnBytes {
			return 0, nil, fmt.Errorf("normalnode: A's stream exceeds %d bytes", maxSnapshotOwnBytes)
		}
		frames = append(frames, raw)
		if ref.Sequence == next-1 {
			return anchor, frames, nil
		}
	}
}

// View joins the cut with the other origins' durable streams. It refuses a
// stream that ends before what its origin asserted durable, a missing one and
// a second copy of A's own.
func (c SnapshotCut) View(others []ckpt.Stream) (ckpt.View, error) {
	v := ckpt.View{Authority: c.Authority, Cut: c.Cut, Streams: append([]ckpt.Stream{c.Own}, others...)}
	through := map[record.OriginStream]uint64{}
	for _, s := range v.Streams {
		if _, dup := through[s.Stream]; dup || s.Anchor == 0 {
			return ckpt.View{}, fmt.Errorf("normalnode: stream of origin %s twice, or without an anchor", s.Stream.Origin)
		}
		through[s.Stream] = s.Through()
	}
	if i := slices.IndexFunc(c.Covered, func(s record.SourceCoverage) bool { return through[s.Stream] < s.Through }); i >= 0 {
		s := c.Covered[i]
		return ckpt.View{}, fmt.Errorf("normalnode: the durable copy of origin %s ends at %d, before %d", s.Stream.Origin, through[s.Stream], s.Through)
	}
	return v, nil
}

package normalnode

// The streams behind a checkpoint, read without keeping them (task 9d5, slice 6c4b;
// docs/spec/Checkpoints-W3-producer.md, "What a pass reads"). A manifest names frames of
// the slots after the checkpoint before, which are at most as many as the view takes claims,
// and of each stream only the ends. So only those are kept, and a pass begins to read near
// where the one before ended (client_checkpoint_marks.go).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// streamReader reads the streams for a checkpoint at k. The slots after before are the
// manifest's own. covered is how far the checkpoint before has each stream: up to there
// every frame is of its slots, except for a grant that it lists as unresolved. left is what
// may still be read of the copies.
type streamReader struct {
	k       record.OrderedSlot
	before  uint64
	covered map[record.OriginStream]uint64
	left    int
	// wanted, if not nil, are frames to look for: true once one was read, with this hash.
	wanted map[record.NormalRef]bool
	// old, if not nil, are others of the same kind (retirement.old).
	old map[record.NormalRef]bool
	// floor, if not nil, takes every frame in order (return_floor.go).
	floor *nextFloor
	// open are the grants that the checkpoint before lists as unresolved.
	open []record.NormalRef
	// seen is what earlier passes read. Without it every stream is read whole.
	seen *streamsSeen
}

func (e *checkpointEvidence) reader(cut clientCut) *streamReader {
	r := &streamReader{k: cut.Cut.Slot, covered: map[record.OriginStream]uint64{}, left: maxSnapshotOwnBytes, seen: &e.p.seen}
	if e.leave != nil {
		e.leave.old = e.leave.cl.framesBelow(cut.Cut.Slot)
		if f := e.leave.floor; f != nil {
			maps.Copy(e.leave.old, f.belowPlaces(e.leave.cl.frames.Refs()))
			r.floor = f
		}
		r.wanted, r.old = e.leave.frames, e.leave.old
	}
	if e.current != nil { // the manifest's predecessor, of the same authority (gather)
		r.before, r.open = e.current.Manifest.Cut.Slot.Serial, e.current.Manifest.Unresolved
		for _, s := range e.current.Manifest.Sources {
			r.covered[s.Stream] = s.Through
		}
	}
	return r
}

// readStreams reads the copies up to the cut, and A's own stream up to before next.
func (e *checkpointEvidence) readStreams(ctx context.Context, r *streamReader, next uint64) (others []ckpt.Stream, own ckpt.Stream, err error) {
	began := time.Now()
	r.seen.only(e.streams())
	for _, s := range e.others {
		stream, err := r.copy(ctx, s)
		if err != nil {
			e.p.copiesRead(ctx, began, err)
			return nil, own, err
		}
		// Below the checkpoint before, where the view may have retired claims, a copy may not
		// end. The manifest is held to the rest.
		if end := stream.Through(); e.p.ranged() && end < r.covered[s.Stream] {
			err := fmt.Errorf("normalnode: copy of origin %s: it ends at %d, and the checkpoint has it up to %d", s.Stream.Origin, end, r.covered[s.Stream])
			e.p.copiesRead(ctx, began, err)
			return nil, own, err
		}
		others = append(others, stream)
	}
	e.p.copiesRead(ctx, r.seen.whole(e.others, began), nil)
	own, err = r.own(ctx, e.own, next)
	return others, own, err
}

// readAgain reads the streams behind the current checkpoint like the capture that made it,
// for claims that are left over: no capture runs in this pass (Z1). What it reads is not
// kept.
func (e *checkpointEvidence) readAgain(ctx context.Context, cl *closure) error {
	k := e.current.Manifest.Cut
	if e.leave = e.p.leaving(cl, k); e.leave == nil {
		return nil
	}
	r := e.reader(clientCut{SnapshotCut: SnapshotCut{Cut: k}})
	_, _, err := e.readStreams(ctx, r, r.covered[e.own.Stream]+1)
	return err
}

// took notes a frame that was read.
func (r *streamReader) took(ref record.NormalRef) {
	for _, m := range []map[record.NormalRef]bool{r.wanted, r.old} {
		if _, ok := m[ref]; ok {
			m[ref] = true
		}
	}
}

// copy reads a copy up to before the first frame of a slot after k. It grows on while it
// is read. Listed in the checkpoint, later frames would look as if the baseline held them.
func (r *streamReader) copy(ctx context.Context, s CheckpointStream) (ckpt.Stream, error) {
	out := ckpt.Stream{Stream: s.Stream, Anchor: firstOf(s)}
	w, err := r.walk(ctx, s, &out)
	if err != nil {
		return out, fmt.Errorf("normalnode: copy of origin %s: %w", s.Stream.Origin, err)
	}
	if w.bytes > r.left { // also if nothing is new
		return out, fmt.Errorf("normalnode: copy of origin %s: the copies exceed %d bytes", s.Stream.Origin, maxSnapshotOwnBytes)
	}
	err = w.each(ctx, func(raw []byte, ref record.NormalRef) (bool, error) {
		slot, named, err := r.slot(ref, raw)
		if err != nil {
			return false, err
		}
		if named && (!r.lineage(slot) || slot.Serial > r.k.Serial) {
			return false, nil
		}
		if w.bytes+len(raw) > r.left {
			return false, fmt.Errorf("the copies exceed %d bytes", maxSnapshotOwnBytes)
		}
		return true, w.took(raw, ref, named && r.needs(ref, slot))
	})
	if err != nil {
		return out, fmt.Errorf("normalnode: copy of origin %s: %w", s.Stream.Origin, err)
	}
	r.left -= w.bytes
	w.end()
	return out, nil
}

// own reads A's stream up to before next. Every appended frame is synced before its
// sequence is taken, so all of them are durable. A grant after k is needed as well: the
// manifest lists it as unresolved.
func (r *streamReader) own(ctx context.Context, s CheckpointStream, next uint64) (ckpt.Stream, error) {
	out := ckpt.Stream{Stream: s.Stream, Anchor: firstOf(s)}
	w, err := r.walk(ctx, s, &out)
	if err != nil {
		return out, fmt.Errorf("normalnode: A's stream below %d: %w", next, err)
	}
	take := func(raw []byte, ref record.NormalRef) (bool, error) {
		slot, named, err := r.slot(ref, raw)
		if err != nil {
			return false, err
		}
		if w.bytes+len(raw) > maxSnapshotOwnBytes {
			return false, fmt.Errorf("it exceeds %d bytes", maxSnapshotOwnBytes)
		}
		if out.Read == nil {
			out.Anchor = ref.Sequence
		}
		return ref.Sequence+1 < next, w.took(raw, ref, named && r.lineage(slot) && r.needs(ref, slot) || ref.Kind == record.NormalLifetimeSealKind)
	}
	if w.from+1 != next { // else all of it was read
		err = w.each(ctx, take)
	}
	if err == nil && out.Through()+1 != next {
		err = errors.New("it ends before")
	}
	if err != nil {
		return out, fmt.Errorf("normalnode: A's stream below %d: %w", next, err)
	}
	w.end()
	return out, nil
}

// needs reports whether the manifest can name a frame of slot. It names no acceptance. The
// capture also gets A's seals, one for each return: a slot may need one as its proof.
func (r *streamReader) needs(ref record.NormalRef, slot record.OrderedSlot) bool {
	return slot.Serial > r.before && ref.Kind != record.NormalAcceptanceKind
}

func (r *streamReader) lineage(s record.OrderedSlot) bool {
	return s.Authority == r.k.Authority && s.Sequencer == r.k.Sequencer
}

// slot returns the slot that a frame belongs to, also of a result. named is false for a
// frame of no slot, such as a receiver's checkpoint, and for one that is covered: the
// cursor decoded it, and the manifest does not name it. If that were wrong the capture
// would fail for want of its bytes.
func (r *streamReader) slot(ref record.NormalRef, frame []byte) (slot record.OrderedSlot, named bool, err error) {
	if ref.Sequence <= r.covered[ref.Stream] && ref.Kind != record.NormalGrantKind {
		return slot, false, nil
	}
	n, err := record.DecodeNormal(frame)
	if err != nil {
		return slot, false, err
	}
	if p, ok := n.Payload.(record.NormalResult); ok {
		return p.Selected.Slot, true, nil
	}
	return slotOf(n.Payload)
}

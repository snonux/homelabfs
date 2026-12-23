package receiver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// scanOwn advances the own-stream cursor over every frame appended since the
// last scan. It tracks the open instance's checkpoint count and bytes for the
// budget, and the latest valid checkpoint per foreign stream. Every top-level
// NormalFrontier counts for the budget; only valid ones become evidence.
func (r *Receiver) scanOwn(ctx context.Context) error {
	instances := r.cfg.Own.Instances()
	for {
		data, ref, err := r.ownCursor.Next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if errors.Is(err, segment.ErrReleased) {
			if err := r.rebaseOwn(ctx); err != nil {
				return err
			}
			instances = r.cfg.Own.Instances()
			continue
		}
		if err != nil {
			return err
		}
		r.ownNext = ref.Sequence + 1
		if idx := instanceOf(instances, ref.Sequence); idx != r.ownIndex {
			r.ownIndex, r.ckFrames, r.ckBytes = idx, 0, 0
		}
		if ref.Kind != record.NormalFrontierKind {
			continue
		}
		r.ckFrames++
		r.ckBytes += int64(len(data))
		r.noteCheckpoint(data, ref.Sequence)
	}
}

// rebaseOwn moves the scan to the base of an own stream that was trimmed past
// it. The frames between are gone unread. That overstates nothing: every
// checkpoint this receiver wrote was scanned right after its append, and one
// that was not is still pending.
func (r *Receiver) rebaseOwn(ctx context.Context) error {
	c, err := r.cfg.Own.Cursor(ctx, nil)
	if err != nil {
		return err
	}
	r.ownCursor = c
	return nil
}

func instanceOf(instances []segment.OriginInstance, sequence uint64) int {
	for _, in := range instances {
		if in.First <= sequence && sequence <= in.Last {
			return in.Index
		}
	}
	return -1
}

// noteCheckpoint records one own-stream checkpoint as the latest evidence for
// its foreign stream when it passes the shape check and the stream is in v,
// also when its origin has left S.
func (r *Receiver) noteCheckpoint(data []byte, seq uint64) {
	s, info := r.checkpointIn(data)
	if info == nil {
		return
	}
	info.seq = seq
	var c *copyState
	switch {
	case r.authorize(r.cfg.Self.Node, s) == nil:
		c = r.state(s)
	case r.hasLeft(s):
		c = r.departedState(s)
	default:
		return
	}
	if c.ck != nil && c.ck.launch == info.launch && info.through < c.ck.through {
		// Durable is monotone per launch: a decreasing frame is no evidence.
		return
	}
	c.ck = info
}

// checkpointIn decodes a checkpoint that a launch of this node wrote, or
// returns nil. The caller checks the stream and knows the position.
func (r *Receiver) checkpointIn(data []byte) (record.OriginStream, *checkpointInfo) {
	rec, err := record.DecodeNormal(data)
	if err != nil || rec.Creator.Node != r.cfg.Self.Node {
		return record.OriginStream{}, nil
	}
	f, err := ValidateCheckpoint(rec)
	if err != nil {
		return record.OriginStream{}, nil
	}
	info := &checkpointInfo{data: bytes.Clone(data), through: f.Durable, launch: rec.Creator}
	if f.Durable > 0 {
		info.last = f.Sources[0].Last
	}
	return f.Stream, info
}

// Flush writes every pending checkpoint whose interval has elapsed. A
// checkpoint over the per-instance budget is refused, writes nothing and stays
// pending as CHECKPOINT_BLOCKED; ingest continues meanwhile. On an own stream
// that is trimmed (OriginSource.ReserveRelease) it also writes a checkpoint
// again that would hold back the trim, and while that stream is full it writes
// only what a trim waits for (keep.go).
func (r *Receiver) Flush(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.scanOwn(ctx); err != nil {
		return err
	}
	now := r.cfg.Now()
	for _, c := range r.sorted(r.departedBehind(ctx)...) {
		// A gated copy writes nothing until its install is published. The
		// exact-Last guard is belt-and-braces: a RESYNC copy whose base ref is
		// unknown (the pointer's cut lies above the base) and that has no
		// checkpoint yet has no exact Last to name.
		room := r.cfg.Own.Reserve()
		behind := r.behind(c, room)
		due := (c.pending || c.zeroDue || behind) && !c.lostLaunch && !c.gated && c.src != nil && c.err == nil && (c.through == 0 || c.last.Sequence == c.through)
		if !due || (!c.lastWrite.IsZero() && now.Sub(c.lastWrite) < r.cfg.Interval) {
			continue
		}
		needed := trimmed(room) && (behind || c.awaited(r.cfg.Self))
		if room.Full && !needed {
			c.blocked = true
			continue
		}
		if err := r.writeCheckpoint(ctx, c, needed); err != nil {
			return err
		}
		if !c.blocked {
			c.lastWrite = now
		}
	}
	return nil
}

// sorted returns the state of every stream and of others, in a stable order. It
// needs r.mu held.
func (r *Receiver) sorted(others ...*copyState) []*copyState {
	streams := append(make([]*copyState, 0, len(r.streams)+len(others)), others...)
	for _, c := range r.streams {
		streams = append(streams, c)
	}
	slices.SortFunc(streams, func(a, b *copyState) int { return bytes.Compare(streamKey(a.stream), streamKey(b.stream)) })
	return streams
}

func streamKey(s record.OriginStream) []byte {
	var b []byte
	for _, u := range []record.UUID{s.Origin, s.Journal} {
		b = append(b, u[:]...)
	}
	return b
}

// writeCheckpoint appends one checkpoint for c into r's own stream, opening
// the stream with OriginOpen first if r has never written it. The copy frames
// through c.through are already synced (OriginSource syncs before Append
// returns), and Own.Append syncs the checkpoint before it becomes the reply.
// One that a trim needs is not held to the budget: a node that writes nothing
// else never begins an instance with a fresh one, and would block every other
// node's trims for good.
func (r *Receiver) writeCheckpoint(ctx context.Context, c *copyState, needed bool) error {
	if r.ownNext == 1 {
		if err := r.openOwn(ctx); err != nil {
			return err
		}
	}
	data, err := record.EncodeNormal(r.checkpointRecord(c))
	if err != nil {
		return err
	}
	if !needed && !r.budgetAllows(int64(len(data))) {
		c.blocked = true
		return nil
	}
	if _, err := r.cfg.Own.Append(ctx, data); err != nil {
		if trimmed(r.cfg.Own.Reserve()) && errors.Is(err, segment.ErrNoRoom) {
			c.blocked = true // nothing written; a trim makes room
			return nil
		}
		return err
	}
	if err := r.scanOwn(ctx); err != nil {
		return err
	}
	c.pending, c.zeroDue, c.blocked = false, false, false
	c.zeroDone = c.zeroDone || c.through == 0
	if c.state == StateLost {
		c.state = StateOK
	}
	return nil
}

func (r *Receiver) openOwn(ctx context.Context) error {
	maxBytes := r.cfg.OwnLimits.Instance.Bytes
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
	open := record.NormalRecord{Stream: r.cfg.OwnStream, Sequence: 1, Operation: operationID(r.cfg.OwnStream, 1), Creator: r.cfg.Self, Payload: record.OriginOpen{Segment: r.cfg.OwnStream.Journal, MaximumBytes: uint64(max(maxBytes, 1024))}}
	data, err := record.EncodeNormal(open)
	if err != nil {
		return err
	}
	if _, err := r.cfg.Own.Append(ctx, data); err != nil {
		return err
	}
	return r.scanOwn(ctx)
}

func (r *Receiver) checkpointRecord(c *copyState) record.NormalRecord {
	f := record.NormalFrontier{Stream: c.stream, Received: c.through, Durable: c.through}
	if c.through > 0 {
		f.Sources = []record.SourceCoverage{{Stream: c.stream, Holder: r.cfg.Self, Through: c.through, Last: c.last}}
	}
	if r.cfg.Cuts != nil {
		f.Selected, f.Installed, f.Checkpoint = normalizeCuts(r.cfg.Cuts(c.stream))
	}
	seq := r.ownNext
	return record.NormalRecord{Stream: r.cfg.OwnStream, Sequence: seq, Operation: operationID(r.cfg.OwnStream, seq), Creator: r.cfg.Self, Observed: timestamp(r.cfg.Now()), Payload: f}
}

// budgetAllows reports whether a checkpoint of size bytes fits the open
// instance's checkpoint ceiling. A frame that will roll into a new instance
// meets a fresh budget.
func (r *Receiver) budgetAllows(size int64) bool {
	instances := r.cfg.Own.Instances()
	frames, used := r.ckFrames, r.ckBytes
	if n := len(instances); n > 0 {
		open := instances[n-1]
		segs, limitBytes := r.cfg.OwnLimits.Instance.Segments, r.cfg.OwnLimits.Instance.Bytes
		if segs == 0 {
			segs = 4096
		}
		if limitBytes == 0 {
			limitBytes = 64 << 20
		}
		if open.Sealed || open.Last-open.First+1 >= uint64(segs) || size > limitBytes-open.Bytes {
			frames, used = 0, 0
		}
	}
	return frames+1 <= r.maxFrames && used+size <= r.maxBytes
}

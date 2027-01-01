package receiver

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"slices"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// scanOwn advances the own-stream cursor over every frame appended since the
// last scan. It counts the checkpoints and their bytes per instance for the
// budget (budget.go), and the latest valid checkpoint per foreign stream. Every top-level
// NormalFrontier counts for the budget; only valid ones become evidence.
func (r *Receiver) scanOwn(ctx context.Context) error {
	instances := r.cfg.Own.Instances()
	r.forgetTrimmed(instances)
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
			r.forgetTrimmed(instances)
			continue
		}
		if err != nil {
			return err
		}
		r.ownNext = ref.Sequence + 1
		if ref.Kind != record.NormalFrontierKind {
			continue
		}
		r.noteUse(instanceOf(instances, ref.Sequence), int64(len(data)))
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
	c.confirms(info)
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

// turnWork bounds one turn of a flush pass (FlushIn): so many checkpoints it
// tries to write, each with a sync, and copies of departed origins it verifies.
const turnWork = 16

// Flush is FlushIn for a caller that already excludes, or does not have, other
// appends to r's own stream.
func (r *Receiver) Flush(ctx context.Context) error {
	return r.FlushIn(ctx, func(turn func() error) error { return turn() })
}

// FlushIn writes every pending checkpoint whose interval has elapsed. A
// checkpoint over the budget (budget.go) is refused, writes nothing and stays
// pending as CHECKPOINT_BLOCKED; ingest continues meanwhile. On an own stream
// that is trimmed (OriginSource.ReserveRelease) it also writes a checkpoint
// again that would hold back the trim, and while that stream is full it writes
// only what a trim waits for (keep.go). Config.OwnRoom can hold back more.
//
// One pass goes once through every copy there is when it begins, in turns of
// turnWork. exclusive runs each turn while every other append to r's own stream
// waits; between two turns those appends and Ingest go on. An error of exclusive
// or of a turn ends the pass, and what is left stays pending. So does
// ErrNotPermitted, and an install, which is no error (lockInstall).
func (r *Receiver) FlushIn(ctx context.Context, exclusive func(turn func() error) error) error {
	var left []*copyState
	begun := false
	for !begun || len(left) > 0 {
		err := exclusive(func() (err error) {
			if !r.turns.TryRLock() {
				left, begun = nil, true
				return nil
			}
			defer r.turns.RUnlock()
			r.mu.Lock()
			defer r.mu.Unlock()
			if !begun {
				left, begun = r.sorted(slices.Collect(maps.Values(r.departed))...), true
			}
			left, err = r.flushTurn(ctx, left)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// flushTurn flushes the copies from the front of todo and returns the rest. What
// the own stream has room for is read again after each write only: nothing else
// changes it during a turn, and with thousands of streams it is slow to compute.
func (r *Receiver) flushTurn(ctx context.Context, todo []*copyState) ([]*copyState, error) {
	if err := r.scanOwn(ctx); err != nil {
		return todo, err
	}
	if r.cfg.Opens && r.ownNext == 1 && (r.cfg.OwnRoom == nil || r.cfg.OwnRoom(false)) {
		if err := r.openOwn(ctx); err != nil {
			return todo, err
		}
	}
	now, own := r.cfg.Now(), r.ownRoom()
	for work := 0; len(todo) > 0 && work < turnWork; todo = todo[1:] {
		c := todo[0]
		c.looksAgain(ctx)
		behind := r.behind(c, own)
		if r.departed[c.stream] == c {
			if !behind {
				continue
			}
			if c.src == nil && c.err == nil {
				work++
			}
			if !r.departedReady(ctx, c) {
				continue
			}
		}
		if !c.due(behind) || !r.founded(c) || (!c.urged && !c.lastWrite.IsZero() && now.Sub(c.lastWrite) < r.cfg.Interval) {
			continue
		}
		needed := trimmed(own.state) && (behind || c.awaited(r.cfg.Self))
		if own.state.Full && !needed || r.cfg.OwnRoom != nil && !r.cfg.OwnRoom(needed) {
			c.blocked = true
			continue
		}
		work++
		next := r.ownNext
		if err := r.writeCheckpoint(ctx, c, needed); err != nil {
			return todo, err
		}
		if !c.blocked {
			c.lastWrite = now
		}
		if r.ownNext != next {
			own = r.ownRoom()
		}
	}
	return todo, nil
}

// Urge has the next flush write the checkpoint of s, if one is due, without waiting for
// Config.Interval and outside of the budget: a write of its creator is waiting for it (a creator
// that keeps no copy of its own; docs/design/Fourth-node.md).
func (r *Receiver) Urge(s record.OriginStream) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.streams[s]; c != nil && c.pending {
		c.urged = true
	}
}

// due reports whether c has a checkpoint to write. A gated copy writes nothing
// until its install is published. The exact-Last guard is belt-and-braces: a
// RESYNC copy whose base ref is unknown (the pointer's cut lies above the base)
// and that has no checkpoint yet has no exact Last to name.
func (c *copyState) due(behind bool) bool {
	return (c.pending || c.zeroDue || behind) && !c.lostLaunch && !c.gated && c.src != nil && c.err == nil && (c.through == 0 || c.last.Sequence == c.through)
}

// sorted returns the state of every stream and of others, in a stable order. It
// needs r.mu held.
func (r *Receiver) sorted(others ...*copyState) []*copyState {
	streams := slices.AppendSeq(others, maps.Values(r.streams))
	slices.SortFunc(streams, func(a, b *copyState) int { return compareStreams(a.stream, b.stream) })
	return streams
}

// compareStreams orders the streams of one volume.
func compareStreams(a, b record.OriginStream) int {
	return cmp.Or(bytes.Compare(a.Origin[:], b.Origin[:]), bytes.Compare(a.Journal[:], b.Journal[:]))
}

// writeCheckpoint appends one checkpoint for c into r's own stream, opening
// the stream with OriginOpen first if r has never written it. The copy frames
// through c.through are already synced (OriginSource syncs before Append
// returns), and Own.Append syncs the checkpoint before it becomes the reply.
// One that a trim needs is not held to the budget: a node that writes nothing
// else never begins an instance with a fresh one, and would block every other
// node's trims for good. Neither is one that a write waits for (Urge).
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
	if !needed && !c.urged && !r.budgetAllows(int64(len(data))) {
		c.blocked = true
		return nil
	}
	if _, err := r.appendOwn(ctx, data); err != nil {
		if trimmed(r.cfg.Own.Reserve()) && errors.Is(err, segment.ErrNoRoom) {
			c.blocked = true // nothing written; a trim makes room
			return nil
		}
		return err
	}
	if err := r.scanOwn(ctx); err != nil {
		return err
	}
	c.pending, c.zeroDue, c.blocked, c.urged = false, false, false, false
	c.zeroDone = c.zeroDone || c.through == 0
	return nil
}

// ErrNotPermitted ends a flush pass, or an install before it changes a copy: Config.Permitted
// says no. What is left stays pending.
var ErrNotPermitted = errors.New("receiver: this node may not append to its own stream or install now")

func (r *Receiver) permitted() bool { return r.cfg.Permitted == nil || r.cfg.Permitted() }

// appendOwn asks for permission before each frame, not once in a pass: a promise that
// closes the authority during a pass of thousands of checkpoints is followed by the one
// frame at most whose write it met.
func (r *Receiver) appendOwn(ctx context.Context, data []byte) (record.NormalRef, error) {
	if !r.permitted() {
		return record.NormalRef{}, ErrNotPermitted
	}
	ref, err := r.cfg.Own.Append(ctx, data)
	if err == nil && r.cfg.Wrote != nil {
		r.cfg.Wrote(ref, data)
	}
	return ref, err
}

// OpeningOf is the first frame of the stream own of self, for whoever has to have one there before a receiver writes.
func OpeningOf(own record.OriginStream, self record.Launch, limits segment.OriginLimits) record.NormalRecord {
	maxBytes := limits.Instance.Bytes
	if maxBytes == 0 {
		maxBytes = 64 << 20
	}
	return record.NormalRecord{Stream: own, Sequence: 1, Operation: operationID(own, 1), Creator: self, Payload: record.OriginOpen{Segment: own.Journal, MaximumBytes: uint64(max(maxBytes, 1024))}}
}

func (r *Receiver) openOwn(ctx context.Context) error {
	data, err := record.EncodeNormal(OpeningOf(r.cfg.OwnStream, r.cfg.Self, r.cfg.OwnLimits))
	if err != nil {
		return err
	}
	if _, err := r.appendOwn(ctx, data); err != nil {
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

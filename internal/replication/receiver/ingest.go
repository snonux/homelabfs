package receiver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

func parseUUID(s string) (record.UUID, error) { return fsapi.ParseUUID(s) }

func timestamp(t time.Time) record.Time {
	return record.Time{Seconds: t.Unix(), Nanoseconds: uint32(t.Nanosecond())}
}

// Ingest applies the D5 table to one exact original frame forwarded by
// forwarder (the origin itself or a historical forwarder in S). Rejections
// return ErrRejected and change nothing. A copy I/O failure poisons only that
// stream's copy until reopen and is returned as an error.
func (r *Receiver) Ingest(ctx context.Context, forwarder record.UUID, frame []byte) (Reply, error) {
	ref, err := record.NormalReference(frame)
	if err != nil {
		return Reply{}, errors.Join(ErrRejected, err)
	}
	if _, err := record.DecodeNormal(frame); err != nil {
		return Reply{}, errors.Join(ErrRejected, err)
	}
	if err := r.authorize(forwarder, ref.Stream); err != nil {
		return Reply{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.load(ctx, ref.Stream)
	if err != nil {
		return Reply{}, err
	}
	action, err := r.apply(ctx, c, ref, frame)
	if err != nil {
		return Reply{}, err
	}
	return r.reply(c, action), nil
}

func (r *Receiver) apply(ctx context.Context, c *copyState, ref record.NormalRef, frame []byte) (Action, error) {
	switch n := ref.Sequence; {
	case c.state == StateConflict:
		return Conflict, nil
	case n <= c.through:
		_, err := c.src.Append(ctx, frame)
		if errors.Is(err, segment.ErrCorrupt) {
			return r.conflict(ctx, c, n, frame)
		}
		return Duplicate, err
	case n > c.through+1:
		// HoleAt is recorded in every state (LOST included) for the need.
		c.holeAt = c.through + 1
		if c.state == StateOK {
			c.state = StateHole
		}
		return Hole, nil
	case c.state == StateCapped:
		return Blocked, nil
	}
	if _, err := c.src.Append(ctx, frame); err != nil {
		if errors.Is(err, segment.ErrLimit) {
			// Stop ingest for s at the cap; never skip a frame.
			c.state = StateCapped
			return Blocked, nil
		}
		c.state, c.err = StateFailed, err
		return 0, err
	}
	c.through, c.last = ref.Sequence, ref
	if c.holeAt != 0 && c.holeAt <= c.through {
		c.holeAt = 0
		if c.state == StateHole {
			c.state = StateOK
		}
	}
	if ref.Kind != record.NormalFrontierKind && ref.Sequence > c.checkpointThrough() {
		c.pending = true
	}
	return Appended, nil
}

// conflict preserves the arriving bytes beside the untouched copy and stops
// ingest for s. The preserved file also re-blocks the stream after restart.
func (r *Receiver) conflict(ctx context.Context, c *copyState, n uint64, frame []byte) (Action, error) {
	dir := quarantineRoot + "/" + streamSuffix(c.stream)
	if _, err := preserve(ctx, r.cfg.Backend, dir, fmt.Sprintf("s%020d", n), frame); err != nil {
		c.state, c.err = StateFailed, err
		return 0, err
	}
	c.state = StateConflict
	return Conflict, nil
}

func (c *copyState) checkpointThrough() uint64 {
	if c.ck == nil {
		return 0
	}
	return c.ck.through
}

func (r *Receiver) reply(c *copyState, action Action) Reply {
	rep := Reply{Stream: c.stream, Action: action, Through: c.through}
	if action == Hole || action == Progress {
		rep.HoleAt = c.through + 1
	}
	if c.ck != nil {
		rep.Checkpoint = append([]byte(nil), c.ck.data...)
	}
	return rep
}

// Need returns the PROGRESS r owes a sender of s: its latest durable
// checkpoint and the resume point. For a stream r holds nothing of, it creates
// the empty copy and makes the one Durable=0 checkpoint of this launch due.
func (r *Receiver) Need(ctx context.Context, s record.OriginStream) (Reply, error) {
	if err := r.authorize(r.cfg.Self.Node, s); err != nil {
		return Reply{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.load(ctx, s)
	if err != nil {
		return Reply{}, err
	}
	if c.through == 0 && !c.zeroDone && (c.ck == nil || c.ck.launch != r.cfg.Self) {
		c.zeroDue = true
	}
	return r.reply(c, Progress), nil
}

// Status reports the receiver side of the lag vector for s; State is zero for
// a stream the receiver has never seen.
func (r *Receiver) Status(s record.OriginStream) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.streams[s]
	if c == nil {
		return Status{}
	}
	return Status{State: c.state, Through: c.through, CheckpointThrough: c.checkpointThrough(), HoleAt: c.holeAt, Pending: c.pending || c.zeroDue, Blocked: c.blocked}
}

// Quarantined returns the preserved conflicting byte sets for s.
func (r *Receiver) Quarantined(ctx context.Context, s record.OriginStream) ([][]byte, error) {
	dir := quarantineRoot + "/" + streamSuffix(s)
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(names))
	for _, n := range names {
		b, err := readWhole(ctx, r.cfg.Backend, dir+"/"+n)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// StageGatedBase is the receiver side of the checkpoint-resynchronization
// transition for a stream whose needed prefix no durable holder still has. It
// writes the pinned base only into a private gated destination after the
// explicit transition approves its exact hash. The base never enters the copy,
// never advances Through, never counts as coverage and leaves the hole open;
// installing it belongs to the transition (8r3). It returns the path.
func (r *Receiver) StageGatedBase(ctx context.Context, s record.OriginStream, base []byte, approval ResyncApproval) (string, error) {
	if err := r.authorize(r.cfg.Self.Node, s); err != nil {
		return "", err
	}
	if approval == nil || len(base) == 0 {
		return "", fmt.Errorf("receiver: gated base requires an explicit resynchronization transition")
	}
	if err := approval.ApproveResync(s, sha256.Sum256(base)); err != nil {
		return "", fmt.Errorf("receiver: gated base refused: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return preserve(ctx, r.cfg.Backend, gatedRoot+"/"+streamSuffix(s), "base", base)
}

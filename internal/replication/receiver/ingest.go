package receiver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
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
	if r.streams[ref.Stream] == nil {
		if room, _ := r.roomFor(ref, frame); !room {
			return Reply{Stream: ref.Stream, Action: Blocked}, nil // a new copy has files of its own
		}
	}
	c, err := r.load(ctx, ref.Stream)
	if err != nil {
		return Reply{}, err
	}
	if c.gated {
		return Reply{}, fmt.Errorf("%w: %w", ErrRejected, ErrResyncPending)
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
	case n < base(c.src):
		return 0, fmt.Errorf("%w: frame %d of journal %s", ErrReleased, n, c.stream.Journal)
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
	case c.isAnother(ref):
		return r.conflict(ctx, c, n, frame)
	}
	if r.cfg.Pinned != nil && r.cfg.Pinned(c.stream, c.src, len(frame)) {
		return Blocked, nil // a full pin: the frame stays owed, and the copy is not capped
	}
	var room bool
	if room, c.trimWaits = r.roomFor(ref, frame); !room {
		return Blocked, nil
	}
	if c.held != nil { // the cut beginning of this very frame
		if err := r.releaseHeld(ctx, c, frame); errors.Is(err, segment.ErrOtherFrame) {
			return r.conflict(ctx, c, ref.Sequence, frame)
		} else if err != nil {
			return 0, err
		}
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
	c.advance(ref)
	if c.holeAt != 0 && c.holeAt <= c.through {
		c.holeAt = 0
		if c.state == StateHole {
			c.state = StateOK
		}
	}
	c.cameBack(ref)
	if ref.Kind != record.NormalFrontierKind && ref.Sequence > c.checkpointThrough() {
		c.pending = true
	}
	return Appended, nil
}

// CopyFrame is what a frame of another node is to the trims.
type CopyFrame uint8

const (
	Ordinary CopyFrame = iota
	// CopiedCheckpoint is one of the creator's own receiver checkpoints. They stand between its
	// last owed frame and its release, and a copy takes no frame before those in front of it.
	CopiedCheckpoint
	// CopiedRelease is a release: a trim waits until every replica has confirmed it.
	CopiedRelease
)

// roomFor asks Config.Room for a frame that a copy would take next. waits is what the frame is to
// a trim that may wait for it, if there is no room.
func (r *Receiver) roomFor(ref record.NormalRef, frame []byte) (room bool, waits CopyFrame) {
	if r.cfg.Room == nil || r.cfg.Room(len(frame), Ordinary) {
		return true, Ordinary
	}
	kind := r.copyFrame(ref)
	if kind != Ordinary && r.cfg.Room(len(frame), kind) {
		return true, Ordinary
	}
	return false, kind
}

// copyFrame: a checkpoint counts only while r's own stream is trimmed: without trims nothing gives
// its room back. A release needs no such rule, since only trims write one. Reserve is slow with
// many streams, so it is asked last.
func (r *Receiver) copyFrame(ref record.NormalRef) CopyFrame {
	switch {
	case ref.Kind == record.NormalSourceReleaseKind:
		return CopiedRelease
	case ref.Kind == record.NormalFrontierKind && trimmed(r.cfg.Own.Reserve()):
		return CopiedCheckpoint
	}
	return Ordinary
}

// Exclusive runs write while the receiver takes no frame and writes no checkpoint. write must
// not call r. The caller holds the own stream's lock, as for Flush.
func (r *Receiver) Exclusive(write func() error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return write()
}

// base is the first sequence a copy still holds or would take.
func base(src *segment.OriginSource) uint64 {
	if as := src.Anchors(); len(as) > 0 {
		return as[len(as)-1].First
	}
	return 1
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

// advance moves the end of the verified copy to ref.
func (c *copyState) advance(ref record.NormalRef) {
	c.through, c.last, c.trimWaits = ref.Sequence, ref, Ordinary
	if ref.Kind == record.NormalSourceReleaseKind {
		c.released = ref.Sequence
	}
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
	if c.ck != nil && r.founded(c) {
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

// Checkpoint is one durable checkpoint frame of r's own stream: Stream is the
// foreign stream it covers, Last the last frame there that it confirms (zero: none), Ref
// names the checkpoint's own frame, Frame is its exact bytes.
type Checkpoint struct {
	Stream record.OriginStream
	Last   record.NormalRef
	Ref    record.NormalRef
	Frame  []byte
}

// Checkpoints returns the latest checkpoint of every stream that this launch
// wrote, in a stable order. One of an earlier launch is left out: it says
// nothing about what this launch verified. So is one of a copy that rests on an installed
// checkpoint that does not read (mend.go).
func (r *Receiver) Checkpoints() ([]Checkpoint, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Checkpoint
	for s, c := range r.streams {
		if c.ck == nil || c.ck.launch != r.cfg.Self || !r.founded(c) {
			continue
		}
		ref, err := record.NormalReference(c.ck.data)
		if err != nil {
			return nil, err
		}
		out = append(out, Checkpoint{Stream: s, Last: c.ck.last, Ref: ref, Frame: bytes.Clone(c.ck.data)})
	}
	slices.SortFunc(out, func(a, b Checkpoint) int { return compareStreams(a.Stream, b.Stream) })
	return out, nil
}

// ReadCheckpoint reads the frame of k, one of Checkpoints, from the disk again.
func (r *Receiver) ReadCheckpoint(ctx context.Context, k Checkpoint) ([]byte, error) {
	return r.cfg.Own.Read(ctx, k.Ref)
}

// Status reports the receiver side of the lag vector for s; State is zero for
// a stream the receiver has never seen.
func (r *Receiver) Status(s record.OriginStream) Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.streams[s]
	if c == nil {
		// A departed one is reported once its copy was looked at.
		if c = r.departed[s]; c == nil || c.src == nil && c.err == nil {
			return Status{}
		}
	}
	return Status{State: c.state, Through: c.through, CheckpointThrough: c.checkpointThrough(), HoleAt: c.holeAt, Pending: c.pending || c.zeroDue, Blocked: c.blocked, TrimWaits: c.trimWaits}
}

// Quarantined returns the preserved conflicting byte sets for s. It skips the
// temporary file of a preservation that a power cut stopped: no frame was kept.
// A file that does not hold the bytes its name promises (an older version could
// leave one unfinished) is no evidence; the error names each, beside the others.
// Both block the stream all the same.
func (r *Receiver) Quarantined(ctx context.Context, s record.OriginStream) ([][]byte, error) {
	dir := quarantineRoot + "/" + streamSuffix(s)
	names, err := listNames(ctx, r.cfg.Backend, dir)
	if err != nil {
		return nil, err
	}
	out := make([][]byte, 0, len(names))
	var damaged error
	for _, n := range names {
		if stageTemp.MatchString(n) {
			continue
		}
		b, err := readWhole(ctx, r.cfg.Backend, dir+"/"+n)
		if err != nil {
			return nil, err
		}
		if !strings.HasSuffix(n, fmt.Sprintf("-%x.bin", sha256.Sum256(b))) {
			damaged = errors.Join(damaged, fmt.Errorf("receiver: preserved frame %s/%s is unfinished or damaged (%d bytes): it proves that a conflict was seen, not what arrived; keep it, the stream stays blocked until the operator resolves the conflict", dir, n, len(b)))
			continue
		}
		out = append(out, b)
	}
	return out, damaged
}

package receiver

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
)

// Trims of copies (task gb5; docs/spec/Checkpoints-W3-daemon-wiring.md). The
// receiver owns every copy's open source, so a trim runs inside it.

// ErrCopyKept refuses the trim of a copy whose state does not prove that this
// node can lose a prefix of it.
var ErrCopyKept = errors.New("receiver: this copy may not be trimmed")

// CopyEvidence is what the trim of a copy is decided on. Checkpoint is the
// sequence that this node's latest durable checkpoint of the stream names. The
// copy must keep that frame: without it the next lifetime reads the copy as LOST.
type CopyEvidence struct {
	Source     *segment.OriginSource
	Checkpoint uint64
}

// Copies lists every stream this receiver has a copy of, in a stable order.
func (r *Receiver) Copies() []record.OriginStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []record.OriginStream
	for _, c := range r.sorted() {
		if c.src != nil {
			out = append(out, c.stream)
		}
	}
	return out
}

// CopyEvidence returns the evidence for the copy of s. Frames that arrive later
// only add to it, and a later checkpoint names a higher frame.
func (r *Receiver) CopyEvidence(s record.OriginStream) (CopyEvidence, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.trimmable(s)
	if err != nil {
		return CopyEvidence{}, err
	}
	return CopyEvidence{Source: c.src, Checkpoint: c.ck.through}, nil
}

// ErrCopyUnusable refuses to read a copy that is failed, or that a resync is
// about to replace.
var ErrCopyUnusable = errors.New("receiver: this copy is not usable")

// Copy returns the open source of the copy of s for a reader. Its verified
// prefix is durable and only grows, unless the caller lets a trim run.
func (r *Receiver) Copy(s record.OriginStream) (*segment.OriginSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.usable(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCopyUnusable, err)
	}
	return c.src, nil
}

// ErrNotYet says that a copy does not hold a frame now and may do so later.
var ErrNotYet = errors.New("receiver: this copy does not hold the frame yet")

// Holds reports whether this node's own disk has exactly the given frames, all of one
// foreign stream: its copy is in state OK, reaches them, and each file, read now, has
// the frame's hash. The copy takes a frame only after it synced file and directory,
// and an open syncs anew what an earlier lifetime left, so such a frame is durable
// here. A frame that is below the base of the copy, or differs, is an error; one that
// has not arrived, or a copy with a gap, is ErrNotYet.
func (r *Receiver) Holds(ctx context.Context, frames ...record.NormalRef) error {
	if len(frames) == 0 {
		return errors.New("receiver: no frame to look for")
	}
	src, err := r.reaches(frames)
	if err != nil {
		return err
	}
	for _, ref := range frames { // no lock: a slow disk holds up no ingest
		if _, err := src.Read(ctx, ref); err != nil {
			r.noteReadAgain(ctx, src, ref, err)
			return fmt.Errorf("receiver: frame %d of the copy of origin %s: %w", ref.Sequence, ref.Stream.Origin, err)
		}
	}
	return nil
}

// reaches returns the copy of the one stream of frames if its synced prefix reaches
// them all.
func (r *Receiver) reaches(frames []record.NormalRef) (*segment.OriginSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := frames[0].Stream
	if c := r.streams[s]; c == nil || c.src == nil && c.err == nil {
		return nil, fmt.Errorf("%w: no copy of origin %s", ErrNotYet, s.Origin)
	}
	c, err := r.usable(s)
	if err != nil {
		return nil, fmt.Errorf("%w: origin %s: %w", ErrCopyUnusable, s.Origin, err)
	}
	if c.state == StateCapped {
		return nil, fmt.Errorf("%w: origin %s: the copy is full", ErrCopyUnusable, s.Origin)
	}
	for _, ref := range frames {
		switch {
		case ref.Stream != s:
			return nil, errors.New("receiver: frames of more than one stream")
		case c.state != StateOK || ref.Sequence > c.through:
			return nil, fmt.Errorf("%w: frame %d, the copy ends at %d", ErrNotYet, ref.Sequence, c.through)
		}
	}
	return c.src, nil
}

// RefusedCopy is a copy on this node's disk that nobody may rest on, and why.
type RefusedCopy struct {
	Stream record.OriginStream
	Err    error
}

// Refused lists the copies that are failed, in conflict, lost, full or about to be
// replaced. One that is only behind, with a gap or not, is none of them. It looks at no
// file: a frame that went bad since it was read is not in it.
func (r *Receiver) Refused() (out []RefusedCopy) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.sorted() {
		if c.src == nil && c.err == nil {
			continue // no copy yet
		}
		_, err := r.usable(c.stream)
		switch {
		case c.err != nil:
			err = c.err
		case c.state == StateConflict:
			err = errors.New("in conflict: the origin sent other bytes at a position that it has")
		case c.state == StateLost:
			err = fmt.Errorf("it lost frames that it had: it ends at %d, confirmed was %d", c.through, c.confirmed())
		case c.state == StateCapped:
			err = errors.New("it is full")
		}
		if err != nil {
			out = append(out, RefusedCopy{c.stream, err})
		}
	}
	return out
}

// usable needs r.mu held.
func (r *Receiver) usable(s record.OriginStream) (*copyState, error) {
	c, err := r.readable(s)
	if err == nil && !r.founded(c) {
		return nil, fmt.Errorf("it rests on the installed checkpoint, which does not read: %w", r.broken)
	}
	return c, err
}

// readable is usable for the frames of the copy alone, whatever is below them.
func (r *Receiver) readable(s record.OriginStream) (*copyState, error) {
	c := r.streams[s]
	switch {
	case c == nil || c.src == nil:
		return nil, errors.New("it is not open")
	case c.err != nil:
		return nil, c.err
	case c.gated || c.state != StateOK && c.state != StateHole && c.state != StateCapped:
		return nil, fmt.Errorf("state %d, resync pending %v", c.state, c.gated)
	case len(c.missing) > 0: // and full as well
		return nil, fmt.Errorf("it lost frame %d, which this node confirmed", c.confirmed())
	}
	return c, nil
}

// trimmable needs r.mu held.
func (r *Receiver) trimmable(s record.OriginStream) (*copyState, error) {
	c, err := r.usable(s)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCopyKept, err)
	}
	if c.ck == nil || c.ck.launch != r.cfg.Self || c.ck.through == 0 {
		return nil, fmt.Errorf("%w: this lifetime has no checkpoint of it yet", ErrCopyKept)
	}
	return c, nil
}

// TrimCopy runs trim on the copy of s and the backend that maps to its files,
// while the receiver takes no frame and writes no checkpoint. When trim
// reports a change, with or without an error, the copy is reopened. One that
// does not reopen fails until the next Open; the other copies go on. trim must
// not call the Receiver. The caller holds the own stream's lock, as for Flush.
func (r *Receiver) TrimCopy(ctx context.Context, s record.OriginStream, trim func(src *segment.OriginSource, copies segment.Backend) (changed bool, err error)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, err := r.trimmable(s)
	if err != nil {
		return err
	}
	changed, err := trim(c.src, r.copies)
	if !changed {
		return err
	}
	// Not cut by ctx: a canceled reopen would fail a sound copy.
	if rerr := c.src.Reopen(context.WithoutCancel(ctx)); rerr != nil {
		c.state, c.err = StateFailed, rerr
		return errors.Join(err, rerr)
	}
	if c.state == StateCapped {
		c.state = StateOK // there may be room now; the next frame finds out
	}
	return err
}

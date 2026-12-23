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

// trimmable needs r.mu held.
func (r *Receiver) trimmable(s record.OriginStream) (*copyState, error) {
	c := r.streams[s]
	switch {
	case c == nil || c.src == nil:
		return nil, fmt.Errorf("%w: it is not open", ErrCopyKept)
	case c.err != nil:
		return nil, fmt.Errorf("%w: %w", ErrCopyKept, c.err)
	case c.gated || c.state != StateOK && c.state != StateHole && c.state != StateCapped:
		return nil, fmt.Errorf("%w: state %d, resync pending %v", ErrCopyKept, c.state, c.gated)
	case c.ck == nil || c.ck.launch != r.cfg.Self || c.ck.through == 0:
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

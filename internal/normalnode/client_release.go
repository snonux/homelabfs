package normalnode

// A's memory role gives finished slots up (task 9d5, slice 6c2;
// docs/design/Core-client-release.md; ClientOptions.Retirement, off by default). It is
// the first place where A forgets bytes that it accepted, so both conditions must hold,
// and nothing else counts for one of them:
//
//   - The slot is published. A asks its answers table alone, and only a complete entry
//     counts: that one can give every answer that the memory role gave. A result that
//     the role accepted is not enough, since its publication may have failed; then the
//     slot ends only with the role's answer to the repeated result.
//   - A's own disk has the origin's fragment, choice and result, each with the hash that
//     the role holds. The origin's disk has them too, so there are two. Only A's receiver
//     is asked, which looks at the files. No other node's word counts, nor a reply, an
//     empty queue or a time.
//
// A slot that fails a condition stays held and is asked again later. No release changes
// what A sends, writes or answers.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// holdsFunc reports whether this node's own copy of one origin's stream has exactly
// these frames on its disk (receiver.Receiver.Holds).
type holdsFunc func(ctx context.Context, frames []record.NormalRef) error

// ownCopies is the memory role's CoverageVerifier: it takes coverage by self alone, and
// asks self's receiver for every frame that the role would forget.
type ownCopies struct {
	self  record.Launch
	holds holdsFunc
}

func (o ownCopies) VerifyCoverage(c memory.Coverage) error {
	if c.Source.Holder != o.self {
		return fmt.Errorf("normalnode: node %s's word about a copy, not this node's: %w", c.Source.Holder.Node, fsapi.Permission)
	}
	if !slices.Contains(c.Frames, c.Source.Last) {
		return fmt.Errorf("normalnode: coverage ends at a frame that the memory role does not hold: %w", fsapi.Invalid)
	}
	return o.holds(context.Background(), c.Frames)
}

// releasePublished releases every slot of the memory role that may go. It must not run
// inside serial.Sequence, because it reads the disk. The error is the first that is more
// than a copy that is still behind.
func (c *closure) releasePublished() error {
	if c.copies == nil {
		return nil
	}
	var first error
	for _, s := range c.recipient.Settled() {
		a := c.published.complete(s.Slot.Serial)
		if a == nil || a.cut().Slot != s.Slot || a.grant.ref() != s.Grant || a.result.ref() != s.Result {
			continue
		}
		err := c.recipient.Release(s.Grant, record.SourceCoverage{Stream: s.Result.Stream, Holder: c.copies.self, Through: s.Result.Sequence, Last: s.Result})
		switch {
		case err == nil, first != nil, errors.Is(err, receiver.ErrNotYet), errors.Is(err, ErrNotReady):
		case errors.Is(err, memory.ErrState): // the other caller released it meanwhile
		default:
			first = fmt.Errorf("slot %d stays in A's memory role: %w", s.Slot.Serial, err)
		}
	}
	return first
}

// afterRelease returns the refusal of a fragment or a choice that A still retains and
// whose slot the memory role released, or nil if err is anything else. Such a frame is
// evidence of its slot, so it is not dropped. A correct origin never sends it: after its
// result it repeats only that, and the table answers.
func (c *closure) afterRelease(ref record.NormalRef, err error) error {
	if c.copies == nil || !errors.Is(err, memory.ErrState) && !errors.Is(err, memory.ErrOrder) {
		return nil
	}
	frame, held := c.frames.Frame(ref)
	if !held {
		return nil
	}
	slot, bad := originSlot(frame)
	if a := c.published.complete(slot.Serial); bad != nil || a == nil || a.cut().Slot != slot {
		return nil
	}
	return fmt.Errorf("normalnode: a frame of kind %d for the released slot %d: %w: %w", ref.Kind, slot.Serial, fsapi.Stale, err)
}

// releasing returns A's closure if its memory role releases slots, else nil.
func (r *Replication) releasing() *closure {
	if cl := r.clientClosure(); cl != nil && cl.copies != nil {
		return cl
	}
	return nil
}

// HeldResults returns on A how many finished slots its memory role still holds the
// frames of, and 0 on another node or without the client path.
func (r *Replication) HeldResults() int {
	if cl := r.clientClosure(); cl != nil {
		return len(cl.recipient.Settled())
	}
	return 0
}

// holds is the holdsFunc of a running node.
func (n *Node) holds(ctx context.Context, frames []record.NormalRef) error {
	if catchUp := n.catchUp.Load(); catchUp != nil {
		return catchUp.holds(ctx, frames)
	}
	return fmt.Errorf("%w: no catch-up runs", ErrNotReady)
}

// holds asks the receiver of the running round, which cannot end meanwhile.
func (c *CatchUp) holds(ctx context.Context, frames []record.NormalRef) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	switch {
	case c.round == nil:
		return fmt.Errorf("%w: no catch-up round runs", ErrNotReady)
	case c.round.receiver == nil:
		return errors.New("normalnode: this node keeps no copies of the volume")
	}
	return c.round.receiver.Holds(ctx, frames...)
}

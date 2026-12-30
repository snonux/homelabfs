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
// A client's sync has no slot. It is over once A attested it, and goes on the second
// condition alone.
//
// A slot that fails a condition stays held and is asked again later. No release changes
// what A sends, writes or answers.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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
	end   func(context.Context, record.OriginStream) (*record.NormalRef, error) // Node.copyEnd, or nil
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

// releasePublished releases every slot of the memory role that may go. Only the catch-up
// calls it, at each step. It reads the disk without a time limit, so it must run neither
// inside serial.Sequence nor on the worker that handles A's sessions: a slow file of one
// copy would hold up every node. The role has room for every claim of the view, so no
// write waits for it. The error is the first that is more than a copy that is still
// behind.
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
		case errors.Is(err, memory.ErrState): // another call released it meanwhile
		default:
			first = fmt.Errorf("slot %d stays in A's memory role: %w", s.Slot.Serial, err)
		}
	}
	return errors.Join(first, c.releaseSyncs())
}

// releaseSyncs releases the barriers that A's own copies have. It comes after the slots: a
// copy with the result of one has every sync before it (keptSyncs relies on that).
func (c *closure) releaseSyncs() error {
	var first error
	for _, ref := range c.recipient.HeldBarriers() {
		err := c.recipient.ReleaseBarrier(ref, record.SourceCoverage{Stream: ref.Stream, Holder: c.copies.self, Through: ref.Sequence, Last: ref})
		switch {
		case err == nil, first != nil, errors.Is(err, receiver.ErrNotYet), errors.Is(err, ErrNotReady):
		case errors.Is(err, memory.ErrState): // another call released it meanwhile
		default:
			first = fmt.Errorf("the sync at %d of origin %s stays in A's memory role: %w", ref.Sequence, ref.Stream.Origin, err)
		}
	}
	return first
}

// releaseHang is the operation under which a hung release is reported. It is one of its
// own: "memory role" is a try with an end, and its log lines may be used up.
const releaseHang = "memory role release"

var errReleaseLate = errors.New("normalnode: a release still reads A's own copies, probably on a disk that does not answer; until it ends this node takes no receiver checkpoint, sends no PROGRESS and does not stop")

// release is the catch-up's step for the memory role. A read of a copy may never
// return, and the catch-up waits for it, so a release that still runs after c.late is
// reported then, and each lateAgain after it. Its end is reported too. The time only
// makes a line in the log: nothing is released, given up or refused because of it.
func (c *CatchUp) release(cl *closure) {
	end := whileLate(c.late, func() { c.o.Report(releaseHang, record.UUID{}, errReleaseLate) })
	err := cl.releasePublished()
	end()
	c.o.Report(releaseHang, record.UUID{}, nil)
	c.o.Report("memory role", record.UUID{}, err)
}

// whileLate calls tell once limit has passed, and each lateAgain after it, until end is
// called. After end returns tell is not called any more.
func whileLate(limit time.Duration, tell func()) (end func()) {
	ended, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for wait := limit; ; wait = lateAgain {
			select {
			case <-ended:
				return
			case <-time.After(wait):
			}
			tell()
		}
	}()
	return func() { close(ended); <-done }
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

// holds asks the receiver of the running round, which cannot end meanwhile. An own stream
// that does not open refuses every copy, as for the checkpoint producer (inventory): this
// node does not know all that it confirmed, so no copy with a cut end was repaired either.
func (c *CatchUp) holds(ctx context.Context, frames []record.NormalRef) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	switch {
	case c.round == nil:
		return fmt.Errorf("%w: no catch-up round runs", ErrNotReady)
	case c.round.unknown != nil:
		return fmt.Errorf("%w: %w", errOwnUnknown, c.round.unknown)
	case c.round.receiver == nil:
		return errors.New("normalnode: this node keeps no copies of the volume")
	}
	err := c.round.receiver.Holds(ctx, frames...)
	if err == nil {
		return nil
	}
	left := c.beyondStart(c.round, frames)
	switch len(left) {
	case 0:
		return nil
	case len(frames):
		return err
	}
	return c.round.receiver.Holds(ctx, left...) // the trim took a part of the slot
}

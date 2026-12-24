package normalnode

// How far this node's copy of another node's stream goes (task 9d5, slice 6c5b, conditions
// 2, 3 and 6 of docs/design/Core-client-release.md, "Before 6e"). With the key
// all_origin_retirement such a copy can be the only place on this node with the bytes of an
// acknowledged write. So whoever builds on it, a recovery or a new authority, must never
// take a copy that cannot be judged for one that has nothing. Nobody asks yet but the status.

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// ErrCopyUnknown says that this node cannot tell how far a copy goes. It does not say that
// the copy has nothing, nor that there is none: whoever asks must wait.
var ErrCopyUnknown = errors.New("normalnode: how far this node's copy goes is unknown")

// errOwnUnknown: a checkpoint in a journal that does not open may confirm more than a copy
// has, and nobody would notice.
var errOwnUnknown = errors.New("normalnode: this node does not know all that it confirmed, since not every earlier own stream opens")

// CopyExtent returns the sequence up to which this node's own disk has every frame of s,
// the stream of another node. Every doubt is ErrCopyUnknown, whose number says nothing. 0
// without an error is a copy that is open, whole and empty, and of which this node never
// confirmed a frame that it knows of.
//
// What a node confirmed is what its receiver checkpoints name and what its current closure
// checkpoint covers. A frame that only a release of the memory role rested on can be missing
// without a doubt here, so no slot may count as never written because of this number alone.
func (c *CatchUp) CopyExtent(ctx context.Context, s record.OriginStream) (uint64, error) {
	a, _, generation, ok := c.repl.installedAt()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var through uint64
	var err error
	switch r := c.round; {
	case !ok || r == nil || r.generation != generation:
		err = fmt.Errorf("%w: no catch-up round runs under this install", ErrNotReady)
	case r.unknown != nil:
		err = fmt.Errorf("%w: %w", errOwnUnknown, r.unknown)
	case r.receiver == nil:
		err = errors.New("this node keeps no copies of the volume")
	default:
		// In this order: frames arrive meanwhile. What is open now has at least the number,
		// also if it is refused after it.
		open := slices.Contains(r.receiver.Copies(), s)
		through = r.receiver.Status(s).Through
		refused := c.refusedCopies(r)
		if at := slices.IndexFunc(refused, func(f receiver.RefusedCopy) bool { return f.Stream == s }); at >= 0 {
			err = refused[at].Err
		} else if !open {
			err = errors.New("no copy of it is open")
		} else {
			err = c.holdsCovered(ctx, r, a, s)
		}
	}
	if err != nil {
		return 0, fmt.Errorf("%w: origin %s, journal %s: %w", ErrCopyUnknown, s.Origin, s.Journal, err)
	}
	return through, nil
}

// holdsCovered wants the copy of s to have the last frame that the current closure
// checkpoint covers.
func (c *CatchUp) holdsCovered(ctx context.Context, r *catchUpRound, a record.NormalAuthority, s record.OriginStream) error {
	covered, err := coveredBy(ctx, c.journals.backend, a, s)
	if err != nil || covered == nil {
		return err
	}
	if err := r.receiver.Holds(ctx, *covered); err != nil {
		return fmt.Errorf("a closure checkpoint covers it up to frame %d: %w", covered.Sequence, err)
	}
	return nil
}

// coveredBy returns the last frame of s that the current checkpoint of a's closure covers,
// as it is on the disk of root, a journal root. nil: there is no store, nothing is published
// in it, or it covers nothing of s. A store that cannot be read whole is an error. A store
// may be open beside it: its checkpoints only advance, and only over synced frames.
func coveredBy(ctx context.Context, root segment.Backend, a record.NormalAuthority, s record.OriginStream) (*record.NormalRef, error) {
	m, raw, err := closurestore.ReadCurrent(ctx, root, a.Cluster, a.Closure)
	if err != nil {
		return nil, fmt.Errorf("this node's closure checkpoint cannot be read: %w", err)
	}
	if raw == nil {
		return nil, nil
	}
	if at := slices.IndexFunc(m.Sources, func(c record.SourceCut) bool { return c.Stream == s }); at >= 0 {
		return m.Sources[at].Last, nil
	}
	return nil, nil
}

// refusedCopies are the copies on which this node may not rest, with the reason: those of
// retiredState.refusedCopies, and those that lost confirmed frames. An own stream that does
// not open makes all of them doubtful, and comes first under its own name. The caller holds
// c.mu, and r has a receiver.
func (c *CatchUp) refusedCopies(r *catchUpRound) (out []receiver.RefusedCopy) {
	if r.unknown != nil {
		out = append(out, receiver.RefusedCopy{Stream: r.own.Stream(), Err: errOwnUnknown})
	}
	out = append(out, c.repl.retired.refusedCopies(r.receiver, c.self.Node)...)
	for _, s := range r.receiver.Copies() {
		l, lost := c.lost[s]
		if lost && !slices.ContainsFunc(out, func(f receiver.RefusedCopy) bool { return f.Stream == s }) {
			out = append(out, receiver.RefusedCopy{Stream: s, Err: fmt.Errorf("it ended at %d when it was opened, and this node had confirmed %d", l.Through, l.Confirmed)})
		}
	}
	return out
}

// noteLost keeps for this whole lifetime which copies lost confirmed frames. The receiver
// forgets that with its next checkpoint, which is a lower one, and so does a later round,
// which finds that one. The next lifetime looks at the checkpoints of all earlier ones: it
// either finds the confirmed frame, with its hash, or the loss again.
func (c *CatchUp) noteLost(rcv *receiver.Receiver) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, l := range rcv.Lost() {
		if c.lost == nil {
			c.lost = map[record.OriginStream]receiver.LostCopy{}
		}
		if l.Confirmed > c.lost[l.Stream].Confirmed {
			c.lost[l.Stream] = l
		}
	}
}

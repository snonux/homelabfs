package normalnode

// How far this node's copy of another node's stream goes (task 9d5, slice 6c5b, conditions
// 2, 3 and 6 of docs/design/Core-client-release.md, "Before 6e"). With the key
// all_origin_retirement such a copy can be the only place on this node with the bytes of an
// acknowledged write. So whoever builds on it, a recovery or a new authority, must never
// take a copy that cannot be judged for one that has nothing. Nobody asks yet but the status.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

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

// errOwnWasUnknown: as errOwnUnknown, but in an earlier round of this lifetime. The receiver of
// that round could not see a loss, and wrote a lower checkpoint that hides it from this one.
var errOwnWasUnknown = errors.New("normalnode: this node does not know all that it confirmed until its next start, since an earlier own stream did not open before")

// CopyExtent returns the sequence up to which this node's own disk has every frame of s,
// the stream of another node. Of a copy that was trimmed or resynced it is the end, and the
// frames below its base are gone. Every doubt is ErrCopyUnknown, whose number says nothing.
//
// 0 without an error is a copy that is open, whole and empty, and of which this node never
// confirmed a frame that it knows of. It does not say that the node never had one: a node
// whose disk was replaced, own journals included, answers 0 too, as soon as s's origin has
// made contact.
//
// What a node confirmed is what its receiver checkpoints name and what its current closure
// checkpoint covers. A frame that only a release of the memory role rested on can be missing
// without a doubt here, so no slot may count as never written because of this number alone.
func (c *CatchUp) CopyExtent(ctx context.Context, s record.OriginStream) (uint64, error) {
	return c.copyExtent(ctx, s, closurestore.CheckCurrent)
}

// checkCurrent is closurestore.CheckCurrent, or closurestore.Checks.Current for a reader that has little time.
type checkCurrent func(ctx context.Context, b segment.Backend, cluster, closure record.UUID, keep int) (record.ClosureCheckpoint, []byte, error)

func (c *CatchUp) copyExtent(ctx context.Context, s record.OriginStream, check checkCurrent) (uint64, error) {
	a, _, generation, ok := c.repl.installedAt()
	c.mu.RLock()
	defer c.mu.RUnlock()
	var through uint64
	var err error
	switch r := c.round; {
	case !ok || r == nil || r.generation != generation:
		err = fmt.Errorf("%w: no catch-up round runs under this install", ErrNotReady)
	case r.doubt() != nil:
		err = fmt.Errorf("%w: %w", errOwnUnknown, r.doubt())
	case c.wasUnknown:
		err = errOwnWasUnknown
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
			err = c.holdsCovered(ctx, r, a, s, through, check)
		}
	}
	if err != nil {
		return 0, fmt.Errorf("%w: origin %s, journal %s: %w", ErrCopyUnknown, s.Origin, s.Journal, err)
	}
	return through, nil
}

// holdsCovered wants the copy of s, which goes to through for the caller, to have the last
// frame that the current closure checkpoint covers. That frame may arrive while this asks, so
// it must also lie within through: else the caller would give a number below it.
func (c *CatchUp) holdsCovered(ctx context.Context, r *catchUpRound, a record.NormalAuthority, s record.OriginStream, through uint64, check checkCurrent) error {
	cuts, err := closureCutsBy(ctx, c.journals.backend, a, check, nil, 0)
	covered := coveredIn(cuts, s)
	if err != nil || covered == nil {
		return err
	}
	if covered.Sequence > through {
		return fmt.Errorf("a closure checkpoint covers it up to frame %d, and it went to %d when it was asked", covered.Sequence, through)
	}
	if err := r.receiver.Holds(ctx, *covered); err != nil {
		return fmt.Errorf("a closure checkpoint covers it up to frame %d: %w", covered.Sequence, err)
	}
	return nil
}

// coveredBy returns the last frame of s that the current checkpoint of a's closure covers,
// nil if it covers none.
func coveredBy(ctx context.Context, root segment.Backend, a record.NormalAuthority, s record.OriginStream) (*record.NormalRef, error) {
	cuts, err := closureCuts(ctx, root, a)
	return coveredIn(cuts, s), err
}

func coveredIn(cuts []record.SourceCut, s record.OriginStream) *record.NormalRef {
	if at := slices.IndexFunc(cuts, func(c record.SourceCut) bool { return c.Stream == s }); at >= 0 {
		return cuts[at].Last
	}
	return nil
}

// closureCuts returns what the current checkpoint of a's closure covers of each stream, as
// it is on the disk of root, a journal root: the store if it has one, else the gated root
// that a replica resync installed. Nothing if neither is published. A store or gated root
// that cannot be read whole is an error. A store may be open beside it: its checkpoints
// only advance, and only over synced frames.
func closureCuts(ctx context.Context, root segment.Backend, a record.NormalAuthority) ([]record.SourceCut, error) {
	return closureCutsWithin(ctx, root, a, nil, 0)
}

// closureCutsWithin is closureCuts, but reads the artifacts under the gated root only if known
// has no readback of them that began less than limit ago.
func closureCutsWithin(ctx context.Context, root segment.Backend, a record.NormalAuthority, known *receiver.InstalledReadback, limit time.Duration) ([]record.SourceCut, error) {
	return closureCutsBy(ctx, root, a, closurestore.CheckCurrent, known, limit)
}

func closureCutsBy(ctx context.Context, root segment.Backend, a record.NormalAuthority, check checkCurrent, known *receiver.InstalledReadback, limit time.Duration) ([]record.SourceCut, error) {
	m, head, err := check(ctx, root, a.Cluster, a.Closure, 1)
	if err != nil {
		return nil, fmt.Errorf("this node's closure checkpoint cannot be read: %w", err)
	}
	if head == nil {
		cuts, err := receiver.InstalledCutsWithin(ctx, root, a, known, limit)
		if err != nil {
			return nil, fmt.Errorf("this node's installed checkpoint cannot be read: %w", err)
		}
		return cuts, nil
	}
	return m.Sources, nil
}

// A closure store that cannot be read at the open of the copies is read storeReads times, with
// defaultStoreWait between two, before it counts as a doubt: the notes of a doubt are for good.
const (
	storeReads       = 5
	defaultStoreWait = time.Second
)

// cutsAtOpen is closureCuts for the open of the copies. Any error can pass, so it asks again.
func (c *CatchUp) cutsAtOpen(ctx context.Context, a record.NormalAuthority) (cuts []record.SourceCut, err error) {
	for n := 1; ; n++ {
		if cuts, err = closureCuts(ctx, c.journals.backend, a); err == nil || n == storeReads {
			return cuts, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(cmp.Or(c.o.storeWait, defaultStoreWait)):
		}
	}
}

// refusedCopies are the copies on which this node may not rest, with the reason: those of
// retiredState.refusedCopies, and those that lost confirmed frames. An own stream that does
// not open, or did not in an earlier round, makes all of them doubtful, and comes first under
// this node's own name. The caller holds c.mu, and r has a receiver.
func (c *CatchUp) refusedCopies(r *catchUpRound) (out []receiver.RefusedCopy) {
	if r.doubt() != nil {
		out = append(out, receiver.RefusedCopy{Stream: r.own.Stream(), Err: errOwnUnknown})
	} else if c.wasUnknown {
		out = append(out, receiver.RefusedCopy{Stream: r.own.Stream(), Err: errOwnWasUnknown})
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

// noteLost keeps for this whole lifetime which copies lost confirmed frames, and whether a
// round could not tell. It looks at every copy that ends before its checkpoint, not only at
// those that the receiver calls lost: one in conflict gets the lower checkpoint too. It also
// looks at what this node's closure checkpoint covers, which the receiver asks only about a
// cut end: if the file of the last frame is gone, nothing is cut (cuts, or why they could not be read:
// cutsAtOpen). If a closure checkpoint cannot be read, CopyExtent reads it again each time, but for the repair of a torn journal every copy
// counts as one that may have lost frames (receiver.NoteDoubt). The
// mark is not one per copy, since a copy can be made after the round began. The receiver
// ends a loss once the confirmed frames are back; here it lasts longer, since the receiver
// does not know what a closure checkpoint covers of a copy without a cut end. The next
// lifetime looks at the checkpoints of all earlier ones: it either finds the confirmed
// frame, with its hash, or the loss again.
func (c *CatchUp) noteLost(ctx context.Context, a record.NormalAuthority, r *catchUpRound, rcv *receiver.Receiver, cuts []record.SourceCut, unread error) {
	covered := map[record.OriginStream]uint64{}
	if unread != nil {
		c.o.Report("note of a lost copy", record.UUID{}, errors.Join(fmt.Errorf("normalnode: whether a copy lost frames is not known: %w", unread), rcv.NoteDoubt(ctx)))
	}
	for _, cut := range cuts {
		covered[cut.Stream] = cut.Through
		if cut.Stream.Origin == c.self.Node || !slices.Contains(a.Admitted, cut.Stream.Origin) || beforeEpoch(a, cut.Stream) {
			continue // the receiver has no copy from before a takeover, so it would find a loss in each
		}
		if err := rcv.NoteLost(ctx, cut.Stream, cut.Through); err != nil {
			c.o.Report("note of a lost copy", record.UUID{}, fmt.Errorf("normalnode: origin %s, journal %s: %w", cut.Stream.Origin, cut.Stream.Journal, err))
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wasUnknown = c.wasUnknown || r.doubt() != nil
	for _, s := range rcv.Copies() {
		st := rcv.Status(s)
		confirmed := max(st.CheckpointThrough, covered[s])
		if st.Through >= confirmed || confirmed <= c.lost[s].Confirmed {
			continue
		}
		if c.lost == nil {
			c.lost = map[record.OriginStream]receiver.LostCopy{}
		}
		c.lost[s] = receiver.LostCopy{Stream: s, Through: st.Through, Confirmed: confirmed}
	}
}

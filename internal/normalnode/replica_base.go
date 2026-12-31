package normalnode

// The view of a replica (replica_view.go) under an authority that came of a takeover
// (docs/design/Lab-mount.md, "Behind a takeover"): what it begins from, what A's word is for a
// node that only keeps copies, and when a takeover ends an inspection.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// stopLook is how often an inspection looks whether a takeover began at this node.
const stopLook = 20 * time.Millisecond

// provenBase is what this authority began with, as the disk of this node has it now. It has to be
// the view that this node took when it installed the authority: that one both nodes of the
// takeover agreed on, or it came as a file. Each grant of A names the files in it, and
// fromBase holds them against that.
func (r *viewRun) provenBase(ctx context.Context) (*succession, error) {
	had := r.c.repl.roles.succeeds(r.hash)
	if had == nil || r.c.takeover == nil || r.c.takeover.successors == nil {
		return nil, fmt.Errorf("%w: a takeover made this authority: %w (the command takeover-base gives it)", errViewStart, ErrNoBase)
	}
	if had.view == nil {
		return nil, fmt.Errorf("%w: with transactions the base is no view: %w", errViewStart, fsapi.Unsupported)
	}
	view, err := r.c.takeover.successors.lookAtBase(ctx, r.hash)
	if err != nil {
		return nil, err
	}
	if view.Digest() != had.view.Digest() {
		return nil, fmt.Errorf("%w: it is %x now, and this node took %x", ErrBaseFile, view.Digest(), had.view.Digest())
	}
	return &succession{hash: r.hash, view: view, limits: had.limits}, nil
}

// baseDigest names what the authority a began with, zero for a first one. It covers the ledger too, which no grant names. The base is
// read once more, behind the rebuild and also if that began at a checkpoint, so an answer has no base that is gone or another one now.
func (c *CatchUp) baseDigest(ctx context.Context, a record.NormalAuthority, hash record.Hash) (none record.Hash, _ error) {
	if record.FirstAuthority(a) {
		return none, nil
	}
	k, err := (&viewRun{c: c, a: a, hash: hash}).provenBase(ctx)
	if err != nil {
		return none, err
	}
	return k.view.Digest(), nil
}

// fromBase brings the view that the authority before left through cut.
func (r *viewRun) fromBase(ctx context.Context, cut record.SelectedRef, history fsservice.ReplicaHistory) (*logicalview.Store, error) {
	k, err := r.provenBase(ctx)
	if err != nil {
		return nil, err
	}
	files, _, hash, err := k.begins(ctx, r.a)
	if err != nil {
		return nil, err
	}
	digest := k.view.Digest()
	return r.replayOver(ctx, cut, hash, k.trust(viewTrust{}, files), history, func(c logicalview.Config, g logicalview.GenesisReplay) (*logicalview.Store, error) {
		return k.view.Replay(ctx, c, digest[:], g)
	})
}

// cameAfter says whether the installed authority came of the authority of, as the activation says
// that this node keeps. A checkpoint of such a one is of no use here, and no doubt either: the
// base has all that it had.
func (r *viewRun) cameAfter(of record.Hash) bool {
	if record.FirstAuthority(r.a) || r.c.takeover == nil || r.c.takeover.successors == nil {
		return false
	}
	kept, ok, err := r.c.takeover.successors.readActivation()
	return err == nil && ok && kept.Authority == r.hash && slices.Contains(kept.Lineage, of)
}

// granted is A's word for a node that A tells nothing else: one that only keeps copies
// (ErrKeepsCopies). A makes the grant of a slot only once it has published the one before
// (sequencer.Machine.Protect), and names that one in it. So the newest slot has no such
// word until the next change. Nil if there is none for slot.
func (r *viewRun) granted(ctx context.Context, slot uint64) (*record.SelectedRef, error) {
	for _, s := range r.round.receiver.Copies() {
		if s.Origin != r.a.Sequencer.Node {
			continue
		}
		src, err := r.wholeCopy(s)
		if err != nil {
			return nil, err
		}
		cur, err := src.Cursor(ctx, nil)
		if err != nil {
			return nil, err
		}
		for {
			raw, ref, err := cur.Next(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			if ref.Kind != record.NormalGrantKind || ref.Creator != r.a.Sequencer {
				continue
			}
			f, err := record.DecodeNormal(raw)
			if err != nil {
				return nil, err
			}
			if g, ok := f.Payload.(record.NormalGrant); ok && g.Slot.Authority == r.hash && g.Slot.Sequencer == r.a.Sequencer && g.Slot.Serial > slot {
				return g.Predecessor, nil
			}
		}
	}
	return nil, nil
}

// takenOver is why nothing is inspected under a now: a takeover closed it, or this node answered a
// step of one. It waits for nobody.
func (c *CatchUp) takenOver(a record.NormalAuthority, hash record.Hash) error {
	err := c.repl.auth.Closed(a)
	if err == nil && c.takeover != nil {
		err = c.takeover.answers.Held(hash)
	}
	if err != nil {
		return fmt.Errorf("%w: a takeover of this authority began: %w", ErrNotReady, err)
	}
	return nil
}

// untilStopped is ctx until a takeover begins here. Then the inspection gives its memory back at
// once, as the report of a takeover needs a lot, and nothing of the takeover waits for it.
func (c *CatchUp) untilStopped(ctx context.Context, a record.NormalAuthority, hash record.Hash) (_ context.Context, end func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	go func() {
		t := time.NewTicker(stopLook)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := c.takenOver(a, hash); err != nil {
					cancel(err)
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(nil) }
}

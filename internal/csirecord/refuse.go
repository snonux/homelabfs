package csirecord

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/coord"
)

// The mark Stage.Refused (task fc5; docs/spec/CSI-records.md, "The mark"): the stage's
// right to the volume was seen to have passed on, so it is never served again. The mark is
// in the stage's own entry of the record file: whatever damages or loses the mark damages
// or loses the whole file, which Open refuses. It goes only with the stage.

// WasComplete reports that this host knows that the claim named the stage once, so that it
// matters if somebody else has the claim now. Only such a stage can have the mark. A stage that
// is ending is one (task wc5): its end still has to release the claim. The claim may have named
// a claiming or an abandoned stage too, but there another holder is usually a lost race.
func (cur Stage) WasComplete() bool { return cur.State != Claiming && cur.End != Abandoned }

// Refuse makes the mark durable. Only after nil may the guest get IO because of the claim.
// After ErrFailed it is not known whether the mark is durable.
func (s *Store) Refuse(ctx context.Context, volume ID, generation uint64) error {
	cur, done, err := s.begin(volume)
	if err != nil {
		return err
	}
	defer done()
	switch {
	case cur == nil || cur.Generation != generation || !cur.WasComplete():
		return fmt.Errorf("%w: stage %d", ErrNotStaged, generation)
	case cur.Refused:
		return nil
	}
	cur.Refused = true
	return s.put(ctx, *cur)
}

// servable refuses a stage that has the mark, before its claim is read: a claim that names
// the stage again does not show that nobody else wrote meanwhile. A stage that is ending is
// refused too: under a new authority an Unstage could give up such a claim.
func (cur Stage) servable() error {
	if cur.Refused {
		return fmt.Errorf("%w: %w: stage %d", ErrClaimMismatch, ErrRefused, cur.Generation)
	}
	return nil
}

// EndRefused ends a stage that has the mark on the operator's word that the guest has the
// volume no longer mounted, its pods included. No authority is asked for: after a restart
// such a stage has none that is installed. If the claim names the stage again, that claim
// is given up only with alone, the operator's word that no other host has a stage now;
// otherwise the answer is ErrClaimNamed. A claim from before the stage needs alone
// too, else ErrClaimPredates: it hides who has the volume, and this host could take it. If
// the first look gives one of the two, nothing changes. Any other claim stays as it is. A
// call that was interrupted is repeated; the mark stays until the record is gone.
func (s *Store) EndRefused(ctx context.Context, volume ID, generation uint64, alone bool, revoke func(context.Context) error) error {
	if !volume.Valid() || generation == 0 || revoke == nil {
		return fmt.Errorf("%w: end of a refused stage", ErrInvalid)
	}
	cur, done, err := s.begin(volume)
	if err != nil {
		return err
	}
	defer done()
	switch {
	case cur == nil || generation < cur.Generation:
		return s.retired(generation)
	case generation > cur.Generation:
		return ErrUnknownGeneration
	case !cur.Refused:
		return fmt.Errorf("%w: stage %d", ErrNotRefused, generation)
	}
	if _, _, err := s.claimOfRefused(ctx, *cur, alone); err != nil {
		return err
	}
	if cur.State == Staged {
		cur.State, cur.End, cur.Publications = Closing, Unmounted, []Publication{}
		if err := s.put(ctx, *cur); err != nil {
			return err
		}
	}
	return s.finish(ctx, cur, revoke, func(ctx context.Context, cur Stage) error { return s.releaseRefused(ctx, cur, alone) })
}

// retired answers a call that names a stage before the current one: ErrUnknownGeneration
// if it was never allocated, else nil.
func (s *Store) retired(generation uint64) error {
	if generation > s.LastStage() {
		return ErrUnknownGeneration
	}
	return nil
}

// claimOfRefused reads the claim and says whether it names the stage. Without alone it
// refuses a claim that says nothing true about the other hosts.
func (s *Store) claimOfRefused(ctx context.Context, cur Stage, alone bool) (r ClaimRecord, held bool, err error) {
	if r, err = ReadClaim(ctx, s.claims, cur.Volume); err != nil {
		return r, false, err
	}
	if held, err = r.Claim.names(s.owner, cur); err != nil {
		return r, false, err
	}
	c := r.Claim
	switch open := c.Worker == "" || c.Worker == s.owner.Worker && c.Store == s.owner.Store; {
	case alone:
	case held:
		return r, false, fmt.Errorf("%w: %w: stage %d", ErrClaimMismatch, ErrClaimNamed, cur.Generation)
	case open && c.Highest < cur.Generation:
		// It never held this stage, although this host got it once: an older copy.
		return r, false, fmt.Errorf("%w: %w: stage %d", ErrClaimMismatch, ErrClaimPredates, cur.Generation)
	}
	return r, held, nil
}

// releaseRefused gives up the claim if it names the stage. Without alone, as for the guest's
// own Unstage, that is refused: the claim passed on once, and one that names the stage again
// is a restored copy beside which another host may still have its stage.
func (s *Store) releaseRefused(ctx context.Context, cur Stage, alone bool) error {
	for range claimAttempts {
		r, held, err := s.claimOfRefused(ctx, cur, alone)
		if err != nil || !held {
			return err
		}
		if err := swapClaim(ctx, s.claims, r, r.Claim.endStage(cur)); !errors.Is(err, coord.ErrConflict) {
			return err
		}
	}
	return coord.ErrConflict
}

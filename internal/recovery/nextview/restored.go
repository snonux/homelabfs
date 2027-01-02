package nextview

// The view that a rollback begins with (task or3; docs/design/Rollback-in-the-daemon.md, R1): a published checkpoint, and nothing
// that was written after it.

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/storage"
)

// Restored is what the checkpoint k of old leaves. k has the reader of its claims (ClaimsFrom). It keeps every ID and object
// that k has, and the answer of each slot up to its cut that k still has a claim of. The view does not need k any more, so WriteBase takes it.
//
// It asks no disk what came after k: a rollback leaves that out on purpose. That k is the checkpoint of the set, and that the frames
// which its claims name are on the disks of the set, is for the caller to prove (restore.Validate).
func Restored(ctx context.Context, old record.NormalAuthority, k baseline.Baseline, limits logicalview.Limits) (_ *View, retErr error) {
	if on, _ := old.Runs(); on {
		return nil, fmt.Errorf("%w: the authority of the set has them, so what it kept is a start and no published checkpoint (RestoredStart)", ErrTransactions)
	}
	hash, err := record.NormalAuthorityHash(old)
	switch {
	case err != nil:
		return nil, err
	case !k.Ranged():
		return nil, fmt.Errorf("nextview: %w", baseline.ErrNeedsLedger)
	case len(old.Volumes) != 1 || k.Cluster != old.Cluster || k.Closure != old.Closure || k.Volume != old.Volumes[0].Volume || k.Generation != old.Volumes[0].Generation:
		return nil, fmt.Errorf("nextview: %w: the checkpoint is of another volume", fsapi.Stale)
	case k.Cut.Slot.Authority != hash || k.Cut.Slot.Sequencer != old.Sequencer:
		return nil, fmt.Errorf("nextview: %w: a checkpoint of another authority", fsapi.Stale)
	}
	says := k.NamelessEnd()
	if err := CheckSetting(old, &says, says); err != nil {
		return nil, err
	}
	digest, err := baseline.FilesHash(k.Snapshot)
	if err != nil {
		return nil, err
	}
	c := logicalview.Config{Authority: old, Limits: limits, NamelessEnd: says, Verifier: checkpointTrust(digest), Baseline: []storage.Snapshot{k.Snapshot}}
	if c.Budget, err = limits.PrivateBudget(); err != nil {
		return nil, err
	}
	if _, err := rand.Read(c.Generation[:]); err != nil {
		return nil, err
	}
	s, err := k.Restore(ctx, c, digest[:])
	if err != nil {
		return nil, fmt.Errorf("nextview: the checkpoint: %w", err)
	}
	fold, err := logicalview.NewFold(s)
	if err != nil {
		return nil, errors.Join(err, s.Close())
	}
	defer fold.Close()
	from := View{checkpoint: &k}
	v := &View{old: old, through: k.Cut.Slot.Serial, cut: &k.Cut, answers: map[record.UUID]Answer{}, rolledBack: true}
	if v.inherited, err = fold.Leave(ctx); err != nil {
		return nil, err
	}
	if err := from.eachArchived(ctx, func(a Answer) { v.answers[a.Operation], v.last = a, a }); err != nil {
		return nil, err
	}
	if v.last.Slot != v.through {
		return nil, fmt.Errorf("nextview: %w: the last claim of the checkpoint is of slot %d, and its cut of slot %d", fsapi.Stale, v.last.Slot, v.through)
	}
	v.history, err = v.sum(hash)
	return v, err
}

// checkpointTrust takes the one state that Restored gives it.
type checkpointTrust record.Hash

func (t checkpointTrust) Check(ctx context.Context, c logicalview.Check) error {
	switch {
	case len(c.Domains) > 0:
	case c.Phase == logicalview.Baseline && len(c.Baseline) == 1:
		if got, err := baseline.FilesHash(c.Baseline[0]); err != nil || got == record.Hash(t) {
			return errors.Join(err, ctx.Err())
		}
	case c.Phase == logicalview.Recovery && bytes.Equal(c.Evidence.Proof, t[:]):
		return ctx.Err()
	}
	return fmt.Errorf("nextview: %w: a view of a checkpoint asks for trust in phase %d", fsapi.Stale, c.Phase)
}

// Unowned is the successor that WriteBase names in a view which has none yet: what a rollback begins with is made before its authority.
var Unowned record.Hash

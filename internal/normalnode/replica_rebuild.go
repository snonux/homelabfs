package normalnode

import (
	"context"
	"errors"
	"fmt"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// rebuildReplica builds the private view of a replica from what this node
// itself holds: the checkpoint that it installed, A's policy for it, the
// publications after it (replicaHistory, fsservice.ReplicaSuffix), and A's
// word how far they go (toldPublished). BootstrapReplica checks all of it.
//
// It has no caller but tests, and only RoleConfig.runs with a capacity
// policy, which no daemon sets, lets it run. The caller holds the closure and
// lifetime gates. settings has no baseline. The view may lie
// behind A's newest cut (toldPublished), serves nobody and releases nothing.
func (c *CatchUp) rebuildReplica(ctx context.Context, settings logicalview.Config) (*logicalview.Store, error) {
	a, hash, _, ok := c.repl.installedAt()
	round := c.current()
	if !ok || round == nil || round.receiver == nil || a.Sequencer.Node == c.self.Node {
		return nil, fmt.Errorf("%w: no replica of another node's closure", ErrNotReady)
	}
	if c.repl.roles == nil || c.repl.roles.cfg.runs == nil || !c.repl.roles.cfg.runs.capacity.permits(hash) {
		return nil, fmt.Errorf("%w: no capacity policy for this authority", ErrNotReady)
	}
	policy, d, err := policyForSelf(ctx, round.receiver, a, c.self.Node, c.repl.roles.cfg.runs.capacity)
	if err != nil {
		return nil, err
	}
	at, m, installed, err := receiver.InstalledManifest(ctx, c.journals.backend, a)
	if err != nil {
		return nil, err
	}
	if policy == nil || !installed || at != d {
		return nil, fmt.Errorf("%w: the checkpoint of A's policy is not installed", ErrNotReady)
	}
	pred, err := c.installedPredecessor(ctx, a, m)
	if err != nil {
		return nil, err
	}
	through, err := c.repl.publishedBehind(hash, m.Cut)
	if err != nil {
		return nil, err
	}
	// After A's word, so that B's receipts for all that it covers are there.
	history, err := newReplicaHistory(ctx, round.receiver.Copy, round.own, c.repl.receiptsGiven(hash))
	if err != nil {
		return nil, err
	}
	suffix, err := fsservice.ReplicaSuffix(m.Cut, through, settings.Limits.Claims, history)
	if err != nil {
		return nil, errors.Join(err, history.failed)
	}
	settings.Authority = a
	s, err := BootstrapReplica(ctx, round.receiver, receiver.RestoreInput{Policy: policy, Inputs: ckpt.Inputs{Authority: a, Predecessor: pred},
		View: settings, Published: &suffix, Frames: history})
	if err != nil {
		return nil, errors.Join(err, history.failed)
	}
	return s, nil
}

// publishedBehind is the newest cut that A told this node of, or cut, that of
// its checkpoint. A's word may be older than the checkpoint, from an earlier
// session or write. That is no contradiction: A had published cut too.
func (r *Replication) publishedBehind(hash record.Hash, cut record.SelectedRef) (record.SelectedRef, error) {
	told, err := r.toldPublished(hash)
	if err != nil {
		return record.SelectedRef{}, err
	}
	through, err := laterCut(&cut, told)
	if err != nil {
		return record.SelectedRef{}, err
	}
	return *through, nil
}

func (c *CatchUp) installedPredecessor(ctx context.Context, a record.NormalAuthority, m record.ClosureCheckpoint) (*record.ClosureCheckpoint, error) {
	if m.Predecessor == nil {
		return nil, nil
	}
	holders, err := c.stageHolders(ctx, a)
	if err != nil {
		return nil, err
	}
	return predecessorOf(ctx, c.journals.backend, a, m, holders)
}

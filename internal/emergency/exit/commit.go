package exit

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// exitCommitted is the NORMAL_REQUIRED step: activate every closure's
// successor in the rebuilt lineage, build ExitCommitted from the two
// verified install receipts and the record's MODE_INSTALL vector, and CAS
// to EXIT_COMMITTED. No gate opens here.
func (c *Controller) exitCommitted(ctx context.Context, at attempt, cur em.Control, ref em.ObjectRef) error {
	exit := at.plan.Transition
	_, prepRef, err := c.one(ctx, cur, em.KindExitPrepare)
	if err != nil {
		return err
	}
	acts, err := c.activations(ctx, at)
	if err != nil {
		return err
	}
	for _, a := range acts {
		if err := c.cfg.Lineage.Activate(ctx, a); err != nil {
			return err
		}
	}
	var receipts []em.PairReceipt
	for _, name := range []string{"install/a", "install/b"} {
		ans, err := stored[InstallAnswer](ctx, c.cfg.Steps, exit, name)
		if err != nil {
			return err
		}
		receipts = append(receipts, ans.Receipts...)
	}
	ec := em.ExitCommitted{Exit: exit, Prepared: prepRef, NormalRequired: cur.NormalRequired,
		Receipts: sortReceipts(receipts), PredecessorControl: at.plan.ExpectedControl}
	b, err := em.EncodeExitCommittedObject(ec, minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrReceipt, err)
	}
	ecRef, err := registry.ObjectRefOf(b)
	if err != nil {
		return err
	}
	return c.cas(ctx, cur, ref, func(n *em.Control) { n.Exit = &ecRef }, [][]byte{b})
}

// activations are the closures' activation requests from the stored
// successor authorities.
func (c *Controller) activations(ctx context.Context, at attempt) ([]ActivateRequest, error) {
	auths, err := stored[[][]byte](ctx, c.cfg.Steps, at.plan.Transition, "authorities")
	if err != nil {
		return nil, err
	}
	if len(auths) != len(at.plan.Scope.Closures) {
		return nil, fmt.Errorf("%w: %d authorities for %d closures", ErrSuccessor, len(auths), len(at.plan.Scope.Closures))
	}
	var out []ActivateRequest
	for i, k := range at.plan.Scope.Closures {
		a, err := record.DecodeNormalAuthority(auths[i])
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		h, err := record.NormalAuthorityHash(a)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrSuccessor, err)
		}
		out = append(out, ActivateRequest{Exit: at.plan.Transition, Closure: k, Authority: h, Manifest: a.ManifestSHA256, A: at.a, B: at.b})
	}
	return out, nil
}

// release finishes the exit after EXIT_COMMITTED: both nodes durably record
// the EXIT_COMMITTED record and object, the rebuilt lineage's activation is
// revalidated, and only then are the workload gates released at both
// nodes (ServingReady). Every call is idempotent.
func (c *Controller) release(ctx context.Context, cur em.Control, ref em.ObjectRef) error {
	at, err := c.load(ctx, cur)
	if err != nil {
		return err
	}
	if at.plan.Action != em.ActionExit || cur.Exit == nil {
		return fmt.Errorf("%w: EXIT_COMMITTED of another transition", ErrPlan)
	}
	ctl, err := c.cfg.Objects.ReadObject(ctx, ref)
	if err != nil {
		return err
	}
	ec, err := c.cfg.Objects.ReadObject(ctx, *cur.Exit)
	if err != nil {
		return err
	}
	pair := []em.NodeLaunch{at.a, at.b}
	for _, to := range pair {
		if err := c.cfg.Pair.Commit(ctx, CommitRequest{Exit: at.plan.Transition, To: to, Control: ctl, Committed: ec}); err != nil {
			return err
		}
	}
	acts, err := c.activations(ctx, at)
	if err != nil {
		return err
	}
	for _, a := range acts {
		if err := c.cfg.Lineage.Check(ctx, a); err != nil {
			return fmt.Errorf("%w: %w", ErrGated, err)
		}
	}
	for _, to := range pair {
		if err := c.cfg.Pair.Release(ctx, to, at.plan.Transition); err != nil {
			return err
		}
	}
	return nil
}

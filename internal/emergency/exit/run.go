package exit

import (
	"context"
	"errors"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Run resumes the open exit attempt from its registry record until the
// gates are released, or until a step fails. Every step is idempotent, so
// a crash anywhere is resumed by calling Run again; it never erases intent,
// rolls a phase back or resumes emergency writes.
func (c *Controller) Run(ctx context.Context) error {
	for {
		cur, ref, err := c.current(ctx)
		if err != nil {
			return err
		}
		if cur.Phase == em.PhaseExitCommitted {
			return c.release(ctx, cur, ref)
		}
		if !exitPhase(cur.Phase) {
			return fmt.Errorf("%w: no open exit attempt (phase %d)", ErrPlan, cur.Phase)
		}
		at, err := c.load(ctx, cur)
		if err != nil {
			return err
		}
		var step func(context.Context, attempt, em.Control, em.ObjectRef) error
		switch cur.Phase {
		case em.PhaseExitIntent:
			step = c.pairDurable
		case em.PhasePairDurable:
			step = c.normalRequired
		default:
			step = c.exitCommitted
		}
		if err := step(ctx, at, cur, ref); err != nil {
			return err
		}
	}
}

// current reads the registry, completing an interrupted publish first.
func (c *Controller) current(ctx context.Context) (em.Control, em.ObjectRef, error) {
	cur, ref, err := c.cfg.Registry.Current()
	if errors.Is(err, registry.ErrPending) {
		if err := c.cfg.Registry.Reconcile(ctx); err != nil {
			return em.Control{}, em.ObjectRef{}, err
		}
		cur, ref, err = c.cfg.Registry.Current()
	}
	return cur, ref, err
}

// cas publishes the next phase of the same transition.
func (c *Controller) cas(ctx context.Context, cur em.Control, ref em.ObjectRef, mut func(*em.Control), objects [][]byte) error {
	next := cur
	next.Revision, next.Previous, next.Phase = cur.Revision+1, &ref, cur.Phase+1
	next.Evidence = append([]em.ObjectRef(nil), cur.Evidence...)
	mut(&next)
	g, err := c.cfg.Guards.Guard(ctx)
	if err != nil {
		return err
	}
	_, err = c.cfg.Registry.CAS(ctx, registry.Proposal{Expected: ref, Next: next, Guard: g, Objects: objects})
	return err
}

// evidence returns the stored objects of the given kind the record cites.
func (c *Controller) evidence(ctx context.Context, cur em.Control, kind em.Kind) ([][]byte, []em.ObjectRef, error) {
	var out [][]byte
	var refs []em.ObjectRef
	for _, r := range cur.Evidence {
		if r.Kind != kind {
			continue
		}
		b, err := c.cfg.Objects.ReadObject(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		out, refs = append(out, b), append(refs, r)
	}
	return out, refs, nil
}

// one returns the single cited object of a kind.
func (c *Controller) one(ctx context.Context, cur em.Control, kind em.Kind) ([]byte, em.ObjectRef, error) {
	obs, refs, err := c.evidence(ctx, cur, kind)
	if err != nil {
		return nil, em.ObjectRef{}, err
	}
	if len(obs) != 1 {
		return nil, em.ObjectRef{}, fmt.Errorf("%w: record cites %d objects of kind %d", ErrPlan, len(obs), kind)
	}
	return obs[0], refs[0], nil
}

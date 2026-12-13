package activation

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// selecting (EXCLUDING -> SELECTING): positive exclusion for every proposed
// launch, verified, stored, then cited by the SELECTING record. Network
// silence, an etcd majority, quorum loss, an admin identity or a claimed
// epoch never stand in for it (l.292-296): only verified LaunchEvidence
// moves the attempt.
func (c *Controller) selecting(ctx context.Context, v view) error {
	g, err := c.guard(ctx)
	if err != nil {
		return err
	}
	r, err := c.record(ctx, v.plan.Transition)
	if err != nil {
		return err
	}
	objs := r.Launch
	if objs == nil {
		if objs, err = c.collect(ctx, v); err != nil {
			return err
		}
	}
	if err := c.verifyLaunches(v, objs, g); err != nil {
		return err
	}
	if r.Launch == nil {
		r.Launch = objs
		if err := c.cfg.Steps.Save(ctx, r); err != nil {
			return err
		}
	}
	return c.advance(ctx, v, objs, nil)
}

// collect asks the broker for one LaunchEvidence per proposed launch.
func (c *Controller) collect(ctx context.Context, v view) ([][]byte, error) {
	objs := make([][]byte, 0, len(v.plan.ProposedLaunches))
	for _, l := range v.plan.ProposedLaunches {
		b, err := c.cfg.Exclusion.Evidence(ctx, v.plan, v.planRef, l)
		if err != nil {
			return nil, fmt.Errorf("%w: launch %x: %w", ErrExclusion, l.Node[:4], err)
		}
		objs = append(objs, b)
	}
	return objs, nil
}

// verifyLaunches: exactly one verified LaunchEvidence per proposed launch,
// of this registry, bound to the exact plan bytes (em.CheckLaunchEvidence)
// and to the current broker guard, and accepted by the verifier. A stored
// output is verified again, so a resumed attempt never trusts its own
// earlier step without the verifier.
func (c *Controller) verifyLaunches(v view, objs [][]byte, g registry.Guard) error {
	if len(objs) != len(v.plan.ProposedLaunches) {
		return fmt.Errorf("%w: %d proofs for %d proposed launches", ErrExclusion, len(objs), len(v.plan.ProposedLaunches))
	}
	for i, b := range objs {
		e, err := em.DecodeLaunchEvidenceObject(b, em.Minor21)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrExclusion, err)
		}
		switch {
		case e.Node != v.plan.ProposedLaunches[i]:
			return fmt.Errorf("%w: proof %d names launch %x, not the proposed one", ErrExclusion, i, e.Node.Node[:4])
		case e.Registry != c.cfg.RegistryID:
			return fmt.Errorf("%w: proof of another registry", ErrExclusion)
		case e.GuardRevision != g.Revision || e.GuardSHA256 != g.SHA256:
			return fmt.Errorf("%w: proof guard revision %d, broker guard %d", ErrExclusion, e.GuardRevision, g.Revision)
		}
		if err := em.CheckLaunchEvidence(e, v.planObj, em.Minor21, c.cfg.Verifier); err != nil {
			return fmt.Errorf("%w: %w", ErrExclusion, err)
		}
	}
	return nil
}

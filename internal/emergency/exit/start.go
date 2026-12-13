package exit

import (
	"context"
	"fmt"
	"reflect"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Request is an operator exit request: the Plan (kind 2) and Approval
// (kind 5) objects.
type Request struct {
	Plan, Approval []byte
}

// attempt is one exit attempt as the registry records it.
type attempt struct {
	plan             em.Plan
	planRef, apprRef em.ObjectRef
	a, b             em.NodeLaunch
}

// Start applies step 1's intent: it checks the plan and approval and CASes
// EMERGENCY_ACTIVE to EXIT_INTENT. An identical retry of an open or
// committed attempt returns nil; Run continues it. A refusal writes nothing.
func (c *Controller) Start(ctx context.Context, r Request) error {
	cur, curRef, err := c.current(ctx)
	if err != nil {
		return err
	}
	planRef, err := registry.ObjectRefOf(r.Plan)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if cur.Plan != nil && *cur.Plan == planRef && (exitPhase(cur.Phase) || cur.Phase == em.PhaseExitCommitted) {
		return nil
	}
	if exitPhase(cur.Phase) {
		return fmt.Errorf("%w: exit %x at phase %d", ErrConflict, cur.Transition[:4], cur.Phase)
	}
	plan, err := em.DecodePlanObject(r.Plan, minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlan, err)
	}
	appr, err := em.DecodeApprovalObject(r.Approval)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlan, err)
	}
	apprRef, err := registry.ObjectRefOf(r.Approval)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if err := c.checkApproval(plan, planRef, appr); err != nil {
		return err
	}
	at := attempt{plan: plan, planRef: planRef, apprRef: apprRef}
	if err := c.checkStart(ctx, cur, curRef, &at); err != nil {
		return err
	}
	next := cur
	next.Revision, next.Previous = cur.Revision+1, &curRef
	next.Transition, next.Phase, next.Plan, next.Approval = plan.Transition, em.PhaseExitIntent, &planRef, &apprRef
	g, err := c.cfg.Guards.Guard(ctx)
	if err != nil {
		return err
	}
	_, err = c.cfg.Registry.CAS(ctx, registry.Proposal{Expected: curRef, Next: next, Guard: g, Objects: [][]byte{r.Plan, r.Approval}})
	return err
}

// exitPhase reports an open exit attempt (GATED is a held attempt too, but
// it is reached only by a reviewed administrative transition).
func exitPhase(p em.Phase) bool { return p >= em.PhaseExitIntent && p < em.PhaseExitCommitted }

func (c *Controller) checkApproval(plan em.Plan, planRef em.ObjectRef, a em.Approval) error {
	if plan.Action != em.ActionExit {
		return fmt.Errorf("%w: action %d is not exit", ErrPlan, plan.Action)
	}
	if a.Registry != c.cfg.RegistryID || a.Cluster != plan.Cluster || a.Transition != plan.Transition ||
		a.Plan != planRef || a.Action != em.ActionExit {
		return fmt.Errorf("%w: approval of another plan, action or registry", ErrPlan)
	}
	now := c.cfg.Now()
	if now.Seconds < a.NotBefore.Seconds || now.Seconds >= a.NotAfter.Seconds {
		return fmt.Errorf("%w: outside the approval window", ErrPlan)
	}
	return nil
}

// checkStart binds the plan to the current EMERGENCY_ACTIVE record and
// resolves the pair: A is the designated node's current launch, B the
// plan's peer, which holds an unrevoked recovery-only grant (D7; decided
// 2026-12-13 under the owner's delegation, see Emergency.md EM16).
func (c *Controller) checkStart(ctx context.Context, cur em.Control, curRef em.ObjectRef, at *attempt) error {
	p := at.plan
	if cur.Phase != em.PhaseEmergencyActive || cur.Current == nil {
		return fmt.Errorf("%w: exit needs EMERGENCY_ACTIVE, phase %d", ErrPlan, cur.Phase)
	}
	if p.ExpectedControl != curRef || p.Generation != cur.Generation || p.Designated != cur.Designated ||
		!reflect.DeepEqual(p.Scope, cur.Scope) {
		return fmt.Errorf("%w: plan does not extend the current emergency", ErrPlan)
	}
	if len(p.Successors) != 0 || p.Loss != 0 {
		return fmt.Errorf("%w: exit plan with successor descriptors or loss", ErrPlan)
	}
	a, b, err := pairOf(p, *cur.Current)
	if err != nil {
		return err
	}
	if err := c.checkGrant(ctx, cur, b); err != nil {
		return err
	}
	at.a, at.b = a, b
	return nil
}

// pairOf: the proposed launches are exactly A (the designated node's
// current launch) and B (the plan's peer).
func pairOf(p em.Plan, current em.NodeLaunch) (em.NodeLaunch, em.NodeLaunch, error) {
	if p.Peer == nil || len(p.ProposedLaunches) != 2 {
		return em.NodeLaunch{}, em.NodeLaunch{}, fmt.Errorf("%w: exit needs a peer and two proposed launches", ErrPlan)
	}
	b := *p.Peer
	for _, l := range p.ProposedLaunches {
		if l != current && l != b {
			return em.NodeLaunch{}, em.NodeLaunch{}, fmt.Errorf("%w: proposed launch %x is not the pair", ErrPlan, l.Node[:4])
		}
	}
	if p.ProposedLaunches[0] == p.ProposedLaunches[1] || current.Node == b.Node {
		return em.NodeLaunch{}, em.NodeLaunch{}, fmt.Errorf("%w: pair is not two distinct nodes", ErrPlan)
	}
	return current, b, nil
}

// checkGrant: the record holds an unrevoked recovery-only grant for exactly
// B's launch.
func (c *Controller) checkGrant(ctx context.Context, cur em.Control, b em.NodeLaunch) error {
	revoked := map[em.ObjectRef]bool{}
	for _, ref := range cur.Revocations {
		ob, err := c.cfg.Objects.ReadObject(ctx, ref)
		if err != nil {
			return err
		}
		v, err := em.DecodeRevocationObject(ob, minor)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrPlan, err)
		}
		revoked[v.Grant] = true
	}
	for _, ref := range cur.Grants {
		ob, err := c.cfg.Objects.ReadObject(ctx, ref)
		if err != nil {
			return err
		}
		g, err := em.DecodeGrantObject(ob, minor)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrPlan, err)
		}
		if g.Launch == b && !revoked[ref] {
			return nil
		}
	}
	return fmt.Errorf("%w: peer %x holds no current recovery-only grant", ErrPlan, b.Node[:4])
}

// load reconstructs the open attempt from the registry record, never from
// the caller.
func (c *Controller) load(ctx context.Context, cur em.Control) (attempt, error) {
	if cur.Plan == nil || cur.Approval == nil {
		return attempt{}, fmt.Errorf("%w: record without plan", ErrPlan)
	}
	b, err := c.cfg.Objects.ReadObject(ctx, *cur.Plan)
	if err != nil {
		return attempt{}, err
	}
	p, err := em.DecodePlanObject(b, minor)
	if err != nil {
		return attempt{}, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if cur.Current == nil {
		return attempt{}, fmt.Errorf("%w: record without current launch", ErrPlan)
	}
	a, bl, err := pairOf(p, *cur.Current)
	if err != nil {
		return attempt{}, err
	}
	return attempt{plan: p, planRef: *cur.Plan, apprRef: *cur.Approval, a: a, b: bl}, nil
}

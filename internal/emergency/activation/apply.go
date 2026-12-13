package activation

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Request is one `hfsctl emergency apply --plan PLAN --approval APPROVAL`
// (l.187): the exact plan and approval object bytes, and the D9 preview
// inputs the registry needs for the coordination check (Closures maps each
// scope-unavailable volume to its closure; an unknown closure counts as
// held).
type Request struct {
	Plan, Approval []byte
	Closures       map[em.UUID]em.UUID
	Acknowledged   bool
	SurveyClean    bool
}

// attempt is the decoded, checked plan and approval of one attempt.
type attempt struct {
	plan        em.Plan
	planObj     []byte
	planRef     em.ObjectRef
	approval    em.Approval
	approvalRef em.ObjectRef
}

// Apply starts the attempt (or finds its identical earlier start) and runs
// it to EMERGENCY_ACTIVE. It returns the transition UUID; on error the
// attempt waits at the last durable phase and Run resumes it.
func (c *Controller) Apply(ctx context.Context, req Request) (em.UUID, error) {
	tr, err := c.Start(ctx, req)
	if err != nil {
		return tr, err
	}
	return tr, c.Run(ctx, tr)
}

// Start is PLANNED: it decodes and checks the plan and approval and CASes
// the current ENROLLED or EXIT_COMMITTED record to INTENT. An identical
// retry of an open or finished attempt returns its transition without
// writing. Every refusal writes nothing.
func (c *Controller) Start(ctx context.Context, req Request) (em.UUID, error) {
	a, err := decodeAttempt(req.Plan, req.Approval)
	if err != nil {
		return em.UUID{}, err
	}
	cur, curRef, err := c.current(ctx)
	if err != nil {
		return em.UUID{}, err
	}
	if cur.Plan != nil && *cur.Plan == a.planRef && cur.Approval != nil && *cur.Approval == a.approvalRef {
		return a.plan.Transition, nil
	}
	if registry.Active(cur.Phase) {
		return em.UUID{}, fmt.Errorf("%w: transition %x in phase %d", ErrConflict, cur.Transition[:4], cur.Phase)
	}
	if err := c.checkAttempt(a); err != nil {
		return em.UUID{}, err
	}
	if a.plan.ExpectedControl != curRef {
		return em.UUID{}, fmt.Errorf("%w: plan expects another record than revision %d", ErrPredecessor, cur.Revision)
	}
	g, err := c.guard(ctx)
	if err != nil {
		return em.UUID{}, err
	}
	p := registry.Proposal{Expected: curRef, Next: intentRecord(cur, curRef, a), Guard: g,
		Objects: [][]byte{a.planObj, req.Approval}, Closures: req.Closures,
		Acknowledged: req.Acknowledged, SurveyClean: req.SurveyClean}
	if _, err := c.cfg.Registry.CAS(ctx, p); err != nil {
		return em.UUID{}, err
	}
	return a.plan.Transition, nil
}

func decodeAttempt(planObj, approvalObj []byte) (attempt, error) {
	plan, err := em.DecodePlanObject(planObj, em.Minor21)
	if err != nil {
		return attempt{}, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	planRef, err := registry.ObjectRefOf(planObj)
	if err != nil {
		return attempt{}, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	approval, err := em.DecodeApprovalObject(approvalObj)
	if err != nil {
		return attempt{}, fmt.Errorf("%w: %w", ErrApproval, err)
	}
	approvalRef, err := registry.ObjectRefOf(approvalObj)
	if err != nil {
		return attempt{}, fmt.Errorf("%w: %w", ErrApproval, err)
	}
	return attempt{plan: plan, planObj: planObj, planRef: planRef, approval: approval, approvalRef: approvalRef}, nil
}

// checkAttempt is the plan/approval check of l.187 and l.198-205: the
// approval names exactly this plan digest, action, transition, registry,
// cluster and policy; the action is ACTIVATE; and the execution window is
// open now. The approval signature and audit continuity are the registry's
// ApprovalVerifier's job at the CAS.
func (c *Controller) checkAttempt(a attempt) error {
	ap, p := a.approval, a.plan
	switch {
	case ap.Plan != a.planRef:
		return fmt.Errorf("%w: approval names another plan digest", ErrApproval)
	case ap.Action != p.Action:
		return fmt.Errorf("%w: approval action %d, plan action %d", ErrApproval, ap.Action, p.Action)
	case ap.Transition != p.Transition || ap.Cluster != p.Cluster || ap.Registry != c.cfg.RegistryID:
		return fmt.Errorf("%w: approval of another transition, cluster or registry", ErrApproval)
	case ap.PolicySHA256 != p.PolicySHA256:
		return fmt.Errorf("%w: approval of another policy", ErrApproval)
	case p.Action != em.ActionActivate:
		// Loss activation (action 2) needs the loss-identity allocation of
		// its own task; admit, revoke, exit, resume and supersede are not
		// activations.
		return fmt.Errorf("%w: action %d", ErrAction, p.Action)
	}
	return c.checkWindow(ap)
}

// checkWindow: not_before <= now < not_after.
func (c *Controller) checkWindow(ap em.Approval) error {
	now := c.cfg.Now()
	if now.Before(ap.NotBefore) || !now.Before(ap.NotAfter) {
		return fmt.Errorf("%w: now %d outside [%d, %d)", ErrWindow, now.Seconds, ap.NotBefore.Seconds, ap.NotAfter.Seconds)
	}
	return nil
}

// intentRecord is the INTENT record of a: the plan's binding, the first
// namespace serial if none is allocated, and fresh evidence; grants,
// revocations, bars, deny_v1 and normal_required carry over.
func intentRecord(cur em.Control, curRef em.ObjectRef, a attempt) em.Control {
	n := cur
	n.Revision = cur.Revision + 1
	n.Previous = &curRef
	n.Transition, n.Generation, n.Designated = a.plan.Transition, a.plan.Generation, a.plan.Designated
	n.Phase = em.PhaseIntent
	n.Plan, n.Approval = &a.planRef, &a.approvalRef
	n.Scope, n.Coordination, n.Budget = a.plan.Scope, a.plan.Coordination, a.plan.Budget
	n.Current, n.Exit, n.Evidence = nil, nil, nil
	if n.NamespaceSerial == 0 {
		n.NamespaceSerial = 1
	}
	return n
}

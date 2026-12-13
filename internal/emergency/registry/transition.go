package registry

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// resolver finds referenced objects among the proposal's new objects and
// the host store.
type resolver struct {
	store Store
	extra map[em.ObjectRef][]byte
}

func newResolver(s Store, objects [][]byte) (*resolver, error) {
	res := &resolver{store: s, extra: map[em.ObjectRef][]byte{}}
	for _, b := range objects {
		ref, err := ObjectRefOf(b)
		if err != nil {
			return nil, err
		}
		res.extra[ref] = b
	}
	return res, nil
}

func (res *resolver) get(ctx context.Context, ref em.ObjectRef) ([]byte, error) {
	if b, ok := res.extra[ref]; ok {
		return b, nil
	}
	b, err := res.store.ReadObject(ctx, ref)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: kind %d %x", ErrMissingObject, ref.Kind, ref.SHA256[:4])
	}
	return b, err
}

// requireRefs: every object a Control references is stored or supplied, so
// it is durable before the record that names it.
func (res *resolver) requireRefs(ctx context.Context, c em.Control) error {
	refs := append(append(append([]em.ObjectRef(nil), c.Grants...), c.Revocations...), c.Evidence...)
	for _, p := range []*em.ObjectRef{c.Plan, c.Approval, c.Exit} {
		if p != nil {
			refs = append(refs, *p)
		}
	}
	for _, ref := range refs {
		if _, err := res.get(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}

func (res *resolver) plan(ctx context.Context, ref em.ObjectRef, minor uint16) (em.Plan, error) {
	b, err := res.get(ctx, ref)
	if err != nil {
		return em.Plan{}, err
	}
	p, err := em.DecodePlanObject(b, minor)
	if err != nil {
		return em.Plan{}, fmt.Errorf("%w: %w", ErrPlanBinding, err)
	}
	return p, nil
}

func (res *resolver) approval(ctx context.Context, ref em.ObjectRef) (em.Approval, error) {
	b, err := res.get(ctx, ref)
	if err != nil {
		return em.Approval{}, err
	}
	a, err := em.DecodeApprovalObject(b)
	if err != nil {
		return em.Approval{}, fmt.Errorf("%w: %w", ErrApproval, err)
	}
	return a, nil
}

// Active reports whether a phase belongs to an emergency attempt: every
// phase after ENROLLED up to, but not including, EXIT_COMMITTED (GATED
// preserves the attempt).
func Active(p em.Phase) bool { return p != em.PhaseEnrolled && p != em.PhaseExitCommitted }

// checkNext applies every transition rule to a proposal whose expected
// predecessor is current.
func (r *Registry) checkNext(ctx context.Context, p Proposal, res *resolver) error {
	cur, n := r.cur.control, p.Next
	if n.Registry != r.cfg.Registry || n.Cluster != r.cfg.Cluster || n.Run != r.cfg.Run {
		return fmt.Errorf("%w: record of another registry", ErrIdentity)
	}
	if n.Revision != cur.Revision+1 || n.Previous == nil || *n.Previous != r.cur.ref {
		return fmt.Errorf("%w: record does not extend revision %d", ErrConflict, cur.Revision)
	}
	if p.Guard.Revision == 0 || p.Guard.Revision < r.cur.frontier.GuardRevision {
		return fmt.Errorf("%w: guard revision %d below %d", ErrTransition, p.Guard.Revision, r.cur.frontier.GuardRevision)
	}
	if err := res.requireRefs(ctx, n); err != nil {
		return err
	}
	if err := checkMonotone(cur, n); err != nil {
		return err
	}
	action := em.Action(0)
	if n.Transition == cur.Transition {
		if err := r.checkSameTransition(ctx, n, res); err != nil {
			return err
		}
	} else {
		plan, err := r.checkNewTransition(ctx, p, res)
		if err != nil {
			return err
		}
		action = plan.Action
	}
	return r.checkGrants(ctx, n, action, res)
}

// checkMonotone: the namespace serial never decreases, deny_v1 never clears,
// and grants and revocation tombstones are never dropped (l.524-527, l.531-541).
func checkMonotone(cur, n em.Control) error {
	if n.NamespaceSerial < cur.NamespaceSerial || (cur.DenyV1 == 1 && n.DenyV1 != 1) {
		return fmt.Errorf("%w: serial %d deny_v1 %d after serial %d deny_v1 %d",
			ErrNamespace, n.NamespaceSerial, n.DenyV1, cur.NamespaceSerial, cur.DenyV1)
	}
	if !containsAll(n.Grants, cur.Grants) || !containsAll(n.Revocations, cur.Revocations) {
		return fmt.Errorf("%w: grant or revocation dropped", ErrGrant)
	}
	return nil
}

func containsAll(set, sub []em.ObjectRef) bool {
	have := make(map[em.ObjectRef]bool, len(set))
	for _, r := range set {
		have[r] = true
	}
	for _, r := range sub {
		if !have[r] {
			return false
		}
	}
	return true
}

// checkSameTransition: one forward phase step of activation or exit, or
// GATED, with the plan, approval, generation, designated node, scope and
// namespace unchanged. GATED keeps every normal_required obligation.
func (r *Registry) checkSameTransition(ctx context.Context, n em.Control, res *resolver) error {
	cur := r.cur.control
	if cur.Phase == em.PhaseEnrolled {
		return fmt.Errorf("%w: ENROLLED moves only under a new plan", ErrTransition)
	}
	if !sameRef(n.Plan, cur.Plan) || !sameRef(n.Approval, cur.Approval) || n.Generation != cur.Generation ||
		n.Designated != cur.Designated || !reflect.DeepEqual(n.Scope, cur.Scope) {
		return fmt.Errorf("%w: binding changed inside transition", ErrTransition)
	}
	if n.NamespaceSerial != cur.NamespaceSerial || n.DenyV1 != cur.DenyV1 {
		return fmt.Errorf("%w: namespace changed inside transition", ErrNamespace)
	}
	forward := n.Phase == cur.Phase+1 && ((cur.Phase >= em.PhaseIntent && cur.Phase < em.PhaseEmergencyActive) ||
		(cur.Phase >= em.PhaseExitIntent && cur.Phase < em.PhaseExitCommitted))
	gate := n.Phase == em.PhaseGated && cur.Phase != em.PhaseGated && cur.Phase != em.PhaseExitCommitted
	switch {
	case gate:
		if !containsAllRecords(n.NormalRequired, cur.NormalRequired) {
			return fmt.Errorf("%w: GATED drops normal_required", ErrTransition)
		}
		return nil
	case !forward:
		return fmt.Errorf("%w: phase %d to %d", ErrTransition, cur.Phase, n.Phase)
	case cur.Phase == em.PhaseIntent:
		return r.checkMirror(ctx, res)
	}
	return nil
}

func sameRef(a, b *em.ObjectRef) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

func containsAllRecords(set, sub []em.RecordRef) bool {
	for _, s := range sub {
		found := false
		for _, x := range set {
			if reflect.DeepEqual(x, s) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// checkNewTransition: the record matches a fresh plan bound to the exact
// predecessor, its verified approval, an edge the action permits, the
// namespace allocation, and the coordination policy (D9, G5).
func (r *Registry) checkNewTransition(ctx context.Context, p Proposal, res *resolver) (em.Plan, error) {
	n := p.Next
	if n.Plan == nil || n.Approval == nil {
		return em.Plan{}, fmt.Errorf("%w: new transition without plan and approval", ErrPlanBinding)
	}
	plan, err := res.plan(ctx, *n.Plan, r.cfg.Minor)
	if err != nil {
		return em.Plan{}, err
	}
	if err := r.checkPlanBinding(plan, n); err != nil {
		return em.Plan{}, err
	}
	if err := r.checkApproval(ctx, plan, n, res); err != nil {
		return em.Plan{}, err
	}
	if err := checkEdge(r.cur.control, n, plan.Action); err != nil {
		return em.Plan{}, err
	}
	if err := r.checkAllocation(ctx, n, plan, res); err != nil {
		return em.Plan{}, err
	}
	return plan, r.checkCoordination(ctx, plan, p.Closures, p.Acknowledged, p.SurveyClean)
}

func (r *Registry) checkPlanBinding(plan em.Plan, n em.Control) error {
	if plan.Cluster != r.cfg.Cluster || plan.Run != r.cfg.Run || plan.ExpectedControl != r.cur.ref ||
		plan.Transition != n.Transition || plan.Generation != n.Generation || plan.Designated != n.Designated ||
		!reflect.DeepEqual(plan.Scope, n.Scope) {
		return fmt.Errorf("%w: record does not match its plan", ErrPlanBinding)
	}
	return nil
}

func (r *Registry) checkApproval(ctx context.Context, plan em.Plan, n em.Control, res *resolver) error {
	a, err := res.approval(ctx, *n.Approval)
	if err != nil {
		return err
	}
	if a.Registry != r.cfg.Registry || a.Cluster != r.cfg.Cluster || a.Transition != n.Transition ||
		a.Plan != *n.Plan || a.Action != plan.Action {
		return fmt.Errorf("%w: approval of another plan or action", ErrApproval)
	}
	if r.cfg.Approvals == nil {
		return fmt.Errorf("%w: no approval verifier", ErrApproval)
	}
	if err := r.cfg.Approvals.VerifyApproval(a, plan); err != nil {
		return fmt.Errorf("%w: %w", ErrApproval, err)
	}
	return nil
}

// checkEdge maps each action to the only phase edge it may take.
func checkEdge(cur, n em.Control, action em.Action) error {
	ok := false
	switch action {
	case em.ActionActivate, em.ActionActivateWithLoss:
		ok = (cur.Phase == em.PhaseEnrolled || cur.Phase == em.PhaseExitCommitted) &&
			n.Phase == em.PhaseIntent && n.Generation != cur.Generation
	case em.ActionSupersede:
		ok = cur.Phase == em.PhaseGated && n.Phase == em.PhaseIntent && n.Generation != cur.Generation
	case em.ActionAdmit, em.ActionRevoke:
		ok = cur.Phase == em.PhaseEmergencyActive && n.Phase == em.PhaseEmergencyActive && sameEmergency(cur, n)
	case em.ActionExit:
		ok = cur.Phase == em.PhaseEmergencyActive && n.Phase == em.PhaseExitIntent && sameEmergency(cur, n)
	}
	if !ok {
		return fmt.Errorf("%w: action %d from phase %d to %d", ErrTransition, action, cur.Phase, n.Phase)
	}
	return nil
}

func sameEmergency(cur, n em.Control) bool {
	return n.Generation == cur.Generation && n.Designated == cur.Designated
}

// checkAllocation: the first activation allocates serial 1; each loss
// allocates the next serial, sets deny_v1 and must cite its LossIdentity;
// every other transition keeps the namespace (l.531-541).
func (r *Registry) checkAllocation(ctx context.Context, n em.Control, plan em.Plan, res *resolver) error {
	cur := r.cur.control
	serial, deny := cur.NamespaceSerial, cur.DenyV1
	activation := plan.Action == em.ActionActivate || plan.Action == em.ActionActivateWithLoss
	loss := plan.Loss == 1
	switch {
	case activation && serial == 0:
		serial = 1
	case loss:
		serial++
	}
	if loss {
		deny = 1
	}
	if serial > em.MaxNamespaceBars+1 {
		return fmt.Errorf("%w: namespace serials exhausted", ErrNamespace)
	}
	if n.NamespaceSerial != serial || n.DenyV1 != deny {
		return fmt.Errorf("%w: serial %d deny_v1 %d, want %d and %d", ErrNamespace, n.NamespaceSerial, n.DenyV1, serial, deny)
	}
	if !loss {
		return nil
	}
	return r.checkLossIdentity(ctx, n, res)
}

func (r *Registry) checkLossIdentity(ctx context.Context, n em.Control, res *resolver) error {
	found := 0
	for _, ref := range n.Evidence {
		if ref.Kind != em.KindLossIdentity {
			continue
		}
		b, err := res.get(ctx, ref)
		if err != nil {
			return err
		}
		l, err := em.DecodeLossIdentityObject(b, r.cfg.Minor)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrNamespace, err)
		}
		want := em.Namespace{Registry: r.cfg.Registry, Serial: n.NamespaceSerial}
		if l.Registry != r.cfg.Registry || l.Cluster != r.cfg.Cluster || l.Transition != n.Transition ||
			l.Previous != r.cur.ref || l.Plan != *n.Plan || l.Approval != *n.Approval || l.Namespace != want {
			return fmt.Errorf("%w: loss identity of another transition or serial", ErrNamespace)
		}
		found++
	}
	if found != 1 {
		return fmt.Errorf("%w: loss intent cites %d loss identities", ErrNamespace, found)
	}
	return nil
}

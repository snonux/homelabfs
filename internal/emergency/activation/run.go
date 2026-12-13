package activation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Run resumes transition until EMERGENCY_ACTIVE (`resume --transition`,
// l.188). It reads the plan and approval from the registry record, so it
// cannot enlarge the attempt's authority.
func (c *Controller) Run(ctx context.Context, transition em.UUID) error {
	for {
		done, err := c.step(ctx, transition)
		if err != nil || done {
			return err
		}
	}
}

// Step advances transition by exactly one phase. At EMERGENCY_ACTIVE it is
// a no-op.
func (c *Controller) Step(ctx context.Context, transition em.UUID) error {
	_, err := c.step(ctx, transition)
	return err
}

// view is the attempt as the current record shows it.
type view struct {
	attempt
	ctl em.Control
	ref em.ObjectRef
}

func (c *Controller) step(ctx context.Context, transition em.UUID) (bool, error) {
	v, err := c.load(ctx, transition)
	if err != nil {
		return false, err
	}
	switch v.ctl.Phase {
	case em.PhaseEmergencyActive:
		return true, nil
	case em.PhaseGated:
		return false, ErrGated
	}
	if err := c.checkWindow(v.approval); err != nil {
		return false, err
	}
	// The guard is read once per step: the evidence check and the CAS bind
	// this one value (advance confirms it is still current).
	g, err := c.guard(ctx)
	if err != nil {
		return false, err
	}
	if err := c.checkCoverage(ctx, v.ctl.Evidence, nil, g); err != nil {
		return false, err
	}
	switch v.ctl.Phase {
	case em.PhaseIntent:
		err = c.excluding(ctx, v, g)
	case em.PhaseExcluding:
		err = c.selecting(ctx, v, g)
	case em.PhaseSelecting:
		err = c.localDurable(ctx, v, g)
	case em.PhaseLocalDurable:
		err = c.advance(ctx, v, g, nil, nil)
	case em.PhaseActivating:
		err = c.active(ctx, v, g)
	default:
		err = fmt.Errorf("%w: phase %d is not an activation phase", ErrUnknownTransition, v.ctl.Phase)
	}
	return false, err
}

// load reads the current record of transition and its plan and approval
// objects from the registry's host store.
func (c *Controller) load(ctx context.Context, transition em.UUID) (view, error) {
	ctl, ref, err := c.current(ctx)
	if err != nil {
		return view{}, err
	}
	if ctl.Transition != transition || ctl.Plan == nil || ctl.Approval == nil {
		return view{}, fmt.Errorf("%w: %x is not the current attempt", ErrUnknownTransition, transition[:4])
	}
	planObj, err := c.cfg.Objects.ReadObject(ctx, *ctl.Plan)
	if err != nil {
		return view{}, err
	}
	approvalObj, err := c.cfg.Objects.ReadObject(ctx, *ctl.Approval)
	if err != nil {
		return view{}, err
	}
	a, err := decodeAttempt(planObj, approvalObj)
	if err != nil {
		return view{}, err
	}
	if a.planRef != *ctl.Plan || a.approvalRef != *ctl.Approval {
		return view{}, fmt.Errorf("%w: stored plan or approval does not match the record", registry.ErrCorrupt)
	}
	return view{attempt: a, ctl: ctl, ref: ref}, nil
}

// advance CASes the record one phase forward under guard g, adding
// evidence (with the objects that are not stored yet) and an optional
// current launch. The guard is read again first: if it moved since the
// step read g, the step waits, so no record is published under a guard
// other than the one its evidence was checked against.
func (c *Controller) advance(ctx context.Context, v view, g registry.Guard, evidence [][]byte, current *em.NodeLaunch) error {
	if err := c.confirmGuard(ctx, g); err != nil {
		return err
	}
	n := v.ctl
	n.Revision = v.ctl.Revision + 1
	n.Previous = &v.ref
	n.Phase = v.ctl.Phase + 1
	n.Evidence = slices.Clone(v.ctl.Evidence)
	for _, b := range evidence {
		ref, err := registry.ObjectRefOf(b)
		if err != nil {
			return err
		}
		if !slices.Contains(n.Evidence, ref) {
			n.Evidence = append(n.Evidence, ref)
		}
	}
	sortObjectRefs(n.Evidence)
	if current != nil {
		n.Current = current
	}
	_, err := c.cfg.Registry.CAS(ctx, registry.Proposal{Expected: v.ref, Next: n, Guard: g, Objects: evidence})
	return err
}

// confirmGuard reads the broker guard again and waits if it moved since
// the step read g.
func (c *Controller) confirmGuard(ctx context.Context, g registry.Guard) error {
	now, err := c.guard(ctx)
	if err != nil {
		return err
	}
	if now != g {
		return fmt.Errorf("%w: broker guard moved from revision %d to %d during the step", ErrExclusion, g.Revision, now.Revision)
	}
	return nil
}

// sortObjectRefs applies the ObjectRef set order: (kind, sha256).
func sortObjectRefs(refs []em.ObjectRef) {
	slices.SortFunc(refs, func(a, b em.ObjectRef) int {
		if a.Kind != b.Kind {
			return int(a.Kind) - int(b.Kind)
		}
		return bytes.Compare(a.SHA256[:], b.SHA256[:])
	})
}

// excluding (INTENT -> EXCLUDING): install the coordination mirror, then
// CAS; the registry checks the mirror (G5).
func (c *Controller) excluding(ctx context.Context, v view, g registry.Guard) error {
	if err := c.cfg.Mirror.InstallMirror(ctx, v.plan, v.planRef); err != nil {
		return fmt.Errorf("activation: coordination mirror: %w", err)
	}
	return c.advance(ctx, v, g, nil, nil)
}

// active (ACTIVATING -> EMERGENCY_ACTIVE): replay behind gates, then
// publish activation with the designated node's new launch current.
func (c *Controller) active(ctx context.Context, v view, g registry.Guard) error {
	launch, err := designatedLaunch(v.plan)
	if err != nil {
		return err
	}
	var sel []em.ObjectRef
	for _, e := range v.ctl.Evidence {
		if e.Kind == em.KindSelection {
			sel = append(sel, e)
		}
	}
	if len(sel) != len(v.plan.Scope.Closures) {
		return fmt.Errorf("%w: %d selections for %d closures", ErrBlocked, len(sel), len(v.plan.Scope.Closures))
	}
	if err := c.cfg.Activator.Activate(ctx, v.plan.Transition, sel); err != nil {
		return fmt.Errorf("activation: activator: %w", err)
	}
	return c.advance(ctx, v, g, nil, &launch)
}

// designatedLaunch is the plan's one proposed launch of the designated node.
func designatedLaunch(p em.Plan) (em.NodeLaunch, error) {
	var out []em.NodeLaunch
	for _, l := range p.ProposedLaunches {
		if l.Node == p.Designated {
			out = append(out, l)
		}
	}
	if len(out) != 1 {
		return em.NodeLaunch{}, fmt.Errorf("%w: %d proposed launches of the designated node", ErrPlan, len(out))
	}
	return out[0], nil
}

// record loads transition's step record, or a fresh one.
func (c *Controller) record(ctx context.Context, transition em.UUID) (Record, error) {
	r, err := c.cfg.Steps.Load(ctx, transition)
	if errors.Is(err, ErrNoRecord) {
		return Record{Transition: transition}, nil
	}
	return r, err
}

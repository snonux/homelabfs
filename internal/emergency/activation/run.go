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
	switch v.ctl.Phase {
	case em.PhaseIntent:
		err = c.excluding(ctx, v)
	case em.PhaseExcluding:
		err = c.selecting(ctx, v)
	case em.PhaseSelecting:
		err = c.localDurable(ctx, v)
	case em.PhaseLocalDurable:
		err = c.advance(ctx, v, nil, nil)
	case em.PhaseActivating:
		err = c.active(ctx, v)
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

// advance CASes the record one phase forward, adding evidence (with the
// objects that are not stored yet) and an optional current launch.
func (c *Controller) advance(ctx context.Context, v view, evidence [][]byte, current *em.NodeLaunch) error {
	g, err := c.guard(ctx)
	if err != nil {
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
	_, err = c.cfg.Registry.CAS(ctx, registry.Proposal{Expected: v.ref, Next: n, Guard: g, Objects: evidence})
	return err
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
func (c *Controller) excluding(ctx context.Context, v view) error {
	if err := c.cfg.Mirror.InstallMirror(ctx, v.plan, v.planRef); err != nil {
		return fmt.Errorf("activation: coordination mirror: %w", err)
	}
	return c.advance(ctx, v, nil, nil)
}

// active (ACTIVATING -> EMERGENCY_ACTIVE): replay behind gates, then
// publish activation with the designated node's new launch current.
func (c *Controller) active(ctx context.Context, v view) error {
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
	return c.advance(ctx, v, nil, &launch)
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

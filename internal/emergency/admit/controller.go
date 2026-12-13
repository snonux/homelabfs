package admit

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/emergency/gate"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Guards reads the broker launch-guard state every CAS binds.
type Guards interface {
	Guard(ctx context.Context) (registry.Guard, error)
}

// Mirror updates the recovery peers of the coordination emergency policy
// (G5: a mirror written after the registry CAS). Grant lists the grantee for
// every scope volume, Revoke removes it; both are idempotent.
type Mirror interface {
	Grant(ctx context.Context, g em.Grant) error
	Revoke(ctx context.Context, g em.Grant) error
}

// Sessions installs the exact current Control and the grants and
// revocations it cites into the node's emergency Authorizer and closes the
// sessions that lost their right. It is idempotent.
type Sessions interface {
	Install(ctx context.Context, control []byte, objects map[em.ObjectRef][]byte) error
}

// GateSessions is the Sessions of a gate.Authorizer: it reads the mirror
// and installs the policy, which pins incarnations on Closer.
type GateSessions struct {
	Authorizer *gate.Authorizer
	Closer     gate.Closer
	Mirror     func(context.Context) (*coord.Policy, error)
	Minor      uint16
}

// Install implements Sessions.
func (s GateSessions) Install(ctx context.Context, control []byte, objects map[em.ObjectRef][]byte) error {
	m, err := s.Mirror(ctx)
	if err != nil {
		return err
	}
	return s.Authorizer.Install(gate.Policy{Minor: s.Minor, Control: control, Objects: objects, Mirror: m}, s.Closer)
}

// Config is one controller on the designated survivor. Objects is the
// registry's host store; Members are the enrolled cluster members.
type Config struct {
	Registry   *registry.Registry
	Objects    registry.Store
	RegistryID em.UUID
	Minor      uint16
	Members    []em.UUID
	Guards     Guards
	Mirror     Mirror
	Sessions   Sessions
	Pins       Pins
	Now        func() em.Time
}

// Controller applies admit and revoke plans. It keeps no state of its own:
// every call reads the registry.
type Controller struct {
	cfg Config
}

// New checks the configuration.
func New(cfg Config) (*Controller, error) {
	switch {
	case cfg.Registry == nil || cfg.Objects == nil || cfg.Now == nil || cfg.RegistryID.IsZero():
		return nil, fmt.Errorf("%w: registry, objects, registry identity and clock are required", ErrConfig)
	case cfg.Guards == nil || cfg.Mirror == nil || cfg.Sessions == nil || cfg.Pins == nil:
		return nil, fmt.Errorf("%w: guards, mirror, sessions and pins are required", ErrConfig)
	case cfg.Minor != em.Minor20 && cfg.Minor != em.Minor21:
		return nil, fmt.Errorf("%w: minor %d", ErrConfig, cfg.Minor)
	case len(cfg.Members) == 0:
		return nil, fmt.Errorf("%w: enrolled members are required", ErrConfig)
	}
	cfg.Members = slices.Clone(cfg.Members)
	return &Controller{cfg: cfg}, nil
}

// request is one decoded plan with its approval.
type request struct {
	plan                 em.Plan
	planObj, approvalObj []byte
	planRef, approvalRef em.ObjectRef
	approval             em.Approval
}

// decode checks that the approval names exactly this plan digest, action,
// transition, registry, cluster and policy, and that the action is want.
// The approval signature is the registry's ApprovalVerifier's job at the CAS.
func (c *Controller) decode(planObj, approvalObj []byte, want em.Action) (request, error) {
	r := request{planObj: planObj, approvalObj: approvalObj}
	var err error
	if r.plan, err = em.DecodePlanObject(planObj, c.cfg.Minor); err != nil {
		return r, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if r.planRef, err = registry.ObjectRefOf(planObj); err != nil {
		return r, fmt.Errorf("%w: %w", ErrPlan, err)
	}
	if r.approval, err = em.DecodeApprovalObject(approvalObj); err != nil {
		return r, fmt.Errorf("%w: %w", ErrApproval, err)
	}
	if r.approvalRef, err = registry.ObjectRefOf(approvalObj); err != nil {
		return r, fmt.Errorf("%w: %w", ErrApproval, err)
	}
	ap, p := r.approval, r.plan
	switch {
	case ap.Plan != r.planRef:
		return r, fmt.Errorf("%w: approval names another plan digest", ErrApproval)
	case ap.Action != p.Action:
		return r, fmt.Errorf("%w: approval action %d, plan action %d", ErrApproval, ap.Action, p.Action)
	case ap.Transition != p.Transition || ap.Cluster != p.Cluster || ap.Registry != c.cfg.RegistryID:
		return r, fmt.Errorf("%w: approval of another transition, cluster or registry", ErrApproval)
	case ap.PolicySHA256 != p.PolicySHA256:
		return r, fmt.Errorf("%w: approval of another policy", ErrApproval)
	case p.Action != want:
		return r, fmt.Errorf("%w: action %d, want %d", ErrAction, p.Action, want)
	}
	return r, nil
}

// state is the verified current record with its exact bytes and grants.
type state struct {
	control em.Control
	ref     em.ObjectRef
	bytes   []byte
	set     grantSet
}

// load reads the current record, completing a pending publish first (the
// identical publish only; registry.Reconcile).
func (c *Controller) load(ctx context.Context) (state, error) {
	ctl, ref, err := c.cfg.Registry.Current()
	if errors.Is(err, registry.ErrPending) {
		if err := c.cfg.Registry.Reconcile(ctx); err != nil {
			return state{}, err
		}
		ctl, ref, err = c.cfg.Registry.Current()
	}
	if err != nil {
		return state{}, err
	}
	st := state{control: ctl, ref: ref}
	if st.bytes, err = c.cfg.Objects.ReadObject(ctx, ref); err != nil {
		return state{}, fmt.Errorf("%w: current control: %w", ErrEvidence, err)
	}
	st.set, err = loadGrants(ctl, c.cfg.Minor, func(r em.ObjectRef) ([]byte, error) { return c.cfg.Objects.ReadObject(ctx, r) })
	return st, err
}

// applied reports whether the current record is the one r's plan published.
func (st state) applied(r request) bool {
	return st.control.Plan != nil && *st.control.Plan == r.planRef && st.control.Transition == r.plan.Transition
}

// checkFresh is the check of a plan that is not applied yet: it extends the
// current record, its window is open (not_before <= now < not_after), an
// emergency with a designated current launch is active, and the plan keeps
// generation, designated node and scope.
func (c *Controller) checkFresh(st state, r request) error {
	cur, p := st.control, r.plan
	if p.ExpectedControl != st.ref {
		return fmt.Errorf("%w: revision %d", ErrPredecessor, cur.Revision)
	}
	now, ap := c.cfg.Now(), r.approval
	if now.Before(ap.NotBefore) || !now.Before(ap.NotAfter) {
		return fmt.Errorf("%w: now %d outside [%d, %d)", ErrWindow, now.Seconds, ap.NotBefore.Seconds, ap.NotAfter.Seconds)
	}
	if cur.Phase != em.PhaseEmergencyActive || cur.Current == nil {
		return fmt.Errorf("%w: phase %d", ErrInactive, cur.Phase)
	}
	if p.Cluster != cur.Cluster || p.Run != cur.Run || p.Generation != cur.Generation || p.Designated != cur.Designated ||
		!reflect.DeepEqual(p.Scope, cur.Scope) || len(p.Scope.Closures) == 0 {
		return fmt.Errorf("%w: plan does not keep the emergency's generation, designated node and scope", ErrPlan)
	}
	if p.Peer == nil {
		return fmt.Errorf("%w: the plan names no peer", ErrPeer)
	}
	return nil
}

// publish appends one grant or revocation by registry CAS under r's plan.
func (c *Controller) publish(ctx context.Context, st state, r request, object []byte, change func(*em.Control)) error {
	g, err := c.cfg.Guards.Guard(ctx)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGuard, err)
	}
	if g.Revision == 0 {
		return fmt.Errorf("%w: revision 0", ErrGuard)
	}
	next := st.control
	next.Revision, next.Previous = st.control.Revision+1, &st.ref
	next.Transition, next.Plan, next.Approval = r.plan.Transition, &r.planRef, &r.approvalRef
	next.Grants, next.Revocations = slices.Clone(next.Grants), slices.Clone(next.Revocations)
	change(&next)
	sortRefs(next.Grants)
	sortRefs(next.Revocations)
	_, err = c.cfg.Registry.CAS(ctx, registry.Proposal{Expected: st.ref, Next: next, Guard: g,
		Objects: [][]byte{r.planObj, r.approvalObj, object}})
	return err
}

// install hands the current record to the session policy.
func (c *Controller) install(ctx context.Context, st state) error {
	return c.cfg.Sessions.Install(ctx, st.bytes, st.set.objects)
}

// Revalidate is the reconnect check on the survivor: grant must still be
// the current grant of exactly launch.
func (c *Controller) Revalidate(ctx context.Context, grant em.UUID, launch em.NodeLaunch) (em.Grant, error) {
	st, err := c.load(ctx)
	if err != nil {
		return em.Grant{}, err
	}
	return checkGrant(st.control, st.set, grant, launch)
}

// Resume is the survivor restart: it holds the current grant's transfer
// pins again and reinstalls the session policy from the durable record. It
// returns the current grant, or nil when there is none.
func (c *Controller) Resume(ctx context.Context) (*em.Grant, error) {
	st, err := c.load(ctx)
	if err != nil {
		return nil, err
	}
	var out *em.Grant
	if _, g, ok := st.set.current(); ok && registry.Active(st.control.Phase) {
		if err := c.cfg.Pins.Hold(ctx, g.Grant, g.TransferPins); err != nil {
			return nil, err
		}
		out = &g
	}
	return out, c.install(ctx, st)
}

// ReleasePins releases a grant's transfer pins only when r names the
// current record and covers every held pin. A revocation, a closed session
// or elapsed time never releases them.
func (c *Controller) ReleasePins(ctx context.Context, r Reconciled) error {
	st, err := c.load(ctx)
	if err != nil {
		return err
	}
	if r.Control != st.ref {
		return fmt.Errorf("%w: reconciliation is not against the current record", ErrPinned)
	}
	held, err := c.cfg.Pins.Held(ctx, r.Grant)
	if err != nil {
		return err
	}
	for _, p := range held {
		if !slices.Contains(r.Covered, p) {
			return fmt.Errorf("%w: a held pin is not covered", ErrPinned)
		}
	}
	return c.cfg.Pins.Release(ctx, r.Grant)
}

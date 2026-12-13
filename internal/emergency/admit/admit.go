package admit

import (
	"context"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Admission is one applied admit: the grant, its object ref and the Control
// that cites it.
type Admission struct {
	Grant   em.Grant
	Ref     em.ObjectRef
	Control em.ObjectRef
}

// Admit applies an approved admit plan: it holds the transfer pins,
// publishes the recovery-only grant by registry CAS, lists the grantee in
// the coordination mirror and installs the session policy. Repeating the
// request after a crash or a lost reply completes the remaining steps and
// returns the identical grant; the approval window is checked only before
// the publish.
func (c *Controller) Admit(ctx context.Context, planObj, approvalObj []byte) (Admission, error) {
	r, err := c.decode(planObj, approvalObj, em.ActionAdmit)
	if err != nil {
		return Admission{}, err
	}
	st, err := c.load(ctx)
	if err != nil {
		return Admission{}, err
	}
	if !st.applied(r) {
		if err := c.admitFresh(ctx, st, r); err != nil {
			return Admission{}, err
		}
		if st, err = c.load(ctx); err != nil {
			return Admission{}, err
		}
	}
	for ref, g := range st.set.grants {
		if g.Plan == r.planRef {
			return c.finishAdmit(ctx, st, ref, g)
		}
	}
	return Admission{}, fmt.Errorf("%w: the plan's record cites no grant of it", ErrConflict)
}

// admitFresh checks the plan against the current record, holds the pins
// and publishes the grant.
func (c *Controller) admitFresh(ctx context.Context, st state, r request) error {
	if err := c.checkFresh(st, r); err != nil {
		return err
	}
	if err := c.checkPeer(st, r.plan); err != nil {
		return err
	}
	g, err := buildGrant(st, r, c.cfg.Minor)
	if err != nil {
		return err
	}
	obj, err := em.EncodeGrantObject(g, c.cfg.Minor)
	if err != nil {
		return fmt.Errorf("%w: grant: %w", ErrPlan, err)
	}
	ref, err := registry.ObjectRefOf(obj)
	if err != nil {
		return err
	}
	if err := c.cfg.Pins.Hold(ctx, g.Grant, g.TransferPins); err != nil {
		return err
	}
	return c.publish(ctx, st, r, obj, func(n *em.Control) { n.Grants = append(n.Grants, ref) })
}

// checkPeer: the peer is an enrolled member other than the designated
// node, in a launch that no earlier grant, revocation or the plan's old
// launches used, and no other recovery-only peer is granted.
func (c *Controller) checkPeer(st state, p em.Plan) error {
	peer := *p.Peer
	switch {
	case !slices.Contains(c.cfg.Members, peer.Node) || peer.Node == st.control.Designated:
		return fmt.Errorf("%w: %x is not an enrolled non-designated member", ErrPeer, peer.Node[:4])
	case st.set.usedLaunch(peer) || slices.ContainsFunc(p.OldLaunches, func(l em.NodeLaunch) bool { return sameRun(l, peer) }):
		return fmt.Errorf("%w: launch %x is an old or revoked launch", ErrPeer, peer.Launch[:4])
	}
	if _, g, ok := st.set.current(); ok {
		return fmt.Errorf("%w: node %x already holds the recovery-only grant", ErrPeer, g.Launch.Node[:4])
	}
	return nil
}

// buildGrant derives every grant field from the plan and the current
// record, so the same plan always yields the same bytes.
func buildGrant(st state, r request, minor uint16) (em.Grant, error) {
	pins, err := transferPins(r.plan, minor)
	if err != nil {
		return em.Grant{}, fmt.Errorf("%w: transfer pins: %w", ErrPlan, err)
	}
	cur := st.control
	return em.Grant{Registry: cur.Registry, Cluster: cur.Cluster, Generation: cur.Generation,
		Grant: derive("homelabfs.emergency.grant/1", r.planRef), Predecessor: st.ref, Plan: r.planRef, Approval: r.approvalRef,
		Role: em.GrantRecoveryOnly, Launch: *r.plan.Peer, Scope: r.plan.Scope, Source: cur.Designated,
		Capabilities: em.CapRecoveryReceive | em.CapRecoveryReport, SessionRevision: st.set.highWater() + 1,
		Staging: derive("homelabfs.emergency.staging/1", r.planRef), TransferPins: pins, Budget: r.plan.Budget}, nil
}

// finishAdmit runs the steps after the publish; each is idempotent.
func (c *Controller) finishAdmit(ctx context.Context, st state, ref em.ObjectRef, g em.Grant) (Admission, error) {
	if err := c.cfg.Pins.Hold(ctx, g.Grant, g.TransferPins); err != nil {
		return Admission{}, err
	}
	if err := c.cfg.Mirror.Grant(ctx, g); err != nil {
		return Admission{}, err
	}
	if err := c.install(ctx, st); err != nil {
		return Admission{}, err
	}
	return Admission{Grant: g, Ref: ref, Control: st.ref}, nil
}

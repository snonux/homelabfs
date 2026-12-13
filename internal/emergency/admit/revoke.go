package admit

import (
	"context"
	"fmt"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// RevokeRequest is an approved revoke plan, whose Peer names the granted
// launch to exclude, with the reason and the LaunchEvidence ref (kind 8)
// the revocation cites.
type RevokeRequest struct {
	Plan, Approval []byte
	Reason         uint8
	Evidence       em.ObjectRef
}

// Revoked is one applied revocation.
type Revoked struct {
	Revocation em.Revocation
	Ref        em.ObjectRef
	Control    em.ObjectRef
}

// Revoke publishes the revocation first, then closes the peer's sessions,
// then removes it from the coordination mirror. It never releases transfer
// pins (ReleasePins). Repeating the request completes the remaining steps;
// a repeat with another reason or evidence is ErrConflict.
func (c *Controller) Revoke(ctx context.Context, req RevokeRequest) (Revoked, error) {
	r, err := c.decode(req.Plan, req.Approval, em.ActionRevoke)
	if err != nil {
		return Revoked{}, err
	}
	if err := req.Evidence.Expect(em.KindLaunchEvidence); err != nil {
		return Revoked{}, fmt.Errorf("%w: revocation evidence: %w", ErrEvidence, err)
	}
	st, err := c.load(ctx)
	if err != nil {
		return Revoked{}, err
	}
	if !st.applied(r) {
		if err := c.revokeFresh(ctx, st, r, req); err != nil {
			return Revoked{}, err
		}
		if st, err = c.load(ctx); err != nil {
			return Revoked{}, err
		}
	}
	for gref, v := range st.set.revoked {
		if v.Plan != r.planRef {
			continue
		}
		if v.Reason != req.Reason || v.Evidence != req.Evidence {
			return Revoked{}, fmt.Errorf("%w: published with another reason or evidence", ErrConflict)
		}
		return c.finishRevoke(ctx, st, st.set.revRefs[gref], v, st.set.grants[gref])
	}
	return Revoked{}, fmt.Errorf("%w: the plan's record cites no revocation of it", ErrConflict)
}

// revokeFresh checks the plan against the current grant and publishes the
// revocation.
func (c *Controller) revokeFresh(ctx context.Context, st state, r request, req RevokeRequest) error {
	if err := c.checkFresh(st, r); err != nil {
		return err
	}
	gref, g, ok := st.set.current()
	if !ok || g.Launch != *r.plan.Peer {
		return fmt.Errorf("%w: for launch %x", ErrNoGrant, r.plan.Peer.Launch[:4])
	}
	cur := st.control
	v := em.Revocation{Registry: cur.Registry, Cluster: cur.Cluster, Generation: cur.Generation, Grant: gref,
		Predecessor: st.ref, Plan: r.planRef, Approval: r.approvalRef, SessionRevision: st.set.highWater() + 1,
		Reason: req.Reason, ExcludedLaunch: g.Launch, Evidence: req.Evidence}
	obj, err := em.EncodeRevocationObject(v, c.cfg.Minor)
	if err != nil {
		return fmt.Errorf("%w: revocation: %w", ErrPlan, err)
	}
	ref, err := registry.ObjectRefOf(obj)
	if err != nil {
		return err
	}
	return c.publish(ctx, st, r, obj, func(n *em.Control) { n.Revocations = append(n.Revocations, ref) })
}

// finishRevoke runs the steps after the publish; each is idempotent.
func (c *Controller) finishRevoke(ctx context.Context, st state, ref em.ObjectRef, v em.Revocation, g em.Grant) (Revoked, error) {
	if err := c.install(ctx, st); err != nil {
		return Revoked{}, err
	}
	if err := c.cfg.Mirror.Revoke(ctx, g); err != nil {
		return Revoked{}, err
	}
	return Revoked{Revocation: v, Ref: ref, Control: st.ref}, nil
}

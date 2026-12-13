package registry

import (
	"context"
	"fmt"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// grantSet is the decoded grants and revocations of one candidate record.
type grantSet struct {
	grants  map[em.ObjectRef]em.Grant
	revoked map[em.ObjectRef]bool
	added   []em.ObjectRef
	revAdd  []em.ObjectRef
}

// checkGrants validates the grants and revocations a record appends
// (l.516-527): each new object is bound to this record's predecessor, plan,
// approval and generation; a role-1 grant names the current designated
// launch; a revocation names a granted launch at a higher session revision
// and revokes it once. At most one unrevoked grant per role exists. An admit
// appends exactly one recovery-only grant, a revoke exactly one revocation,
// and no other action appends a recovery-only grant.
func (r *Registry) checkGrants(ctx context.Context, n em.Control, action em.Action, res *resolver) error {
	gs, err := r.decodeGrants(ctx, n, res)
	if err != nil {
		return err
	}
	roles := map[uint8]int{}
	for ref, g := range gs.grants {
		if !gs.revoked[ref] {
			roles[g.Role]++
		}
	}
	if roles[em.GrantDesignatedServing] > 1 || roles[em.GrantRecoveryOnly] > 1 {
		return fmt.Errorf("%w: more than one current grant of a role", ErrGrant)
	}
	addedRecovery := 0
	for _, ref := range gs.added {
		if gs.grants[ref].Role == em.GrantRecoveryOnly {
			addedRecovery++
		}
	}
	switch {
	case action == em.ActionAdmit && (len(gs.added) != 1 || addedRecovery != 1 || len(gs.revAdd) != 0):
		return fmt.Errorf("%w: admit must append exactly one recovery-only grant", ErrGrant)
	case action == em.ActionRevoke && (len(gs.revAdd) != 1 || len(gs.added) != 0):
		return fmt.Errorf("%w: revoke must append exactly one revocation", ErrGrant)
	case action != em.ActionAdmit && addedRecovery != 0:
		return fmt.Errorf("%w: recovery-only grant outside admit", ErrGrant)
	}
	return nil
}

func (r *Registry) decodeGrants(ctx context.Context, n em.Control, res *resolver) (grantSet, error) {
	cur := r.cur.control
	gs := grantSet{grants: map[em.ObjectRef]em.Grant{}, revoked: map[em.ObjectRef]bool{}}
	old := map[em.ObjectRef]bool{}
	for _, ref := range append(append([]em.ObjectRef(nil), cur.Grants...), cur.Revocations...) {
		old[ref] = true
	}
	for _, ref := range n.Grants {
		b, err := res.get(ctx, ref)
		if err != nil {
			return gs, err
		}
		g, err := em.DecodeGrantObject(b, r.cfg.Minor)
		if err != nil {
			return gs, fmt.Errorf("%w: %w", ErrGrant, err)
		}
		gs.grants[ref] = g
		if !old[ref] {
			if err := r.checkNewGrant(g, n); err != nil {
				return gs, err
			}
			gs.added = append(gs.added, ref)
		}
	}
	for _, ref := range n.Revocations {
		if err := r.decodeRevocation(ctx, ref, n, old[ref], res, &gs); err != nil {
			return gs, err
		}
	}
	return gs, nil
}

func (r *Registry) checkNewGrant(g em.Grant, n em.Control) error {
	if g.Registry != r.cfg.Registry || g.Cluster != r.cfg.Cluster || g.Generation != n.Generation ||
		g.Predecessor != r.cur.ref || n.Plan == nil || g.Plan != *n.Plan || n.Approval == nil || g.Approval != *n.Approval {
		return fmt.Errorf("%w: grant not bound to this record", ErrGrant)
	}
	switch g.Role {
	case em.GrantDesignatedServing:
		if n.Current == nil || g.Launch != *n.Current {
			return fmt.Errorf("%w: serving grant is not the current designated launch", ErrGrant)
		}
	case em.GrantRecoveryOnly:
		if g.Launch.Node == n.Designated {
			return fmt.Errorf("%w: recovery-only grant to the designated node", ErrGrant)
		}
	}
	return nil
}

func (r *Registry) decodeRevocation(ctx context.Context, ref em.ObjectRef, n em.Control, existing bool, res *resolver, gs *grantSet) error {
	b, err := res.get(ctx, ref)
	if err != nil {
		return err
	}
	v, err := em.DecodeRevocationObject(b, r.cfg.Minor)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGrant, err)
	}
	g, ok := gs.grants[v.Grant]
	if !ok || gs.revoked[v.Grant] {
		return fmt.Errorf("%w: revocation of an unknown or revoked grant", ErrGrant)
	}
	gs.revoked[v.Grant] = true
	if existing {
		return nil
	}
	if v.Registry != r.cfg.Registry || v.Cluster != r.cfg.Cluster || v.Generation != n.Generation ||
		v.Predecessor != r.cur.ref || n.Plan == nil || v.Plan != *n.Plan || n.Approval == nil || v.Approval != *n.Approval ||
		v.ExcludedLaunch != g.Launch || v.SessionRevision <= g.SessionRevision {
		return fmt.Errorf("%w: revocation not bound to this record and grant", ErrGrant)
	}
	gs.revAdd = append(gs.revAdd, ref)
	return nil
}

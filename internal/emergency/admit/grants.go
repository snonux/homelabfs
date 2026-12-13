package admit

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// grantSet is every grant and revocation one Control cites.
type grantSet struct {
	grants  map[em.ObjectRef]em.Grant
	revoked map[em.ObjectRef]em.Revocation // by grant ref
	revRefs map[em.ObjectRef]em.ObjectRef  // grant ref -> revocation ref
	objects map[em.ObjectRef][]byte
}

// loadGrants reads and decodes the cited objects through read. A missing
// object, one that does not match its ref, or one that does not decode is
// ErrEvidence.
func loadGrants(c em.Control, minor uint16, read func(em.ObjectRef) ([]byte, error)) (grantSet, error) {
	s := grantSet{grants: map[em.ObjectRef]em.Grant{}, revoked: map[em.ObjectRef]em.Revocation{},
		revRefs: map[em.ObjectRef]em.ObjectRef{}, objects: map[em.ObjectRef][]byte{}}
	get := func(ref em.ObjectRef) ([]byte, error) {
		b, err := read(ref)
		if err != nil {
			return nil, fmt.Errorf("%w: kind %d %x: %w", ErrEvidence, ref.Kind, ref.SHA256[:4], err)
		}
		if got, err := registry.ObjectRefOf(b); err != nil || got != ref {
			return nil, fmt.Errorf("%w: kind %d %x does not match its ref", ErrEvidence, ref.Kind, ref.SHA256[:4])
		}
		s.objects[ref] = b
		return b, nil
	}
	for _, ref := range c.Grants {
		b, err := get(ref)
		if err != nil {
			return s, err
		}
		g, err := em.DecodeGrantObject(b, minor)
		if err != nil {
			return s, fmt.Errorf("%w: grant: %w", ErrEvidence, err)
		}
		s.grants[ref] = g
	}
	for _, ref := range c.Revocations {
		b, err := get(ref)
		if err != nil {
			return s, err
		}
		v, err := em.DecodeRevocationObject(b, minor)
		if err != nil {
			return s, fmt.Errorf("%w: revocation: %w", ErrEvidence, err)
		}
		if _, ok := s.grants[v.Grant]; !ok {
			return s, fmt.Errorf("%w: revocation of an uncited grant", ErrEvidence)
		}
		s.revoked[v.Grant], s.revRefs[v.Grant] = v, ref
	}
	return s, nil
}

// highWater is the highest session revision any grant or revocation used.
func (s grantSet) highWater() uint64 {
	var n uint64
	for _, g := range s.grants {
		n = max(n, g.SessionRevision)
	}
	for _, v := range s.revoked {
		n = max(n, v.SessionRevision)
	}
	return n
}

// current returns the unrevoked recovery-only grant, if any. The registry
// admits at most one.
func (s grantSet) current() (em.ObjectRef, em.Grant, bool) {
	for ref, g := range s.grants {
		if _, gone := s.revoked[ref]; !gone && g.Role == em.GrantRecoveryOnly {
			return ref, g, true
		}
	}
	return em.ObjectRef{}, em.Grant{}, false
}

// usedLaunch reports whether l shares its incarnation or launch identity
// with a launch that was granted before or excluded by a revocation. Such a
// launch is never granted (again): a revocation is permanent.
func (s grantSet) usedLaunch(l em.NodeLaunch) bool {
	for _, g := range s.grants {
		if g.Role == em.GrantRecoveryOnly && sameRun(g.Launch, l) {
			return true
		}
	}
	for _, v := range s.revoked {
		if sameRun(v.ExcludedLaunch, l) {
			return true
		}
	}
	return false
}

func sameRun(a, b em.NodeLaunch) bool {
	return a.Incarnation == b.Incarnation || a.Launch == b.Launch
}

// checkGrant is the reconnect and restart check: the emergency is active
// with a designated current launch, and grant is cited, recovery-only, of
// this registry and generation, sourced from the designated node, unrevoked
// and granted to exactly launch.
func checkGrant(c em.Control, s grantSet, grant em.UUID, launch em.NodeLaunch) (em.Grant, error) {
	if !registry.Active(c.Phase) || c.Current == nil {
		return em.Grant{}, fmt.Errorf("%w: phase %d", ErrInactive, c.Phase)
	}
	for ref, g := range s.grants {
		if g.Grant != grant || g.Role != em.GrantRecoveryOnly {
			continue
		}
		switch {
		case g.Registry != c.Registry || g.Cluster != c.Cluster || g.Generation != c.Generation || g.Source != c.Designated:
			return em.Grant{}, fmt.Errorf("%w: grant of another registry, generation or source", ErrNoGrant)
		case s.revRefs[ref] != (em.ObjectRef{}):
			return em.Grant{}, fmt.Errorf("%w: grant %x", ErrRevoked, grant[:4])
		case g.Launch != launch:
			return em.Grant{}, fmt.Errorf("%w: node %x incarnation %x", ErrIncarnation, launch.Node[:4], launch.Incarnation[:4])
		}
		return g, nil
	}
	return em.Grant{}, fmt.Errorf("%w: grant %x", ErrNoGrant, grant[:4])
}

// derive is a plan-bound identity: the first 16 bytes of
// SHA-256(label || 0x00 || plan object SHA-256).
func derive(label string, plan em.ObjectRef) em.UUID {
	h := sha256.New()
	h.Write([]byte(label))
	h.Write([]byte{0})
	h.Write(plan.SHA256[:])
	var u em.UUID
	copy(u[:], h.Sum(nil))
	return u
}

// transferPins is the sorted set of every suffix frame the plan's selected
// histories name.
func transferPins(p em.Plan, minor uint16) ([]em.RecordRef, error) {
	var refs []em.RecordRef
	for _, h := range p.Predecessors {
		refs = append(refs, h.Suffix...)
	}
	for _, h := range p.Predecessors3 {
		refs = append(refs, h.Suffix...)
	}
	type keyed struct {
		key []byte
		ref em.RecordRef
	}
	ks := make([]keyed, 0, len(refs))
	for _, r := range refs {
		full, err := r.Encode(minor)
		if err != nil {
			return nil, err
		}
		// Set order ignores the protection byte (index 1).
		ks = append(ks, keyed{key: append([]byte{full[0]}, full[2:]...), ref: r})
	}
	slices.SortFunc(ks, func(a, b keyed) int { return bytes.Compare(a.key, b.key) })
	ks = slices.CompactFunc(ks, func(a, b keyed) bool { return a.ref == b.ref })
	out := make([]em.RecordRef, len(ks))
	for i, k := range ks {
		out[i] = k.ref
	}
	return out, em.CheckRecordRefSet(out, minor)
}

func sortRefs(refs []em.ObjectRef) {
	slices.SortFunc(refs, func(a, b em.ObjectRef) int {
		if a.Kind != b.Kind {
			return int(a.Kind) - int(b.Kind)
		}
		return bytes.Compare(a.SHA256[:], b.SHA256[:])
	})
}

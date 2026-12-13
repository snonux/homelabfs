package record

import (
	"bytes"
	"slices"
)

// PlacementGraph is the explicit input of VerifyPlacementTransition: the two
// kind-28 copies held at A and B, the activated predecessor and the successor
// authority, and the creator bytes of every promise and readiness ref.
type PlacementGraph struct {
	A, B        []byte
	Successor   NormalAuthority
	Predecessor NormalAuthority
	Frames      map[NormalRef][]byte
}

// VerifyPlacementTransition checks the kind-28 graph rules (Normal-format.md,
// "Placement transition kinds 28 and 29 (EM20 addendum)") and returns the
// manifest. Passing proves byte-graph consistency of the joint conjunction
// only: not sync, retention, readiness of the live D, activation or serving
// rights. A missing input fails like a missing edge.
func VerifyPlacementTransition(g PlacementGraph) (PlacementTransition, error) {
	m, err := placementPair(g.A, g.B)
	if err != nil {
		return m, err
	}
	if err := placementAuthorities(m, g.Predecessor, g.Successor); err != nil {
		return m, err
	}
	if err := placementMembership(m, g.Predecessor, g.Successor); err != nil {
		return m, err
	}
	if err := placementPromises(m, g.Successor, g.Frames); err != nil {
		return m, err
	}
	return m, placementReadiness(m, g.Frames)
}

// placementPair decodes both copies: creators exactly A and B, byte-equal
// payloads.
func placementPair(a, b []byte) (PlacementTransition, error) {
	ra, err := DecodeNormal(a)
	if err != nil {
		return PlacementTransition{}, err
	}
	rb, err := DecodeNormal(b)
	if err != nil {
		return PlacementTransition{}, err
	}
	m, ok := ra.Payload.(PlacementTransition)
	if _, okB := rb.Payload.(PlacementTransition); !ok || !okB {
		return PlacementTransition{}, failure("placement graph: frame of another kind")
	}
	if ra.Creator == rb.Creator || !bytes.Equal(a[24+normalHeaderBytes:len(a)-4], b[24+normalHeaderBytes:len(b)-4]) {
		return PlacementTransition{}, failure("placement graph: copies at A and B differ")
	}
	return m, nil
}

// placementAuthorities binds both authorities to the manifest hashes and
// checks what a placement transition never changes: cluster, registry,
// recovery generation, closure, the pair, and the member volumes' identities
// and generations. Every member's epoch grows and the boundary holds exactly
// one cut per member.
func placementAuthorities(m PlacementTransition, pred, succ NormalAuthority) error {
	ph, err := NormalAuthorityHash(pred)
	if err != nil {
		return err
	}
	sh, err := NormalAuthorityHash(succ)
	if err != nil {
		return err
	}
	if ph != m.Predecessor || sh != m.Successor {
		return failure("placement graph: authority missing or different")
	}
	valid := pred.Cluster == succ.Cluster && pred.Registry == succ.Registry && pred.RecoveryGeneration == succ.RecoveryGeneration && pred.Closure == succ.Closure
	valid = valid && succ.RegistryRevision >= pred.RegistryRevision
	valid = valid && pred.Sequencer == m.Sequencer && succ.Sequencer == m.Sequencer && pred.OwnerPartner == m.Partner && succ.OwnerPartner == m.Partner
	valid = valid && len(pred.Volumes) == len(succ.Volumes) && len(m.Boundary) == len(pred.Volumes)
	for i := range pred.Volumes {
		p, s := pred.Volumes[i], succ.Volumes[i]
		valid = valid && p.Volume == s.Volume && p.Generation == s.Generation && s.Epoch > p.Epoch && boundaryHas(m.Boundary, p.Volume)
	}
	if !valid {
		return failure("placement graph: closure, pair, volume or epoch binding")
	}
	return nil
}

// placementMembership checks the profile's S/R change: MOVE replaces X by D
// in R(V) only, with D already in S and S unchanged; ADMIT extends S by D
// alone with every R unchanged; REINSTALL changes neither.
func placementMembership(m PlacementTransition, pred, succ NormalAuthority) error {
	valid := true
	switch m.Profile {
	case PlacementMove:
		valid = slices.Equal(pred.Admitted, succ.Admitted) && contains(pred.Admitted, m.Target.Node)
		for i, p := range pred.Volumes {
			want := p.Replicas
			if p.Volume == m.Move.Volume {
				valid = valid && contains(p.Replicas, m.Move.Leaving) && !contains(p.Replicas, m.Target.Node)
				want = replaceSorted(p.Replicas, m.Move.Leaving, m.Target.Node)
			}
			valid = valid && slices.Equal(succ.Volumes[i].Replicas, want)
		}
	case PlacementAdmit:
		valid = !contains(pred.Admitted, m.Target.Node) && slices.Equal(succ.Admitted, replaceSorted(pred.Admitted, UUID{}, m.Target.Node))
		valid = valid && sameReplicas(pred, succ)
	case PlacementReinstall:
		valid = slices.Equal(pred.Admitted, succ.Admitted) && sameReplicas(pred, succ)
	}
	if !valid {
		return failure("placement graph: S or R change outside the profile")
	}
	return nil
}

func sameReplicas(pred, succ NormalAuthority) bool {
	for i := range pred.Volumes {
		if !slices.Equal(pred.Volumes[i].Replicas, succ.Volumes[i].Replicas) {
			return false
		}
	}
	return true
}

// replaceSorted returns the canonical (byte-sorted) set with out removed and
// in added. A zero out removes nothing.
func replaceSorted(set []UUID, out, in UUID) []UUID {
	r := make([]UUID, 0, len(set)+1)
	for _, u := range set {
		if u != out {
			r = append(r, u)
		}
	}
	r = append(r, in)
	slices.SortFunc(r, func(a, b UUID) int { return bytes.Compare(a[:], b[:]) })
	return r
}

// placementPromises resolves every promise ref to actual bytes of a
// TransitionPromise for this attempt, over the predecessor, at the epoch of
// every successor volume (RC01 G-P3).
func placementPromises(m PlacementTransition, succ NormalAuthority, frames map[NormalRef][]byte) error {
	for _, ref := range m.Promises {
		r, err := resolvePlacementRef(ref, frames)
		if err != nil {
			return err
		}
		p, ok := r.Payload.(TransitionPromise)
		valid := ok && p.Transition == m.Transition && p.PredecessorAuthority == m.Predecessor
		for _, v := range succ.Volumes {
			valid = valid && v.Epoch == p.Epoch
		}
		if !valid {
			return failure("placement graph: promise attempt, predecessor or epoch binding")
		}
	}
	return nil
}

// placementReadiness resolves a move's kind-29 ref: D's record for this
// attempt and V over the predecessor whose Through is exactly V's boundary cut.
func placementReadiness(m PlacementTransition, frames map[NormalRef][]byte) error {
	if m.Readiness == nil {
		return nil
	}
	r, err := resolvePlacementRef(*m.Readiness, frames)
	if err != nil {
		return err
	}
	p, ok := r.Payload.(PlacementReadiness)
	valid := ok && p.Transition == m.Transition && p.Volume == m.Move.Volume && p.Predecessor == m.Predecessor
	for _, c := range m.Boundary {
		if c.Volume == p.Volume {
			valid = valid && c == p.Through
		}
	}
	if !valid {
		return failure("placement graph: readiness attempt, volume or boundary binding")
	}
	return nil
}

func resolvePlacementRef(ref NormalRef, frames map[NormalRef][]byte) (NormalRecord, error) {
	b, ok := frames[ref]
	if !ok {
		return NormalRecord{}, failure("placement graph: named bytes missing")
	}
	got, err := NormalReference(b)
	if err != nil {
		return NormalRecord{}, err
	}
	if got != ref {
		return NormalRecord{}, failure("placement graph: named bytes differ")
	}
	return DecodeNormal(b)
}

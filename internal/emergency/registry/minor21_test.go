package registry

import (
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// The 2.1 fixtures mirror the EM04 plan21 vector: a normal3 cut, one
// all-origin source and a normal3 fence predecessor.

func rid(b byte) record.UUID { return record.UUID(id(b)) }

func stream3() record.OriginStream {
	return record.OriginStream{Cluster: rid(1), Volume: rid(0x11), Generation: rid(0x22),
		Configuration: rid(0x33), Epoch: 7, Origin: rid(0x66), Journal: rid(0x67)}
}

func normalRef3() record.NormalRef {
	return record.NormalRef{Stream: stream3(), Sequence: 4,
		Creator: record.Launch{Node: rid(0x66), Incarnation: rid(0x68)},
		Kind:    record.NormalChoiceKind, SHA256: record.Hash(hash(0xab))}
}

func cut3() em.Cut {
	cert := stream3()
	cert.Origin, cert.Journal = rid(0x44), rid(0x45)
	return em.Cut{Tag: em.CutNormal3, Selected: record.SelectedRef{
		Slot: record.OrderedSlot{Authority: record.Hash(hash(0xa1)),
			Sequencer: record.Launch{Node: rid(0x44), Incarnation: rid(0x46)}, Serial: 3},
		Certificate: record.NormalRef{Stream: cert, Sequence: 9,
			Creator: record.Launch{Node: rid(0x44), Incarnation: rid(0x46)},
			Kind:    record.NormalSelectionKind, SHA256: record.Hash(hash(0xac))},
	}}
}

// plan21 converts a 2.0 fixture plan into the 2.1 form, observed by the
// given read.
func (w *world) plan21(s planSpec, observed em.PolicyObservation) []byte {
	w.t.Helper()
	p, _ := w.plan(s)
	last := normalRef3()
	pred := em.PredecessorAuthority{Volume: id(0x11), Authority: em.AuthorityRef{Tag: em.AuthorityNormal3,
		VolumeID: id(0x11), Normal3: em.NormalObjectRef{Kind: em.NormalObjectAuthority, Length: 404, SHA256: hash(0xa9)}}}
	p.Predecessors, p.Selected = nil, nil
	p.Predecessors3 = []em.History3{{Volume: id(0x11), Selected: cut3(),
		Sources: []record.SourceCut{{Stream: stream3(), Anchor: 1, Through: 4, Last: &last}},
		Suffix:  []em.RecordRef{{Encoding: em.EncodingNormal3, Protection: em.ProtectionNormal, Normal: normalRef3()}}}}
	p.Origins = []em.UUID{id(0x44), id(0x55), id(0x66), id(0x77)}
	p.FencePredecessors = []em.PredecessorAuthority{pred}
	p.Successors[0].Emergency.Predecessors = []em.PredecessorAuthority{pred}
	p.SelectedCuts = []em.Cut{cut3()}
	p.Observed = observed
	p.RequiredFeatures = em.PlanFeatures21
	b, err := em.EncodePlanObject(p, em.Minor21)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func TestMinor21PlanBindsObservedPolicy(t *testing.T) {
	w := newMemWorld(t)
	cfg := w.config()
	cfg.Minor = em.Minor21
	r, err := Enroll(t.Context(), cfg, genesis(), guard(1))
	if err != nil {
		t.Fatal(err)
	}
	c, ref := current(t, r)
	observed, err := w.policy.ObservePolicy(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pb := w.plan21(planSpec{expected: ref, transition: 0x03, generation: 0x23, action: em.ActionActivate}, observed)
	pref := mustRef(t, pb)
	ab := w.approval(pref, 0x03, em.ActionActivate)
	aref := mustRef(t, ab)
	next := c
	next.Revision, next.Previous = 2, &ref
	next.Transition, next.Generation, next.Phase = id(0x03), id(0x23), em.PhaseIntent
	next.Plan, next.Approval, next.NamespaceSerial = &pref, &aref, 1
	p := Proposal{Expected: ref, Next: next, Guard: guard(1), Objects: [][]byte{pb, ab}}
	if err := r.Preview(t.Context(), pb, nil, false, false); err != nil {
		t.Fatal(err)
	}
	// Another writer moved the policy since the plan observed it (e.g. the
	// loss machine's L2 put a loss_hold elsewhere): the INTENT CAS refuses.
	w.policy.set(func(o *em.PolicyObservation) { o.ModificationRevision++ })
	_, err = r.CAS(t.Context(), p)
	wantErr(t, err, ErrLossHold)
	w.policy.set(func(o *em.PolicyObservation) { o.ModificationRevision-- })
	ref = w.cas(r, p)
	// The mirror read for EXCLUDING must be linearizable and emergency.
	c, _ = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) { o.Source, o.Mode = em.ObservationLocal, em.PolicyModeEmergency })
	_, err = r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding))
	wantErr(t, err, ErrLossHold)
	// An emergency-mode policy at the plan's own observed revision is not
	// this generation's mirror (e.g. a superseded attempt's): still refused.
	w.policy.set(func(o *em.PolicyObservation) { o.Source = em.ObservationLinearizable })
	_, err = r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding))
	wantErr(t, err, ErrLossHold)
	w.policy.set(func(o *em.PolicyObservation) { o.ModificationRevision++ })
	w.cas(r, advance(c, ref, em.PhaseExcluding))
	// The 2.1 registry reopens from its minor-1 objects.
	if _, err := Open(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

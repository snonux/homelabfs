package registry

import (
	"context"
	"errors"
	"sync"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/loss"
)

func TestOpenNeverCreatesOnBoot(t *testing.T) {
	host, audit := NewMemStore(), NewMemStore()
	w := newWorld(t, host, audit)
	_, err := w.open()
	wantErr(t, err, ErrNotEnrolled)
	if host.Len() != 0 || audit.Len() != 0 {
		t.Fatalf("boot wrote %d host and %d audit entries", host.Len(), audit.Len())
	}
}

func TestEnrollThenReopen(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	if c.Phase != em.PhaseEnrolled || c.Revision != 1 {
		t.Fatalf("genesis %+v", c)
	}
	_, err := Enroll(t.Context(), w.config(), genesis(), guard(1))
	wantErr(t, err, ErrEnrolled)
	r2, err := w.open()
	if err != nil {
		t.Fatal(err)
	}
	if _, ref2 := current(t, r2); ref2 != ref {
		t.Fatalf("reopened %v, want %v", ref2, ref)
	}
}

func TestEnrollRefusesNonGenesis(t *testing.T) {
	w := newMemWorld(t)
	g := genesis()
	g.Cluster = id(9)
	_, err := Enroll(t.Context(), w.config(), g, guard(1))
	wantErr(t, err, ErrIdentity)
}

func TestFullLifecycleAndExactPredecessor(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := w.activate(r)
	if c.Phase != em.PhaseEmergencyActive || c.NamespaceSerial != 1 || c.DenyV1 != 0 {
		t.Fatalf("active control %+v", c)
	}
	// A proposal against a stale predecessor loses.
	g, gref := genesisOf(t)
	stale := w.intent(g, gref, 0x04, 0x24).proposal
	stale.Next.Revision = c.Revision + 1
	_, err := r.CAS(t.Context(), stale)
	wantErr(t, err, ErrConflict)
	// Exit: EMERGENCY_ACTIVE -> EXIT_INTENT under an exit plan, then commit.
	ex := w.newTransition(c, ref, planSpec{transition: 0x05, generation: 0x23, action: em.ActionExit}, em.PhaseExitIntent)
	w.cas(r, ex.proposal)
	for _, ph := range []em.Phase{em.PhasePairDurable, em.PhaseNormalRequired} {
		c, ref := current(t, r)
		w.cas(r, advance(c, ref, ph))
	}
	c, ref = current(t, r)
	p := advance(c, ref, em.PhaseExitCommitted)
	exit, err := em.EncodeObject(em.KindExitCommitted, []byte("opaque exit fixture"))
	if err != nil {
		t.Fatal(err)
	}
	exitRef := mustRef(t, exit)
	p.Next.Exit = &exitRef
	_, err = r.CAS(t.Context(), p)
	wantErr(t, err, ErrMissingObject)
	p.Objects = [][]byte{exit}
	w.cas(r, p)
	// A later activation from EXIT_COMMITTED keeps serial 1 without loss.
	c, ref = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeNormal })
	again := w.intent(c, ref, 0x06, 0x26)
	again.proposal.Next.Exit = nil
	w.cas(r, again.proposal)
	if c, _ = current(t, r); c.NamespaceSerial != 1 || c.DenyV1 != 0 {
		t.Fatalf("second activation serial %d deny %d", c.NamespaceSerial, c.DenyV1)
	}
}

func genesisOf(t *testing.T) (em.Control, em.ObjectRef) {
	t.Helper()
	g := genesis()
	b, err := em.EncodeControlObject(g, em.Minor20)
	if err != nil {
		t.Fatal(err)
	}
	return g, mustRef(t, b)
}

func TestPhaseRules(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	// ENROLLED cannot advance in the same transition or skip to ACTIVE.
	_, err := r.CAS(t.Context(), advance(c, ref, em.PhaseIntent))
	wantErr(t, err, ErrTransition)
	st := w.intent(c, ref, 0x03, 0x23)
	st.proposal.Next.Phase = em.PhaseEmergencyActive
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrTransition)
	// The generation must be fresh and the designated node bound by the plan.
	st = w.intent(c, ref, 0x03, 0x22)
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrTransition)
	st = w.intent(c, ref, 0x03, 0x23)
	st.proposal.Next.Designated = id(0x55)
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrPlanBinding)
	// The initial upgrade allocates serial 1 exactly.
	st = w.intent(c, ref, 0x03, 0x23)
	st.proposal.Next.NamespaceSerial = 0
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrNamespace)
	ref = w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	c, _ = current(t, r)
	// Skipping a phase and changing the generation mid-transition are refused.
	_, err = r.CAS(t.Context(), advance(c, ref, em.PhaseSelecting))
	wantErr(t, err, ErrTransition)
	p := advance(c, ref, em.PhaseExcluding)
	p.Next.Generation = id(0x29)
	_, err = r.CAS(t.Context(), p)
	wantErr(t, err, ErrTransition)
}

func TestGatedKeepsObligationsAndSupersedes(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	ref = w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	c, _ = current(t, r)
	ref = w.cas(r, advance(c, ref, em.PhaseGated))
	c, _ = current(t, r)
	// GATED cannot advance, and cannot reset the namespace serial.
	_, err := r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding))
	wantErr(t, err, ErrTransition)
	st := w.newTransition(c, ref, planSpec{transition: 0x07, generation: 0x27, action: em.ActionSupersede}, em.PhaseIntent)
	st.proposal.Next.NamespaceSerial = 0
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrNamespace)
	st = w.newTransition(c, ref, planSpec{transition: 0x07, generation: 0x27, action: em.ActionSupersede}, em.PhaseIntent)
	w.cas(r, st.proposal)
}

func TestLossAllocatesNextSerialAndDeniesV1(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	st := w.newTransition(c, ref, planSpec{transition: 0x03, generation: 0x23, action: em.ActionActivateWithLoss}, em.PhaseIntent)
	st.proposal.Next.NamespaceSerial, st.proposal.Next.DenyV1 = 1, 1
	// Without its LossIdentity the loss intent is refused.
	_, err := r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrNamespace)
	li := w.lossIdentity(st, ref, 1)
	st.proposal.Objects = append(st.proposal.Objects, li)
	st.proposal.Next.Evidence = []em.ObjectRef{mustRef(t, li)}
	ref = w.cas(r, st.proposal)
	c, _ = current(t, r)
	if c.NamespaceSerial != 1 || c.DenyV1 != 1 {
		t.Fatalf("loss intent serial %d deny %d", c.NamespaceSerial, c.DenyV1)
	}
	// Gate, supersede without loss: deny_v1 stays 1 and the serial stays.
	ref = w.cas(r, advance(c, ref, em.PhaseGated))
	c, _ = current(t, r)
	sup := w.newTransition(c, ref, planSpec{transition: 0x07, generation: 0x27, action: em.ActionSupersede}, em.PhaseIntent)
	sup.proposal.Next.DenyV1 = 0
	_, err = r.CAS(t.Context(), sup.proposal)
	wantErr(t, err, ErrNamespace)
}

func (w *world) lossIdentity(st step, prev em.ObjectRef, serial uint64) []byte {
	w.t.Helper()
	var bars []em.Namespace
	for s := uint64(1); s < serial; s++ {
		bars = append(bars, em.Namespace{Registry: id(0x0a), Serial: s})
	}
	l := em.LossIdentity{Registry: id(0x0a), Cluster: id(1), Transition: st.plan.Transition, Previous: prev,
		Plan: st.planRef, Approval: st.apprRef, Namespace: em.Namespace{Registry: id(0x0a), Serial: serial},
		RejectV1: 1, ExcludedNamespaces: bars, Excluded: []em.Position{pos(0x22, 2)}, UnknownOutcomes: 1}
	b, err := em.EncodeLossIdentityObject(l, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func TestApprovalBinding(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	st := w.intent(c, ref, 0x03, 0x23)
	// An approval of another action, or a missing verifier, is refused.
	bad := w.approval(st.planRef, 0x03, em.ActionExit)
	badRef := mustRef(t, bad)
	p := st.proposal
	p.Objects = [][]byte{p.Objects[0], bad}
	p.Next.Approval = &badRef
	_, err := r.CAS(t.Context(), p)
	wantErr(t, err, ErrApproval)
	cfg := w.config()
	cfg.Approvals = nil
	r2, err := Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r2.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrApproval)
}

func TestCompetingPlansOneWinner(t *testing.T) {
	for round := 0; round < 20; round++ {
		w := newMemWorld(t)
		r := w.enroll()
		c, ref := current(t, r)
		props := []Proposal{w.intent(c, ref, 0x03, 0x23).proposal, w.intent(c, ref, 0x04, 0x24).proposal}
		errs := make([]error, len(props))
		var wg sync.WaitGroup
		for i := range props {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = r.CAS(context.Background(), props[i])
			}(i)
		}
		wg.Wait()
		wins := 0
		for _, err := range errs {
			if err == nil {
				wins++
			} else if !errors.Is(err, ErrConflict) {
				t.Fatalf("loser error %v", err)
			}
		}
		if wins != 1 {
			t.Fatalf("round %d: %d winners (%v)", round, wins, errs)
		}
	}
}

func TestIdenticalRetryIsIdempotent(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	p := w.intent(c, ref, 0x03, 0x23).proposal
	first := w.cas(r, p)
	second, err := r.CAS(t.Context(), p)
	if err != nil || second != first {
		t.Fatalf("retry %v %v, want %v", second, err, first)
	}
}

func TestLossHoldRefusesPreviewAndApply(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	st := w.intent(c, ref, 0x03, 0x23)
	w.policy.set(func(o *em.PolicyObservation) {
		o.LossHolds = []em.LossHold{{Closure: id(0x99), Transition: id(0x97)}}
	})
	planBytes := st.proposal.Objects[0]
	wantErr(t, r.Preview(t.Context(), planBytes, nil, false, false), ErrLossHold)
	_, err := r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrLossHold)
	// A hold on another closure does not refuse. (The unknown-closure rule
	// for unavailable volumes is EM04's PreviewObservation, tested there.)
	w.policy.set(func(o *em.PolicyObservation) {
		o.LossHolds = []em.LossHold{{Closure: id(0x98), Transition: id(0x97)}}
	})
	if err := r.Preview(t.Context(), planBytes, nil, false, false); err != nil {
		t.Fatal(err)
	}
	// Unreadable coordination refuses both.
	w.policy.err = errors.New("no quorum")
	wantErr(t, r.Preview(t.Context(), planBytes, nil, false, false), ErrCoordination)
	_, err = r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrCoordination)
	w.policy.err = nil
	w.cas(r, st.proposal)
}

func TestModeRules(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	st := w.intent(c, ref, 0x03, 0x23)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency })
	_, err := r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrLossHold)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeNormal })
	ref = w.cas(r, st.proposal)
	// INTENT -> EXCLUDING waits for the emergency coordination policy.
	c, _ = current(t, r)
	_, err = r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding))
	wantErr(t, err, ErrLossHold)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency })
	w.cas(r, advance(c, ref, em.PhaseExcluding))
}

func TestGrantsAndRevocationsAppendOnly(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := w.activate(r)
	adm := w.newTransition(c, ref, planSpec{transition: 0x08, generation: 0x23, action: em.ActionAdmit}, em.PhaseEmergencyActive)
	g1 := w.grant(adm, ref, 0x60, launch(0x66, 0x68, 0x69))
	adm.proposal.Objects = append(adm.proposal.Objects, g1)
	g1ref := mustRef(t, g1)
	adm.proposal.Next.Grants = []em.ObjectRef{g1ref}
	ref = w.cas(r, adm.proposal)
	c, _ = current(t, r)
	// A second recovery-only peer while the first is unrevoked is refused.
	adm2 := w.newTransition(c, ref, planSpec{transition: 0x09, generation: 0x23, action: em.ActionAdmit}, em.PhaseEmergencyActive)
	g2 := w.grant(adm2, ref, 0x61, launch(0x55, 0x58, 0x59))
	adm2.proposal.Objects = append(adm2.proposal.Objects, g2)
	adm2.proposal.Next.Grants = sortedRefs(g1ref, mustRef(t, g2))
	_, err := r.CAS(t.Context(), adm2.proposal)
	wantErr(t, err, ErrGrant)
	// Dropping a grant is refused.
	drop := w.newTransition(c, ref, planSpec{transition: 0x0a, generation: 0x23, action: em.ActionExit}, em.PhaseExitIntent)
	drop.proposal.Next.Grants = nil
	_, err = r.CAS(t.Context(), drop.proposal)
	wantErr(t, err, ErrGrant)
	// Revoke the peer; the tombstone then survives into exit.
	rev := w.newTransition(c, ref, planSpec{transition: 0x0b, generation: 0x23, action: em.ActionRevoke}, em.PhaseEmergencyActive)
	rv := w.revocation(rev, ref, g1ref, launch(0x66, 0x68, 0x69))
	rev.proposal.Objects = append(rev.proposal.Objects, rv)
	rev.proposal.Next.Revocations = []em.ObjectRef{mustRef(t, rv)}
	ref = w.cas(r, rev.proposal)
	c, _ = current(t, r)
	ex := w.newTransition(c, ref, planSpec{transition: 0x0c, generation: 0x23, action: em.ActionExit}, em.PhaseExitIntent)
	ex.proposal.Next.Revocations = nil
	_, err = r.CAS(t.Context(), ex.proposal)
	wantErr(t, err, ErrGrant)
}

func sortedRefs(a, b em.ObjectRef) []em.ObjectRef {
	if string(a.SHA256[:]) > string(b.SHA256[:]) {
		a, b = b, a
	}
	return []em.ObjectRef{a, b}
}

func (w *world) grant(st step, prev em.ObjectRef, grant byte, l em.NodeLaunch) []byte {
	w.t.Helper()
	return w.grantRev(st, prev, grant, l, 1)
}

func (w *world) grantRev(st step, prev em.ObjectRef, grant byte, l em.NodeLaunch, session uint64) []byte {
	w.t.Helper()
	g := em.Grant{Registry: id(0x0a), Cluster: id(1), Generation: st.plan.Generation, Grant: id(grant),
		Predecessor: prev, Plan: st.planRef, Approval: st.apprRef, Role: em.GrantRecoveryOnly, Launch: l,
		Scope: scope(), Source: id(0x44), Capabilities: em.CapRecoveryReceive | em.CapRecoveryReport,
		SessionRevision: session, Staging: id(grant + 1), Budget: budget()}
	b, err := em.EncodeGrantObject(g, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func (w *world) revocation(st step, prev, grant em.ObjectRef, l em.NodeLaunch) []byte {
	w.t.Helper()
	return w.revocationRev(st, prev, grant, l, 2)
}

func (w *world) revocationRev(st step, prev, grant em.ObjectRef, l em.NodeLaunch, session uint64) []byte {
	w.t.Helper()
	v := em.Revocation{Registry: id(0x0a), Cluster: id(1), Generation: st.plan.Generation, Grant: grant,
		Predecessor: prev, Plan: st.planRef, Approval: st.apprRef, SessionRevision: session,
		Reason: em.RevokeAdministrator, ExcludedLaunch: l,
		Evidence: em.ObjectRef{Kind: em.KindLaunchEvidence, Length: 900, SHA256: hash(0xe8)}}
	b, err := em.EncodeRevocationObject(v, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	return b
}

func TestLossObserverImplementsLossEmergency(t *testing.T) {
	var _ loss.Emergency = LossObserver{}
	w := newMemWorld(t)
	r := w.enroll()
	obs := LossObserver{Registry: r}
	closure := record.UUID(id(0x99))
	s, err := obs.Observe(t.Context(), closure)
	if err != nil || s.Member || s.Revision != 1 {
		t.Fatalf("enrolled observation %+v %v", s, err)
	}
	c, ref := current(t, r)
	w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	s, err = obs.Observe(t.Context(), closure)
	if err != nil || !s.Member || s.Revision != 2 {
		t.Fatalf("intent observation %+v %v", s, err)
	}
	_, err = LossObserver{}.Observe(t.Context(), closure)
	if err == nil {
		t.Fatal("observer without a registry must be unreadable")
	}
}

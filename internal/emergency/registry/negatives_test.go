package registry

import (
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Single negative cases for rules that earlier tests left unguarded
// (review h05 round 1, NON-BLOCKING 3).

func TestGuardRevisionNeverLowers(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	p := w.intent(c, ref, 0x03, 0x23).proposal
	p.Guard = guard(2)
	ref = w.cas(r, p)
	c, _ = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency })
	_, err := r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding)) // guard(1) < 2
	wantErr(t, err, ErrTransition)
}

func TestRecoveryGrantNeverToDesignated(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := w.activate(r)
	adm := w.newTransition(c, ref, planSpec{transition: 0x08, generation: 0x23, action: em.ActionAdmit}, em.PhaseEmergencyActive)
	g := w.grant(adm, ref, 0x60, launch(0x44, 0x48, 0x49))
	adm.proposal.Objects = append(adm.proposal.Objects, g)
	adm.proposal.Next.Grants = []em.ObjectRef{mustRef(t, g)}
	_, err := r.CAS(t.Context(), adm.proposal)
	wantErr(t, err, ErrGrant)
}

func TestAdmitAndRevokeKeepGenerationAndDesignated(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action em.Action
		spec   planSpec
	}{
		{"admit/generation", em.ActionAdmit, planSpec{transition: 0x08, generation: 0x24}},
		{"admit/designated", em.ActionAdmit, planSpec{transition: 0x08, generation: 0x23, designated: 0x55}},
		{"revoke/generation", em.ActionRevoke, planSpec{transition: 0x08, generation: 0x24}},
		{"revoke/designated", em.ActionRevoke, planSpec{transition: 0x08, generation: 0x23, designated: 0x55}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newMemWorld(t)
			r := w.enroll()
			c, ref := w.activate(r)
			tc.spec.action = tc.action
			st := w.newTransition(c, ref, tc.spec, em.PhaseEmergencyActive)
			_, err := r.CAS(t.Context(), st.proposal)
			wantErr(t, err, ErrTransition)
		})
	}
}

func TestLossIdentityMustNamePredecessor(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	st := w.newTransition(c, ref, planSpec{transition: 0x03, generation: 0x23, action: em.ActionActivateWithLoss}, em.PhaseIntent)
	st.proposal.Next.NamespaceSerial, st.proposal.Next.DenyV1 = 1, 1
	other := em.ObjectRef{Kind: em.KindControl, Length: ref.Length, SHA256: hash(0xc9)}
	li := w.lossIdentity(st, other, 1)
	st.proposal.Objects = append(st.proposal.Objects, li)
	st.proposal.Next.Evidence = []em.ObjectRef{mustRef(t, li)}
	_, err := r.CAS(t.Context(), st.proposal)
	wantErr(t, err, ErrNamespace)
}

func TestRevocationRaisesSessionRevision(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := w.activate(r)
	adm := w.newTransition(c, ref, planSpec{transition: 0x08, generation: 0x23, action: em.ActionAdmit}, em.PhaseEmergencyActive)
	peer := launch(0x66, 0x68, 0x69)
	g := w.grantRev(adm, ref, 0x60, peer, 2)
	gref := mustRef(t, g)
	adm.proposal.Objects = append(adm.proposal.Objects, g)
	adm.proposal.Next.Grants = []em.ObjectRef{gref}
	ref = w.cas(r, adm.proposal)
	c, _ = current(t, r)
	rev := w.newTransition(c, ref, planSpec{transition: 0x0b, generation: 0x23, action: em.ActionRevoke}, em.PhaseEmergencyActive)
	v := w.revocationRev(rev, ref, gref, peer, 2) // not above the grant's 2
	rev.proposal.Objects = append(rev.proposal.Objects, v)
	rev.proposal.Next.Revocations = []em.ObjectRef{mustRef(t, v)}
	_, err := r.CAS(t.Context(), rev.proposal)
	wantErr(t, err, ErrGrant)
}

func TestAdmitRevokeExitNeedEmergencyMirror(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action em.Action
		phase  em.Phase
	}{
		{"admit", em.ActionAdmit, em.PhaseEmergencyActive},
		{"revoke", em.ActionRevoke, em.PhaseEmergencyActive},
		{"exit", em.ActionExit, em.PhaseExitIntent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newMemWorld(t)
			r := w.enroll()
			c, ref := w.activate(r)
			w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeNormal })
			st := w.newTransition(c, ref, planSpec{transition: 0x08, generation: 0x23, action: tc.action}, tc.phase)
			_, err := r.CAS(t.Context(), st.proposal)
			wantErr(t, err, ErrLossHold)
		})
	}
}

func TestMirrorRefusesScopeLossHold(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	ref = w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	c, _ = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) {
		o.Mode = em.PolicyModeEmergency
		o.LossHolds = []em.LossHold{{Closure: id(0x99), Transition: id(0x97)}}
	})
	_, err := r.CAS(t.Context(), advance(c, ref, em.PhaseExcluding))
	wantErr(t, err, ErrLossHold)
}

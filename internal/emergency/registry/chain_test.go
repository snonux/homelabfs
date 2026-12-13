package registry

import (
	"crypto/ed25519"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// Forged frontier chains signed with the enrolled key: a same-key fork is
// still lost continuity (Emergency-format l.672-675, review h05 round 1,
// NON-BLOCKING 2). Each case breaks exactly one checkChain condition.

// forge signs f with the enrolled key and stores it in the audit store.
func (w *world) forge(audit *MemStore, f em.RegistryFrontier) em.ObjectRef {
	w.t.Helper()
	input, err := em.FrontierSigningInput(f, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	copy(f.Signature[:], ed25519.Sign(w.key, input))
	b, err := em.EncodeRegistryFrontierObject(f, em.Minor20)
	if err != nil {
		w.t.Fatal(err)
	}
	ref := mustRef(w.t, b)
	if err := audit.CreateObject(w.t.Context(), ref, b); err != nil {
		w.t.Fatal(err)
	}
	return ref
}

func TestForgedSameKeyChainBlocks(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(prev *em.RegistryFrontier, rev1 em.ObjectRef)
	}{
		{"ordinal-skip", func(p *em.RegistryFrontier, _ em.ObjectRef) { p.Ordinal, p.Previous = 1, nil }},
		{"control-fork", func(p *em.RegistryFrontier, rev1 em.ObjectRef) { p.Control = rev1 }},
		{"guard-lowered", func(p *em.RegistryFrontier, _ em.ObjectRef) { p.GuardRevision = 9 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, audit := NewMemStore(), NewMemStore()
			w := newWorld(t, host, audit)
			r := w.enroll()
			_, rev1 := current(t, r)
			c, ref := current(t, r)
			w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
			prev := r.cur.frontier // genuine frontier of revision 2
			c, ref = current(t, r)
			w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency })
			w.cas(r, advance(c, ref, em.PhaseExcluding))
			top := r.cur.frontier // genuine frontier of revision 3
			if _, err := w.open(); err != nil {
				t.Fatalf("genuine chain: %v", err)
			}
			tc.mutate(&prev, rev1)
			pref := w.forge(audit, prev)
			top.Previous = &pref
			tref := w.forge(audit, top)
			ptr, err := em.EncodePointer(tref)
			if err != nil {
				t.Fatal(err)
			}
			audit.SetPointer(FrontierName, ptr)
			_, err = w.open()
			wantErr(t, err, ErrContinuity)
		})
	}
}

// TestFrontierCodecRefusesMissingPreviousAboveOrdinalOne pins that a chain
// cannot end early: ordinal > 1 without previous does not decode.
func TestFrontierCodecRefusesMissingPreviousAboveOrdinalOne(t *testing.T) {
	w := newMemWorld(t)
	r := w.enroll()
	c, ref := current(t, r)
	w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	f := r.cur.frontier
	f.Previous = nil
	if _, err := em.EncodeRegistryFrontier(f, em.Minor20); err == nil {
		t.Fatal("frontier of ordinal 2 without previous encoded")
	}
}

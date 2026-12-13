package registry

import (
	"crypto/ed25519"
	"crypto/sha256"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

// snapshot copies a store's pointer as a restore would bring it back.
func pointer(t *testing.T, s *MemStore, name string) []byte {
	t.Helper()
	b, err := s.ReadPointer(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRestoredOlderCurrentCannotLowerFrontier(t *testing.T) {
	host, audit := NewMemStore(), NewMemStore()
	w := newWorld(t, host, audit)
	r := w.enroll()
	old := pointer(t, host, CurrentName)
	c, ref := current(t, r)
	w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	c, ref = current(t, r)
	w.policy.set(func(o *em.PolicyObservation) { o.Mode = em.PolicyModeEmergency })
	w.cas(r, advance(c, ref, em.PhaseExcluding))
	// Restore the host CURRENT of revision 1 behind the revision-3 frontier.
	host.SetPointer(CurrentName, old)
	_, err := w.open()
	wantErr(t, err, ErrContinuity)
	// The live registry also refuses once it notices on reconcile, for good.
	wantErr(t, r.Reconcile(t.Context()), ErrContinuity)
	_, _, err = r.Current()
	wantErr(t, err, ErrContinuity)
	host.SetPointer(CurrentName, pointer(t, audit, FrontierName)) // wrong kind: still blocked
	wantErr(t, r.Reconcile(t.Context()), ErrContinuity)
}

func TestRestoredOlderAuditBlocks(t *testing.T) {
	host, audit := NewMemStore(), NewMemStore()
	w := newWorld(t, host, audit)
	r := w.enroll()
	old := pointer(t, audit, FrontierName)
	c, ref := current(t, r)
	w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
	audit.SetPointer(FrontierName, old)
	_, err := w.open()
	wantErr(t, err, ErrContinuity)
}

func TestMissingWitnessBlocks(t *testing.T) {
	for _, which := range []string{"audit", "host"} {
		t.Run(which, func(t *testing.T) {
			host, audit := NewMemStore(), NewMemStore()
			w := newWorld(t, host, audit)
			r := w.enroll()
			c, ref := current(t, r)
			w.cas(r, w.intent(c, ref, 0x03, 0x23).proposal)
			if which == "audit" {
				audit.DeletePointer(FrontierName)
			} else {
				host.DeletePointer(CurrentName)
			}
			_, err := w.open()
			wantErr(t, err, ErrContinuity)
		})
	}
}

func TestForkedFrontierSignatureBlocks(t *testing.T) {
	host, audit := NewMemStore(), NewMemStore()
	w := newWorld(t, host, audit)
	w.enroll()
	// A freshly generated key cannot reset or fork the frontier.
	seed := sha256.Sum256([]byte("another key"))
	cfg := w.config()
	cfg.PublicKey = ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	cfg.Signer = nil // a read-only open under the other key
	_, err := Open(t.Context(), cfg)
	wantErr(t, err, ErrContinuity)
	// A different registry UUID cannot bypass the frontier either.
	cfg = w.config()
	cfg.Registry = id(0x0d)
	_, err = Open(t.Context(), cfg)
	wantErr(t, err, ErrContinuity)
}

func TestPendingCASReconcilesForwardOnly(t *testing.T) {
	host, audit := NewMemStore(), NewMemStore()
	w := newWorld(t, host, audit)
	r := w.enroll()
	c, ref := current(t, r)
	p := w.intent(c, ref, 0x03, 0x23).proposal
	host.FailPointerAfter(CurrentName, 0) // the host CURRENT replace fails
	_, err := r.CAS(t.Context(), p)
	if err == nil {
		t.Fatal("CAS with a failed CURRENT replace acknowledged")
	}
	// The ambiguous result keeps the registry gated until reconciled.
	_, _, err = r.Current()
	wantErr(t, err, ErrPending)
	host.FailPointerAfter("", 0)
	r2, err := w.open()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = r2.Current()
	wantErr(t, err, ErrPending)
	if host.Len() == 0 {
		t.Fatal("no objects")
	}
	before := pointer(t, host, CurrentName)
	if _, err := w.open(); err != nil {
		t.Fatal(err)
	}
	if string(pointer(t, host, CurrentName)) != string(before) {
		t.Fatal("Open wrote CURRENT")
	}
	if err := r2.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, gref := current(t, r2)
	if got.Phase != em.PhaseIntent || got.Revision != 2 {
		t.Fatalf("reconciled to %+v", got)
	}
	// The identical retry of the ambiguous CAS acknowledges the same record.
	again, err := r2.CAS(t.Context(), p)
	if err != nil || again != gref {
		t.Fatalf("retry %v %v want %v", again, err, gref)
	}
}

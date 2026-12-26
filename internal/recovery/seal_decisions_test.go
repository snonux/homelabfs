package recovery_test

import (
	"context"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Return A's actual seal with one decision or resend instruction changed.
// The tests stop at the phase boundary, before any installation.
type decisionReply struct {
	w    *world
	edit func(*recovery.Reconciliation)
}

func (d decisionReply) Reconcile(_ context.Context, s recovery.Submission) (recovery.Sealed, error) {
	r := recovery.Reconcile(d.w.ledger(s.Old), s)
	if r.Hold != recovery.Running {
		d.w.t.Fatal(r.Reason)
	}
	d.edit(&r)
	raw, _, err := recovery.SealFrame(r.Seal, d.w.aStream, d.w.aNext, d.w.authority.Sequencer, record.Time{})
	return recovery.Sealed{Seal: raw, Durable: true, Resend: r.Resend}, err
}

func decisionBoundary(t *testing.T, last phase, decline bool, edit func(*recovery.Reconciliation)) (recovery.Status, int) {
	t.Helper()
	w := newWorld(t)
	if err := w.runTo(w.newClaim(0x31, decline), last); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	hints := recovery.Hints{Pointer: w.pointer()}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	cfg.Streams = []record.OriginStream{w.stream}
	cfg.Sequencer = decisionReply{w, edit}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for range 6 {
		st, err := m.Step(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if st.Phase == recovery.Installing || st.Hold != recovery.Running {
			return st, len(m.Resend())
		}
	}
	t.Fatal("no decision")
	return recovery.Status{}, 0
}

func TestSealDecisionBoundary(t *testing.T) {
	keep := func(*recovery.Reconciliation) {}
	reopen := func(r *recovery.Reconciliation) { r.Seal.Unresolved = r.Seal.Grants }
	for _, tc := range []struct {
		name    string
		last    phase
		decline bool
		edit    func(*recovery.Reconciliation)
		want    int
	}{
		{"staged", phaseStage, false, keep, 0},
		{"committed", phaseChoice, false, keep, 2},
		{"declined", phaseChoice, true, keep, 0},
		{"commit reopened", phaseChoice, false, reopen, -1},
		{"decline reopened", phaseChoice, true, reopen, -1},
		{"missing grant", phaseChoice, false, func(r *recovery.Reconciliation) { r.Seal.Grants = nil }, -1},
		{"missing unresolved", phaseStage, false, func(r *recovery.Reconciliation) { r.Seal.Unresolved = nil }, -1},
		{"short frontier", phaseChoice, false, func(r *recovery.Reconciliation) { r.Seal.IssuedThrough = 0 }, -1},
		{"extra fragment", phaseChoice, false, func(r *recovery.Reconciliation) { r.Resend = append(r.Resend, r.Resend[0]) }, -1},
		{"duplicate pair", phaseChoice, false, func(r *recovery.Reconciliation) { r.Resend = append(r.Resend, r.Resend...) }, -1},
		{"wrong order", phaseChoice, false, func(r *recovery.Reconciliation) { r.Resend[0], r.Resend[1] = r.Resend[1], r.Resend[0] }, -1},
		{"unknown second", phaseChoice, false, func(r *recovery.Reconciliation) { r.Resend[1].SHA256[0] ^= 1 }, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, n := decisionBoundary(t, tc.last, tc.decline, tc.edit)
			if tc.want < 0 {
				if st.Phase != recovery.Reconciling || st.Hold != recovery.Quarantined || n != 0 {
					t.Fatalf("bad seal gave %+v and %d frames", st, n)
				}
			} else if st.Phase != recovery.Installing || st.Hold != recovery.Running || n != tc.want {
				t.Fatalf("valid seal gave %+v and %d frames", st, n)
			}
		})
	}
}

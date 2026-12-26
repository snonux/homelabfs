package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func TestLedgerWaitsForRetainedEvidence(t *testing.T) {
	w := newWorld(t)
	c := w.newClaim(0x31, false)
	if err := w.runTo(c, phaseGrant); err != nil {
		t.Fatal(err)
	}
	ref := w.accept(c, 1, c.grantRef, 0)
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	l, s := w.ledger(w.previous()), w.submission()
	check := func(want string) {
		t.Helper()
		if got := recovery.Reconcile(l, s); got.Hold != recovery.Waiting || got.Reason != want || len(got.Seal.Reports) != 0 {
			t.Fatalf("want waiting %s, got %v %s", want, got.Hold, got.Reason)
		}
	}
	check(recovery.ReasonGrantNotDurable)
	delete(l.RetainedFrames, ref)
	check(recovery.ReasonUnknownBoundary)
}

// Every position still exists in the reported prefix. Only A's exact
// acceptance frame contradicts the choice, result or grant there.
func TestLedgerChecksRetainedTargets(t *testing.T) {
	for _, fault := range []string{"none", "choice", "result", "slot", "operation", "duplicate", "result length"} {
		t.Run(fault, func(t *testing.T) {
			w := newWorld(t)
			c := w.newClaim(0x31, false)
			if err := w.runTo(c, phaseResultAccept); err != nil {
				t.Fatal(err)
			}
			w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
			l, s := w.ledger(w.previous()), w.submission()
			if len(l.Retained) != 3 {
				t.Fatal("need three retained acceptances")
			}
			if fault != "none" {
				idx := 2
				if fault == "choice" {
					idx = 1
				}
				a := w.accepted[idx].payload
				op := c.op
				switch fault {
				case "choice", "result":
					a.Target.SHA256[0] ^= 1
					a.Dependencies = []record.NormalRef{a.Target}
				case "slot":
					a.Slot.Serial++
				case "operation":
					op = uid(0x39)
				case "result length":
					a.DurableThrough++
				}
				if fault == "duplicate" {
					l.Retained = append(l.Retained, l.Retained[idx])
				} else {
					w.accepted[idx].ref = w.aFrame(op, a)
					l = w.ledger(w.previous())
				}
			}
			got := recovery.Reconcile(l, s)
			if fault == "none" {
				if got.Hold != recovery.Running || len(got.Seal.Retained) != 3 {
					t.Fatalf("intact result rejected: %v %s", got.Hold, got.Reason)
				}
			} else if got.Hold != recovery.Quarantined || len(got.Seal.Reports)+len(got.Resend) != 0 {
				t.Fatalf("bad acceptance: %v %s", got.Hold, got.Reason)
			}
		})
	}
}

package recovery_test

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Only two actual frames. For the oldest launch, BuildReports allocates
// the third position to another report before building the fourth.
func floorReports(t *testing.T) (*world, recovery.Submission) {
	t.Helper()
	w := newWorld(t)
	if err := w.runTo(w.newClaim(0x31, false), phaseStage); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc1)})
	prior := w.submission().Reports[0].Payload
	prior.Attempt = uid(0xdb)
	if _, err := w.oAppend(prior.Attempt, prior); err != nil {
		t.Fatal(err)
	}
	w.launches = append(w.launches, record.Launch{Node: nodeO, Incarnation: uid(0xc2)})
	s := w.submission()
	if len(s.Reports) != 2 || s.Reports[0].Ref.Sequence != 3 || s.Reports[1].Ref.Sequence != 4 {
		t.Fatal("need consecutive reports")
	}
	return w, s
}

func TestLedgerRequiresInspectedDurablePrefix(t *testing.T) {
	w, s := floorReports(t)
	for _, r := range s.Reports {
		s.Reports = []recovery.Report{r}
		s.Old = r.Payload.Old
		for _, through := range []uint64{0, 2, 3, 4} {
			l := w.ledger(s.Old)
			other := w.stream
			other.Journal = uid(0x73)
			l.Assertions = append(l.Assertions, segment.DurableAssertion{Stream: other, Through: 50}, segment.DurableAssertion{Stream: w.stream, Through: through})
			got := recovery.Reconcile(l, s)
			if through <= 2 {
				if got.Hold != recovery.Running || len(got.Seal.Unresolved) != len(r.Payload.Fragments) {
					t.Errorf("valid prefix, report %d, hold %v %s", r.Ref.Sequence, got.Hold, got.Reason)
				}
			} else if got.Hold != recovery.Quarantined || len(got.Seal.Reports)+len(got.Resend) != 0 {
				t.Errorf("asserted %d, inspected 2, report %d, hold %v %s", through, r.Ref.Sequence, got.Hold, got.Reason)
			}
		}
	}
}

func TestLedgerRequiresExactPlannedPrefix(t *testing.T) {
	for _, fault := range []string{"absent", "different", "twice", "unexpected"} {
		t.Run(fault, func(t *testing.T) {
			w, s := floorReports(t)
			earlier, r := s.Reports[0], s.Reports[1]
			if len(r.Prior) != 1 {
				t.Fatal("missing earlier plan")
			}
			switch fault {
			case "absent":
				r.Prior = nil
			case "different":
				r.Prior[0][0] ^= 1
			case "twice":
				r.Prior = append(r.Prior, r.Prior[0])
			case "unexpected":
				earlier.Prior = r.Prior
				r = earlier
			}
			s.Old = r.Payload.Old
			s.Reports = []recovery.Report{r}
			got := recovery.Reconcile(w.ledger(s.Old), s)
			if got.Hold != recovery.Quarantined || len(got.Seal.Reports)+len(got.Resend) != 0 {
				t.Fatalf("bad plan accepted, hold %v %s", got.Hold, got.Reason)
			}
		})
	}
}

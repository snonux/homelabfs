package takeover

// Attacks of the review of T12, second part (task ad5; docs/reviews/REVIEW-ad5-t12.md, "The second part").

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// C served, and is started again before B does: the launch in the activation is over, so nobody can write until T14. The attempt must not
// end with "nobody needs to look: B and C serve".
func TestReviewT12bFinishedWithoutC(t *testing.T) {
	d := serving(t)
	s := d.atB()
	a := s.start(d.command())
	d.after = func(q ReportCall, _ *record.ReportPart) error {
		if q.Ask.What == record.ReportServe && q.Ask.To.Node == id(nodeC) && slices.Contains(d.order, "serves@4") {
			d.after = nil
			d.again(nodeC, 91) // right behind its answer
		}
		return nil
	}
	got := s.stops(a)
	if !strings.HasPrefix(got, "NEEDS_OPERATOR("+launchOver+id(nodeC).String()) {
		t.Fatalf("C is over, and the attempt ends as %s: %s", got, a.over.Needs())
	}
}

// etcd is set back to a copy from before I4 at each call behind it, and the controller of the attempt is started again at once: only its
// disk and what B keeps are left. A command at either node makes no second successor once anybody could serve the first.
func TestReviewT12bSetBackAndStartedAgain(t *testing.T) {
	for at := 1; ; at++ {
		d := serving(t)
		disk := newDisk(t, 3, vfs.Lose, vfs.Lose)
		s := d.sit(launch(nodeC, lifeC), disk)
		a := s.start(d.command())
		old, n, hit := d.etcd.SaveRevision(), 0, false
		s.client.before = func(call string) {
			if call == "activate" {
				old = d.etcd.SaveRevision()
			}
			if a.last(codeI4, nil) == nil {
				return
			}
			if n++; n == at {
				hit = true
				if err := d.etcd.RestoreRevision(old); err != nil {
					t.Fatal(err)
				}
			}
		}
		s.stops(a)
		if !hit {
			if at < 5 {
				t.Fatalf("only %d calls", at-1)
			}
			return
		}
		kept := len(d.order) > 0
		_ = s.asks.Close()
		d.again(nodeC, 92)
		later := d.sit(launch(nodeC, 92), disk)
		cmd := d.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		if _, err := later.Start(t.Context(), cmd); len(names(err)) == 0 {
			t.Fatalf("call %d: a second successor from C, %v", at, d.order)
		}
		if _, err := d.atB().Start(t.Context(), cmd); kept && len(names(err)) == 0 {
			t.Fatalf("call %d: a second successor from B, %v", at, d.order)
		}
	}
}

package takeover_test

// Attacks of the independent review of T10 (docs/reviews/REVIEW-ad5-t10.md), from the command to C4.

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	. "git.buetow.org/homelabfs/internal/recovery/takeover"
)

// The guest of A is started again between the proof and C4, with a daemon that has rights. C4 must not complete. C3 of
// this attempt is over, so nobody asks for that launch any more. The attempt says so by a name of its own, and a new command helps.
func TestReviewAStartsAgainBeforeC4(t *testing.T) {
	w := newWhole(t)
	s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	later := LaunchOf(NodeA, 40)
	started := false
	w.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
		if call == "guard" && err == nil && !started { // the last call before the proof is stored
			started = true
			w.rig.Boot(IDOf(NodeA), 40, true)
			w.runs = append(w.runs, exclusion.Run{Daemon: later, Guest: w.rig.Guest(IDOf(NodeA)).Target, Generations: []record.UUID{IDOf(70)}})
		}
		return raw, err
	}
	asked := 0
	for i := range 4 {
		if got := s.Waits(a); got != "WAITING(open-after-C3:"+IDOf(NodeA).String()+")" {
			t.Fatal(got)
		}
		if said := s.Detail(a); !strings.Contains(said, later.Incarnation.String()) || !strings.Contains(said, "new command") {
			t.Fatal(said)
		}
		if i == 0 {
			asked = len(w.rig.Asked) + len(w.rig.Sent)
		}
	}
	if !started || len(w.rig.Asked)+len(w.rig.Sent) != asked {
		t.Fatal("the attempt asked for the new launch")
	}
	w.stops(1, 0, 0)
	b, err := s.Begin(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Run(b); got != AtC4 {
		t.Fatal(got)
	}
	w.stops(2, 0, 0)
	if f := s.Fenced(t, b); len(f) != 4 || !f[later] || !f[LaunchOf(NodeA, LifeA)] {
		t.Fatal(f)
	}
}

// A view at a B that lives is closed by nobody, mounted or not, so a client at B is enough to stop every takeover.
func TestReviewShowsAViewAtBHoldsEveryTakeover(t *testing.T) {
	for _, mounted := range []bool{false, true} {
		w := newWhole(t)
		w.runs[1].Views = []exclusion.View{{ID: IDOf(50), Mounted: mounted}}
		w.rig.Guest(IDOf(NodeB)).Views = []record.UUID{IDOf(50)}
		s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
		a, err := s.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Waits(a); got != "WAITING("+NewCommand+IDOf(NodeB).String()+")" {
			t.Fatal(got)
		}
		w.stops(0, 0, 0)
	}
}

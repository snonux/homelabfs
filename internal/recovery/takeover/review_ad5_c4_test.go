package takeover_test

// Attacks of the review of the cures of T10 (docs/reviews/REVIEW-ad5-t10.md, "The cures"), at C4. A test with Shows in its
// name passes while its finding is there.

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	. "git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// laterA is an attempt that waits in C4 for a later launch of A, which began behind the proof and runs.
func laterA(t *testing.T) (*whole, Seat, *Attempt) {
	t.Helper()
	w := newWhole(t)
	s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
	a, err := s.Begin()
	if err != nil {
		t.Fatal(err)
	}
	started := false
	w.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
		if call == "guard" && err == nil && !started { // the last call before the proof is stored
			started = true
			w.rig.Boot(IDOf(NodeA), 40, true)
			w.runs = append(w.runs, exclusion.Run{Daemon: LaunchOf(NodeA, 40), Guest: w.rig.Guest(IDOf(NodeA)).Target, Generations: []record.UUID{IDOf(70)}})
		}
		return raw, err
	}
	if got := s.Waits(a); got != "WAITING(open-after-C3:"+IDOf(NodeA).String()+")" {
		t.Fatal(got)
	}
	return w, s, a
}

// The detail of the wait says that a person has to give a new command. "needs", which the status has for what a person does, said
// beside it that nobody has to do anything (K1). Now it names the command, for the waits of C3 that only that ends too, and
// for no other one.
func TestReviewCuresSomebodyIsToldToGiveTheNewCommand(t *testing.T) {
	_, s, a := laterA(t)
	if said := s.Detail(a); !strings.Contains(said, "new command") {
		t.Fatal(said)
	}
	for reason, command := range map[string]bool{"open-after-C3:": true, "new-command:": true, "close:": false} {
		at := Stand{Attempt: a.ID(), Step: "C4", Hold: transition.Waiting, Reason: reason + IDOf(NodeA).String()}
		if needs := at.Needs(); strings.HasPrefix(needs, "nothing while it runs") == command || strings.Contains(needs, "takeover-start again") != command || strings.Contains(needs, "--supersede") != command {
			t.Fatal(reason, needs)
		}
	}
}

// C4 named the later launch as open, and the guest runs. Then its join record is not among those that are read, without an
// error. C4 completed (K2). Now what the join records said once is in the log, also for the next attempt.
func TestReviewCuresC4KeepsTheLaunchThatItNamed(t *testing.T) {
	w, s, a := laterA(t)
	w.runs = w.runs[:3]
	if got := s.Waits(a); got != "WAITING(discovery)" {
		t.Fatal(got)
	}
	b, err := s.Begin(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Waits(b); got != "WAITING(discovery)" {
		t.Fatal(got)
	}
	if !w.rig.Guest(IDOf(NodeA)).Running {
		t.Fatal("A is down, so the test tests nothing")
	}
	w.stops(1, 0, 0)
}

// The wait holds over every round and never lets the attempt past C4 while the later guest runs, and a stop of that guest by a
// person does not end it either: only a new command asks for the recorded stop, and stops nobody again.
func TestReviewCuresOnlyANewCommandEndsTheWaitOfC4(t *testing.T) {
	w, s, a := laterA(t)
	for range 20 {
		if got := s.Waits(a); !strings.HasPrefix(got, "WAITING(open-after-C3:") {
			t.Fatal(got)
		}
	}
	w.rig.Fence(IDOf(NodeA), record.Authority{Volume: w.rig.Volume, Generation: IDOf(6), Configuration: IDOf(7), Epoch: 1, Owner: IDOf(NodeA), Partner: IDOf(NodeB),
		Members: []record.UUID{IDOf(NodeA), IDOf(NodeB), IDOf(NodeC)}, CoordinatorTerm: 1, OwnerIncarnation: IDOf(LifeA), PartnerIncarnation: IDOf(LifeB)})
	if got := s.Waits(a); !strings.HasPrefix(got, "WAITING(open-after-C3:") {
		t.Fatal(got)
	}
	b, err := s.Begin(a.ID())
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Run(b); got != AtC4 {
		t.Fatal(got)
	}
	w.stops(2, 0, 0)
}

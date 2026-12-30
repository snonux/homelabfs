package takeover

// Attacks of the review of the cures before T10 (task ad5; docs/reviews/REVIEW-ad5-t10-pre.md, the cures before T10 and the
// ordered builder). A test with Shows in its name passes while the finding is there.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// The look of D1 hears of a launch of A, and a line stands against the attempt in the same look. It ends (or waits) before
// anything of D1 is in the log of the asks, so the launch is in no log. After a restart of the daemon the next attempt
// comes to the end of C4, and nobody closed that launch.
func TestReviewP10ShowsWhatD1WasToldIsLostWithALine(t *testing.T) {
	w, b := fenced(t)
	s, later, looks := w.atC(), launch(nodeA, 77), 0
	x := w.nodes[id(nodeB)]
	x.look = func(context.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		looks++
		if x.facts.Room = looks != 2; looks == 2 { // the second one is that of D1
			x.facts.Launches = []record.Launch{later}
		} else {
			x.facts.Launches = nil
		}
	}
	a := s.start(w.command())
	t.Log("the attempt:", s.run(a))
	if !slices.Contains(s.told[w.hash], later) {
		t.Fatal("this process was not told")
	}
	if _, ok, err := s.asked(a.ID()); ok || err != nil {
		t.Fatal("cured: the log of the asks has the attempt", err)
	}
	x.look, x.facts.Room, x.facts.Launches = nil, true, nil
	s = w.nextC(b, s, 90)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	a = s.start(cmd)
	if got := s.waits(a); got != atC4 {
		t.Fatalf("cured: %s, %s", got, a.detail)
	}
}

// The same without a restart: the process still knows it, whatever ended the attempt.
func TestReviewP10TheProcessKeepsWhatD1WasTold(t *testing.T) {
	w, b := fenced(t)
	s, later, looks := w.atC(), launch(nodeA, 77), 0
	x := w.nodes[id(nodeB)]
	x.look = func(context.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		looks++
		x.facts.Launches = nil
		if x.facts.Room = looks != 2; looks == 2 {
			x.facts.Launches = []record.Launch{later}
		}
	}
	a := s.start(w.command())
	s.run(a)
	x.look, x.facts.Room, x.facts.Launches = nil, true, nil
	cmd := w.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	s.missed(b, s.start(cmd), later)
}

// What a node told is for good: a name that nobody can close holds C4 of every later attempt, also after a restart and
// though nobody names it any more. It is the safe side, and T10 needs a way out of it.
func TestReviewP10AToldLaunchHoldsEveryLaterAttempt(t *testing.T) {
	w, b := fenced(t)
	s, later := w.atC(), launch(nodeB, 77)
	w.nodes[id(nodeB)].facts.Launches = []record.Launch{later}
	a := s.start(w.command())
	s.waits(a)
	w.nodes[id(nodeB)].facts.Launches = nil
	for life := byte(90); life < 93; life++ {
		s = w.nextC(b, s, life)
		cmd := w.command()
		cmd.Supersedes = []record.UUID{a.ID()}
		a = s.start(cmd)
		if got := s.waits(a); got != BlockDiscovery || !strings.Contains(a.detail, later.Incarnation.String()) {
			t.Fatalf("%s, %s", got, a.detail)
		}
	}
}

// An attempt was told of a launch at a later look, so only its log of the asks has it. The daemon is started again, the
// next attempt reads it there and waits for it, as it should, but notes it nowhere. If a person now moves the directory of
// the first attempt away, as the refusal of a damaged one tells them, the third attempt misses the launch. A new attempt
// begins with what its process was told; it could begin with all that Begun gives.
func TestReviewP10ShowsTheNextAttemptNotesNothingOfTheLogs(t *testing.T) {
	w, b := fenced(t)
	s, later, looks := w.atC(), launch(nodeA, 77), 0
	x := w.nodes[id(nodeB)]
	x.look = func(context.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if looks++; looks == 3 { // that of D5
			x.facts.Launches = []record.Launch{later}
		} else {
			x.facts.Launches = nil
		}
	}
	first := s.start(w.command())
	if got := s.waits(first); got != BlockDiscovery || !slices.Contains(s.toldOf(first), later) {
		t.Fatal(got)
	}
	x.look, x.facts.Launches = nil, nil
	s = w.nextC(b, s, 90)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{first.ID()}
	second := s.start(cmd)
	if got := s.waits(second); got != BlockDiscovery || !strings.Contains(second.detail, later.Incarnation.String()) {
		t.Fatalf("%s, %s", got, second.detail)
	}
	if len(s.toldOf(second)) != 0 {
		t.Fatal("cured: the second attempt notes it too")
	}
	_ = s.asks.Close()
	dir := participant.AskDirectory + "/" + id(theCluster).String() + "/" + first.ID().String()
	if err := s.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	s = w.nextC(b, s, 91)
	cmd.Supersedes = []record.UUID{second.ID()}
	if got := s.waits(s.start(cmd)); got != atC4 {
		t.Fatalf("cured: %s", got)
	}
}

// Both nodes tell as many launches as a message takes, all of them new. Both logs take them, no look writes them twice, and
// the next process reads them.
func TestReviewP10TheMostThatTwoNodesTellFits(t *testing.T) {
	w, b := fenced(t)
	s := w.atC()
	many := func(node byte) (out []record.Launch) {
		for i := range record.MaxFactsLaunches {
			l := launch(node, 100)
			l.Incarnation[1], l.Incarnation[2] = byte(i>>8), byte(i)
			out = append(out, l)
		}
		return Distinct(out)
	}
	w.nodes[id(nodeB)].facts.Launches, w.nodes[id(nodeC)].facts.Launches = many(nodeA), many(nodeC)
	first := s.start(w.command())
	if got := s.waits(first); got != BlockDiscovery || len(s.toldOf(first)) != 2*record.MaxFactsLaunches {
		t.Fatal(got, first.detail, len(s.toldOf(first)))
	}
	w.nodes[id(nodeB)].facts.Launches, w.nodes[id(nodeC)].facts.Launches = nil, nil
	s = w.nextC(b, s, 90)
	got, err := s.begun(t.Context(), id(volume), w.hash)
	if err != nil || len(got) < 2*record.MaxFactsLaunches {
		t.Fatal(len(got), err)
	}
}

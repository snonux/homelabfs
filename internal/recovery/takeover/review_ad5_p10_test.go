package takeover

// Attacks of the review of the cures before T10 (task ad5; docs/reviews/REVIEW-ad5-t10-pre.md, the cures before T10 and the
// ordered builder). A test with Shows in its name passes while the finding is there.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// The look of D1 hears of a launch of A, and a line stands against the attempt in the same look. It ends (or waits) before
// D1 has found all, and the log of the asks has the launch before that. After a restart of the daemon, and lost power, the
// next attempt misses it at C4, and closes it. (Finding 3, cured: before, the launch was in no log.)
func TestReviewP10WhatD1WasToldIsKeptWithALine(t *testing.T) {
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
	if got, ok, err := s.asked(a.ID()); !ok || err != nil || got.Finds() || got.End == nil || !slices.Contains(got.Told, later) {
		t.Fatalf("the log of the asks has %+v, %t, %v", got, ok, err)
	}
	x.look, x.facts.Room, x.facts.Launches = nil, true, nil
	s.disk.Crash()
	s = w.nextC(b, s, 90)
	cmd := w.command()
	cmd.Supersedes = []record.UUID{a.ID()}
	s.missed(b, s.start(cmd), later)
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
// next attempt reads it there, waits for it, and notes it in both its logs. A person now moves the directory of the first
// attempt away, and either one of the second, and the third attempt still misses the launch. (Finding 4, cured.)
func TestReviewP10TheNextAttemptNotesWhatTheLogsSay(t *testing.T) {
	for _, moved := range []string{participant.AskDirectory + "/%s/%s", transition.Directory + "/%s/attempts/%s"} {
		t.Run(moved, func(t *testing.T) { reviewP10Notes(t, moved) })
	}
}

func reviewP10Notes(t *testing.T, moved string) {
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
	if !slices.Contains(s.toldOf(second), later) {
		t.Fatal("the second attempt does not note it")
	}
	_ = s.asks.Close()
	for i, dir := range []string{fmt.Sprintf(participant.AskDirectory+"/%s/%s", id(theCluster), first.ID()), fmt.Sprintf(moved, id(theCluster), second.ID())} {
		if err := s.disk.Simulator.Rename(t.Context(), dir, "kept"+string(rune('0'+i))); err != nil {
			t.Fatal(err)
		}
	}
	s = w.nextC(b, s, 91)
	cmd.Supersedes = []record.UUID{second.ID()}
	s.missed(b, s.start(cmd), later)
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

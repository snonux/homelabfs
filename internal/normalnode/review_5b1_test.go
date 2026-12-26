package normalnode

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of slice 5b1 (r15-one-order-5b1, e3fb69b1): the cures of P1, W1, N1 and M1. My own
// attacks. Report: REVIEW-r15-5b1.md on r15-review-5b1. A test that shows a finding logs it.

// look5b1Moved is places with each at serial to.
func look5b1Moved(places []origintxn.Equivalent, to uint64) []origintxn.Equivalent {
	out := slices.Clone(places)
	for i := range out {
		out[i].EndsAt = &to
	}
	return out
}

// Every kind of slot behind a kept place, with and without a certificate of A. A's power is
// cut at each sync while a session and a transaction run; what was not synced is lost, so
// the last slots of a cut have a choice and no certificate. The recovery over these disks
// goes on and keeps its place. Then the place is moved to each serial before it, as an
// earlier recovery over older disks would have kept it. None of these goes on, which the
// test asks. Which check answers is counted: A's certificate (stale) or the cut (reaches).
// If the cut ever answers, the check of the cut is no dead code behind the certificates'
// check, and a mutant without it is a hole in the tests, not a proof that it is not needed.
func TestLook5b1EverySlotBehindAPlace(t *testing.T) {
	names := map[string]int{}
	for at := 1; ; at++ {
		w := newPowerWorld(t, 581, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		w.work(1)
		cut := w.dark()
		w.net.lose.set(nil)
		w.cut(true)
		in := w.othersInput(true)
		if whole, err := origintxn.Recover(in); err == nil {
			places, _ := look5b0Places(whole.Volatile())
			if len(places) == 0 {
				t.Fatalf("cut %d: no place kept", at)
			}
			for to := uint64(0); to < *places[0].EndsAt; to++ {
				_, err := origintxn.Recover(look5b0With(in, look5b1Moved(places, to)...))
				switch {
				case err == nil:
					t.Fatalf("cut %d: with a place at serial %d the recovery goes on over a cut that ends at %d", at, to, *places[0].EndsAt)
				case !errors.Is(err, origintxn.ErrContradiction):
					names["another name: "+err.Error()]++
				case strings.Contains(err.Error(), "A has a certificate for serial"):
					names["the certificate"]++
				case strings.Contains(err.Error(), "the journals have chosen slots up to serial"):
					names["the cut"]++
				default:
					names["a contradiction of another kind: "+err.Error()]++
				}
			}
		}
		if !cut {
			break
		}
	}
	t.Logf("what answers for a slot behind a place: %v", names)
	if names["the certificate"] == 0 {
		t.Fatal("no certificate behind a place was reached")
	}
	if names["the cut"] == 0 {
		t.Log("the cut never answered alone on these disks: whether its check is needed rests on reading")
	} else {
		t.Logf("the check of the cut answered %d times where no certificate of A lies behind the place: it is needed", names["the cut"])
	}
}

// A that was gone at the first recovery and whose disk is there at the next. A's power is
// cut at each of its syncs while a session and a transaction run; B lives and seals its
// copy. The first recovery gets no disk of A and reads B's copy; the next gets A's disk
// too, and what the first kept. A's disk can hold a slot that B never got. The next
// recovery then never begins from another history, which the test asks: it reads the
// same, or is refused. Where it is refused, the way on is the evidence of the first
// (without A's disk), which reads the same again; the refusal's text does not say so (R1).
func TestLook5b1ADiskOfAThatWasGoneAtTheFirstRecovery(t *testing.T) {
	counts := map[string]int{}
	for at := 1; ; at++ {
		w := newPowerWorld(t, 583, vfs.Lose)
		if !w.begin() {
			t.Fatal("dark")
		}
		p := w.power[roleA]
		p.mu.Lock()
		p.at = p.syncs + at
		p.mu.Unlock()
		w.work(1)
		cut := w.dark()
		w.net.lose.set(nil)
		w.cut(false)
		withoutA := func(e *runEvidence) { e.Disks = e.Disks[1:] }
		w.hide = withoutA
		gone := w.othersInput(true)
		first, err := origintxn.Recover(gone)
		if err != nil {
			counts["the first does not go on"]++
		} else {
			w.hide = nil
			next, err := origintxn.Recover(look5b0With(w.othersInput(true), first.Volatile()...))
			switch {
			case err == nil && next.Baseline() != first.Baseline():
				t.Fatalf("cut %d: with A's disk the next recovery begins from another history, with no error", at)
			case err == nil:
				counts["the same"]++
			case errors.Is(err, origintxn.ErrContradiction) && strings.Contains(err.Error(), "behind the place"):
				counts["refused by the place"]++
				if !strings.Contains(err.Error(), "without") || !strings.Contains(err.Error(), "disk") {
					counts["R1: the refusal names no way on"]++
				}
			default:
				counts["another answer: "+err.Error()]++
			}
			again, err := origintxn.Recover(look5b0With(gone, first.Volatile()...))
			if err != nil || again.Baseline() != first.Baseline() {
				t.Fatalf("cut %d: the first one's evidence with what it kept: %v", at, err)
			}
		}
		if !cut {
			break
		}
	}
	t.Logf("%v", counts)
}

// A healthy chain of recoveries: the same disks again and again, each with what the one
// before kept (a successor that crashed before it served, three times). Each reads what
// the first read and begins from the same history, keeps no second place, and hands on
// what it got with every copy before every place. Each beginning of what the second kept,
// as a power cut during its write leaves it, beside what the first kept or alone, lets a
// third go on to the same.
func TestLook5b1TheSameDisksAgainWithWhatWasKept(t *testing.T) {
	_, in, _, kept := look5b0Alone(t, 582)
	first, err := origintxn.Recover(in)
	if err != nil {
		t.Fatal(err)
	}
	for round := 2; round <= 4; round++ {
		next, err := origintxn.Recover(look5b0With(in, kept...))
		if err != nil {
			t.Fatalf("recovery %d over the same disks, with what the one before kept: %v", round, err)
		}
		if next.Baseline() != first.Baseline() || len(next.OthersWrites()) != 1 || !next.OthersWrites()[0].Commit {
			t.Fatalf("recovery %d begins from another history", round)
		}
		again := next.Volatile()
		places, copies := look5b0Places(again)
		before, _ := look5b0Places(kept)
		if len(places) != len(before) {
			t.Fatalf("recovery %d hands on %d places, it got %d", round, len(places), len(before))
		}
		if len(copies) == 0 {
			t.Fatalf("recovery %d hands on no copy", round)
		}
		for i, e := range again {
			if e.EndsAt == nil && i >= len(copies) {
				t.Fatalf("recovery %d: a copy behind a place at %d", round, i)
			}
			for name, with := range map[string][]origintxn.Equivalent{"alone": again[:i+1], "beside the older": slices.Concat(kept, again[:i+1])} {
				third, err := origintxn.Recover(look5b0With(in, with...))
				if err != nil || third.Baseline() != first.Baseline() {
					t.Fatalf("recovery %d: the first %d of %d kept things, %s: %v", round, i+1, len(again), name, err)
				}
			}
		}
		kept = again
	}
}

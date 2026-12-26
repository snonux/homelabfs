package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of slice 5b (r15-one-order-5b, ec764e9d): the successor's view over the ordinary
// writes of other origins. My own attacks. Report: REVIEW-r15-5b.md on r15-review-5b. A
// test that shows a finding logs it.

// look5bWorld is a world with the reading of the others' writes on at every node, begun,
// with one answered write of C ("three").
func look5bWorld(t *testing.T, seed uint64) *powerWorld {
	t.Helper()
	w := newPowerWorld(t, seed, vfs.Lose)
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
	}
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	return w
}

// look5bArm cuts A's power at its sync number at from now.
func look5bArm(w *powerWorld, at int) {
	p := w.power[roleA]
	p.mu.Lock()
	p.at = p.syncs + at
	p.mu.Unlock()
}

// look5bCut ends the armed cut: whether it came, and A and B start again, with the reading
// on as before (a node that starts again has the switch off).
func look5bCut(w *powerWorld) (came bool) {
	came = w.dark()
	w.net.lose.set(nil)
	w.cut(true)
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.othersWrites = true
	}
	return came
}

// The successor's view at each power cut of A. Behind one answered write of C, A's power is
// cut at each of its syncs while C writes, a session and a transaction run, and C writes
// again; what was not synced is lost. The successor then begins by the whole path (the
// recovery, what it keeps, the replay, the install). Asked: it begins, or the recovery is
// refused by a name; where it begins, every write that C's client was told is done is shown,
// and a new write of C behind it is answered and shown.
func TestLook5bTheSuccessorsViewAtEachCutOfA(t *testing.T) {
	counts := map[string]int{}
	for at := 1; ; at++ {
		w := look5bWorld(t, 591)
		look5bArm(w, at)
		told := []string{"three"}
		for _, name := range []string{"four", "", "five"} {
			if name == "" {
				w.work(1)
			} else if _, effect := w.toldC(w.asksOfC(name)); effect {
				told = append(told, name)
			}
		}
		came := look5bCut(w)
		start, err := w.recoverOthers()
		if err != nil {
			counts["refused: "+err.Error()]++
		} else {
			names := namesOf(start)
			for _, name := range told {
				if !slices.Contains(names, name) {
					t.Fatalf("cut %d: C was told that %q is done, and the successor's image has %v", at, name, names)
				}
			}
			w.nodes[roleA].r.roles.cfg.runs.othersWrites = true // recoverOthers leaves it off
			if !w.begin() {
				t.Fatalf("cut %d: the successor does not begin", at)
			}
			if _, effect := w.toldC(w.asksOfC("six")); !effect {
				t.Fatalf("cut %d: a new write of C under the successor was not answered", at)
			}
			for _, name := range append(told, "six") {
				if !w.shows(name) {
					t.Fatalf("cut %d: the successor does not show %q", at, name)
				}
			}
			counts["begins"]++
		}
		if !came {
			break
		}
	}
	t.Logf("%v", counts)
	if counts["begins"] == 0 {
		t.Fatal("no successor began")
	}
}

// look5bOpen is a world in which A's power went at its sync number at while a session and
// a transaction ran, behind an answered write of C. ok: the cut came. open: the evidence
// has a transaction without an outcome, and whether that one has a COMMIT decision.
func look5bOpen(t *testing.T, at int) (w *powerWorld, ok, open, commit bool) {
	t.Helper()
	w = look5bWorld(t, 592)
	look5bArm(w, at)
	w.work(1)
	ok = look5bCut(w)
	r, err := origintxn.Recover(w.othersInput(true))
	w.nodes[roleA].r.roles.cfg.runs.othersWrites = true // othersInput leaves it off
	if err != nil {
		return w, ok, false, false
	}
	for _, x := range r.Transactions() {
		if x.Outcome == nil {
			open, commit = true, commit || x.Commit
		}
	}
	return w, ok, open, commit
}

// V1 on real disks, which the author names as open. A's power goes in the middle of a
// transaction, so the evidence has an open one. A successor begins; its power goes at each
// sync of its start too, or not at all. The successor behind that one begins, C writes and
// is answered, and all power goes once more. The next recovery then has a write of another
// origin behind a transaction that was open two authorities before. Asked: it is never
// refused where C was told that the write is done, since no later evidence mends such a
// refusal, and the successor's image has the write. What happens is counted.
func TestLook5bAWriteOfAnotherOriginBehindATransactionThatWasOpen(t *testing.T) {
	counts, tried, kinds := map[string]int{}, 0, map[bool]bool{}
	for at := 1; len(kinds) < 2; at++ { // the first cut without a decision, the first with a COMMIT decision
		_, ok, open, commit := look5bOpen(t, at)
		if !ok {
			break
		}
		if !open || kinds[commit] {
			continue
		}
		tried, kinds[commit] = tried+1, true
		for second := 1; ; second++ {
			w, _, _, _ := look5bOpen(t, at)
			look5bArm(w, second)
			began := w.begin()
			came := look5bCut(w)
			if !w.begin() {
				t.Fatalf("cuts %d and %d: the successor behind them does not begin", at, second)
			}
			_, told := w.toldC(w.asksOfC("four"))
			look5bCut(w)
			start, err := w.recoverOthers()
			name := map[bool]string{true: "the transaction had a COMMIT decision", false: "the transaction had no decision"}[commit] +
				map[bool]string{true: ", the first successor began", false: ", the first successor's start was cut"}[began]
			switch {
			case err != nil && told:
				t.Logf("X1: cuts %d and %d, %s: C was told that its write is done, and the next recovery is refused: %v", at, second, name, err)
				counts[name+": REFUSED behind an answer"]++
			case err != nil:
				counts[name+": refused, C not answered: "+err.Error()]++
			case told && !slices.Contains(namesOf(start), "four"):
				t.Fatalf("cuts %d and %d, %s: C was told that its write is done, and the image has %v", at, second, name, namesOf(start))
			default:
				counts[name+": the write stands"]++
			}
			if !came {
				break
			}
		}
	}
	t.Logf("%d cuts with an open transaction: %v", tried, counts)
	if tried == 0 {
		t.Log("no cut left an open transaction: V1 on real disks is not shown")
	}
}

package survey

import (
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

func (h *history) allTo(from, to int) {
	for len(h.nodes[to].copies[from]) < h.nodes[from].synced {
		h.copyTo(from, to, false)
	}
}

// goneWorld is a run at whose end the disks of O, which keeps no copy, and of gone are not there. gone is A, whose own clients never
// came, or B or C beside an A that lives and has in memory what it selected. second is the rule of O, that B or C confirms each choice before it goes to A.
func goneWorld(t testing.TB, seed uint64, gone, last, steps int, second bool) *history {
	return goneWorldOf(t, seed, gone, last, steps, second, true)
}

// goneWorldOf is goneWorld, and without fills A brings nothing to its disk before the survey.
func goneWorldOf(t testing.TB, seed uint64, gone, last, steps int, second, fills bool) *history {
	h := newHistory(t, seed)
	h.second = second
	does := func(origin, steps int) {
		h.write(origin, h.r.IntN(5) > 0, steps)
		for range h.r.IntN(4) {
			if from, to := h.r.IntN(nodes), h.r.IntN(nO); from != to && (from != nO || second) {
				h.copyTo(from, to, h.r.IntN(2) == 0)
			}
		}
	}
	for range h.r.IntN(5) {
		does(nB+h.r.IntN(nO), 5)
	}
	does(last, steps)
	if gone != nA { // it lives, and its journal is on its disk before it reports
		h.sync(nA)
	}
	if stays := nB + nC - gone; gone != nA && fills { // fillsLost: A brings its own copies up to the last choice that it selected, from its memory
		for _, w := range h.writes {
			for w.origin != nA && w.origin != stays && (w != h.writes[len(h.writes)-1] || steps >= 4) && uint64(len(h.nodes[nA].copies[w.origin])) < w.choice {
				h.copyTo(w.origin, nA, false)
			}
		}
	}
	for n := range h.nodes {
		h.nodes[n].journal = h.nodes[n].journal[:h.nodes[n].synced]
	}
	h.nodes[gone], h.nodes[nO] = node{}, node{}
	return h
}

// givesUp is the attempt without O and gone, and the two reports that there are.
func (h *history) givesUp(gone int) (Attempt, []Report) {
	h.t.Helper()
	a := h.attempt()
	a.NoOwnWrites = gone == nA
	missing := []record.Launch{launchOf(gone), launchOf(nO)}
	a.Excluded = append(a.Excluded, missing...)
	var out []Report
	var said []record.OriginCloseReport
	for n := range nO {
		if n == gone {
			continue
		}
		d := h.disk(n)
		d.LostRAM = gone == nA // with a B that says so, as with a later launch of it
		r, err := Seal(h.auth, h.promise(), d)
		if err != nil || r.Disk.Unread != "" {
			h.t.Fatal(err, r.Disk.Unread)
		}
		out, said = append(out, r), append(said, r.Records...)
	}
	proves := LostPartner
	if gone == nA {
		proves = LostSequencer
		out[0].Records[0].LostRAM, said[0].LostRAM = false, false
	}
	proven, err := proves(a, missing, said)
	if err != nil {
		h.t.Fatal(err)
	}
	b := Both{Reports: out, Basis: BasisOf(proven)}
	if node, beside := b.Basis.GaveUpBeside(h.auth); len(b.Basis.GivenUp) != 2 || beside != (gone != nA) || beside && node != launchOf(gone).Node {
		h.t.Fatalf("%+v of %+v", b.Basis, proven)
	}
	if err := b.Check(h.auth, h.promise()); err != nil {
		h.t.Fatal(err)
	}
	a.Equivalents = b.Attempt(h.auth, h.promise()).Equivalents // as each node of the pair makes them again
	return a, out
}

// shown reports whether a copy that is left has the choice of w, or the journal of its origin.
func (h *history) shown(w *write) bool {
	has := func(frames []frame) bool {
		return slices.ContainsFunc(frames, func(f frame) bool { return f.ref.Sequence == w.choice })
	}
	return w.choice > 0 && (has(h.nodes[w.origin].journal) || slices.ContainsFunc(h.nodes[:], func(n node) bool { return has(n.copies[w.origin]) }))
}

// Without O, and without A, B or C, there is always a cut. Each write has the outcome that a disk shows, and none that was selected is left out.
func TestWithoutTheNodeThatKeepsNoCopy(t *testing.T) {
	t.Parallel()
	for _, gone := range []int{nA, nB, nC} {
		acked, open, unseen := 0, 0, 0
		everyGone(t, gone, true, func(name string, h *history, steps int) {
			a, reports := h.givesUp(gone)
			d, err := decides(t, a, reports)
			if err != nil || !d.Ready() {
				t.Fatalf("%s: %v, %+v", name, err, d.Blocks)
			}
			for i, w := range h.writes {
				at := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == w.serial })
				commit := at >= 0 && d.Cut[at].Outcome == selection.OutcomeCommit
				chosen := i < len(h.writes)-1 || steps >= 4
				switch {
				case commit != (h.shown(w) && w.commit) || chosen && commit != w.commit || w.acked && !commit:
					t.Fatalf("%s: slot %d of %+v", name, w.serial, d.Cut)
				case w.acked:
					acked++
				case w.origin == nO && w.choice > 0 && !h.shown(w):
					unseen++
				case w.choice == 0:
					open++
				}
			}
		})
		t.Logf("without node %d: %d writes acknowledged, %d open, %d choices that only O had", gone, acked, open, unseen)
		if acked < 300 || open < 30 || unseen < 5 {
			t.Fatal("the histories do not reach the rule")
		}
	}
}

func everyGone(t *testing.T, gone int, second bool, do func(name string, h *history, steps int)) {
	t.Helper()
	for seed := range uint64(40) {
		for last := nB; last < nodes; last++ {
			for steps := 1; steps <= 5; steps++ {
				do(fmt.Sprintf("without node %d, seed %d, last through %d, step %d", gone, seed, last, steps), goneWorld(t, seed, gone, last, steps, second), steps)
			}
		}
	}
}

// Without the rule that B or C confirms a choice of O first, a write that a client was told of can have no effect. So the rule is needed, and
// no check finds that it was left out.
func TestAChoiceOfONodeAloneIsNotEnough(t *testing.T) {
	t.Parallel()
	lost := 0
	everyGone(t, nA, false, func(_ string, h *history, _ int) {
		a, reports := h.givesUp(nA)
		d, err := decides(t, a, reports)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range h.writes {
			at := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == w.serial })
			if d.Ready() && w.acked && (at < 0 || d.Cut[at].Outcome != selection.OutcomeCommit) {
				lost++
			}
		}
	})
	t.Logf("%d acknowledged writes lost without the rule", lost)
	if lost == 0 {
		t.Fatal("the histories do not show what the rule is for")
	}
}

// What the word about O needs: that it is over, and that it keeps no copy. A node with a copy is never given up so.
func TestWhatANodeWithoutACopyNeeds(t *testing.T) {
	t.Parallel()
	h := goneWorld(t, 3, nA, nC, 5, true)
	a, reports := h.givesUp(nA)
	var said []record.OriginCloseReport
	for _, r := range reports {
		said = append(said, r.Records...)
	}
	missing := []record.Launch{launchOf(nA), launchOf(nO)}
	alive := a
	alive.Excluded = []record.Launch{launchOf(nA)}
	if _, err := LostSequencer(alive, missing, said); err == nil {
		t.Fatal("a node without a copy that may live is given up")
	}
	d, err := decides(t, alive, reports)
	if err != nil || d.Ready() {
		t.Fatal("there is a cut without its exclusion", err)
	}
	copies := a
	copies.Authority.Volumes = slices.Clone(a.Authority.Volumes)
	copies.Authority.Volumes[0].Replicas = append(slices.Clone(a.Authority.Volumes[0].Replicas), launchOf(nO).Node)
	if _, err := LostSequencer(copies, missing, said); err == nil {
		t.Fatal("a node with a copy is given up without its disk")
	}
	if got := NoCopy(h.auth); !slices.Equal(got, []record.UUID{launchOf(nO).Node}) {
		t.Fatal(got)
	}
}

// Beside an A that stays B or C is given up together with O, and the disk of that node can have the only second copy of a choice of O. So A brings the
// journals of both to its disk first. If it did not, no write that a client was told of is lost all the same: the attempt waits.
func TestTheSequencerBringsTheJournalsFirst(t *testing.T) {
	t.Parallel()
	for _, gone := range []int{nB, nC} {
		waits := 0
		for seed := range uint64(40) {
			for last := nB; last < nodes; last++ {
				h := goneWorldOf(t, seed, gone, last, 5, true, false)
				a, reports := h.givesUp(gone)
				d, err := decides(t, a, reports)
				if err != nil || !d.Ready() {
					waits++
					continue
				}
				for _, w := range h.writes {
					at := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == w.serial })
					if w.acked && (at < 0 || d.Cut[at].Outcome != selection.OutcomeCommit) {
						t.Fatalf("without node %d, seed %d, last through %d: slot %d is lost", gone, seed, last, w.serial)
					}
				}
			}
		}
		t.Logf("without node %d: %d of %d wait", gone, waits, 40*(nodes-nB))
		if waits == 0 {
			t.Fatal("the histories do not show what the fill is for")
		}
	}
}

// What giving a node up beside an A that stays needs of O: that its launch is over, and that it keeps no copy. And only one node with a copy is given up.
func TestWhatAThirdNodeBesideAFourthNeeds(t *testing.T) {
	t.Parallel()
	for _, gone := range []int{nB, nC} {
		h := goneWorld(t, 3, gone, nO, 5, true)
		a, reports := h.givesUp(gone)
		var said []record.OriginCloseReport
		for _, r := range reports {
			said = append(said, r.Records...)
		}
		missing := []record.Launch{launchOf(gone), launchOf(nO)}
		if _, err := LostPartner(a, missing, said); err != nil {
			t.Fatal(err)
		}
		alive := a
		alive.Excluded = slices.DeleteFunc(slices.Clone(a.Excluded), func(l record.Launch) bool { return l.Node == launchOf(nO).Node })
		if _, err := LostPartner(alive, missing, said); err == nil {
			t.Fatalf("without node %d: a node without a copy that may live is given up", gone)
		}
		copies := a
		copies.Authority.Volumes = slices.Clone(a.Authority.Volumes)
		copies.Authority.Volumes[0].Replicas = append(slices.Clone(a.Authority.Volumes[0].Replicas), launchOf(nO).Node)
		if _, err := LostPartner(copies, missing, said); err == nil {
			t.Fatalf("without node %d: two nodes with a copy are given up", gone)
		}
		other := launchOf(nB + nC - gone)
		both := a
		both.Excluded = append(slices.Clone(a.Excluded), other)
		rest := slices.DeleteFunc(slices.Clone(said), func(r record.OriginCloseReport) bool { return r.Origin.Node == other.Node })
		if _, err := LostPartner(both, append(slices.Clone(missing), other), rest); err == nil {
			t.Fatal("B and C are given up together")
		}
	}
}

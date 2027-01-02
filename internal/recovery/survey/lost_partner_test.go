package survey

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
	"git.buetow.org/homelabfs/internal/recovery/selection/squaretest"
)

// partnerWorld is a run at whose end the disk of gone, B or C, is gone and A lives: what A made is all there, as A synced it or still has it.
type partnerWorld struct {
	*history
	gone int
}

// newPartnerWorld is one run: the last write goes through node last and stops after steps. With filled, A's copy of the journal of gone has
// the choice of each write but the last one, as the daemon of A fetches it before the next slot.
func newPartnerWorld(t testing.TB, seed uint64, gone, last, steps int, filled bool) *partnerWorld {
	return newPartnerWorldOf(t, seed, gone, last, steps, filled, authority())
}

func newPartnerWorldOf(t testing.TB, seed uint64, gone, last, steps int, filled bool, a record.NormalAuthority) *partnerWorld {
	w := &partnerWorld{newHistoryOf(t, seed, a), gone}
	does := func(origin, steps int) {
		w.write(origin, w.r.IntN(5) > 0, steps)
		for range w.r.IntN(4) {
			if from, to := w.r.IntN(nodes), w.r.IntN(nodes); from != to && to != gone {
				w.copyTo(from, to, w.r.IntN(2) == 0)
			}
		}
	}
	for range w.r.IntN(5) {
		does(nB+w.r.IntN(nO), 5)
		for filled && len(w.nodes[nA].copies[gone]) < w.nodes[gone].synced {
			w.copyTo(gone, nA, false)
		}
	}
	does(last, steps)
	w.sync(nA)
	for n := range w.nodes { // the disk of A lost nothing, and its copies are what this is about
		if n == nA {
			continue
		}
		for from := range w.nodes[n].copies {
			if w.r.IntN(3) == 0 {
				w.nodes[n].copies[from] = nil
			}
		}
		w.nodes[n].journal = w.nodes[n].journal[:w.nodes[n].synced]
	}
	w.nodes[gone] = node{}
	return w
}

func (w *partnerWorld) without() (Attempt, []Report) {
	w.t.Helper()
	a := w.attempt()
	a.Excluded = append(a.Excluded, launchOf(w.gone))
	a.Equivalents = []selection.Equivalent{{Missing: launchOf(w.gone), Proof: selection.FrontierLostPartner}}
	var out []Report
	for n := range nodes {
		if n == w.gone {
			continue
		}
		r, err := Seal(w.auth, w.promise(), w.disk(n))
		if err != nil || r.Disk.Unread != "" {
			w.t.Fatal(err, r.Disk.Unread)
		}
		out = append(out, r)
	}
	return a, out
}

// shows reports whether a disk that is left has the choice of wr.
func (w *partnerWorld) shows(wr *write) bool {
	if wr.choice == 0 {
		return false
	}
	at := func(frames []frame) bool {
		return slices.ContainsFunc(frames, func(f frame) bool { return f.ref.Sequence == wr.choice })
	}
	if wr.origin != w.gone {
		return at(w.nodes[wr.origin].journal)
	}
	return slices.ContainsFunc(w.nodes[:], func(n node) bool { return at(n.copies[w.gone]) })
}

func everyPartnerLoss(t *testing.T, filled bool, do func(name string, w *partnerWorld, steps int)) {
	t.Helper()
	for _, gone := range []int{nB, nC} {
		for seed := range uint64(40) {
			for last := nB; last < nodes; last++ {
				for steps := 1; steps <= 5; steps++ {
					do(fmt.Sprintf("without %d, seed %d, last through %d, step %d", gone, seed, last, steps), newPartnerWorld(t, seed, gone, last, steps, filled), steps)
				}
			}
		}
	}
}

// Wherever the lost node, B or C, died, each write has the outcome that a disk shows, and no write that a client was told of is left out. Only a slot that A
// selected and whose choice no disk has waits: not one if A has the choice of the last write too.
func TestWithoutTheDiskOfANodeBesideTheSequencer(t *testing.T) {
	t.Parallel()
	for _, filled := range []bool{true, false} {
		open, unseen, waits, acked := 0, 0, 0, 0
		everyPartnerLoss(t, filled, func(name string, w *partnerWorld, steps int) {
			missing := slices.ContainsFunc(w.writes, func(wr *write) bool { return !w.shows(wr) && (wr != w.writes[len(w.writes)-1] || steps >= 4) })
			a, reports := w.without()
			d, err := decides(t, a, reports)
			if err != nil || d.Ready() == missing || d.Quarantined() {
				t.Fatalf("%s: a selected choice is missing: %v; %v, %+v", name, missing, err, d.Blocks)
			}
			if missing {
				if waits++; !blockedBy(d, selection.ReasonUnknownChoice) && !blockedBy(d, selection.ReasonUnknownSource) {
					t.Fatalf("%s: %+v", name, d.Blocks)
				}
				return
			}
			for i, wr := range w.writes {
				commit := d.Cut[i].Outcome == selection.OutcomeCommit
				switch {
				case commit != (w.shows(wr) && wr.commit) || wr.acked && !commit:
					t.Fatalf("%s: slot %d of %+v", name, wr.serial, d.Cut)
				case wr.acked:
					acked++
				case wr.origin == w.gone && wr.choice > 0 && !w.shows(wr):
					unseen++
				case d.Cut[i].Basis == selection.BasisClosedAbsence:
					open++
				}
			}
		})
		t.Logf("filled %v: %d writes acknowledged, %d open, %d choices that only the lost node had, %d wait", filled, acked, open, unseen, waits)
		if acked < 500 || open < 50 || unseen < 10 || waits < 10 {
			t.Fatal("the histories do not reach the rule")
		}
	}
}

// Without the word of A's journal about what is selected, a write that a client of the lost node was told of has no effect.
func TestTheSelectionsOfTheSequencerAreNeeded(t *testing.T) {
	t.Parallel()
	lost := 0
	everyPartnerLoss(t, false, func(_ string, w *partnerWorld, _ int) {
		a, reports := w.without()
		in, err := InputOf(a, reports)
		if err != nil {
			t.Fatal(err)
		}
		in.Selections = nil
		for i := range in.Disks {
			in.Disks[i].Selected = 0
		}
		d := squaretest.Same(t, in)
		for i, wr := range w.writes {
			if d.Ready() && wr.acked && d.Cut[i].Outcome != selection.OutcomeCommit {
				lost++
			}
		}
	})
	if lost == 0 {
		t.Fatal("the model does not see that the rule is gone")
	}
}

// What the proof stands on. Without one of these S4 has nothing that stands for the lost node, and there is no cut.
func TestWhatGivesANodeBesideTheSequencerUp(t *testing.T) {
	for name, gone := range map[string]int{"B": nB, "C": nC} {
		t.Run(name, func(t *testing.T) { givesUp(t, gone, nB+nC-gone) })
	}
}

func givesUp(t *testing.T, gone, stays int) {
	later := record.Launch{Node: launchOf(nA).Node, Incarnation: uid(0x69)}
	for name, c := range map[string]struct {
		change func(w *partnerWorld, a *Attempt, r *[]Report)
		ok     bool
	}{
		"as it is": {func(*partnerWorld, *Attempt, *[]Report) {}, true},
		"its disk is there": {func(w *partnerWorld, a *Attempt, r *[]Report) {
			report, err := Seal(a.Authority, a.Promise, Disk{Reporter: launchOf(gone), Lifetimes: []record.Launch{launchOf(gone)}, Mark: "mark"})
			if err != nil {
				t.Fatal(err)
			}
			*r = append(*r, report)
		}, false},
		"it is not excluded":          {func(_ *partnerWorld, a *Attempt, _ *[]Report) { a.Excluded = nil }, false},
		"A has no report":             {func(_ *partnerWorld, _ *Attempt, r *[]Report) { *r = (*r)[1:] }, false},
		"the other one has no report": {func(_ *partnerWorld, _ *Attempt, r *[]Report) { *r = slices.Delete(*r, 1, 2) }, false},
		"the disk of the other one has a mark": {func(_ *partnerWorld, _ *Attempt, r *[]Report) {
			(*r)[1].Records[0].State, (*r)[1].Disk.Mark = 1, "mark"
		}, false},
		"another promise at A": {func(_ *partnerWorld, _ *Attempt, r *[]Report) { (*r)[0].Records[0].Promise.Term = 9 }, false},
		"A was started again": {func(w *partnerWorld, a *Attempt, r *[]Report) {
			d := w.disk(nA)
			d.Reporter, d.Lifetimes, a.Excluded = later, append(d.Lifetimes, later), append(a.Excluded, launchOf(nA))
			var err error
			if (*r)[0], err = Seal(a.Authority, a.Promise, d); err != nil {
				t.Fatal(err)
			}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newPartnerWorld(t, 3, gone, nC, 2, true)
			a, reports := w.without()
			c.change(w, &a, &reports)
			var said []record.OriginCloseReport
			for _, r := range reports {
				said = append(said, r.Records...)
			}
			proven, err := LostPartner(a, []record.Launch{launchOf(gone)}, said)
			if (err == nil) != c.ok || err != nil && !errors.Is(err, ErrNotProven) || (len(proven) == 1) != c.ok {
				t.Fatalf("S4 has %v, %v", proven, err)
			}
			if d, err := decides(t, a, reports); err != nil || d.Ready() != c.ok {
				t.Fatalf("%v, %+v", err, d.Blocks)
			}
		})
	}
	a, reports := newPartnerWorld(t, 3, gone, nC, 2, true).without()
	for _, missing := range [][]record.Launch{nil, {launchOf(nA)}, {launchOf(gone), launchOf(stays)}, {{Node: launchOf(gone).Node, Incarnation: uid(9)}}} {
		a.Excluded = append(a.Excluded, missing...)
		if _, err := LostPartner(a, missing, slices.Concat(reports[0].Records, reports[1].Records, reports[2].Records)); !errors.Is(err, ErrNotProven) {
			t.Errorf("%v are missing: %v", missing, err)
		}
	}
}

// With transactions the reports prove the same for S4. The ordinary reader knows no slot of a transaction, so it gives no cut from that.
func TestALostPartnerBesideTransactions(t *testing.T) {
	for name, gone := range map[string]int{"B": nB, "C": nC} {
		t.Run(name, func(t *testing.T) { losesBesideTransactions(t, gone) })
	}
}

func losesBesideTransactions(t *testing.T, gone int) {
	auth := authority()
	auth.ManifestSHA256 = record.RunsManifest()
	a, reports := newPartnerWorldOf(t, 3, gone, nC, 2, true, auth).without()
	var said []record.OriginCloseReport
	for _, r := range reports {
		said = append(said, r.Records...)
	}
	if proven, err := LostPartner(a, []record.Launch{launchOf(gone)}, said); err != nil || len(proven) != 1 || proven[0].Proof != selection.FrontierLostPartner {
		t.Fatalf("S4 has %v, %v", proven, err)
	}
	in, err := InputOf(a, reports)
	if err != nil {
		t.Fatal(err)
	}
	if d := squaretest.Same(t, in); d.Ready() || in.LostPartner != nil {
		t.Fatalf("the ordinary reader has a cut: %+v", d.Cut)
	}
}

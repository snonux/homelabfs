package survey

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// lostWorld is a run at whose end A's disk is gone.
type lostWorld struct {
	*history
	bLives   bool // B was never started again
	accepted bool // B accepted a step of a write of A's own
}

// newLostWorld is one run: the last write goes through node last and stops after steps. own is how likely each write
// before it is one of A's own clients, in tenths.
func newLostWorld(t testing.TB, seed uint64, last, steps, own int, bLives bool) *lostWorld {
	w := &lostWorld{history: newHistory(t, seed), bLives: bLives}
	for range w.r.IntN(5) {
		origin := nB + w.r.IntN(nO)
		if w.r.IntN(10) < own {
			origin = nA
		}
		w.does(origin, 5)
	}
	w.does(last, steps)
	w.crash()
	w.nodes[nA] = node{}
	return w
}

func (w *lostWorld) does(origin, steps int) {
	w.write(origin, w.r.IntN(5) > 0, steps)
	w.accepted = w.accepted || origin == nA && steps > 1
	if w.r.IntN(2) == 0 {
		w.sync(nA) // else its last frames were never on its disk, and nobody has them
	}
	if origin == nA && steps == 1 && w.r.IntN(2) == 0 { // the grant comes to B's disk, and B never answers
		for w.sync(nA); len(w.nodes[nB].copies[nA]) < w.nodes[nA].synced; {
			w.copyTo(nA, nB, false)
		}
	}
	for range w.r.IntN(4) {
		if from, to := w.r.IntN(nodes), nB+w.r.IntN(nC); from != to {
			w.copyTo(from, to, w.r.IntN(2) == 0)
		}
	}
}

// laterB is B's launch after a restart. It makes the report then, and that of the authority is excluded.
var laterB = record.Launch{Node: launchOf(nB).Node, Incarnation: uid(0x68)}

// without is the attempt that gives A up.
func (w *lostWorld) without() (Attempt, []Report) {
	w.t.Helper()
	a := w.attempt()
	a.Excluded = append(a.Excluded, launchOf(nA))
	a.Equivalents = []selection.Equivalent{{Missing: launchOf(nA), Proof: selection.FrontierLostSequencer}}
	var out []Report
	for n := nB; n < nodes; n++ {
		d := w.disk(n)
		d.LostRAM = n != nB || w.accepted
		if n == nB && !w.bLives {
			d.Reporter, d.LostRAM = laterB, true
			d.Lifetimes, a.Excluded = append(d.Lifetimes, laterB), append(a.Excluded, launchOf(nB))
		}
		r, err := Seal(w.auth, w.promise(), d)
		if err != nil || r.Disk.Unread != "" {
			w.t.Fatal(err, r.Disk.Unread)
		}
		out = append(out, r)
	}
	return a, out
}

func (w *lostWorld) decides(a Attempt, reports []Report) selection.Decision {
	w.t.Helper()
	d, err := decides(w.t, a, reports)
	if err != nil {
		w.t.Fatal(err)
	}
	return d
}

func blockedBy(d selection.Decision, reason selection.Reason) bool {
	return slices.ContainsFunc(d.Blocks, func(b selection.Block) bool { return b.Reason == reason })
}

// everyLoss runs do for a loss of A's disk behind each step of a last write through each node.
func everyLoss(t *testing.T, own int, do func(name string, w *lostWorld)) {
	t.Helper()
	for seed := range uint64(20) {
		for last := range nodes {
			if last == nA && own == 0 {
				continue
			}
			for steps := 1; steps <= 5; steps++ {
				for _, lives := range []bool{true, false} {
					name := fmt.Sprintf("seed %d, last through %d, step %d, B lives %v", seed, last, steps, lives)
					do(name, newLostWorld(t, seed, last, steps, own, lives))
				}
			}
		}
	}
}

// A's own clients never came. Then there is a cut wherever A died, also if B was started again since, and each write has
// exactly the outcome that its origin chose. No history waits.
func TestWithoutTheDiskOfAThereIsAlwaysACut(t *testing.T) {
	t.Parallel()
	open, hidden, acked := 0, 0, 0
	everyLoss(t, 0, func(name string, w *lostWorld) {
		a, reports := w.without()
		a.NoOwnWrites = true
		d := w.decides(a, reports)
		if !d.Ready() {
			t.Fatalf("%s: %+v", name, d.Blocks)
		}
		if why := w.lost(d); why != "" {
			t.Fatalf("%s: %s", name, why)
		}
		for _, wr := range w.writes {
			i := slices.IndexFunc(d.Cut, func(s selection.Slot) bool { return s.Serial == wr.serial })
			commit := i >= 0 && d.Cut[i].Outcome == selection.OutcomeCommit
			if commit != (wr.choice > 0 && wr.commit) {
				t.Fatalf("%s: slot %d of %+v", name, wr.serial, d.Cut)
			}
			switch {
			case wr.acked:
				acked++
			case i < 0:
				hidden++
			case d.Cut[i].Basis == selection.BasisClosedAbsence:
				open++
			}
		}
	})
	t.Logf("%d writes acknowledged, %d open grants without effect, %d grants that no disk has", acked, open, hidden)
	if open < 50 || hidden < 50 || acked < 500 {
		t.Fatal("the histories do not reach the rule")
	}
}

// A had clients of its own. Then the word of a B that lives and never accepted one of their steps is enough, and nothing
// else is: the closure waits by that name. No write that a client was told of is ever left out.
func TestTheOwnClientsOfALostSequencer(t *testing.T) {
	t.Parallel()
	ready, open, waits := 0, 0, 0
	everyLoss(t, 3, func(name string, w *lostWorld) {
		a, reports := w.without()
		d := w.decides(a, reports)
		if why := w.lost(d); why != "" {
			t.Fatalf("%s: %s", name, why)
		}
		proven := w.bLives && !w.accepted
		switch {
		case d.Ready() != proven:
			t.Fatalf("%s: B's word is %v: %+v", name, proven, d.Blocks)
		case !proven && !blockedBy(d, selection.ReasonOwnWrites):
			t.Fatalf("%s: it waits by another name: %+v", name, d.Blocks)
		case !proven:
			waits++
		default:
			ready++
			if n := len(d.Cut); n > 0 && d.Cut[n-1].Origin == launchOf(nA) && d.Cut[n-1].Outcome == selection.OutcomeNoEffect {
				open++
			}
		}
	})
	t.Logf("%d with a cut, %d of them behind an open grant of A's own, %d wait", ready, open, waits)
	if ready < 50 || waits < 50 || open < 5 {
		t.Fatal("the histories do not reach the rule")
	}
}

// Each word about A's own clients is needed: whoever gives a wrong one loses a write that a client was told of, unless a
// frame denies the word. Then it is a contradiction and never a cut.
func TestAWrongWordAboutTheOwnClientsLosesAWrite(t *testing.T) {
	t.Parallel()
	for name, wrong := range map[string]func(*Attempt, []Report){
		"never had clients": func(a *Attempt, _ []Report) { a.NoOwnWrites = true },
		"B accepted none":   func(_ *Attempt, r []Report) { r[0].Records[0].LostRAM, r[0].Records[0].Continuity = false, true },
	} {
		lost, denied := 0, 0
		everyLoss(t, 3, func(_ string, w *lostWorld) {
			a, reports := w.without()
			wrong(&a, reports)
			d := w.decides(a, reports)
			if w.lost(d) != "" {
				lost++
			}
			if d.Quarantined() {
				denied++
			}
		})
		t.Logf("%s: %d histories lose a write, %d are denied by a frame", name, lost, denied)
		if lost == 0 || denied == 0 {
			t.Errorf("%s: the model does not see that the word is wrong", name)
		}
	}
}

// The disks of the others can have lost an end too. As with A's disk: a write is lost only where nothing at all shows it.
func TestWithoutTheDiskOfAAndWithALostEnd(t *testing.T) {
	t.Parallel()
	ready, waits, quarantined := 0, 0, 0
	everyLoss(t, 0, func(name string, w *lostWorld) {
		n := nB + w.r.IntN(nO)
		w.loseEnd(n, w.r.IntN(2) == 0, w.r.IntN(2) == 0)
		if w.r.IntN(4) == 0 {
			w.nodes[n].mark = "an end was set aside"
		}
		w.judge()
		a, reports := w.without()
		a.NoOwnWrites = true
		d := w.decides(a, reports)
		if why := w.lost(d); why != "" {
			t.Fatalf("%s: %s", name, why)
		}
		switch {
		case d.Ready():
			ready++
		case d.Quarantined():
			quarantined++
		default:
			waits++
		}
	})
	t.Logf("%d ready, %d wait, %d quarantined", ready, waits, quarantined)
	if ready == 0 || waits == 0 || quarantined == 0 {
		t.Fatal("the histories do not reach every answer")
	}
}

// What the proof stands on: without one of these the closure waits, and S4 has nothing that stands for A.
func TestWhatGivesASequencerUp(t *testing.T) {
	base := func() (Attempt, []Report) {
		w := newLostWorld(t, 3, nC, 2, 0, true)
		return w.without()
	}
	restarted := func(a *Attempt, r *[]Report) {
		*a, *r = newLostWorld(t, 3, nC, 2, 0, false).without()
	}
	for name, c := range map[string]struct {
		change func(*Attempt, *[]Report)
		want   error
	}{
		"B lives":                  {func(*Attempt, *[]Report) {}, nil},
		"B was started again":      {restarted, ErrOwnWrites},
		"and A never had clients":  {func(a *Attempt, r *[]Report) { restarted(a, r); a.NoOwnWrites = true }, nil},
		"B lives and accepted one": {func(_ *Attempt, r *[]Report) { (*r)[0].Records[0].LostRAM = true }, ErrOwnWrites},
		"and somebody says that A never had clients": {func(a *Attempt, r *[]Report) {
			(*r)[0].Records[0].LostRAM, a.NoOwnWrites = true, true
		}, ErrOwnDenied},
		"only C kept its RAM": {func(_ *Attempt, r *[]Report) {
			(*r)[0].Records[0].LostRAM, (*r)[1].Records[0].LostRAM = true, false
		}, ErrOwnWrites},
		"A's disk is there, with a mark": {func(a *Attempt, r *[]Report) {
			ofA, err := Seal(a.Authority, a.Promise, Disk{Reporter: launchOf(nA), Lifetimes: []record.Launch{launchOf(nA)}, Mark: "mark"})
			if err != nil {
				t.Fatal(err)
			}
			*r, a.NoOwnWrites = append(*r, ofA), true
		}, ErrNotProven},
		"A is not excluded": {func(a *Attempt, _ *[]Report) { a.Excluded, a.NoOwnWrites = nil, true }, ErrNotProven},
		"C has no report":   {func(a *Attempt, r *[]Report) { *r, a.NoOwnWrites = slices.Delete(*r, 1, 2), true }, ErrNotProven},
		"C's disk has a mark": {func(a *Attempt, r *[]Report) {
			(*r)[1].Records[0].State, (*r)[1].Disk.Mark, a.NoOwnWrites = 1, "mark", true
		}, ErrNotProven},
		"C reports to another cause": {func(a *Attempt, r *[]Report) { (*r)[1].Records[0].Promise.Term, a.NoOwnWrites = 9, true }, ErrNotProven},
	} {
		t.Run(name, func(t *testing.T) {
			a, reports := base()
			c.change(&a, &reports)
			var said []record.OriginCloseReport
			for _, r := range reports {
				said = append(said, r.Records...)
			}
			proven, err := LostSequencer(a, []record.Launch{launchOf(nA)}, said)
			if !errors.Is(err, c.want) || (len(proven) == 1) != (c.want == nil) || c.want == ErrNotProven && errors.Is(err, ErrOwnWrites) {
				t.Fatalf("S4 has %v, %v", proven, err)
			}
			if d, err := decides(t, a, reports); err != nil || d.Ready() != (c.want == nil) {
				t.Fatalf("%v, %+v", err, d.Blocks)
			}
		})
	}
	a, reports := base()
	if _, err := LostSequencer(a, []record.Launch{launchOf(nA), launchOf(nC)}, reports[0].Records); !errors.Is(err, ErrNotProven) {
		t.Fatalf("C is missing too: %v", err)
	}
	ofA := record.OriginCloseReport{Origin: launchOf(nA), Reporter: launchOf(nA), Promise: a.Promise, State: 3}
	if _, err := LostSequencer(a, []record.Launch{launchOf(nA)}, append(slices.Clone(reports[0].Records), ofA)); !errors.Is(err, ErrNotProven) || errors.Is(err, ErrOwnWrites) {
		t.Fatalf("A reported: %v", err)
	}
}

// What the partner kept is read from the journals, and no report can say it. A whole set stands also behind another start of B, and
// one with a frame denies the word that A had no work of its own. The reader of ordinary writes does not know what is in it, and waits.
func TestTheSetOfThePartnerGivesASequencerUp(t *testing.T) {
	for _, lives := range []bool{true, false} {
		for name, c := range map[string]struct {
			kept  KeptWord
			noOwn bool
			own   selection.OwnWrites
			want  error
		}{
			"a whole set":                              {KeptWord{Whole: true, Frames: 3}, false, selection.OwnKept, nil},
			"an empty one":                             {KeptWord{Whole: true}, false, selection.OwnKept, nil},
			"an empty one, and no clients":             {KeptWord{Whole: true}, true, selection.OwnKept, nil},
			"a set with a frame, and no clients, says": {KeptWord{Whole: true, Frames: 1}, true, 0, ErrOwnDenied},
		} {
			a, reports := newLostWorld(t, 3, nC, 2, 0, lives).without()
			a.Kept, a.NoOwnWrites = c.kept, c.noOwn
			var said []record.OriginCloseReport
			for _, r := range reports {
				said = append(said, r.Records...)
			}
			proven, err := LostSequencer(a, []record.Launch{launchOf(nA)}, said)
			if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) || err == nil && proven[0].Own != c.own {
				t.Errorf("%s, B lives %v: S4 has %v, %v", name, lives, proven, err)
			}
			if err != nil {
				continue
			}
			a.Equivalents = proven
			d, err := Decide(a, reports)
			if err != nil || !blockedBy(d, selection.ReasonOwnWrites) {
				t.Errorf("%s, B lives %v: the ordinary choice is made: %+v, %v", name, lives, d, err)
			}
		}
	}
}

package normalnode

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of slice 5c (r15-5c-mixed, 056a517f): own writes of A mixed with C's,
// first behind an open transaction, on disposable disks. The 5b handover left
// that mix untested. A test that shows a finding logs it.

func look5cOn(w *powerWorld) {
	for _, n := range w.nodes {
		n.r.roles.cfg.runs.ownWrites = true
		n.r.roles.cfg.runs.othersWrites = true
	}
}

func (w *powerWorld) recoverMixed() (*runStart, error) {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	look5cOn(w)
	return w.nodes[roleA].r.roles.recoverRuns(w.t.Context(), w.nodes[roleA].r.roles.cfg.Journals.(*SharedJournals).limits, w.authority, e)
}

func (w *powerWorld) mixedInput() origintxn.RecoverInput {
	w.t.Helper()
	in := w.othersInput(true)
	in.OwnWrites = true
	return in
}

func look5cToldA(w ownAsk) bool {
	s := w.status()
	return w.err == nil && s.State == origin.Replied && s.Result != nil && s.Denied == nil
}

// A finished chain with C's write, A's own write and a transaction: the recovery
// with both readings keeps every answered write, and the successor's image has them.
func TestLook5cAFinishedMixOfOwnWritesAndCsIsRead(t *testing.T) {
	w := newPowerWorld(t, 601, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	own := w.asks("own")
	if err := w.published(own, "own"); err != nil {
		t.Fatalf("A's own write: %v", err)
	}
	if !w.work(1) {
		t.Fatal("no transaction")
	}
	if _, effect := w.toldC(w.asksOfC("four")); !effect {
		t.Fatal("C's second write was not answered")
	}
	w.cut(true)
	r, err := origintxn.Recover(w.mixedInput())
	if err != nil {
		t.Fatalf("the recovery of the finished mix: %v", err)
	}
	if len(r.OwnWrites()) != 1 || !r.OwnWrites()[0].Commit || len(r.OthersWrites()) != 2 {
		t.Fatalf("own %+v others %+v", r.OwnWrites(), r.OthersWrites())
	}
	start, err := w.recoverMixed()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	names := namesOf(start)
	for _, name := range []string{"three", "own", "four"} {
		if !slices.Contains(names, name) {
			t.Fatalf("the successor's image has %v, without %q", names, name)
		}
	}
}

func look5cOpenMix(t *testing.T, at int) (w *powerWorld, open, more bool) {
	t.Helper()
	w = newPowerWorld(t, 602, vfs.Lose)
	look5cOn(w)
	if !w.begin() {
		t.Fatal("dark")
	}
	p := w.power[roleA]
	p.mu.Lock()
	p.at = p.syncs + at
	p.mu.Unlock()
	w.work(1)
	if !w.dark() {
		return w, false, false
	}
	w.net.lose.set(nil)
	w.cut(true)
	r, err := origintxn.Recover(w.mixedInput())
	if err != nil {
		return w, false, true
	}
	return w, slices.ContainsFunc(r.Transactions(), func(x origintxn.RecoveredTransaction) bool { return x.Outcome == nil && !x.Commit }), true
}

// Mix A's own write behind a taken-back open transaction with C's writes, on
// disks. An answered write is never lost in silence: the next recovery reads it,
// or it is refused by a name.
func TestLook5cOwnWritesOfABehindAnOpenTransactionMixedWithCs(t *testing.T) {
	var w *powerWorld
	for at, open, more := 1, false, true; !open; at++ {
		if !more {
			t.Fatal("no cut leaves a transaction without a COMMIT decision")
		}
		w, open, more = look5cOpenMix(t, at)
	}
	look5cOn(w)
	cWait := w.takenBack()
	if s, effect := w.toldC(cWait); !effect {
		t.Fatalf("C's write that waited was not answered: %+v", s)
	}
	cFour := w.asksOfC("four")
	if _, effect := w.toldC(cFour); !effect {
		t.Fatal("C's write behind the taken-back run was not answered")
	}
	w.net.lose.set(nil) // B's word may come again; A's own write needs B
	w.net.carriers[roleB].TellOrder()
	w.net.settle()
	t.Logf("after B's word: blocked=%v carrierA=%v carrierB=%v", w.closure().machine.RunsBlocked(), w.net.carriers[roleA].LastError(), w.net.carriers[roleB].LastError())
	own := w.asks("own")
	toldOwn := look5cToldA(own)
	st := own.status()
	t.Logf("A's own write behind the taken-back run: told=%v err=%v state=%v grant=%v result=%v denied=%+v shows=%v", toldOwn, own.err, st.State, st.Grant, st.Result, st.Denied, w.shows("own"))
	if toldOwn && !w.shows("own") {
		t.Fatal("A was told that its own write is done, and the view does not show it")
	}
	w.net.lose.set(nil)
	w.cut(true)
	look5cHoldMix(t, w, own, toldOwn, cFour)
}

func look5cHoldMix(t *testing.T, w *powerWorld, own ownAsk, toldOwn bool, cFour record.UUID) {
	t.Helper()
	r, err := origintxn.Recover(w.mixedInput())
	if err != nil {
		if !strings.Contains(err.Error(), "own write") && !strings.Contains(err.Error(), "ordinary") && !strings.Contains(err.Error(), "open transaction") {
			t.Fatalf("the mix was refused without a name of the write or the open transaction: %v", err)
		}
		t.Logf("recovery refused the mix: toldOwn=%v err=%v", toldOwn, err)
		if _, effect := w.toldC(cFour); effect && strings.Contains(err.Error(), "own write") {
			t.Fatalf("C was told that its write is done, and the recovery is refused for A's own write behind the open transaction: %v", err)
		}
	} else {
		if toldOwn && !slices.ContainsFunc(r.OwnWrites(), func(x origintxn.OwnWrite) bool { return x.Operation == own.operation && x.Commit }) {
			t.Fatalf("A was told that its own write is done, and the recovery read %+v", r.OwnWrites())
		}
		if len(r.OthersWrites()) < 2 {
			t.Fatalf("C's writes: %+v", r.OthersWrites())
		}
	}
	start, startErr := w.recoverMixed()
	if startErr != nil {
		if err == nil {
			t.Fatalf("the recovery read the mix, and the successor was refused: %v", startErr)
		}
		t.Logf("the successor of the mix: %v", startErr)
		return
	}
	names := namesOf(start)
	for _, name := range []string{"three", "four"} {
		if !slices.Contains(names, name) {
			t.Fatalf("C was answered, and the successor's image has %v without %q", names, name)
		}
	}
	if toldOwn && !slices.Contains(names, "own") {
		t.Fatalf("A was told that its own write is done, and the successor's image has %v", names)
	}
	t.Logf("mix: toldOwn=%v names=%v own=%+v others=%d", toldOwn, names, r.OwnWrites(), len(r.OthersWrites()))
}

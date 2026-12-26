package normalnode

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Slice 5b of r15 (part 10 of the transactions, item 3): the successor's view over a
// history with ordinary writes of other origins.

// recoverOthers recovers on A for the successor with the reading of the others' writes
// switched on. What the recovery asks to keep goes to w.kept, as a successor would keep it.
func (w *powerWorld) recoverOthers() (*runStart, error) {
	w.t.Helper()
	w.lineage = append(w.lineage, w.authority)
	defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
	e, err := w.evidence(w.t.Context(), w.authority)
	if err != nil {
		w.t.Fatal(err)
	}
	a := w.nodes[roleA].r.roles
	a.cfg.runs.othersWrites = true
	defer func() { a.cfg.runs.othersWrites = false }()
	return a.recoverRuns(w.t.Context(), a.cfg.Journals.(*SharedJournals).limits, w.authority, e)
}

// namesOf are the names in the first image of what start would serve, sorted.
func namesOf(start *runStart) []string {
	var names []string
	for _, x := range start.history.Images()[0].Image.Entries {
		names = append(names, x.Name)
	}
	slices.Sort(names)
	return names
}

// An answered write of C is in the view that the successor begins with, once, beside what
// the transactions before and behind it made. (Until slice 5b such a history was refused,
// fsservice.ErrOthersWritesRead: TestNoSuccessorBeginsOverAnothersWriteYet.)
func TestTheSuccessorsViewHasAnAnsweredWriteOfAnotherOrigin(t *testing.T) {
	w := newPowerWorld(t, 580, vfs.Lose)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	if !w.work(1) {
		t.Fatal("no transaction behind C's write")
	}
	w.cut(true)
	without, err := w.recoverOwn()
	if err == nil {
		t.Fatalf("without the reading a successor begins over C's write: %v", namesOf(without))
	}
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	names := namesOf(start)
	if n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != "three" })); n != 1 {
		t.Fatalf("the view has C's write %d times: %v", n, names)
	}
	// In the one order: C's write stands between the transactions, as it was granted.
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		t.Fatal(err)
	}
	effects := r.Effects()
	at := slices.IndexFunc(effects, func(e origintxn.Effect) bool { return e.Transaction == nil })
	if at <= 0 || at == len(effects)-1 || len(effects) != len(names) {
		t.Fatalf("C's write is at %d of %d effects, and the view has %v", at, len(effects), names)
	}
}

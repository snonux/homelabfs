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

// Answered writes of C are in the view that the successor begins with, each once, in the one
// order with the transaction between them. (Until slice 5b such a history was refused,
// fsservice.ErrOthersWritesRead.)
func TestTheSuccessorsViewHasAnAnsweredWriteOfAnotherOrigin(t *testing.T) {
	w := newPowerWorld(t, 580, vfs.Lose)
	if !w.begin() {
		t.Fatal("dark")
	}
	if _, effect := w.toldC(w.asksOfC("three")); !effect {
		t.Fatal("C's client was not answered")
	}
	if !w.work(1) {
		t.Fatal("no transaction behind C's write")
	}
	if _, effect := w.toldC(w.asksOfC("four")); !effect {
		t.Fatal("C's client was not answered for its second write")
	}
	w.cut(true)
	if without, err := w.recoverOwn(); err == nil {
		t.Fatalf("without the reading a successor begins over C's writes: %v", namesOf(without))
	}
	start, err := w.recoverOthers()
	if err != nil {
		t.Fatalf("the successor: %v", err)
	}
	names := namesOf(start)
	for _, name := range []string{"three", "four"} {
		if n := len(slices.DeleteFunc(slices.Clone(names), func(s string) bool { return s != name })); n != 1 {
			t.Fatalf("the view has C's write %q %d times: %v", name, n, names)
		}
	}
	// In the one order: the transaction stands between C's writes, as they were granted.
	r, err := origintxn.Recover(w.othersInput(true))
	if err != nil {
		t.Fatal(err)
	}
	effects := r.Effects()
	if len(effects) != 3 || effects[0].Other == nil || effects[1].Transaction == nil || effects[2].Other == nil {
		t.Fatalf("the effects are %+v, and the view has %v", effects, names)
	}
	for _, e := range []origintxn.Effect{effects[0], effects[2]} {
		if e.Other.Origin != w.nodes[roleC].launch || !e.Other.Commit {
			t.Fatalf("an effect of C: %+v", e.Other)
		}
	}
	if effects[0].Other.Serial >= effects[2].Other.Serial {
		t.Fatalf("C's writes are at serials %d and %d", effects[0].Other.Serial, effects[2].Other.Serial)
	}
}

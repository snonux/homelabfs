package transition

import (
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Every launch that ran an attempt against the authority counts, also one whose log a person moved away. Those against
// another authority do not, and damage is no empty answer.
func TestLaunchesOfTheAttempts(t *testing.T) {
	w := newWorld(t)
	ctx, old, other := t.Context(), fill[record.Hash](0x61), fill[record.Hash](0x62)
	a1, a2, a3 := testAttempt, fill[record.UUID](0x21), fill[record.UUID](0x22)
	life3 := record.Launch{Node: nodeX, Incarnation: fill[record.UUID](0x53)}
	begin := func(id record.UUID, by record.Launch, pred record.Hash, supersedes ...record.UUID) {
		h := testHeader(TriggerSequencer)
		h.Predecessors, h.Supersedes = []record.Hash{pred}, supersedes
		if _, err := w.store.Create(ctx, id, by, h); err != nil {
			t.Fatal(err)
		}
	}
	is := func(what string, pred record.Hash, want ...record.Launch) {
		t.Helper()
		got, err := w.store.Launches(ctx, volA, pred)
		if err != nil || len(got) != len(want) || slices.ContainsFunc(want, func(l record.Launch) bool { return !slices.Contains(got, l) }) {
			t.Fatalf("%s: %v %v", what, got, err)
		}
	}
	is("nothing yet", old)
	begin(a1, life3, other)
	begin(a2, launch1, old, a1)
	begin(a3, launch2, old, a2)
	is("two", old, launch1, launch2)
	is("the other authority", other, life3)
	if err := w.disk.Mkdir(ctx, w.store.root()+"/attempts/"+fill[record.UUID](0x23).String(), 0o700); err != nil {
		t.Fatal(err)
	}
	is("a directory without a record", old, launch1, launch2)
	name := w.store.attemptDir(a2) + "/" + recordName(1)
	if err := w.disk.Rename(ctx, name, w.store.attemptDir(a2)+"/strange"); err != nil {
		t.Fatal(err)
	}
	damage := new(DamagedLog)
	if got, err := w.store.Launches(ctx, volA, old); !errors.As(err, &damage) || damage.Dir != w.store.attemptDir(a2) {
		t.Fatal(got, err)
	}
	if err := w.disk.Unlink(ctx, w.store.attemptDir(a2)+"/strange"); err != nil {
		t.Fatal(err)
	}
	is("its log is gone", old, launch1, launch2)
}

// The pair of an attempt stays in its first record, for whoever has lost the log of the asks. A log without one is as before,
// and a launch that is none is refused before anything is written.
func TestLaunchesOfThePair(t *testing.T) {
	w := newWorld(t)
	ctx, old := t.Context(), fill[record.Hash](0x61)
	h := testHeader(TriggerSequencer)
	h.Predecessors = []record.Hash{old}
	b, c := record.Launch{Node: nodeX, Incarnation: fill[record.UUID](0x53)}, record.Launch{Node: nodeX, Incarnation: fill[record.UUID](0x54)}
	if _, err := w.store.Create(ctx, testAttempt, launch1, h, b, record.Launch{Node: nodeX}); err == nil {
		t.Fatal("half a launch")
	}
	if _, owned, err := w.store.Owner(ctx, volA); owned || err != nil {
		t.Fatal(owned, err)
	}
	if _, err := w.store.Create(ctx, testAttempt, launch1, h, b, c, b); err != nil {
		t.Fatal(err)
	}
	again, err := NewStore(w.disk, w.store.cluster)
	if err != nil {
		t.Fatal(err)
	}
	got, err := again.Launches(ctx, volA, old)
	if err != nil || len(got) != 3 || !slices.Contains(got, b) || !slices.Contains(got, c) || !slices.Contains(got, launch1) {
		t.Fatal(got, err)
	}
	if got, err = again.Launches(ctx, volA, fill[record.Hash](0x62)); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

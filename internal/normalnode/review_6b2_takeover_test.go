package normalnode

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Review of r15 slice 6b2, over the disks of real nodes.

// An authority that was never installed anywhere has a record: A kept it and died before it served.
// A later list without it is refused, whatever else is handed in, and one with it goes on.
func TestReview6b2AnAuthorityThatNeverServedStaysInTheList(t *testing.T) {
	w := newPowerWorld(t, 651, vfs.Lose)
	d := newTakeoverDisks(w)
	if !w.begin() || !w.work(1) {
		t.Fatal("dark")
	}
	w.cut(false)
	gone := errors.New("A's power is gone")
	d.before = func(role int) (keepstore.Backend, error) {
		if role == roleA {
			return nil, gone
		}
		return d.disks[role], nil
	}
	never := w.authority
	if err := w.nodes[roleA].r.Install(never); !errors.Is(err, gone) {
		t.Fatal(err)
	}
	d.before = nil
	if _, ok := d.has(roleB, never); !ok {
		t.Fatal("B's disk has no record")
	}
	w.cut(true) // the lineage has not got never: it was not installed on any node
	w.authority.RegistryRevision++
	w.authority.ManifestVersion++
	w.authority.Volumes[0].Epoch++
	err := w.nodes[roleA].r.Install(w.authority)
	if !errors.Is(err, keepstore.ErrDiffer) {
		t.Fatalf("a list without it: %v", err)
	}
	for _, says := range []string{"that the control root ever decided", "may be kept already"} {
		if !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "Nothing was written") {
			t.Errorf("the refusal does not say %q: %v", says, err)
		}
	}
	w.lineage = append(w.lineage, never)
	if !w.begin() || !w.work(2) {
		t.Fatal("dark")
	}
	a, okA := d.has(roleA, w.authority)
	if !okA || len(a.Predecessors) != 2 {
		t.Fatalf("%v, %d authorities before", okA, len(a.Predecessors))
	}
	w.cut(true)
	w.finish()
}

// A list lacked an authority that never wrote anything, and the authority that began from it ended
// before its first grant, so no grant rests on that list. Its record does, and every later list that
// names the missing one is refused, for good. Without the records the same recovery goes on. (Once
// there is a chosen grant the recovery itself refuses the other list: the grant names the history.)
func TestReview6b2AShortListIsKeptForGood(t *testing.T) {
	for _, records := range []bool{true, false} {
		w := newPowerWorld(t, 652, vfs.Lose)
		if records {
			newTakeoverDisks(w)
		}
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		w.cut(true)
		never := w.authority // the control root has it, and no node ever installed it
		w.authority.RegistryRevision++
		w.authority.ManifestVersion++
		w.authority.Volumes = slices.Clone(w.authority.Volumes)
		w.authority.Volumes[0].Epoch++
		w.lineage = append(w.lineage, w.authority)
		if err := w.nodes[roleA].r.Install(w.authority); err != nil { // a list without it; it ends before its first grant
			t.Fatal(err)
		}
		w.cut(true)
		w.lineage = slices.Insert(w.lineage, 1, never) // from now on it is named
		w.lineage = append(w.lineage, w.authority)
		err := w.nodes[roleA].r.Install(w.authority)
		if records != errors.Is(err, keepstore.ErrDiffer) || !records && err != nil {
			t.Fatalf("records %v: %v", records, err)
		}
		if !records {
			continue
		}
		w.lineage = w.lineage[:len(w.lineage)-1]
		w.cut(true) // a new launch, and one more authority, do not help
		if err := w.nodes[roleA].r.Install(w.authority); !errors.Is(err, keepstore.ErrDiffer) {
			t.Fatalf("the next authority: %v", err)
		}
	}
}

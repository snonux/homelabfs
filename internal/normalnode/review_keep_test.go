package normalnode

import (
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/origintxn/keepstore"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reviewCopy is the disk as it is now, for a disk that comes back older.
func reviewCopy(t *testing.T, from *vfs.Simulator) *vfs.Simulator {
	t.Helper()
	to, err := vfs.NewSimulator(vfs.Config{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := readEntries(t.Context(), from, dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := path.Join(dir, e.Name)
			if e.Info.Mode.IsDir() {
				if err := to.Mkdir(t.Context(), name, 0o700); err != nil {
					t.Fatal(err)
				}
				walk(name)
				continue
			}
			f, err := from.Open(t.Context(), name, os.O_RDONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			raw := make([]byte, e.Info.Size)
			if n, err := f.ReadAt(t.Context(), raw, 0); n != len(raw) {
				t.Fatal(err)
			}
			g, err := to.Open(t.Context(), name, os.O_WRONLY|os.O_CREATE, 0o600)
			if err == nil {
				_, err = g.WriteAt(t.Context(), raw, 0)
			}
			if err = errors.Join(err, g.Close(), f.Close()); err != nil {
				t.Fatal(err)
			}
		}
	}
	walk(".")
	return to
}

// A recovery that is refused must leave nothing behind that refuses the next one. A's disk is
// not handed in and C's comes back older than an answered write, so nothing names the write:
// the recovery is refused for A's ledger, and asks for the disk. Behind it every disk is
// handed in, whole, with what the store has by then. Only A keeps; B is asked all the same.
func TestReviewARefusedRecoveryDoesNotStandInTheWay(t *testing.T) {
	for _, role := range []int{roleA, roleB} {
		w := newPowerWorld(t, 611, vfs.Lose)
		if !w.begin() || !w.work(1) {
			t.Fatal("dark")
		}
		old := reviewCopy(t, w.disks[roleC])
		if _, effect := w.toldC(w.asksOfC("three")); !effect {
			t.Fatal("C's client was not answered")
		}
		w.cut(false)
		store, err := vfs.NewSimulator(vfs.Config{Seed: 1})
		if err != nil {
			t.Fatal(err)
		}
		recovered := func(whole bool) (*runStart, error) {
			w.lineage = append(w.lineage, w.authority)
			defer func() { w.lineage = w.lineage[:len(w.lineage)-1] }()
			e, err := w.evidence(t.Context(), w.authority)
			if err != nil {
				t.Fatal(err)
			}
			if !whole {
				e.Disks[roleC].Root = old
				e.Disks = slices.Delete(e.Disks, roleA, roleA+1)
			}
			e.Copies = append(e.Copies, readKept(t, store)...)
			e.Keep = func(ctx context.Context, c []origintxn.Equivalent) error {
				return keptOn(t, store, func(s *keepstore.Store) error { return s.Keep(ctx, c) })
			}
			s := w.nodes[role].r.roles
			s.cfg.runs.othersWrites = true
			defer func() { s.cfg.runs.othersWrites = false }()
			return s.recoverRuns(t.Context(), s.cfg.Journals.(*SharedJournals).limits, w.authority, e)
		}
		if _, err := recovered(false); !errors.Is(err, fsapi.Unavailable) || !strings.Contains(err.Error(), "nobody has the ledger of A") {
			t.Fatalf("role %d, without A's disk: %v", role, err)
		}
		places, copies := look5b0Places(readKept(t, store))
		start, err := recovered(true)
		if err != nil {
			t.Errorf("role %d: the refused recovery kept %d places and %d copies, and with every disk whole the next is refused: %v", role, len(places), len(copies), err)
			continue
		}
		if !slices.Contains(namesOf(start), "three") {
			t.Errorf("role %d: C's answered write is not in the view: %v", role, namesOf(start))
		}
	}
}

// Why B keeps nothing by itself, and A's records go to B's disk instead: say A recovers over
// every disk and reads C's COMMIT, and B recovers over a disk of C without the choice and
// reads nothing. If each kept its own place, the next recovery would get both, the lower
// place would stand, and it would read nothing, without an error, though A's store has the
// copy with the COMMIT.
func TestReviewTwoStoresThatKeptOtherPlaces(t *testing.T) {
	w, in, _, ofA := look5b0Alone(t, 571)
	lost, ok := w.withoutCsChoice()
	if !ok {
		t.Fatal("C's journal has no choice")
	}
	a, errA := origintxn.Recover(in)
	b, errB := origintxn.Recover(lost)
	if err := errors.Join(errA, errB); err != nil {
		t.Fatal(err)
	}
	if a.Baseline() == b.Baseline() {
		t.Fatal("two histories with one baseline: nothing tells A that B kept another one")
	}
	if got, err := look5aRead(look5b0With(in, ofA...)); got != "COMMIT" {
		t.Fatalf("with A's store: %s (%v)", got, err)
	}
	got, err := look5aRead(look5b0With(in, append(slices.Clone(ofA), b.Volatile()...)...))
	if got == "nothing" {
		t.Log("with both stores the next recovery reads nothing behind A's COMMIT, without an error")
	} else {
		t.Logf("cured: with both stores: %s (%v)", got, err)
	}
}

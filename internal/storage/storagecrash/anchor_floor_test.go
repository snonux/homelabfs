package storagecrash

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/index"
	"git.buetow.org/homelabfs/internal/storage"
)

// Cure of N7 (review of rc5, round 2): a start that accepts a journal whose first trim
// lost its commit writes the floor that this journal has, before it serves.
// TestRC5Review2AfterFirstTrimLostThenKill has the kill that needs it.

// keptMarks reads the record of a stopped volume.
func keptMarks(t *testing.T, v volume) (epoch, floor, next uint64) {
	t.Helper()
	ix, err := index.OpenBolt(filepath.Join(workspaceDir(v.Base, latestWorkspace(v.Base)), "data", "index.db"), index.BoltOptions{Layout: index.V2, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	var raw []byte
	if err = ix.View(func(r index.Reader) (e error) { raw, _, e = r.Get(index.Meta, index.StateKey); return }); err != nil {
		t.Fatal(err)
	}
	rec, err := index.DecodeCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Epoch, storage.MarkSequence(rec.Floor), storage.MarkSequence(rec.NextFloor)
}

// nothingToRedo is a volume that lost the commit of its first trim, and whose record
// names the last frame of the journal.
func nothingToRedo(t *testing.T) (volume, map[string][]byte) {
	t.Helper()
	for seed := uint64(8); seed < 20; seed++ {
		v := format(t, t.TempDir())
		v.Reuse, v.Trim = true, true
		for _, m := range grow(t, "a", v, seed, 90, map[string][]byte{}) {
			if !m.firstTrimLost() || lastFrame(t, m.v).seq != m.through {
				continue
			}
			for _, name := range journalFiles(t, m.v) {
				if last := lastOf(name); last != 0 && last <= m.next {
					if err := os.Remove(journalPath(m.v, name)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if firstOf(t, journalFiles(t, m.v)[0]) == m.next+1 {
				return m.v, m.want
			}
		}
	}
	t.Fatal("fixture: no such moment")
	return volume{}, nil
}

// TestFirstTrimLostTakesFloor: the floor is durable before the first command, with
// both keys, also when the redo has nothing to commit. It is next_floor, and stays.
func TestFirstTrimLostTakesFloor(t *testing.T) {
	for name, make := range map[string]func(*testing.T) (volume, map[string][]byte){
		"redo":            func(t *testing.T) (volume, map[string][]byte) { return lostCommit(t, true) },
		"nothing to redo": nothingToRedo,
	} {
		t.Run(name, func(t *testing.T) {
			lost, want := make(t)
			epoch, floor, next := keptMarks(t, lost)
			if floor != 0 || next == 0 {
				t.Fatalf("fixture: floor %d, next_floor %d", floor, next)
			}
			for _, on := range []bool{false, true} {
				v := copyVolume(t, lost)
				v.Trim = on
				n, err := reopenReuse(t, v, false)
				if err != nil {
					t.Fatal(err)
				}
				rec := n.service.Status().Catalog // the last record that is durable
				if got := storage.MarkSequence(rec.Floor); got != next || rec.Epoch <= epoch {
					t.Errorf("trim=%v: it serves with floor %d in record %d, want %d in one after %d", on, got, rec.Epoch, next, epoch)
				}
				if first := firstOf(t, journalFiles(t, v)[0]); first != next+1 {
					t.Errorf("trim=%v: the start dropped frames up to %d", on, first)
				}
				n.close()
				startsAndServes(t, v, false, want, "the next start")
				startsAndServes(t, v, true, want, "the one after")
			}
		})
	}
}

// TestNoFloorWithoutProof: a refused journal leaves the record as it was, and a whole
// one gives none, although its record names a next_floor.
func TestNoFloorWithoutProof(t *testing.T) {
	lost, _ := lostCommit(t, true)
	files := journalFiles(t, lost)
	if len(files) < 2 {
		t.Fatalf("fixture: %v", files)
	}
	if err := os.Remove(journalPath(lost, files[0])); err != nil {
		t.Fatal(err)
	}
	epoch, floor, next := keptMarks(t, lost)
	requireRefused(t, lost, "frames above next_floor are gone")
	if e, f, n := keptMarks(t, lost); e != epoch || f != floor || n != next {
		t.Errorf("the refused start wrote record %d with floor %d", e, f)
	}

	v := format(t, t.TempDir())
	v.Reuse, v.Trim = true, true
	for _, m := range grow(t, "a", v, 8, 90, map[string][]byte{}) {
		if m.firstTrimLost() && firstOf(t, journalFiles(t, m.v)[0]) == 1 {
			m.v.Trim = false
			startsAndServes(t, m.v, false, m.want, "a whole journal")
			if _, f, _ := keptMarks(t, m.v); f != 0 {
				t.Errorf("a whole journal got floor %d", f)
			}
			return
		}
	}
	t.Fatal("fixture: no whole journal with a next_floor")
}

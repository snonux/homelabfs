package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// createdThenCut applies the creation of a new object of the kind after the
// kept checkpoint, lets the store end without a commit, changes the
// object's identity.json at path p as a cut would (plant), and reopens it
// ready to redo that creation. With trim the kept record names a floor.
// It returns the creation and the identity file as the creation wrote it.
func createdThenCut(t *testing.T, trim bool, kind fsapi.Kind, plant func(f *fixture, p string, raw []byte)) (*fixture, Operation, string, []byte) {
	t.Helper()
	const id = 30
	f := reuseOSFixture(t)
	f.config.Trim, f.store.config.Trim = trim, trim
	f.apply(f.create("a", fsapi.Regular, commitObject))
	for k := uint64(1); k <= 3; k++ {
		commitAt(t, f, 10*k, 10*k+5, k+1)
	}
	create := f.create("x", kind, objectID(id))
	f.apply(create)
	if err := f.store.Abandon(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(f.dataDir, objectPath(objectID(id)), "identity.json")
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	plant(f, p, raw)
	reopenForRedo(f, objectID(id))
	return f, create, p, raw
}

// reopenForRedo reopens the abandoned store of f, ready to redo the creation
// of id at frame 36.
func reopenForRedo(f *fixture, id fsapi.ObjectID) {
	t, trim := f.t, f.config.Trim
	t.Helper()
	s, rec, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if (MarkSequence(rec.Floor) != 0) != trim {
		t.Fatalf("floor %d with trim %v", MarkSequence(rec.Floor), trim)
	}
	f.store = s
	plan := RedoPlan{Frames: 1, End: RedoEnd{Sequence: 36}, Objects: map[fsapi.ObjectID]*PlanObject{id: {Create: 36, Reclaim: -1}}}
	if err = s.BeginRedo(t.Context(), plan); err != nil {
		t.Fatalf("begin redo: %v", err)
	}
}

// identityStates are what an identity.json can look like at a start. A cut
// before its fsync leaves the unfinished ones; the others are damage.
var identityStates = []struct {
	name       string
	unfinished bool
	change     func(p string, raw []byte) error
}{
	{"empty", true, func(p string, _ []byte) error { return os.Truncate(p, 0) }},
	{"one byte", true, func(p string, _ []byte) error { return os.Truncate(p, 1) }},
	{"all but one byte", true, func(p string, raw []byte) error { return os.Truncate(p, int64(len(raw)-1)) }},
	{"missing", true, func(p string, _ []byte) error { return os.Remove(p) }},
	{"directory missing", true, func(p string, _ []byte) error { return os.RemoveAll(filepath.Dir(p)) }},
	{"whole", true, func(string, []byte) error { return nil }},
	{"other contents", false, func(p string, raw []byte) error {
		return os.WriteFile(p, bytes.Replace(raw, []byte("OBJECT"), []byte("0BJECT"), 1), 0o600)
	}},
	{"short with a wrong byte", false, func(p string, raw []byte) error { return os.WriteFile(p, append(bytes.Clone(raw[:20]), '#'), 0o600) }},
	{"short, then zeros", false, func(p string, raw []byte) error {
		return errors.Join(os.Truncate(p, 20), os.Truncate(p, int64(len(raw))))
	}},
	{"longer", false, func(p string, raw []byte) error { return os.WriteFile(p, append(bytes.Clone(raw), '\n'), 0o600) }},
	{"empty with another mode", false, func(p string, _ []byte) error { return errors.Join(os.Truncate(p, 0), os.Chmod(p, 0o640)) }},
	{"empty with a second link", false, func(p string, _ []byte) error {
		return errors.Join(os.Truncate(p, 0), os.Link(p, p+"-2"))
	}},
}

// TestRedoFinishesAnIdentity (task 4d5): a cut between the creation of an
// object's identity.json and its fsync leaves it unfinished, and the frame
// of that creation is in the suffix. The redo finishes the file, with Trim
// off and on; a file that is no beginning of what it writes is refused and
// stays as it is.
func TestRedoFinishesAnIdentity(t *testing.T) {
	for _, trim := range []bool{false, true} {
		for _, kind := range []fsapi.Kind{fsapi.Regular, fsapi.Directory, fsapi.Symlink} {
			for _, c := range identityStates {
				t.Run(fmt.Sprintf("trim=%v/kind=%d/%s", trim, kind, c.name), func(t *testing.T) {
					var planted []byte
					f, create, p, raw := createdThenCut(t, trim, kind, func(_ *fixture, p string, raw []byte) {
						if err := c.change(p, raw); err != nil {
							t.Fatal(err)
						}
						planted, _ = os.ReadFile(p)
					})
					err := f.store.ApplyAt(t.Context(), create, journalMark(f, 36, 5))
					got, readErr := os.ReadFile(p)
					if !c.unfinished {
						if err == nil || readErr != nil || !bytes.Equal(got, planted) {
							t.Fatalf("damage not refused or changed: %v, %v, %q was %q", err, readErr, got, planted)
						}
						return
					}
					if err != nil || readErr != nil || !bytes.Equal(got, raw) {
						t.Fatalf("not finished: %v, %v, %q want %q", err, readErr, got, raw)
					}
					if err = f.store.RecoverDone(t.Context()); err != nil {
						t.Fatal(err)
					}
				})
			}
		}
	}
}

// TestOnlyTheRedoFinishesAnIdentity: a file found by a creation that is no
// redo was not left by that creation, so also an empty one is refused.
func TestOnlyTheRedoFinishesAnIdentity(t *testing.T) {
	f, create, _, _ := createdThenCut(t, false, fsapi.Regular, func(*fixture, string, []byte) {})
	if err := f.store.ApplyAt(t.Context(), create, journalMark(f, 36, 5)); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecoverDone(t.Context()); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.dataDir, objectPath(objectID(31)))
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "identity.json"), nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Apply(t.Context(), f.create("y", fsapi.Regular, objectID(31))); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("a creation that is no redo took an empty identity: %v", err)
	}
}

// TestRedoLeavesAnOlderIdentity: the redo writes no identity of an object
// that the checkpoint holds, however it looks.
func TestRedoLeavesAnOlderIdentity(t *testing.T) {
	for _, trim := range []bool{false, true} {
		var old string
		f, create, _, _ := createdThenCut(t, trim, fsapi.Regular, func(f *fixture, p string, _ []byte) {
			old = filepath.Join(f.dataDir, objectPath(commitObject), "identity.json")
			if err := errors.Join(os.Truncate(old, 0), os.Truncate(p, 0)); err != nil {
				t.Fatal(err)
			}
		})
		if err := f.store.ApplyAt(t.Context(), create, journalMark(f, 36, 5)); err != nil {
			t.Fatal(err)
		}
		if err := f.store.RecoverDone(t.Context()); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(old); err != nil || info.Size() != 0 {
			t.Fatalf("trim %v: the redo changed an identity older than the checkpoint: %v, %v", trim, info, err)
		}
	}
}

// TestRedoRefusesToCreateAnOlderObject: the catalog of the checkpoint is
// what proves that a creation is new. A frame that creates an object it
// holds is refused before any file is touched.
func TestRedoRefusesToCreateAnOlderObject(t *testing.T) {
	var old string
	f, _, _, _ := createdThenCut(t, true, fsapi.Regular, func(f *fixture, _ string, _ []byte) {
		old = filepath.Join(f.dataDir, objectPath(commitObject), "identity.json")
		if err := os.Truncate(old, 0); err != nil {
			t.Fatal(err)
		}
	})
	if err := f.store.ApplyAt(t.Context(), f.create("z", fsapi.Regular, commitObject), journalMark(f, 36, 5)); err == nil {
		t.Fatal("the redo created an object of the checkpoint again")
	}
	if info, err := os.Stat(old); err != nil || info.Size() != 0 {
		t.Fatalf("the refused creation changed the identity: %v, %v", info, err)
	}
}

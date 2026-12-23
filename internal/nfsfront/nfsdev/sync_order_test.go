package nfsdev

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/failpoint"
	"git.buetow.org/homelabfs/internal/nfsbudget"
)

// watchSyncs replaces syncDir by one that records the directories and runs
// at before the real sync. The tests that use it do not run in parallel.
func watchSyncs(t *testing.T, at func(dir string) error) *[]string {
	t.Helper()
	var dirs []string
	real := syncDir
	t.Cleanup(func() { syncDir = real })
	syncDir = func(dir string) error {
		dirs = append(dirs, dir)
		if err := at(dir); err != nil {
			return err
		}
		return real(dir)
	}
	return &dirs
}

// TestInitSyncsDirectory (task dc5): Init syncs the volume's directory
// after the manifest is written whole, then the parent, and reports a
// failed sync.
func TestInitSyncsDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "vol")
	dirs := watchSyncs(t, func(d string) error {
		if d == dir {
			_, err := readManifest(dir)
			return err
		}
		return nil
	})
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if want := []string{dir, parent}; !slices.Equal(*dirs, want) {
		t.Fatalf("synced %v, want %v", *dirs, want)
	}
	injected := errors.New("injected")
	for _, fail := range []string{filepath.Join(parent, "vol2"), parent} {
		dir := filepath.Join(parent, "vol2")
		watchSyncs(t, func(d string) error {
			if d == fail {
				return injected
			}
			return nil
		})
		if err := Init(t.Context(), dir, 0o755); !errors.Is(err, injected) {
			t.Fatalf("a failed sync of %s: %v", fail, err)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
}

// TestReusePointerSyncOrder (task dc5): the workspace's directories are
// synced before the pointer names it, and workspaces/ after.
func TestReusePointerSyncOrder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vol")
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(dir, "workspaces")
	dirs := watchSyncs(t, func(d string) error {
		name, err := readReusePointer(dir)
		if err == nil && (name != "") != (d == ws) {
			t.Errorf("pointer %q at the sync of %s", name, d)
		}
		return err
	})
	v, err := OpenReusing(t.Context(), dir, nfsbudget.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	name, err := readReusePointer(dir)
	if err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(ws, name)
	if want := []string{filepath.Join(base, "data"), filepath.Join(base, "journal"), filepath.Join(base, "progress"), base, ws}; !slices.Equal(*dirs, want) {
		t.Fatalf("synced %v, want %v", *dirs, want)
	}
}

// TestFailedReusePointerKeepsJournal (task dc5): an open that cannot write
// the pointer fails, trims nothing and lets go of the volume, so the next
// open in the same process works.
func TestFailedReusePointerKeepsJournal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vol")
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	history(t, dir, OpenWithBudget, 10)
	before := sourceFiles(t, dir)
	reg, ctl := failpoint.NewForTesting()
	injected := errors.New("injected")
	if _, err := ctl.Enable(failpoint.NFSDevReusePointer, failpoint.Rule{Action: failpoint.ReturnError, Err: injected}); err != nil {
		t.Fatal(err)
	}
	if v, err := openTrimmed(t, dir, reg); v != nil || !errors.Is(err, injected) {
		t.Fatalf("open: %v, %v", v, err)
	}
	if name, err := readReusePointer(dir); name != "" || err != nil {
		t.Fatalf("pointer %q, %v after a failed open", name, err)
	}
	for _, p := range before {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("trimmed without a pointer: %v", err)
		}
	}
	v, err := openTrimmed(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkKept(t, v)
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestReuseDanglingPointer (task 9c5, spec Durability): REUSE is a link to nothing.
// It once counted as no pointer, and a start then built a new workspace and
// published over the link. Now each start refuses and leaves workspaces/ alone.
func TestReuseDanglingPointer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vol")
	if err := Init(t.Context(), dir, 0o755); err != nil {
		t.Fatal(err)
	}
	history(t, dir, OpenReusing, 0)
	pointer := filepath.Join(dir, "workspaces", reusePointer)
	kept, err := os.ReadFile(pointer)
	if err = errors.Join(err, os.Remove(pointer), os.Symlink("nowhere", pointer)); err != nil {
		t.Fatal(err)
	}
	for _, trim := range []bool{false, true} {
		v, err := OpenReusing(t.Context(), dir, nfsbudget.Default())
		if trim {
			v, err = openTrimmed(t, dir, nil)
		}
		if err == nil {
			t.Fatal(errors.Join(errors.New("started over a dangling pointer"), v.Close()))
		}
		if to, err := os.Readlink(pointer); to != "nowhere" || err != nil {
			t.Fatalf("the pointer is %q, %v", to, err)
		}
		if all, err := os.ReadDir(filepath.Dir(pointer)); len(all) != 2 || err != nil {
			t.Fatalf("%d entries in workspaces, %v", len(all), err)
		}
	}
	if err = errors.Join(os.Remove(pointer), os.WriteFile(pointer, kept, 0o600)); err != nil {
		t.Fatal(err)
	}
	v, err := OpenReusing(t.Context(), dir, nfsbudget.Default())
	if err != nil {
		t.Fatal(err)
	}
	checkKept(t, v)
	if err = v.Close(); err != nil {
		t.Fatal(err)
	}
}

package oldspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/oldspace/oldspacetest"
	"git.buetow.org/homelabfs/internal/vfs"
)

const volume = "aaaaaaaa-0000-4000-8000-000000000001"

func id(n int) string { return fmt.Sprintf("bbbbbbbb-0000-4000-8000-%012d", n) }

func noPause(context.Context, time.Duration) error { return nil }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func put(t *testing.T, f FS, name string) {
	t.Helper()
	must(t, vfs.PublishFile(t.Context(), f, name+".new", name, []byte("contents of "+name), nil))
}

func mkdir(t *testing.T, f FS, name string) {
	t.Helper()
	must(t, f.Mkdir(t.Context(), name, 0o700))
	must(t, f.SyncDir(t.Context(), path.Dir(name)))
}

// workspace makes one as a start does, with files in it, durably.
func workspace(t *testing.T, f FS, name string, files int) {
	t.Helper()
	mkdir(t, f, name)
	must(t, Mark(t.Context(), f, volume, name))
	fill(t, f, name, files)
}

func fill(t *testing.T, f FS, name string, files int) {
	t.Helper()
	for _, p := range parts {
		mkdir(t, f, path.Join(name, p))
		put(t, f, path.Join(name, p, "format.json"))
	}
	mkdir(t, f, path.Join(name, "data", "objects"))
	for i := range files {
		o := path.Join(name, "data", "objects", fmt.Sprint(i))
		mkdir(t, f, o)
		put(t, f, path.Join(o, "identity.json"))
	}
}

// tree is every name below dir, with the contents of the files.
func tree(t *testing.T, f FS, dir string) (all []string) {
	t.Helper()
	d, err := f.OpenDir(t.Context(), dir)
	must(t, err)
	page, err := d.ReadDir(t.Context(), vfs.MaxReadDir)
	if err != nil && len(page) == vfs.MaxReadDir {
		t.Fatal(err)
	}
	must(t, d.Close())
	for _, e := range page {
		name := path.Join(dir, e.Name)
		if e.Info.Mode.IsDir() {
			all = append(append(all, name), tree(t, f, name)...)
			continue
		}
		raw, err := read(t.Context(), f, name)
		must(t, err)
		all = append(all, name+"="+string(raw))
	}
	slices.Sort(all)
	return all
}

func below(all []string, name string) (some []string) {
	for _, s := range all {
		if s == name || strings.HasPrefix(s, name+"/") {
			some = append(some, s)
		}
	}
	return some
}

// sweep removes all that List says may go.
func sweep(ctx context.Context, f FS, serving string) error {
	old, _, err := List(ctx, f, volume, serving)
	for _, name := range old {
		if err == nil {
			_, err = Remove(ctx, f, volume, name, noPause)
		}
	}
	return err
}

// The power goes at each single change from the pointer to the last removal, and what was not
// synced is lost, kept or a mixture. There is always a proven workspace, whole; what has no
// marker is as it was; and after the cut the same steps end the work.
func TestPowerCutAtEachStep(t *testing.T) {
	modes := []vfs.Config{{}, {DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}}
	for seed := range uint64(12) {
		modes = append(modes, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	}
	for _, mode := range modes {
		cuts := 0
		for ; cutAt(t, mode, cuts); cuts++ {
		}
		if cuts < 50 {
			t.Fatalf("only %d changes", cuts)
		}
	}
}

func cutAt(t *testing.T, mode vfs.Config, n int) (cutOff bool) {
	t.Helper()
	sim, err := vfs.NewSimulator(mode)
	must(t, err)
	proven, killed, failed, next := id(1), id(2), id(3), id(4)
	for _, w := range []string{proven, killed, failed} {
		workspace(t, sim, w, 5)
	}
	must(t, Unmark(t.Context(), sim, failed))
	must(t, Proven(t.Context(), sim, volume, proven))
	workspace(t, sim, next, 5)
	before := tree(t, sim, ".")
	c := oldspacetest.New(sim, n)
	start := func(f FS) error {
		if err := Proven(t.Context(), f, volume, next); err != nil {
			return err
		}
		return sweep(t.Context(), f, next)
	}
	err = start(c)
	if cutOff = c.Off(); !cutOff {
		must(t, err)
	} else if !errors.Is(err, oldspacetest.ErrCut) {
		t.Fatal(err)
	}
	sim.Crash()
	last, _, err := look(t.Context(), sim, volume)
	if err != nil || last != proven && last != next {
		t.Fatalf("cut %d: LAST is %q: %v", n, last, err)
	}
	after := tree(t, sim, ".")
	for _, whole := range []string{last, next, failed} {
		if !slices.Equal(below(before, whole), below(after, whole)) {
			t.Fatalf("cut %d: %s changed: %q", n, whole, below(after, whole))
		}
	}
	// The next start, before it has a workspace of its own, and then this one again.
	must(t, sweep(t.Context(), sim, ""))
	if last == proven && len(below(tree(t, sim, "."), proven)) == 0 {
		t.Fatalf("cut %d: the only proven workspace went", n)
	}
	if last == next {
		must(t, start(sim))
		for _, w := range []string{proven, killed} {
			if left := below(tree(t, sim, "."), w); len(left) > 1 { // an empty directory may stay
				t.Fatalf("cut %d: %q is left", n, left)
			}
		}
	}
	return cutOff
}

// What stays, and that not a name of it changes. A real directory: the simulator has no links.
func TestWhatStays(t *testing.T) {
	now := id(9)
	for _, tc := range []struct {
		name string
		do   func(*testing.T, FS, string)
		why  string
	}{
		{"no marker", func(t *testing.T, f FS, dir string) { must(t, Unmark(t.Context(), f, id(1))) }, "no marker"},
		{"marker of another volume", func(t *testing.T, f FS, dir string) { must(t, Mark(t.Context(), f, id(7), id(1))) }, "another workspace"},
		{"a copy", func(t *testing.T, f FS, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, id(1), Marker), markerOf(volume, id(2)), 0o600))
		}, "another workspace"},
		{"torn marker", func(t *testing.T, f FS, dir string) {
			must(t, os.Truncate(filepath.Join(dir, id(1), Marker), 20))
		}, "another workspace"},
		{"marker is a link", func(t *testing.T, f FS, dir string) {
			m := filepath.Join(dir, id(1), Marker)
			must(t, os.Rename(m, filepath.Join(dir, "elsewhere")))
			must(t, os.Symlink(filepath.Join(dir, "elsewhere"), m))
		}, "marker"},
		{"a person's file", func(t *testing.T, f FS, dir string) { put(t, f, path.Join(id(1), "notes")) }, "notes in it"},
		{"a person's name", func(t *testing.T, f FS, dir string) {
			must(t, f.Rename(t.Context(), id(1), "saved"))
		}, "not one that a start gives"},
		{"a link inside", func(t *testing.T, f FS, dir string) {
			must(t, os.Symlink("/etc", filepath.Join(dir, id(1), "data", "objects", "3", "etc")))
		}, ""},
		{"no pointer", func(t *testing.T, f FS, dir string) { must(t, f.Unlink(t.Context(), Pointer)) }, "no start is known"},
		{"the pointer names nothing", func(t *testing.T, f FS, dir string) { must(t, os.RemoveAll(filepath.Join(dir, now))) }, ""},
		{"a torn pointer", func(t *testing.T, f FS, dir string) { must(t, os.Truncate(filepath.Join(dir, Pointer), 9)) }, ""},
		{"a trimmed volume", func(t *testing.T, f FS, dir string) { put(t, f, "REUSE") }, ""},
		{"a dangling REUSE", func(t *testing.T, f FS, dir string) { must(t, os.Symlink("nothing", filepath.Join(dir, "REUSE"))) }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			f, err := vfs.NewOS(t.Context(), dir)
			must(t, err)
			defer func() { _ = f.Close() }()
			workspace(t, f, id(1), 5)
			workspace(t, f, now, 5)
			must(t, Proven(t.Context(), f, volume, now))
			tc.do(t, f, dir)
			names := func() (all []string) {
				must(t, filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error { all = append(all, p); return err }))
				return all
			}
			before := names()
			old, kept, listErr := List(t.Context(), f, volume, "")
			t.Log(old, kept, listErr)
			if tc.why != "" && !slices.ContainsFunc(kept, func(k Kept) bool { return strings.Contains(k.Why, tc.why) }) {
				t.Errorf("want %q", tc.why)
			}
			if _, err := Remove(t.Context(), f, volume, id(1), noPause); err == nil {
				t.Error("it was removed")
			}
			if !slices.Equal(before, names()) {
				t.Errorf("changed: %q", names())
			}
		})
	}
}

func TestListOfAnotherStart(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	must(t, err)
	workspace(t, sim, id(1), 1)
	workspace(t, sim, id(2), 1)
	must(t, Proven(t.Context(), sim, volume, id(1)))
	if old, _, err := List(t.Context(), sim, volume, id(2)); err == nil {
		t.Fatalf("LAST names another one than the caller's, and %v may go", old)
	}
	if _, err := Remove(t.Context(), sim, volume, id(1), noPause); err == nil {
		t.Fatal("what LAST names was removed")
	}
}

// The removal pauses after each step, and ends at the next name once it is told to.
func TestRemoveInSteps(t *testing.T) {
	sim, err := vfs.NewSimulator(vfs.Config{})
	must(t, err)
	workspace(t, sim, id(1), 200)
	workspace(t, sim, id(2), 1)
	must(t, Proven(t.Context(), sim, volume, id(2)))
	ctx, cancel := context.WithCancel(t.Context())
	pauses := 0
	if _, err := Remove(ctx, sim, volume, id(1), func(context.Context, time.Duration) error {
		if pauses++; pauses == 9 {
			cancel()
		}
		return nil
	}); !errors.Is(err, context.Canceled) || pauses != 9 {
		t.Fatal(pauses, err)
	}
	gone, err := Remove(t.Context(), sim, volume, id(1), noPause)
	must(t, err)
	if left := below(tree(t, sim, "."), id(1)); len(left) != 0 || gone.Files == 0 || gone.Bytes == 0 {
		t.Fatal(left, gone)
	}
}

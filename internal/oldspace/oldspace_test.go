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

// workspace makes one as a start does that is killed before it serves, with files in it, durably.
func workspace(t *testing.T, f FS, name string, files int) {
	t.Helper()
	mkdir(t, f, name)
	must(t, Mark(t.Context(), f, volume, name))
	fill(t, f, name, files)
}

// ended makes one that served, and stopped cleanly or was killed.
func ended(t *testing.T, f FS, name string, cleanly bool) {
	t.Helper()
	workspace(t, f, name, 5)
	must(t, Serves(t.Context(), f, name))
	if cleanly {
		must(t, StoppedCleanly(t.Context(), f, name))
	}
}

func fill(t *testing.T, f FS, name string, files int) {
	t.Helper()
	for _, p := range parts {
		mkdir(t, f, path.Join(name, p))
		if p != sign {
			put(t, f, path.Join(name, p, "format.json"))
		}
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
		file, err := f.Open(t.Context(), name, os.O_RDONLY, 0)
		raw, err := contents(t.Context(), file, err)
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

// sweep removes all that List says may go, as for a start without room.
func sweep(ctx context.Context, f FS, serving string) error {
	p, err := List(ctx, f, volume, serving)
	for _, w := range slices.Concat(p.Free, p.Killed) {
		if err == nil {
			_, err = Remove(ctx, f, volume, w.ID, noPause)
		}
	}
	return err
}

// unmarked is all without the markers, whose names change.
func unmarked(all []string) (some []string) {
	for _, s := range all {
		if !slices.ContainsFunc(states, func(state string) bool { return strings.Contains(s, "/"+state+"=") }) {
			some = append(some, s)
		}
	}
	return some
}

// The power goes at each single change from the pointer to the last removal, and what was not
// synced is lost, kept or a mixture. There is always a proven workspace, whole; what has no
// marker is as it was; one that lost anything says that its removal began; and after the cut the
// same steps end the work. All that also on a disk that refuses the rename to REMOVING.
func TestPowerCutAtEachStep(t *testing.T) {
	modes := []vfs.Config{{}, {DataLoss: vfs.Keep, NamespaceLoss: vfs.Keep}}
	for seed := range uint64(12) {
		modes = append(modes, vfs.Config{Seed: seed, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})
	}
	for _, full := range []bool{false, true} {
		for _, mode := range modes {
			cuts := 0
			for ; cutAt(t, mode, cuts, full); cuts++ {
			}
			if cuts < 50 {
				t.Fatalf("only %d changes", cuts)
			}
		}
	}
}

// begunIfSmaller requires that w is whole, or says that its removal began, or is an empty rest.
func begunIfSmaller(t *testing.T, sim FS, before []string, w string) {
	t.Helper()
	after := below(tree(t, sim, "."), w)
	if len(after) <= 1 || slices.Equal(unmarked(below(before, w)), unmarked(after)) {
		return
	}
	if have, err := inspect(t.Context(), sim, volume, w); err != nil || have.State != Removing {
		t.Fatalf("a part of %s went and it says %q, %v: %q", w, have.State, err, after)
	}
}

func cutAt(t *testing.T, mode vfs.Config, n int, full bool) (cutOff bool) {
	t.Helper()
	sim, err := vfs.NewSimulator(mode)
	must(t, err)
	older, proven, killed, failed, next := id(5), id(1), id(2), id(3), id(4)
	ended(t, sim, older, false)
	ended(t, sim, proven, true)
	must(t, Proven(t.Context(), sim, volume, proven))
	for _, w := range []string{killed, failed} {
		workspace(t, sim, w, 5)
	}
	must(t, Unmark(t.Context(), sim, failed))
	workspace(t, sim, next, 5)
	before := tree(t, sim, ".")
	var disk FS = sim
	if full {
		disk = oldspacetest.Full{FS: sim}
	}
	c := oldspacetest.New(disk, n)
	start := func(f FS) error {
		if err := Proven(t.Context(), f, volume, next); err != nil {
			return err
		}
		if w, err := inspect(t.Context(), f, volume, next); err != nil || w.State == Starting {
			if err := errors.Join(err, Serves(t.Context(), f, next)); err != nil {
				return err
			}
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
	named, _, err := look(t.Context(), sim, volume)
	last := named.ID
	if err != nil || last != proven && last != next {
		t.Fatalf("cut %d: LAST is %q: %v", n, last, err)
	}
	after := tree(t, sim, ".")
	for _, whole := range []string{last, next, failed} {
		if !slices.Equal(unmarked(below(before, whole)), unmarked(below(after, whole))) {
			t.Fatalf("cut %d: %s changed: %q", n, whole, below(after, whole))
		}
	}
	for _, w := range []string{older, proven, killed} {
		begunIfSmaller(t, sim, before, w)
	}
	// The next start, before it has a workspace of its own, and then this one again.
	must(t, sweep(t.Context(), disk, ""))
	if last == proven && len(below(tree(t, sim, "."), proven)) == 0 {
		t.Fatalf("cut %d: the only proven workspace went", n)
	}
	if last == next {
		must(t, start(disk))
		for _, w := range []string{older, proven, killed} {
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
			must(t, os.WriteFile(filepath.Join(dir, id(1), Starting), note{1, markerKind, volume, id(2), 1}.bytes(), 0o600))
		}, "another workspace"},
		{"torn marker", func(t *testing.T, f FS, dir string) {
			must(t, os.Truncate(filepath.Join(dir, id(1), Starting), 20))
		}, "another workspace"},
		{"marker is a link", func(t *testing.T, f FS, dir string) {
			m := filepath.Join(dir, id(1), Starting)
			must(t, os.Rename(m, filepath.Join(dir, "elsewhere")))
			must(t, os.Symlink(filepath.Join(dir, "elsewhere"), m))
		}, "marker"},
		{"one byte more", func(t *testing.T, f FS, dir string) {
			raw := note{1, markerKind, volume, id(1), 7}.bytes()
			must(t, os.WriteFile(filepath.Join(dir, id(1), Starting), append(raw, ' '), 0o600))
		}, "another workspace"},
		{"two markers", func(t *testing.T, f FS, dir string) {
			must(t, os.WriteFile(filepath.Join(dir, id(1), Stopped), note{1, markerKind, volume, id(1), 1}.bytes(), 0o600))
		}, "two markers"},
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
			p, listErr := List(t.Context(), f, volume, "")
			t.Log(p, listErr)
			if tc.why != "" && !slices.ContainsFunc(p.Kept, func(k Kept) bool { return strings.Contains(k.Why, tc.why) }) {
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
	if p, err := List(t.Context(), sim, volume, id(2)); err == nil {
		t.Fatalf("LAST names another one than the caller's, and %v may go", p)
	}
	if _, err := Remove(t.Context(), sim, volume, id(1), noPause); err == nil {
		t.Fatal("what LAST names was removed")
	}
}

// How a removal begins when the disk refuses the rename.
func TestRemovalWithoutTheRename(t *testing.T) {
	set := func(t *testing.T) *vfs.Simulator {
		sim, err := vfs.NewSimulator(vfs.Config{})
		must(t, err)
		ended(t, sim, id(1), true)
		workspace(t, sim, id(2), 1)
		must(t, Proven(t.Context(), sim, volume, id(2)))
		return sim
	}
	t.Run("it goes", func(t *testing.T) {
		sim := set(t)
		_, err := Remove(t.Context(), oldspacetest.Full{FS: sim}, volume, id(1), noPause)
		must(t, err)
		if left := below(tree(t, sim, "."), id(1)); len(left) != 0 {
			t.Fatal(left)
		}
	})
	t.Run("something is in progress", func(t *testing.T) {
		sim := set(t)
		put(t, sim, path.Join(id(1), sign, "notes"))
		before := tree(t, sim, ".")
		if _, err := Remove(t.Context(), oldspacetest.Full{FS: sim}, volume, id(1), noPause); err == nil {
			t.Error("removed")
		}
		if after := tree(t, sim, "."); !slices.Equal(before, after) {
			t.Fatalf("%q", after)
		}
	})
	t.Run("the index outlives the objects", func(t *testing.T) {
		sim := set(t)
		put(t, sim, path.Join(id(1), "data", "index.db"))
		seen := false
		for n := 0; ; n++ {
			if _, err := Remove(t.Context(), oldspacetest.New(oldspacetest.Full{FS: sim}, 3), volume, id(1), noPause); err == nil || n > 200 {
				break
			}
			names := below(tree(t, sim, "."), id(1))
			has := func(s string) bool {
				return slices.ContainsFunc(names, func(n string) bool { return strings.Contains(n, s) })
			}
			if has("/objects") && !has("index.db") {
				t.Fatalf("%q", names)
			}
			seen = seen || has("index.db") && !has("/objects")
		}
		if !seen {
			t.Error("this shows nothing")
		}
	})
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

// What the end of each workspace means for the others. The starts are numbered from 1; s
// stopped cleanly, k was killed while it served, p was killed before that, r is a removal that
// was cut. With serving the last one is the caller's.
func TestHowTheyEnded(t *testing.T) {
	for _, tc := range []struct {
		ends               string
		last               int
		serving            bool
		free, killed, kept string
		unknown            bool
	}{
		{ends: "ss", last: 2, free: "1"},
		{ends: "sk", last: 2, serving: true, free: "1"},
		{ends: "kk", last: 2, serving: true, kept: "1"},
		{ends: "kk", last: 2, killed: "1"},
		{ends: "ks", last: 2, free: "1"},
		{ends: "ksk", last: 3, serving: true, free: "12"},
		{ends: "kpk", last: 3, serving: true, free: "2", kept: "1"},
		{ends: "kkkkk", last: 5, serving: true, free: "123", kept: "4"},
		{ends: "kkskk", last: 5, serving: true, free: "123", kept: "4"},
		{ends: "kkskk", last: 5, free: "123", killed: "4"},
		{ends: "skp", last: 2, free: "13"},
		{ends: "krk", last: 3, killed: "1", free: "2"},
		// Start 2 served, and could not write LAST (review of fl5, F2).
		{ends: "ss", last: 1, unknown: true},
		{ends: "sk", last: 1, unknown: true},
		{ends: "sspp", last: 1, unknown: true},
		{ends: "sss", last: 3, serving: true, free: "12"},
	} {
		t.Run(fmt.Sprintf("%s last %d serving %v", tc.ends, tc.last, tc.serving), func(t *testing.T) {
			sim, err := vfs.NewSimulator(vfs.Config{})
			must(t, err)
			for i, end := range tc.ends {
				w := id(9 - i) // the names say nothing about the order
				if end == 's' || end == 'k' {
					ended(t, sim, w, end == 's')
				} else {
					workspace(t, sim, w, 1)
				}
				if end == 'r' {
					must(t, rename(t.Context(), sim, w, Starting, Removing))
				}
				if i+1 == tc.last {
					must(t, Proven(t.Context(), sim, volume, w))
				}
			}
			serving := ""
			if tc.serving {
				serving = id(9 - tc.last + 1)
			}
			p, err := List(t.Context(), sim, volume, serving)
			if (err != nil) != tc.unknown {
				t.Fatal(p, err)
			}
			numbers := func(ws []Workspace) (s string) {
				for _, w := range ws {
					s += fmt.Sprint(w.Number)
				}
				return s
			}
			kept := ""
			for _, k := range p.Kept {
				w, err := inspect(t.Context(), sim, volume, k.Name)
				must(t, err)
				kept += fmt.Sprint(w.Number)
			}
			if numbers(p.Free) != tc.free || numbers(p.Killed) != tc.killed || kept != tc.kept {
				t.Fatalf("%+v", p)
			}
		})
	}
}

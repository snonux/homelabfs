//go:build linux || freebsd

package vfs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Tasks oc5 and ad5: what the path walk of OS.Open and OS.Stat costs, and what a
// cheaper one would. Until 2027-01-01 OS looked every component up from the root again, so a
// name of d components cost d(d-1)/2 + (d-1) directory opens for Stat and d
// more opens for Open. Now it goes down once. The walkers below exist only in this test: they are the
// alternatives docs/spec/Local-io.md ("Cost of the path walk") compares.

// walker opens or stats a regular file below a root directory.
type walker interface {
	open(name string) error // opens and closes the file
	stat(name string) error
}

func lstatAt(dir int, name string) (unix.Stat_t, error) {
	var st unix.Stat_t
	err := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	return st, err
}

func openDirAt(dir int, name string) (int, error) {
	st, err := lstatAt(dir, name)
	if err != nil {
		return -1, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return -1, syscall.ENOTDIR
	}
	return unix.Openat(dir, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// lookLast finishes both alternatives: the file is checked, and opened if
// open is set, relative to its parent directory.
func lookLast(dir int, base string, open bool) error {
	st, err := lstatAt(dir, base)
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return syscall.EINVAL
	}
	if !open {
		return nil
	}
	fd, err := unix.Openat(dir, base, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	return unix.Close(fd)
}

// osWalker is the backend as it is.
type osWalker struct{ s *OS }

func (w osWalker) open(name string) error {
	f, err := w.s.Open(context.Background(), name, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return f.Close()
}

func (w osWalker) stat(name string) error {
	_, err := w.s.Stat(context.Background(), name)
	return err
}

// singleWalk checks every component as OS does, but goes down once: each
// component is looked up in the descriptor of its checked parent. It keeps no
// descriptor after the call.
type singleWalk struct{ root int }

func (w singleWalk) look(name string, open bool) error {
	parts := strings.Split(name, "/")
	dir := w.root
	defer func() {
		if dir != w.root {
			_ = unix.Close(dir)
		}
	}()
	for _, part := range parts[:len(parts)-1] {
		next, err := openDirAt(dir, part)
		if err != nil {
			return err
		}
		if dir != w.root {
			_ = unix.Close(dir)
		}
		dir = next
	}
	return lookLast(dir, parts[len(parts)-1], open)
}
func (w singleWalk) open(name string) error { return w.look(name, true) }
func (w singleWalk) stat(name string) error { return w.look(name, false) }

// keptHandle keeps the descriptor of every directory above one file. With
// check set, each use proves that every kept directory is still the one its
// name leads to; without it the kept parent is used as it is.
type keptHandle struct {
	dirs  []int // dirs[0] is the root
	names []string
	ids   []Identity
	check bool
}

func identityOf(st unix.Stat_t) Identity {
	return Identity{Device: uint64(st.Dev), File: uint64(st.Ino)}
}

func newKeptHandle(tb testing.TB, root int, dir string, check bool) *keptHandle {
	tb.Helper()
	w := &keptHandle{dirs: []int{root}, check: check}
	for _, part := range strings.Split(dir, "/") {
		parent := w.dirs[len(w.dirs)-1]
		st, err := lstatAt(parent, part)
		if err != nil {
			tb.Fatal(err)
		}
		fd, err := openDirAt(parent, part)
		if err != nil {
			tb.Fatal(err)
		}
		tb.Cleanup(func() { _ = unix.Close(fd) })
		w.dirs, w.names, w.ids = append(w.dirs, fd), append(w.names, part), append(w.ids, identityOf(st))
	}
	return w
}

func (w *keptHandle) look(name string, open bool) error {
	for i := 0; w.check && i < len(w.names); i++ {
		st, err := lstatAt(w.dirs[i], w.names[i])
		if err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFDIR || identityOf(st) != w.ids[i] {
			return fs.ErrInvalid
		}
	}
	return lookLast(w.dirs[len(w.dirs)-1], filepath.Base(name), open)
}
func (w *keptHandle) open(name string) error { return w.look(name, true) }
func (w *keptHandle) stat(name string) error { return w.look(name, false) }

// walkers makes name below a new root and returns the root's host path and
// the four ways to reach the file.
func walkers(tb testing.TB, name string) (string, map[string]walker) {
	tb.Helper()
	root := tb.TempDir()
	if err := os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o700); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0o600); err != nil {
		tb.Fatal(err)
	}
	s, err := NewOS(context.Background(), root)
	if err != nil {
		tb.Fatal(err)
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = errors.Join(s.Close(), unix.Close(fd)) })
	return root, map[string]walker{"os": osWalker{s}, "single-walk": singleWalk{fd},
		"kept-checked": newKeptHandle(tb, fd, filepath.Dir(name), true), "kept-unchecked": newKeptHandle(tb, fd, filepath.Dir(name), false)}
}

// TestOpenSeesChangedPath changes a directory above a file after the file was
// reached once. OS must answer from the path as it is now; the test reddens
// if OS ever answers from a directory that its name no longer leads to. It also
// shows that a kept directory handle without a check fails this, so
// such a handle must never replace the walk.
func TestOpenSeesChangedPath(t *testing.T) {
	const name = "segments/volume/owner/open.hfj"
	at := func(root string, parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	for _, c := range []struct {
		name   string
		change func(root string) error
		want   error
	}{
		{"renamed away", func(root string) error {
			return os.Rename(at(root, "segments/volume"), at(root, "segments/aside"))
		}, fs.ErrNotExist},
		{"replaced by an empty directory", func(root string) error {
			return errors.Join(os.Rename(at(root, "segments/volume"), at(root, "segments/aside")), os.MkdirAll(at(root, "segments/volume/owner"), 0o700))
		}, fs.ErrNotExist},
		{"replaced by a symlink to itself", func(root string) error {
			return errors.Join(os.Rename(at(root, "segments/volume"), at(root, "segments/aside")), os.Symlink("aside", at(root, "segments/volume")))
		}, syscall.ELOOP},
		{"parent replaced by a symlink", func(root string) error {
			return errors.Join(os.Rename(at(root, "segments/volume/owner"), at(root, "aside")), os.Symlink("../../aside", at(root, "segments/volume/owner")))
		}, syscall.ELOOP},
		{"replaced by a file", func(root string) error {
			return errors.Join(os.Rename(at(root, "segments/volume"), at(root, "segments/aside")), os.WriteFile(at(root, "segments/volume"), nil, 0o600))
		}, syscall.EINVAL},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, all := walkers(t, name)
			for kind, w := range all {
				if err := errors.Join(w.open(name), w.stat(name)); err != nil {
					t.Fatalf("%s before the change: %v", kind, err)
				}
			}
			if err := c.change(root); err != nil {
				t.Fatal(err)
			}
			for kind, w := range all {
				checkChanged(t, kind, "open", w.open(name), c.want)
				checkChanged(t, kind, "stat", w.stat(name), c.want)
			}
		})
	}
}

// checkChanged judges one look after a change. The exact error is a contract
// of OS only.
func checkChanged(t *testing.T, kind, op string, err, want error) {
	t.Helper()
	switch {
	case kind == "os" && !errors.Is(err, want):
		t.Errorf("OS %s after the change: %v, want %v", op, err, want)
	case kind == "kept-unchecked" && err != nil:
		t.Errorf("unchecked kept handle %s: %v; it was expected to miss the change", op, err)
	case kind != "kept-unchecked" && err == nil:
		t.Errorf("%s %s reached the file of a directory its name no longer leads to", kind, op)
	}
}

// An error names the path below the root, not below the directory that the walk stood in, and no call leaves a directory open.
func TestWalkNamesAndCloses(t *testing.T) {
	root, _ := walkers(t, "a/b/c/file")
	ctx := t.Context()
	s, err := NewOS(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := errors.Join(os.Symlink("b", filepath.Join(root, "a/link")), unix.Mkfifo(filepath.Join(root, "a/b/fifo"), 0o600)); err != nil {
		t.Fatal(err)
	}
	open := func(flag int) func(string) error {
		return func(name string) error {
			f, err := s.Open(ctx, name, flag, 0o600)
			if err == nil {
				err = f.Close()
			}
			return err
		}
	}
	stat := func(name string) error { _, err := s.Stat(ctx, name); return err }
	openDir := func(name string) error {
		d, err := s.OpenDir(ctx, name)
		if err == nil {
			err = d.Close()
		}
		return err
	}
	syncDir := func(name string) error { return s.SyncDir(ctx, name) }
	next := func() int { // the lowest free descriptor
		fd, err := unix.Open(root, unix.O_RDONLY|unix.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		_ = unix.Close(fd)
		return fd
	}
	before := next()
	for _, c := range []struct {
		what, name, at string
		do             func(string) error
		want           error
	}{
		{"open", "a/b/c/file", "", open(os.O_RDWR), nil},
		{"create", "a/b/c/new", "", open(os.O_RDWR | os.O_CREATE | os.O_EXCL), nil},
		{"create again", "a/b/c/new", "a/b/c/new", open(os.O_RDWR | os.O_CREATE | os.O_EXCL), fs.ErrExist},
		{"open", "a/b/c/none", "a/b/c/none", open(os.O_RDONLY), fs.ErrNotExist},
		{"open", "a/none/c/file", "a/none", open(os.O_RDWR | os.O_CREATE), fs.ErrNotExist},
		{"open", "a/link/c/file", "a/link", open(os.O_RDONLY), syscall.ELOOP},
		{"open", "a/b/c/file/x", "a/b/c/file", open(os.O_RDONLY), syscall.EINVAL},
		{"open", "a/b/fifo", "a/b/fifo", open(os.O_RDONLY), syscall.EINVAL},
		{"open", "a/b/c", "a/b/c", open(os.O_RDONLY), syscall.EINVAL},
		{"stat", "a/b/c/file", "", stat, nil},
		{"stat", ".", "", stat, nil},
		{"stat", "a/b/c/none", "a/b/c/none", stat, fs.ErrNotExist},
		{"stat", "a/link", "a/link", stat, syscall.ELOOP},
		{"opendir", "a/b/c", "", openDir, nil},
		{"opendir", ".", "", openDir, nil},
		{"opendir", "a/b/c/file", "a/b/c/file", openDir, syscall.ENOTDIR},
		{"syncdir", "a/b/c", "", syncDir, nil},
		{"syncdir", ".", "", syncDir, nil},
		{"syncdir", "a/b/c/file", "a/b/c/file", syncDir, syscall.ENOTDIR},
	} {
		err := c.do(c.name)
		var at *fs.PathError
		if !errors.Is(err, c.want) || c.want != nil && (!errors.As(err, &at) || at.Path != c.at) {
			t.Errorf("%s %s: %v, want %v at %q", c.what, c.name, err, c.want, c.at)
		}
		if after := next(); after != before {
			t.Fatalf("%s %s leaves something open: descriptor %d, before %d", c.what, c.name, after, before)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stat("a/b"); !errors.Is(err, fs.ErrClosed) {
		t.Errorf("behind Close: %v", err)
	}
}

// BenchmarkPathWalk measures one Open+Close and one Stat by each walker, for
// the two path shapes a small write uses. It works in TMPDIR, so TMPDIR on a
// ZFS dataset measures ZFS.
func BenchmarkPathWalk(b *testing.B) {
	id := "/11111111-1111-4111-8111-111111111111"
	for _, shape := range []struct{ name, path string }{
		{"journal-7", "segments" + id + id + id + "/e00000000000000000001/owner/00000000000000000001-open.hfj"},
		{"payload-4", "objects/11" + id + "/payload"},
	} {
		_, all := walkers(b, shape.path)
		for _, kind := range []string{"os", "single-walk", "kept-checked", "kept-unchecked"} {
			benchLook(b, shape.name+"/open/"+kind, shape.path, all[kind].open)
			benchLook(b, shape.name+"/stat/"+kind, shape.path, all[kind].stat)
		}
	}
}

func benchLook(b *testing.B, name, path string, look func(string) error) {
	b.Run(name, func(b *testing.B) {
		for b.Loop() {
			if err := look(path); err != nil {
				b.Fatal(err)
			}
		}
	})
}

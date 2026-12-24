package vfs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
	"testing"
)

// linkBackend is what the test of Link needs of both backends.
type linkBackend interface {
	FS
	Discovery
	Linker
}

func TestLink(t *testing.T) {
	sim, err := NewSimulator(Config{})
	if err != nil {
		t.Fatal(err)
	}
	disk, err := NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	for name, b := range map[string]linkBackend{"simulator": sim, "OS": disk} {
		t.Run(name, func(t *testing.T) { testLink(t, b) })
	}
}

func testLink(t *testing.T, b linkBackend) {
	ctx := t.Context()
	links := func(name string) uint64 {
		t.Helper()
		i, err := b.Stat(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return i.Links
	}
	for _, name := range []string{"a", "c"} {
		f, err := b.Open(ctx, name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Mkdir(ctx, "d", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := b.Link(ctx, "a", "b"); err != nil || links("a") != 2 || links("b") != 2 || links("c") != 1 {
		t.Fatal(err)
	}
	if err := errors.Join(b.Link(ctx, "a", "d/a"), b.Unlink(ctx, "b")); err != nil || links("a") != 2 {
		t.Fatal(err)
	}
	if err := b.Rename(ctx, "c", "a"); err != nil || links("d/a") != 1 || links("a") != 1 {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for what, err := range map[string]error{
		"over a file": b.Link(ctx, "a", "d/a"), "nothing": b.Link(ctx, "x", "y"), "a directory": b.Link(ctx, "d", "y"),
		"out of the root": b.Link(ctx, "a", "../y"), "canceled": b.Link(canceled, "a", "y"),
	} {
		if err == nil {
			t.Errorf("linked: %s", what)
		}
	}
	if err := b.Link(ctx, "a", "d/a"); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
}

func TestUnreadable(t *testing.T) {
	for _, err := range []error{syscall.EIO, &fs.PathError{Op: "read", Err: syscall.EIO}, fmt.Errorf("x: %w", errors.Join(fs.ErrInvalid, syscall.EIO))} {
		if !Unreadable(err) {
			t.Error(err)
		}
	}
	if errChecksum != 0 && !Unreadable(&fs.PathError{Op: "read", Err: errChecksum}) {
		t.Error(errChecksum)
	}
	for _, err := range []error{nil, syscall.Errno(0), errors.New("input/output error"), syscall.EACCES, syscall.EPERM, syscall.ENOENT, syscall.EINTR, syscall.ENXIO, syscall.ENOSPC, context.Canceled, fs.ErrClosed} {
		if Unreadable(err) {
			t.Error(err)
		}
	}
}

package vfs

import (
	"errors"
	"os"
	"testing"
)

// One holder at a time, also through a second root of the same tree; another
// directory is free, Close gives the lock back, and only a directory has one.
func TestLockDir(t *testing.T) {
	ctx := t.Context()
	sim, err := NewSimulator(Config{})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first, err := NewOS(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	second, err := NewOS(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	type disk interface {
		FS
		Locker
	}
	for name, d := range map[string][2]disk{"simulator": {sim, sim}, "os": {first, second}} {
		t.Run(name, func(t *testing.T) {
			f, err := d[0].Open(ctx, "file", os.O_CREATE|os.O_RDWR, 0o600)
			if err := errors.Join(err, d[0].Mkdir(ctx, "a", 0o700), d[0].Mkdir(ctx, "b", 0o700)); err != nil {
				t.Fatal(err)
			}
			_ = f.Close()
			held, err := d[0].LockDir(ctx, "a")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := d[1].LockDir(ctx, "a"); !errors.Is(err, ErrLocked) {
				t.Fatalf("a second holder: %v", err)
			}
			other, err := d[1].LockDir(ctx, "b")
			if err != nil {
				t.Fatal(err)
			}
			if err := errors.Join(other.Close(), held.Close()); err != nil {
				t.Fatal(err)
			}
			again, err := d[1].LockDir(ctx, "a")
			if err != nil {
				t.Fatalf("after Close: %v", err)
			}
			defer func() { _ = again.Close() }()
			for _, bad := range []string{"file", "missing", "../a"} {
				if _, err := d[0].LockDir(ctx, bad); err == nil || errors.Is(err, ErrLocked) {
					t.Errorf("%s: %v", bad, err)
				}
			}
		})
	}
	// A crash ends every lock, and an old lock's Close no later one.
	old, err := sim.LockDir(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	sim.Crash()
	now, err := sim.LockDir(ctx, ".")
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := sim.LockDir(ctx, "."); !errors.Is(err, ErrLocked) {
		t.Fatalf("an old lock ended a later one: %v", err)
	}
	if err := now.Close(); err != nil {
		t.Fatal(err)
	}
}

package vfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"testing"
)

func crashedFile(t *testing.T, s *Simulator, name string) string {
	t.Helper()
	f, err := s.Open(t.Context(), name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := make([]byte, 16)
	n, err := f.ReadAt(t.Context(), b, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	return string(b[:n])
}

// A crashed copy has what the crash leaves, and the disk that it is of notices nothing: neither the crash nor what is
// written to the copy later.
func TestCrashedLeavesTheDiskAsItIs(t *testing.T) {
	s, err := NewSimulator(Config{Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	write := func(on *Simulator, name, what string, sync bool) {
		t.Helper()
		f, err := on.Open(ctx, name, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		if _, err := f.WriteAt(ctx, []byte(what), 0); err != nil {
			t.Fatal(err)
		}
		if sync {
			if err := errors.Join(f.Sync(ctx), on.SyncDir(ctx, ".")); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(s, "a", "old", true)
	write(s, "a", "new", false)
	write(s, "b", "new", false)
	if err := s.Rename(ctx, "a", "c"); err != nil {
		t.Fatal(err)
	}
	lost, err := s.Crashed(Config{})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := s.Crashed(Config{DataLoss: Keep, NamespaceLoss: Keep})
	if err != nil {
		t.Fatal(err)
	}
	write(kept, "c", "xxx", true)
	for _, c := range []struct {
		of      *Simulator
		a, b, c string
	}{{lost, "old", "none", "none"}, {kept, "none", "new", "xxx"}, {s, "none", "new", "new"}} {
		if a, b, x := crashedFile(t, c.of, "a"), crashedFile(t, c.of, "b"), crashedFile(t, c.of, "c"); a != c.a || b != c.b || x != c.c {
			t.Errorf("%s %s %s, not %+v", a, b, x, c)
		}
	}
	s.Crash() // its own crash still comes out as it would have
	if a, b, x := crashedFile(t, s, "a"), crashedFile(t, s, "b"), crashedFile(t, s, "c"); a != "old" || b != "none" || x != "none" {
		t.Error("the disk after its own crash:", a, b, x)
	}
}

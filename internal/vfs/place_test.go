package vfs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

type placeBackend interface {
	FS
	Discovery
	Places
}

// Both backends give the same answers.
func TestPlace(t *testing.T) {
	ctx := t.Context()
	sim, err := NewSimulator(Config{})
	if err != nil {
		t.Fatal(err)
	}
	disk, err := NewOS(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = disk.Close() }()
	for name, b := range map[string]placeBackend{"simulator": sim, "OS": disk} {
		t.Run(name, func(t *testing.T) {
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			ok(b.Mkdir(ctx, "a", 0o700))
			ok(b.Mkdir(ctx, "a/b", 0o700))
			ok(PublishFile(ctx, b, "a/b/f.tmp", "a/b/f", []byte("text"), nil))
			root, err := b.Place(ctx)
			ok(err)
			a, err := root.Enter(ctx, "a")
			ok(err)
			in, err := a.Enter(ctx, "b")
			ok(err)
			for _, bad := range []string{".", "..", "a/b", "/a", ""} {
				if _, err := root.Enter(ctx, bad); !errors.Is(err, fs.ErrInvalid) {
					t.Errorf("Enter %q: %v", bad, err)
				}
				if err := a.Unlink(ctx, bad); !errors.Is(err, fs.ErrInvalid) {
					t.Errorf("Unlink %q: %v", bad, err)
				}
			}
			if a.Rmdir(ctx, "b") == nil || a.Unlink(ctx, "b") == nil || a.Rename(ctx, "b", "c") == nil {
				t.Error("a full directory went, or was taken for a file")
			}
			if _, err := in.Enter(ctx, "f"); err == nil {
				t.Error("a file was entered")
			}
			if _, err := a.Open(ctx, "b"); err == nil {
				t.Error("a directory was opened as a file")
			}
			ok(in.Rename(ctx, "f", "g"))
			f, err := in.Open(ctx, "g")
			ok(err)
			text := make([]byte, 4)
			_, err = f.ReadAt(ctx, text, 0)
			ok(errors.Join(err, f.Close()))
			d, err := in.OpenDir(ctx)
			ok(err)
			page, _ := d.ReadDir(ctx, 9)
			if ok(d.Close()); string(text) != "text" || len(page) != 1 || page[0].Name != "g" {
				t.Errorf("%q, %+v", text, page)
			}
			ok(in.Unlink(ctx, "g"))
			if err := in.Unlink(ctx, "g"); !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
			ok(errors.Join(in.Sync(ctx), in.Close(), a.Rmdir(ctx, "b"), a.Sync(ctx), a.Close(), root.Close()))
			if _, err := b.Stat(ctx, "a/b"); !errors.Is(err, fs.ErrNotExist) {
				t.Error(err)
			}
		})
	}
}

// An open place is where it was, whatever its path leads to by now.
func TestPlaceKeepsItsDirectory(t *testing.T) {
	base := t.TempDir()
	root, away := filepath.Join(base, "root"), filepath.Join(base, "away")
	for _, d := range []string{root, away, filepath.Join(root, "a")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(root, "a", "f"), filepath.Join(away, "f")} {
		if err := os.WriteFile(f, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := NewOS(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	top, err := b.Place(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a, err := top.Enter(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Rename(filepath.Join(root, "a"), filepath.Join(root, "b")), os.Symlink(away, filepath.Join(root, "a"))); err != nil {
		t.Fatal(err)
	}
	if err := a.Unlink(t.Context(), "f"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(away, "f")); err != nil {
		t.Fatal(err)
	}
	if _, err := top.Enter(t.Context(), "a"); err == nil {
		t.Fatal("a link was followed")
	}
	_ = errors.Join(a.Close(), top.Close())
}

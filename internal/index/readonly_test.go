package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolterrors "go.etcd.io/bbolt/errors"
)

// fileState is what a read-only open must leave as it was.
func fileState(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d %v %v %x", info.Size(), info.Mode(), info.ModTime().UnixNano(), raw)
}

// grownIndex has more pages than a new file, and its mtime is long ago.
func grownIndex(t *testing.T) (path string, raw []byte) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{Layout: V2})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 64 {
		if err = ix.Update(func(w Writer) error { return w.Put(Sum, fmt.Appendf(nil, "k%d", i), make([]byte, 2000)) }); err != nil {
			t.Fatal(err)
		}
	}
	if err = ix.Close(); err != nil {
		t.Fatal(err)
	}
	if raw, err = os.ReadFile(path); err != nil {
		t.Fatal(err)
	}
	return path, raw
}

func plantIndex(t *testing.T, path string, raw []byte) string {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := errors.Join(os.WriteFile(path, raw, 0o600), os.Chmod(path, 0o400), os.Chtimes(path, old, old)); err != nil {
		t.Fatal(err)
	}
	return fileState(t, path)
}

// TestReadOnlyChangesNothing: a file and a directory without write permission are
// enough (as root the permissions do not count, the comparison does).
func TestReadOnlyChangesNothing(t *testing.T) {
	path, raw := grownIndex(t)
	before := plantIndex(t, path, raw)
	if err := os.Chmod(filepath.Dir(path), 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(filepath.Dir(path), 0o700) }()
	ix, err := OpenBolt(path, BoltOptions{Layout: V2, ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = ix.View(func(r Reader) error {
		if v, ok, err := r.Get(Sum, []byte("k63")); err != nil || !ok || len(v) != 2000 {
			return fmt.Errorf("%d bytes, %v, %v", len(v), ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = ix.Update(func(Writer) error { return nil }); !errors.Is(err, bolterrors.ErrDatabaseReadOnly) {
		t.Fatalf("update: %v", err)
	}
	if err = ix.Close(); err != nil {
		t.Fatal(err)
	}
	if fileState(t, path) != before {
		t.Fatal("the read-only open changed the file")
	}
}

// TestReadOnlyRefusesShortFile: also with one damaged meta page, and up to one
// byte less than the high water mark needs. Exactly that size opens.
func TestReadOnlyRefusesShortFile(t *testing.T) {
	path, raw := grownIndex(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	needs, err := boltBytes(f)
	_ = f.Close()
	page := os.Getpagesize()
	if need := int(needs); err != nil || need <= 4*page || need > len(raw) {
		t.Fatalf("needs %d of %d bytes, %v", need, len(raw), err)
	}
	need := int(needs)
	for _, damaged := range []int{-1, 0, page} {
		b := append([]byte(nil), raw...)
		if damaged >= 0 {
			b[damaged+metaAt+metaBytes-1] ^= 0xff
			f, err := boltBytes(readerAt(b))
			if err != nil {
				t.Fatal(err)
			}
			need = int(f)
		}
		for _, size := range []int{0, 1, 79, 80, page, 2 * page, 4 * page, need - 1} {
			before := plantIndex(t, path+".x", b[:size])
			if _, err := OpenBolt(path+".x", BoltOptions{Layout: V2, ReadOnly: true}); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("meta %d damaged, %d bytes: %v", damaged, size, err)
			}
			if fileState(t, path+".x") != before {
				t.Fatalf("meta %d damaged, %d bytes: the refusal changed the file", damaged, size)
			}
			_ = os.Remove(path + ".x")
		}
		plantIndex(t, path+".x", b[:need])
		ix, err := OpenBolt(path+".x", BoltOptions{Layout: V2, ReadOnly: true})
		if err != nil {
			t.Fatalf("meta %d damaged, whole: %v", damaged, err)
		}
		_ = errors.Join(ix.Close(), os.Remove(path+".x"))
	}
}

type readerAt []byte

func (b readerAt) ReadAt(p []byte, at int64) (int, error) {
	return copy(p, b[at:]), nil
}

package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// impls runs a test against both implementations.
func impls(t *testing.T, fn func(t *testing.T, ix Index)) {
	t.Run("model", func(t *testing.T) { fn(t, NewModel(true)) })
	t.Run("bolt", func(t *testing.T) {
		ix, err := OpenBolt(filepath.Join(t.TempDir(), "index.db"), BoltOptions{NoSync: true})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ix.Close() })
		fn(t, ix)
	})
}

func put(t *testing.T, ix Index, kv ...string) {
	t.Helper()
	if err := ix.Update(func(w Writer) error {
		for i := 0; i < len(kv); i += 2 {
			if err := w.Put(Sum, []byte(kv[i]), []byte(kv[i+1])); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func get(t *testing.T, ix Index, k string) (string, bool) {
	t.Helper()
	var v []byte
	var ok bool
	if err := ix.View(func(r Reader) (e error) { v, ok, e = r.Get(Sum, []byte(k)); return }); err != nil {
		t.Fatal(err)
	}
	return string(v), ok
}

func scan(t *testing.T, ix Index, prefix, from string, limit int) string {
	t.Helper()
	out := ""
	if err := ix.View(func(r Reader) error {
		return r.Scan(Sum, []byte(prefix), []byte(from), limit, func(k, v []byte) error { out += fmt.Sprintf("%s=%s,", k, v); return nil })
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPutGetScanDelete(t *testing.T) {
	impls(t, func(t *testing.T, ix Index) {
		put(t, ix, "a1", "x", "b1", "y", "b2", "z", "b3", "w", "c1", "v")
		if v, ok := get(t, ix, "b2"); !ok || v != "z" {
			t.Fatalf("get b2 = %q %v", v, ok)
		}
		if _, ok := get(t, ix, "nope"); ok {
			t.Fatal("absent key found")
		}
		if got := scan(t, ix, "b", "", 10); got != "b1=y,b2=z,b3=w," {
			t.Fatalf("prefix scan %q", got)
		}
		if got := scan(t, ix, "b", "b2", 1); got != "b2=z," {
			t.Fatalf("from+limit scan %q", got)
		}
		if err := ix.Update(func(w Writer) error { return w.Delete(Sum, []byte("b2")) }); err != nil {
			t.Fatal(err)
		}
		if got := scan(t, ix, "b", "", 10); got != "b1=y,b3=w," {
			t.Fatalf("after delete %q", got)
		}
	})
}

// A failed Update changes nothing, and a reader inside an Update sees its
// own writes.
func TestUpdateIsAtomic(t *testing.T) {
	impls(t, func(t *testing.T, ix Index) {
		put(t, ix, "k", "old")
		boom := errors.New("boom")
		err := ix.Update(func(w Writer) error {
			if e := w.Put(Sum, []byte("k"), []byte("new")); e != nil {
				return e
			}
			if e := w.Put(Sum, []byte("k2"), []byte("v")); e != nil {
				return e
			}
			if v, ok, e := w.Get(Sum, []byte("k")); e != nil || !ok || string(v) != "new" {
				return fmt.Errorf("own write not visible: %q %v %v", v, ok, e)
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatal(err)
		}
		if v, _ := get(t, ix, "k"); v != "old" {
			t.Fatalf("failed update leaked %q", v)
		}
		if _, ok := get(t, ix, "k2"); ok {
			t.Fatal("failed update leaked k2")
		}
	})
}

func TestUnknownBucketRefused(t *testing.T) {
	impls(t, func(t *testing.T, ix Index) {
		err := ix.Update(func(w Writer) error { return w.Put("obj", []byte("k"), []byte("v")) })
		if !errors.Is(err, ErrBucket) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestFormatMarkerWritten(t *testing.T) {
	impls(t, func(t *testing.T, ix Index) {
		if err := ix.View(func(r Reader) error {
			v, ok, e := r.Get(Meta, FormatKey)
			if e != nil || !ok {
				return fmt.Errorf("marker %v %v", ok, e)
			}
			return V1.checkFormat(v)
		}); err != nil {
			t.Fatal(err)
		}
	})
}

// A record that fails its CRC is refused, never returned.
func TestModelCorruptRecordRefused(t *testing.T) {
	m := NewModel(false)
	put(t, m, "k", "value")
	if !m.Corrupt(Sum, []byte("k")) {
		t.Fatal("no record")
	}
	err := m.View(func(r Reader) error { _, _, e := r.Get(Sum, []byte("k")); return e })
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("get: %v", err)
	}
	err = m.View(func(r Reader) error { return r.Scan(Sum, nil, nil, 10, func(_, _ []byte) error { return nil }) })
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("scan: %v", err)
	}
}

func TestBoltCorruptRecordRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{})
	if err != nil {
		t.Fatal(err)
	}
	put(t, ix, "k", "value")
	_ = ix.Close()
	rawUpdate(t, path, func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(Sum))
		raw := append([]byte(nil), b.Get([]byte("k"))...)
		raw[0] ^= 1
		return b.Put([]byte("k"), raw)
	})
	ix, err = OpenBolt(path, BoltOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	err = ix.View(func(r Reader) error { _, _, e := r.Get(Sum, []byte("k")); return e })
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("got %v", err)
	}
}

func rawUpdate(t *testing.T, path string, fn func(*bolt.Tx) error) {
	t.Helper()
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err = db.Update(fn); err != nil {
		t.Fatal(err)
	}
}

// Another version is refused on open and the file is left as it was.
func TestBoltOtherVersionRefused(t *testing.T) {
	for name, change := range map[string]func(*bolt.Tx) error{
		"major 2": func(tx *bolt.Tx) error {
			v := V1.formatValue()
			v[len(Magic)+1] = 2
			return tx.Bucket([]byte(Meta)).Put(FormatKey, seal(Meta, FormatKey, v))
		},
		"unknown bucket": func(tx *bolt.Tx) error { _, e := tx.CreateBucket([]byte("future")); return e },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "index.db")
			ix, err := OpenBolt(path, BoltOptions{})
			if err != nil {
				t.Fatal(err)
			}
			_ = ix.Close()
			rawUpdate(t, path, change)
			before, _ := os.ReadFile(path)
			if _, err = OpenBolt(path, BoltOptions{}); !errors.Is(err, ErrVersion) {
				t.Fatalf("got %v", err)
			}
			after, _ := os.ReadFile(path)
			if string(before) != string(after) {
				t.Fatal("refused open changed the file")
			}
		})
	}
}

func TestBoltReopenKeepsRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{})
	if err != nil {
		t.Fatal(err)
	}
	put(t, ix, "k", "v")
	_ = ix.Close()
	if ix, err = OpenBolt(path, BoltOptions{}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	if v, ok := get(t, ix, "k"); !ok || v != "v" {
		t.Fatalf("got %q %v", v, ok)
	}
}

// A second open of a locked file fails within the timeout instead of hanging.
func TestBoltSecondOpenTimesOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	if _, err = OpenBolt(path, BoltOptions{Timeout: 50e6}); err == nil {
		t.Fatal("second open of a locked index succeeded")
	}
}

func TestModelRollback(t *testing.T) {
	m := NewModel(true)
	put(t, m, "a", "1")
	put(t, m, "a", "2", "b", "1")
	if err := m.Update(func(w Writer) error { return w.Delete(Sum, []byte("a")) }); err != nil {
		t.Fatal(err)
	}
	if m.Commits() != 3 {
		t.Fatalf("commits %d", m.Commits())
	}
	m.Rollback(2) // lose the last commit
	if v, _ := get(t, m, "a"); v != "2" {
		t.Fatalf("after losing last commit a=%q", v)
	}
	m.Rollback(1)
	if v, _ := get(t, m, "a"); v != "1" {
		t.Fatalf("after rollback to 1 a=%q", v)
	}
	if _, ok := get(t, m, "b"); ok {
		t.Fatal("b survived rollback")
	}
}

func TestClosedRefused(t *testing.T) {
	m := NewModel(false)
	_ = m.Close()
	if err := m.View(func(Reader) error { return nil }); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

package index

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestOpenBoltExistingWritesNothing (S5, R1): Existing opens a valid
// index without changing a byte, and refuses a missing file (creating
// none), another layout, and a file whose marker is gone.
func TestOpenBoltExistingWritesNothing(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "index.db")
	ix, err := OpenBolt(p, BoltOptions{Layout: V2})
	if err != nil {
		t.Fatal(err)
	}
	if err = ix.Update(func(w Writer) error { return w.Put(Sum, []byte("k"), []byte("v")) }); err != nil {
		t.Fatal(err)
	}
	if err = ix.Close(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p)
	ix, err = OpenBolt(p, BoltOptions{Layout: V2, Existing: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = ix.View(func(r Reader) error {
		_, ok, e := r.Get(Sum, []byte("k"))
		if !ok {
			e = errors.New("lost")
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	_ = ix.Close()
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("Existing open changed the file")
	}
	// Negative: missing file, no file created.
	missing := filepath.Join(dir, "missing.db")
	if _, err = OpenBolt(missing, BoltOptions{Layout: V2, Existing: true}); err == nil {
		t.Fatal("opened a missing index")
	}
	if _, err = os.Stat(missing); err == nil {
		t.Fatal("Existing created a file")
	}
	// Negative: a V1 file is another layout.
	v1 := filepath.Join(dir, "v1.db")
	ix, err = OpenBolt(v1, BoltOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_ = ix.Close()
	if _, err = OpenBolt(v1, BoltOptions{Layout: V2, Existing: true}); err == nil {
		t.Fatal("V2 Existing opened a V1 index")
	}
	// Negative: no format marker.
	ix, _ = OpenBolt(p, BoltOptions{Layout: V2})
	_ = ix.Update(func(w Writer) error { return w.Delete(Meta, FormatKey) })
	_ = ix.Close()
	if _, err = OpenBolt(p, BoltOptions{Layout: V2, Existing: true}); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("no marker: %v", err)
	}
}

package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

// grown makes an index with n receipts, whose values are of all lengths, some over a page.
func grown(t *testing.T, n int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{Layout: V2, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	for from := 0; from < n; from += 500 {
		if err := ix.Update(func(w Writer) error {
			for i := from; i < min(from+500, n); i++ {
				if err := w.Put(Receipts, SlotKey(uint64(i)), grownValue(i)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func grownValue(i int) []byte {
	size := i % 90
	if i%700 == 3 {
		size = 9000
	}
	return bytes.Repeat([]byte{byte(i)}, size)
}

// File gives what bbolt gives, for a bucket inside the root page, one of a single page and one
// with branches.
func TestFileReadsAsBolt(t *testing.T) {
	for _, n := range []int{0, 1, 40, 20000} {
		path := grown(t, n)
		f, err := OpenFile(path)
		if err != nil {
			t.Fatal(err)
		}
		ix, err := OpenBolt(path, BoltOptions{Layout: V2, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := ix.View(func(r Reader) error {
			for i := range n + 3 {
				want, there, err := r.Get(Receipts, SlotKey(uint64(i)))
				if err != nil || there != (i < n) {
					return fmt.Errorf("bbolt: %d: %v %w", i, there, err)
				}
				got, ok, err := f.Get(Receipts, SlotKey(uint64(i)))
				if err != nil || ok != there || !bytes.Equal(got, want) {
					return fmt.Errorf("%d of %d: %v, %d bytes for %d, %w", i, n, ok, len(got), len(want), err)
				}
			}
			want, _, err := r.Get(Meta, FormatKey)
			got, ok, err2 := f.Get(Meta, FormatKey)
			if !ok || !bytes.Equal(got, want) {
				return fmt.Errorf("the format is %q for %q", got, want)
			}
			return errors.Join(err, err2)
		}); err != nil {
			t.Fatal(err)
		}
		if blank, err := f.Blank(); err != nil || blank {
			t.Fatal(blank, err)
		}
		if _, _, err := f.Get("nothing", nil); !errors.Is(err, ErrCorrupt) {
			t.Fatal(err)
		}
		if err := errors.Join(ix.Close(), f.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

// Whatever bytes are wrong: an error, or the right value. Nothing else, and it ends.
func TestFileOfADamagedIndex(t *testing.T) {
	const n, page = 3000, 4096
	path := grown(t, n)
	good, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(5, 3))
	refused, missing, right := 0, 0, 0
	look := func(raw []byte) {
		t.Helper()
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := OpenFile(path)
		if err != nil {
			refused++
			return
		}
		defer func() { _ = f.Close() }()
		i := r.IntN(n)
		switch got, ok, err := f.Get(Receipts, SlotKey(uint64(i))); {
		case err != nil:
			refused++
		case !ok:
			missing++
		case !bytes.Equal(got, grownValue(i)):
			t.Fatalf("%d is %q", i, got)
		default:
			right++
		}
	}
	for range 4000 {
		raw := bytes.Clone(good)
		for range 1 + r.IntN(len(raw)/page) {
			p := r.IntN(len(raw)/page) * page
			raw[p+r.IntN(200)] = byte(r.Uint32())
		}
		look(raw)
	}
	t.Logf("%d refused, %d missing, %d right", refused, missing, right)
	if refused == 0 || right == 0 {
		t.Fatal("this shows nothing")
	}
	for _, at := range []int{0, page} { // bbolt would go back to the older one
		raw := bytes.Clone(good)
		raw[at+metaAt+48]++
		before := refused
		if look(raw); refused != before+1 {
			t.Fatal("a damaged meta page was passed over")
		}
	}
	// Every branch page points to itself: a circle, on which bbolt uses up the stack.
	raw := bytes.Clone(good)
	for at := 2 * page; at < len(raw); at += page {
		if boltPage(raw[at:]).kind() == boltBranch {
			for i := range boltPage(raw[at:]).count() {
				binary.NativeEndian.PutUint64(raw[at+boltHeader*(1+i)+8:], uint64(at/page))
			}
		}
	}
	before := refused
	if look(raw); refused != before+1 {
		t.Fatal("a circle of pages was read")
	}
}

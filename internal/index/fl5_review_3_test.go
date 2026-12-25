package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Attacks of the third look at fl5 (b61413ca) on File. Its finding H2 is a known gap; the
// others are guards.

const reviewPage = 4096

// asLast asks a file as storage.LastOperation does: a counter in Meta, then the record that it
// names. Each commit of the tests below raises the counter.
func asLast(path string) (n uint64, err error) {
	f, err := OpenFile(path)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	raw, ok, err := f.Get(Meta, StateKey)
	if err != nil || !ok {
		return 0, errors.Join(err, fmt.Errorf("no state: %v", ok))
	}
	n = binary.BigEndian.Uint64(raw)
	raw, ok, err = f.Get(Receipts, SlotKey(n))
	if err != nil || !ok || binary.BigEndian.Uint64(raw) != n {
		return 0, errors.Join(err, fmt.Errorf("no receipt %d: %v", n, ok))
	}
	return n, nil
}

// working makes commits as a store does, with puts, overwrites, deletes and long values, and calls
// each with the file before and after every one. Nothing is synced.
func working(t *testing.T, commits int, seed uint64, each func(i int, before, after []byte, want map[string][]byte)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{Layout: V2, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	r := rand.New(rand.NewPCG(seed, 3))
	want := map[string][]byte{}
	read := func() []byte {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before, slot := read(), uint64(0)
	for i := 1; i <= commits; i++ {
		if err := ix.Update(func(w Writer) error {
			for range 1 + r.IntN(60) {
				key := binary.BigEndian.AppendUint32(nil, uint32(r.IntN(3000)))
				if r.IntN(3) == 0 {
					delete(want, string(key))
					if err := w.Delete(Sum, key); err != nil {
						return err
					}
					continue
				}
				value := bytes.Repeat([]byte{byte(i)}, r.IntN(200))
				if r.IntN(100) == 0 {
					value = bytes.Repeat([]byte{byte(i)}, 4000+r.IntN(20000)) // pages with overflow
				}
				want[string(key)] = value
				if err := w.Put(Sum, key, value); err != nil {
					return err
				}
			}
			for range 1 + r.IntN(20) {
				slot++
				if err := w.Put(Receipts, SlotKey(slot), append(binary.BigEndian.AppendUint64(nil, slot), make([]byte, 60)...)); err != nil {
					return err
				}
			}
			return w.Put(Meta, StateKey, append(binary.BigEndian.AppendUint64(nil, slot), make([]byte, 100)...))
		}); err != nil {
			t.Fatal(err)
		}
		after := read()
		each(i, before, after, want)
		before = after
	}
}

// Every index that a daemon can leave which is killed: after each commit, and in the middle of
// one, when some of its pages are written and its meta page is not. None is called damaged, and
// each gives what was committed last.
func TestReviewFl5cAKilledDaemonsIndexIsWhole(t *testing.T) {
	file := filepath.Join(t.TempDir(), "copy.db")
	r := rand.New(rand.NewPCG(7, 7))
	last, middles := uint64(0), 0
	working(t, 400, 1, func(i int, before, after []byte, want map[string][]byte) {
		put := func(raw []byte) {
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if i > 1 {
			for range 3 { // a part of the pages in ascending order, as bbolt writes them
				raw := bytes.Clone(before)
				upTo := (2 + r.IntN(len(after)/reviewPage-1)) * reviewPage
				if upTo > len(raw) {
					raw = append(raw, make([]byte, upTo-len(raw))...)
				}
				copy(raw[2*reviewPage:upTo], after[2*reviewPage:upTo])
				put(raw)
				if have, err := asLast(file); err != nil || have != last {
					t.Fatalf("killed in commit %d: %d, %v, want %d", i, have, err, last)
				}
				middles++
			}
		}
		put(after)
		have, err := asLast(file)
		if err != nil || have <= last {
			t.Fatalf("after commit %d: %d, %v, before it %d", i, have, err, last)
		}
		last = have
		if i%20 != 0 {
			return
		}
		f, err := OpenFile(file)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		for k := range uint32(3000) {
			key := binary.BigEndian.AppendUint32(nil, k)
			value, there := want[string(key)]
			got, ok, err := f.Get(Sum, key)
			if err != nil || ok != there || !bytes.Equal(got, value) {
				t.Fatalf("commit %d, key %d: %v %v, %d bytes for %d", i, k, ok, err, len(got), len(value))
			}
		}
	})
	t.Logf("%d operations, %d kills in the middle", last, middles)
}

// A power cut on a file system that reorders writes: the meta page of the last commit is on the
// disk and some of its other pages are not, so there lies what was there before. An index that
// lost a page can then be read as a whole one that knows less. That is known and not cured
// (docs/spec/Durability/06-old-workspaces.md): it needs a file system that reorders writes, and a journal that
// lost its end too. The test holds the size of the gap.
func TestKnownGapFL5_ALostPageIsReadAsAnOlderIndex(t *testing.T) {
	file := filepath.Join(t.TempDir(), "copy.db")
	r := rand.New(rand.NewPCG(9, 9))
	refused, right, older, seen := 0, 0, 0, 0
	working(t, 300, 2, func(i int, before, after []byte, _ map[string][]byte) {
		if i < 20 {
			return
		}
		if err := os.WriteFile(file, after, 0o600); err != nil {
			t.Fatal(err)
		}
		want, err := asLast(file)
		if err != nil {
			t.Fatal(err)
		}
		for range 10 {
			raw := bytes.Clone(after)
			for p := 2 * reviewPage; p < len(raw); p += reviewPage {
				if r.IntN(4) != 0 {
					continue
				}
				if clear(raw[p : p+reviewPage]); p < len(before) {
					copy(raw[p:p+reviewPage], before[p:])
				}
			}
			if err := os.WriteFile(file, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			have, err := asLast(file)
			switch {
			case err != nil:
				refused++
			case have == want:
				right++
			default:
				older++
				f, err := OpenFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if _, ok, err := f.Get(Receipts, SlotKey(have+1)); ok || err != nil {
					seen++
				}
				_ = f.Close()
			}
		}
	})
	t.Logf("a quarter of the last commit's pages lost: %d refused, %d right, %d older; of the older ones %d have a receipt behind the last one", refused, right, older, seen)
	if all := refused + right + older; older == 0 || older*100 > 3*all {
		t.Errorf("%d of %d damaged indexes were read as whole ones that know less: the text says about 1 of 100", older, all)
	}
}

// Time and memory for the two records of a large index.
func TestReviewFl5cALargeIndex(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	ix, err := OpenBolt(path, BoltOptions{Layout: V2, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	const n = 400_000
	for from := uint64(1); from <= n; from += 20_000 {
		if err := ix.Update(func(w Writer) error {
			for i := from; i < from+20_000; i++ {
				if err := w.Put(Receipts, SlotKey(i), append(binary.BigEndian.AppendUint64(nil, i), make([]byte, 200)...)); err != nil {
					return err
				}
			}
			return w.Put(Meta, StateKey, binary.BigEndian.AppendUint64(nil, from+20_000-1))
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := ix.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	at := time.Now()
	have, err := asLast(path)
	took := time.Since(at)
	runtime.ReadMemStats(&b)
	t.Logf("%d MiB: %v, %d KiB allocated in all", info.Size()>>20, took, (b.TotalAlloc-a.TotalAlloc)>>10)
	if err != nil || have != n {
		t.Fatal(have, err)
	}
	if b.TotalAlloc-a.TotalAlloc > 4<<20 {
		t.Error("it reads more than a few pages")
	}
}

package storage

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/workstats"
)

// TestReadDirPageWorkBoundedByDirectorySize (task 7z4, step S2): a READDIR
// page must not scan and sort every name in the volume. The work counted by
// workstats.Visited for one page of two names is the same with 8 and with 400
// names in the store.
func TestReadDirPageWorkBoundedByDirectorySize(t *testing.T) {
	page := func(n int) (int64, []Entry) {
		f := fixtureFor(t, "sim")
		for i := range n {
			f.apply(f.create(fmt.Sprintf("n%04d", i), fsapi.Regular, objectID(uint64(1000+i))))
		}
		before := workstats.Read()
		got, err := f.store.ReadDir(t.Context(), f.config.Root, "n0003", 2)
		if err != nil {
			t.Fatal(err)
		}
		return workstats.Read().Sub(before).Visited, got
	}
	small, a := page(8)
	large, b := page(400)
	names := func(es []Entry) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Name)
		}
		return out
	}
	if !slices.Equal(names(a), []string{"n0004", "n0005"}) || !slices.Equal(names(b), names(a)) {
		t.Fatalf("pages %v and %v, want [n0004 n0005]", names(a), names(b))
	}
	t.Logf("one READDIR page of 2 names visited %d index entries with 8 names, %d with 400", small, large)
	if small <= 0 || large > small {
		t.Fatalf("one READDIR page visited %d names with 8 in the store and %d with 400", small, large)
	}
}

// buildIndexed applies a mix that moves every total: creates, a directory, a
// write, a truncate, a rename, an unlink that leaves a tombstone.
func buildIndexed(t *testing.T, backend string) *fixture {
	f := fixtureFor(t, backend)
	f.apply(f.create("a", fsapi.Regular, objectID(2)))
	f.apply(f.create("d", fsapi.Directory, objectID(3)))
	f.apply(f.createAt(objectID(3), "x", fsapi.Regular, objectID(4)))
	f.apply(f.write(objectID(2), 0, []byte("hello world")))
	f.apply(f.truncate(objectID(4), 7))
	f.apply(f.rename("a", "b"))
	f.apply(f.unlinkAt(objectID(3), "x"))
	return f
}

// TestIndexTotalsFollowAppliesAndSurviveReopen (task 7z4): the running totals
// equal a full count after every apply (the fixture checks that), and a
// restart that reopens the store from its image recounts the same totals.
func TestIndexTotalsFollowAppliesAndSurviveReopen(t *testing.T) {
	for _, backend := range []string{"os", "sim"} {
		t.Run(backend, func(t *testing.T) {
			f := buildIndexed(t, backend)
			before, err := f.store.Totals(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			want := Totals{Position: f.store.position, Objects: 4, Entries: 4, Receipts: 7, Bytes: Bytes{Lo: 11 + 7}}
			if before != want {
				t.Fatalf("totals %+v, want %+v", before, want)
			}
			reopenDirectoryImage(f, f.image())
			after, err := f.store.VerifyIndex(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if after != before {
				t.Fatalf("reopen counted %+v, before %+v", after, before)
			}
			got, err := f.store.ReadDir(t.Context(), f.config.Root, "", 10)
			if err != nil || len(got) != 2 || got[0].Name != "b" || got[1].Name != "d" {
				t.Fatalf("root page after reopen %v %v", got, err)
			}
			if names, err := f.store.NamesAt(t.Context(), f.store.position, objectID(3), 1); err != nil || len(names) != 0 {
				t.Fatalf("emptied directory lists %v %v", names, err)
			}
		})
	}
}

// TestVerifyIndexRefusesMismatch (task 7z4, negative): a running total or a
// name order that differs from a full count is refused with IO and closes
// the store's read gate, so a service cannot open on it.
func TestVerifyIndexRefusesMismatch(t *testing.T) {
	for name, corrupt := range map[string]func(*Store){
		"bytes":    func(s *Store) { s.index.totals.Bytes = s.index.totals.Bytes.Add(1) },
		"objects":  func(s *Store) { s.index.totals.Objects-- },
		"retired":  func(s *Store) { s.index.totals.Retired++ },
		"entries":  func(s *Store) { s.index.totals.Entries++ },
		"receipts": func(s *Store) { s.index.totals.Receipts-- },
		"lost name": func(s *Store) {
			s.index.names.Delete(entryKey{s.config.Root, "b"})
		},
		"extra name": func(s *Store) {
			s.index.names.ReplaceOrInsert(entryKey{s.config.Root, "ghost"})
		},
		"moved name": func(s *Store) {
			s.index.names.Delete(entryKey{s.config.Root, "b"})
			s.index.names.ReplaceOrInsert(entryKey{s.config.Root, "ghost"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := buildIndexed(t, "sim")
			corrupt(f.store)
			if _, err := f.store.VerifyIndex(t.Context()); !errors.Is(err, fsapi.IO) {
				t.Fatalf("mismatch accepted: %v", err)
			}
			if _, err := f.store.Totals(t.Context()); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("store still readable after a mismatch: %v", err)
			}
		})
	}
}

// TestLazyReadsRefuseAnAdvancedCatalog (task 7z4, negative): a plan reads at
// one position; once an apply moved the store, every lazy read is Stale.
func TestLazyReadsRefuseAnAdvancedCatalog(t *testing.T) {
	f := buildIndexed(t, "sim")
	at := f.store.position
	if o, ok, err := f.store.ObjectAt(t.Context(), at, objectID(2)); err != nil || !ok || o.Attr.Size != 11 {
		t.Fatalf("object %v %v %v", o, ok, err)
	}
	if e, ok, err := f.store.EntryAt(t.Context(), at, objectID(3), "x"); err != nil || !ok || e.Target != nil || e.Revision == 0 {
		t.Fatalf("tombstone %v %v %v", e, ok, err)
	}
	if _, ok, err := f.store.EntryAt(t.Context(), at, objectID(3), "never"); err != nil || ok {
		t.Fatalf("unused name %v %v", ok, err)
	}
	f.apply(f.create("c", fsapi.Regular, objectID(5)))
	if _, _, err := f.store.ObjectAt(t.Context(), at, objectID(2)); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("object at an old position: %v", err)
	}
	if _, _, err := f.store.EntryAt(t.Context(), at, f.config.Root, "b"); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("entry at an old position: %v", err)
	}
	if _, err := f.store.NamesAt(t.Context(), at, f.config.Root, 1); !errors.Is(err, fsapi.Stale) {
		t.Fatalf("names at an old position: %v", err)
	}
}

func TestBytesExact(t *testing.T) {
	var b Bytes
	b = b.Add(math.MaxInt64).Add(math.MaxInt64).Add(math.MaxInt64)
	if b.Hi != 1 || b.AtMost(math.MaxInt64) {
		t.Fatalf("sum %+v", b)
	}
	b = b.Sub(math.MaxInt64).Sub(math.MaxInt64)
	if b != (Bytes{Lo: math.MaxInt64}) || !b.AtMost(math.MaxInt64) || b.AtMost(math.MaxInt64-1) || (Bytes{}).AtMost(-1) {
		t.Fatalf("difference %+v", b)
	}
}

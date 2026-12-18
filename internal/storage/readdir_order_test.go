package storage

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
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
			want := Totals{Position: f.store.position, Objects: 4, Entries: 4, Receipts: 7, Bytes: Bytes{Lo: 11 + 7},
				Names: 2, Removed: 2, Orphans: 1, OrphanBytes: Bytes{Lo: 7}}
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

// TestVerifyIndexRefusesMismatch (task 7z4, negative; S4b): a running
// total, a set digest or a derived record that differs from a full count,
// or a committed index that differs from its checkpoint record, is refused
// with IO and closes the store's read gate, so a service cannot open on it.
func TestVerifyIndexRefusesMismatch(t *testing.T) {
	for name, corrupt := range indexCorruptions() {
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

// indexCorruptions are the mismatches TestVerifyIndexRefusesMismatch feeds:
// running values, layer records written past the totals, and (B5) records
// changed in the committed index behind its checkpoint record.
func indexCorruptions() map[string]func(*Store) {
	return map[string]func(*Store){
		"bytes":    func(s *Store) { s.cat.totals.bytes = s.cat.totals.bytes.Add(1) },
		"objects":  func(s *Store) { s.cat.totals.records[index.Objects]-- },
		"retired":  func(s *Store) { s.cat.totals.records[index.Retired]++ },
		"entries":  func(s *Store) { s.cat.totals.records[index.Tombs]++ },
		"receipts": func(s *Store) { s.cat.totals.records[index.Receipts]-- },
		"pins":     func(s *Store) { s.cat.totals.activePins++ },
		"digest":   func(s *Store) { s.cat.digests[index.Catalog][0] ^= 1 },
		"lost name": func(s *Store) {
			sneak(s, index.Entries, index.NameKey(s.config.Root.Allocation, "b"), nil)
		},
		"extra name": func(s *Store) {
			sneak(s, index.Entries, index.NameKey(s.config.Root.Allocation, "ghost"), index.EncodeEntry(index.EntryRecord{Revision: 1, Target: objectID(2)}))
		},
		"moved name": func(s *Store) {
			v, _, _ := s.cat.get(index.Entries, index.NameKey(s.config.Root.Allocation, "b"))
			sneak(s, index.Entries, index.NameKey(s.config.Root.Allocation, "b"), nil)
			sneak(s, index.Entries, index.NameKey(s.config.Root.Allocation, "ghost"), v)
		},
		"name and tomb": func(s *Store) {
			sneak(s, index.Tombs, index.NameKey(s.config.Root.Allocation, "b"), index.EncodeRevision(1))
		},
		"lost opid": func(s *Store) {
			r, _, _ := s.cat.receipt(1)
			sneak(s, index.OperationIDs, index.UUIDKey(r.ID), nil)
		},
		// B5: records changed in the committed index, behind the record.
		"committed extra name": func(s *Store) {
			behindRecord(s, index.Entries, index.NameKey(s.config.Root.Allocation, "ghost"), index.EncodeEntry(index.EntryRecord{Revision: 1, Target: objectID(2)}))
		},
		"committed lost receipt": func(s *Store) {
			r, _, _ := s.cat.receipt(1)
			behindRecord(s, index.Receipts, index.SlotKey(1), nil)
			behindRecord(s, index.OperationIDs, index.UUIDKey(r.ID), nil)
		},
		"stale record": func(s *Store) {
			behindRecord(s, index.Meta, nil, nil)
			rec, _, _ := loadRecord(s.idx)
			rec.Totals.Objects++
			raw, _ := index.EncodeCheckpoint(rec)
			behindRecord(s, index.Meta, index.StateKey, raw)
		},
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

// sneak writes a record into the current layer without moving the running
// totals or digests: a test's way to make them disagree with the records.
func sneak(s *Store, bucket string, key, value []byte) {
	s.cat.current.set(bucket, key, value)
}

// behindRecord commits what the layer holds, then changes one record in
// the index alone: the checkpoint record no longer describes the index.
// A nil key only commits.
func behindRecord(s *Store, bucket string, key, value []byte) {
	if err := s.flushLayer(context.Background(), false); err != nil || key == nil {
		if err != nil {
			panic(err)
		}
		return
	}
	err := s.idx.Update(func(w index.Writer) error {
		if value == nil {
			return w.Delete(bucket, key)
		}
		return w.Put(bucket, key, value)
	})
	if err != nil {
		panic(err)
	}
}

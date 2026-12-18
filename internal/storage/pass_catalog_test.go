package storage

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Storage step S4b, commit B7 (plan section 6): the index part of the
// background pass recounts the committed catalog against the checkpoint
// record.

// commitAll commits what the layer holds and returns the record's epoch.
func commitAll(t *testing.T, f *fixture) uint64 {
	t.Helper()
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	rec, _ := readRecord(t, f.store.idx)
	return rec.Epoch
}

// TestPassChecksCatalogAgainstRecord: a clean index reports the epoch it
// matched; an index that differs from its record blocks the store with an
// index-record reason, after a second recount confirms it.
func TestPassChecksCatalogAgainstRecord(t *testing.T) {
	f, _ := passFixture(t, "simulator")
	epoch := commitAll(t, f)
	r, err := f.store.VerifyPass(t.Context(), quick)
	if err != nil || r.CatalogEpoch != epoch || r.CatalogSkipped {
		t.Fatalf("clean pass: %+v, %v; want catalog epoch %d", r, err, epoch)
	}
	behindRecord(f.store, index.Entries, index.NameKey(f.config.Root.Allocation, "ghost"),
		index.EncodeEntry(index.EntryRecord{Revision: 1, Target: objectID(2)}))
	if _, err = f.store.VerifyPass(t.Context(), quick); !errors.Is(err, ErrBlocked) {
		t.Fatalf("index behind its record: %v, want ErrBlocked", err)
	}
	if s := f.store.PassStatus(); !strings.HasPrefix(s.Blocked, "index record") {
		t.Fatalf("block reason %q, want an index-record reason", s.Blocked)
	}
	if _, err = f.store.Totals(t.Context()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("blocked store still serves: %v", err)
	}
}

// TestPassCatalogMeetsCommits: a commit during the recount is no mismatch.
// The pass recounts again and matches the new record; an index that
// commits during every attempt is skipped until the next pass.
func TestPassCatalogMeetsCommits(t *testing.T) {
	f, _ := passFixture(t, "simulator")
	commitAll(t, f)
	next := uint64(10)
	commitOne := func() {
		f.apply(f.create("n"+string(rune('a'+next)), fsapi.Directory, objectID(next)))
		next++
		commitAll(t, f)
	}
	o := quick
	calls := 0
	o.duringCatalog = func() {
		if calls++; calls == 1 {
			commitOne()
		}
	}
	r, err := f.store.VerifyPass(t.Context(), o)
	if err != nil || r.CatalogSkipped || r.CatalogEpoch != commitAll(t, f) || calls != 2 {
		t.Fatalf("one commit during the recount: %+v, %v after %d recounts", r, err, calls)
	}
	o.duringCatalog = commitOne
	if r, err = f.store.VerifyPass(t.Context(), o); err != nil || !r.CatalogSkipped || r.CatalogEpoch != 0 {
		t.Fatalf("a commit during every recount: %+v, %v; want skipped", r, err)
	}
	if s := f.store.PassStatus(); s.Blocked != "" {
		t.Fatalf("commits blocked the store: %q", s.Blocked)
	}
}

// TestCommitRecordsLastPass: the record of a commit after a pass holds the
// pass's end; before any pass it holds none.
func TestCommitRecordsLastPass(t *testing.T) {
	f, _ := passFixture(t, "simulator")
	commitAll(t, f)
	if rec, _ := readRecord(t, f.store.idx); rec.LastPass != (fsapi.Timestamp{}) {
		t.Fatalf("record before any pass has last pass %+v", rec.LastPass)
	}
	r, err := f.store.VerifyPass(t.Context(), quick)
	if err != nil {
		t.Fatal(err)
	}
	f.apply(f.create("after", fsapi.Directory, objectID(40)))
	commitAll(t, f)
	rec, _ := readRecord(t, f.store.idx)
	want := fsapi.Timestamp{Seconds: r.Finished.Unix(), Nanoseconds: uint32(r.Finished.Nanosecond())}
	if rec.LastPass != want {
		t.Fatalf("record last pass %+v, want %+v", rec.LastPass, want)
	}
}

// ghostName puts (value set) or removes (nil) a live name "ghost" in the
// committed index alone, behind the checkpoint record.
func ghostName(t *testing.T, f *fixture, put bool) {
	t.Helper()
	key := index.NameKey(f.config.Root.Allocation, "ghost")
	err := f.store.idx.Update(func(w index.Writer) error {
		if put {
			return w.Put(index.Entries, key, index.EncodeEntry(index.EntryRecord{Revision: 1, Target: objectID(2)}))
		}
		return w.Delete(index.Entries, key)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPassCatalogConfirmsBeforeBlocking (review s4b2 B1, plan 6): a
// mismatch the first recount sees blocks nothing unless a second recount
// of the same epoch sees it too. Gone at the second recount: no block, the
// epoch is matched. The second recount meets a commit: no block either.
func TestPassCatalogConfirmsBeforeBlocking(t *testing.T) {
	t.Run("gone at the second recount", func(t *testing.T) {
		f, _ := passFixture(t, "simulator")
		epoch := commitAll(t, f)
		ghostName(t, f, true)
		o, calls := quick, 0
		o.duringCatalog = func() {
			if calls++; calls == 1 {
				ghostName(t, f, false) // after the first recount saw it
			}
		}
		r, err := f.store.VerifyPass(t.Context(), o)
		if err != nil || r.CatalogEpoch != epoch || r.CatalogSkipped || f.store.PassStatus().Blocked != "" {
			t.Fatalf("transient mismatch: %+v, %v, block %q; want epoch %d matched", r, err, f.store.PassStatus().Blocked, epoch)
		}
	})
	t.Run("second recount meets a commit", func(t *testing.T) {
		f, _ := passFixture(t, "simulator")
		commitAll(t, f)
		ghostName(t, f, true)
		o, calls := quick, 0
		o.duringCatalog = func() {
			if calls++; calls == 2 { // during the confirming recount
				ghostName(t, f, false)
				f.apply(f.create("moved", fsapi.Directory, objectID(50)))
				commitAll(t, f)
			}
		}
		r, err := f.store.VerifyPass(t.Context(), o)
		if err != nil || f.store.PassStatus().Blocked != "" || r.CatalogEpoch != commitAll(t, f) {
			t.Fatalf("confirmation met a commit: %+v, %v, block %q", r, err, f.store.PassStatus().Blocked)
		}
	})
}

// TestPassCatalogSkipsRaiseOverdue (review s4b2 (b)): a catalog check that
// meets a commit on every attempt is skipped; consecutive skipped passes
// are counted, and at MaxCatalogSkips the pass report is overdue. A pass
// whose catalog check completes resets the count.
func TestPassCatalogSkipsRaiseOverdue(t *testing.T) {
	f, _ := passFixture(t, "simulator")
	commitAll(t, f)
	next := uint64(60)
	o := quick
	o.MaxCatalogSkips = 2
	o.duringCatalog = func() {
		f.apply(f.create(fmt.Sprintf("s%d", next), fsapi.Directory, objectID(next)))
		next++
		commitAll(t, f)
	}
	for pass, wantOverdue := range []bool{false, true, true} {
		r, err := f.store.VerifyPass(t.Context(), o)
		s := f.store.PassStatus()
		if err != nil || !r.CatalogSkipped || r.Overdue != wantOverdue || s.CatalogSkips != pass+1 || s.Last.Overdue != wantOverdue {
			t.Fatalf("pass %d: %+v, %v, status %+v; want %d skips, overdue %v", pass, r, err, s, pass+1, wantOverdue)
		}
	}
	o.duringCatalog = nil
	if r, err := f.store.VerifyPass(t.Context(), o); err != nil || r.Overdue || f.store.PassStatus().CatalogSkips != 0 {
		t.Fatalf("completed check: %+v, %v, %d skips; want reset", r, err, f.store.PassStatus().CatalogSkips)
	}
}

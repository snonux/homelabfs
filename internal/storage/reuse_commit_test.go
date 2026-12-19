package storage

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// reuseFixture is fixtureFor on the simulator with Reuse set and the data
// root wrapped in a faultFS (S5 tests).
func reuseFixture(t *testing.T, reuse bool) (*fixture, *faultFS) {
	t.Helper()
	d, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	j, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	data := &faultFS{Filesystem: d}
	f := &fixture{t: t, next: 10, data: data, journal: j}
	f.config = Config{Volume: uuid(1), Root: objectID(1), Reuse: reuse}
	root := Object{Descriptor: Descriptor{objectID(1), fsapi.Directory, uuid(4)}, Attr: attrs(objectID(1), fsapi.Directory, 2), LedgerRevision: 1, Parent: &Parent{Revision: 1, Object: objectID(1)}}
	f.store, err = Format(t.Context(), f.data, f.journal, f.config, root, fsapi.Position{Volume: uuid(1), Generation: uuid(2), Configuration: uuid(3), Epoch: 1})
	if err != nil {
		t.Fatal(err)
	}
	return f, data
}

// TestReuseCommitSyncsPayloadFirst (S5, C1 and C2): with Reuse on, a
// commit fsyncs the interval's payload files before its index write
// (commit-flushed, commit-tail-covered, then commit-pages); with Reuse
// off nothing changes (no C1 point). Negative: a failed payload fsync
// stops the commit, which writes no record, and blocks the store.
func TestReuseCommitSyncsPayloadFirst(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		f, _ := reuseFixture(t, reuse)
		var mu sync.Mutex
		var points []string
		setHook(f.store, func(p string) { mu.Lock(); points = append(points, p); mu.Unlock() })
		f.apply(f.create("a", fsapi.Regular, objectID(20)))
		f.apply(f.write(objectID(20), 3, []byte("payload")))
		if err := f.store.flushLayer(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		got := slices.Clone(points)
		mu.Unlock()
		want := []string{"cut", "commit-pages", "commit-meta", "commit-reread", "layer-dropped"}
		if reuse {
			want = []string{"cut", "commit-flushed", "commit-tail-covered", "commit-floor-chosen", "commit-pages", "commit-meta", "commit-reread", "layer-dropped"}
		}
		if !slices.Equal(got, want) {
			t.Fatalf("reuse %v: points %v, want %v", reuse, got, want)
		}
	}

	f, data := reuseFixture(t, true)
	f.apply(f.create("a", fsapi.Regular, objectID(20)))
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	before, _ := readRecord(t, f.store.idx)
	f.apply(f.write(objectID(20), 0, []byte("x")))
	data.failFile = objectPath(objectID(20)) + "/payload"
	if err := f.store.flushLayer(t.Context(), false); !errors.Is(err, fsapi.IO) {
		t.Fatalf("commit after a failed payload fsync: %v", err)
	}
	if after, _ := readRecord(t, f.store.idx); after.Epoch != before.Epoch {
		t.Fatalf("record %d written after a failed C1 (was %d)", after.Epoch, before.Epoch)
	}
	if _, err := f.store.Totals(t.Context()); err == nil {
		t.Fatal("store serves after a failed C1")
	}
}

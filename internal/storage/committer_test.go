package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/index"
)

// Storage step S4b, commit B4: cut, committer (C4-C6), hard-limit wait, the
// checkpoint record and the crash points of plan 4.2.

// gate blocks the committer at one named point until opened.
type gate struct {
	at      string
	reached chan struct{}
	open    chan struct{}
	once    sync.Once
}

func newGate(at string) *gate {
	return &gate{at: at, reached: make(chan struct{}), open: make(chan struct{})}
}

func (g *gate) hook(name string) {
	if name == g.at {
		g.once.Do(func() { close(g.reached) })
		<-g.open
	}
}

func setHook(s *Store, fn func(string)) {
	s.mu.Lock()
	s.hooks.commit = fn
	s.mu.Unlock()
}

// readRecord reads the checkpoint record of the store's index.
func readRecord(t *testing.T, ix index.Index) (index.Checkpoint, bool) {
	t.Helper()
	var raw []byte
	var ok bool
	if err := ix.View(func(r index.Reader) (e error) { raw, ok, e = r.Get(index.Meta, index.StateKey); return }); err != nil {
		t.Fatal(err)
	}
	if !ok {
		return index.Checkpoint{}, false
	}
	c, err := index.DecodeCheckpoint(raw)
	if err != nil {
		t.Fatal(err)
	}
	return c, true
}

// metadataOps builds n creates (no payload, so no sum write needs the index
// while a commit holds it).
func metadataOps(f *fixture, from, n int) []Operation {
	var out []Operation
	for i := range n {
		id := objectID(uint64(1000 + from + i))
		out = append(out, f.create(name(from+i), fsapi.Regular, id))
		f.apply(out[len(out)-1])
	}
	return out
}

func name(i int) string { return "m" + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) }

// TestCheckpointHoldsValuesAtCut (review s4b1, carry-over): checkpoint K
// holds the totals and set digests at cut K, not the running values of a
// layer that keeps changing while K is committed; the record equals a
// recount of the index and differs from the running totals.
func TestCheckpointHoldsValuesAtCut(t *testing.T) {
	f := fixtureFor(t, "simulator")
	metadataOps(f, 0, 5)
	g := newGate("commit-pages")
	setHook(f.store, g.hook)
	f.store.mu.Lock()
	job, err := f.store.startCommit(false)
	f.store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	<-g.reached
	metadataOps(f, 5, 3) // into the new current layer while K commits
	close(g.open)
	<-job.done
	if job.err != nil {
		t.Fatal(job.err)
	}
	rec, ok := readRecord(t, f.store.idx)
	if !ok || rec.Epoch != job.record.Epoch || rec.Clean {
		t.Fatalf("record %+v %v", rec, ok)
	}
	r, err := recount(indexSource{f.store.idx}, f.config.Root)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Totals != recordTotals(r.totals) || rec.Digests != payloadless(r.digests) {
		t.Fatalf("record %+v differs from a recount of the index %+v", rec.Totals, recordTotals(r.totals))
	}
	f.store.mu.Lock()
	running := recordTotals(f.store.cat.totals)
	f.store.mu.Unlock()
	if running == rec.Totals || running.Objects != rec.Totals.Objects+3 {
		t.Fatalf("running %+v, record %+v: want 3 objects more", running, rec.Totals)
	}
}

// TestCommitRereadMismatchBlocks (plan 4.2, C5 mismatch in a running
// service): a record that reads back different blocks the store, whether
// its CRC fails or it is a valid, sealed record of the epoch before
// (review s4b2: only the byte compare catches that one).
func TestCommitRereadMismatchBlocks(t *testing.T) {
	for _, older := range []bool{false, true} {
		t.Run(fmt.Sprintf("older record %v", older), func(t *testing.T) {
			f := fixtureFor(t, "simulator")
			metadataOps(f, 0, 2)
			commitAll(t, f)
			var prev []byte
			model := f.store.idx.(*index.Model)
			_ = model.View(func(r index.Reader) (e error) { prev, _, e = r.Get(index.Meta, index.StateKey); return })
			metadataOps(f, 2, 1)
			late := f.create("late", fsapi.Regular, objectID(900))
			setHook(f.store, func(name string) {
				switch {
				case name == "commit-meta" && older:
					_ = model.Update(func(w index.Writer) error { return w.Put(index.Meta, index.StateKey, prev) })
				case name == "commit-meta":
					model.Corrupt(index.Meta, index.StateKey)
				}
			})
			if err := f.store.flushLayer(t.Context(), false); !errors.Is(err, fsapi.IO) {
				t.Fatalf("flush %v, want IO", err)
			}
			if _, err := f.store.Stat(t.Context(), f.config.Root); !errors.Is(err, fsapi.Unavailable) {
				t.Fatalf("store serves after a failed reread: %v", err)
			}
			if err := f.store.Apply(t.Context(), late); err == nil {
				t.Fatal("apply after a failed commit")
			}
		})
	}
}

// TestHardLimitWait (plan 4.2): with the previous layer uncommitted, the
// worker waits once the current layer reaches twice its trigger; the
// waiting command is not applied until the commit ends, and a command
// cancelled while it waits is never applied.
func TestHardLimitWait(t *testing.T) {
	f := fixtureFor(t, "simulator")
	f.store.mu.Lock()
	f.store.cat.trigger = trigger{size: 1 << 30, keys: 8, dirty: time.Hour}
	f.store.mu.Unlock()
	g := newGate("commit-pages")
	waited := make(chan struct{}, 1)
	setHook(f.store, func(name string) {
		if name == "hard-limit-wait" {
			select {
			case waited <- struct{}{}:
			default:
			}
		}
		g.hook(name)
	})
	i := fillToHardLimit(t, f)
	within(t, g.reached, "the commit at its gate")
	before := f.store.position
	ctx, cancel := context.WithCancel(t.Context())
	op := f.create(name(i+1), fsapi.Regular, objectID(uint64(1001+i)))
	done := make(chan error, 1)
	go func() { done <- f.store.Apply(ctx, op) }()
	within(t, waited, "the hard-limit wait")
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || f.store.position != before {
		t.Fatalf("cancelled wait: %v, position %d -> %d", err, before.Sequence, f.store.position.Sequence)
	}
	go func() { done <- f.store.Apply(t.Context(), op) }()
	select {
	case err := <-done:
		t.Fatalf("apply passed the hard limit: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(g.open)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// fillToHardLimit applies creates until a commit is pending and the current
// layer is at its hard limit; it returns the last name's index.
func fillToHardLimit(t *testing.T, f *fixture) int {
	for i := 0; ; i++ {
		// One Apply each: a duplicate, as f.apply sends, would wait too.
		if err := f.store.Apply(t.Context(), f.create(name(i), fsapi.Regular, objectID(uint64(1000+i)))); err != nil {
			t.Fatal(err)
		}
		f.store.mu.Lock()
		full := f.store.cat.job != nil && f.store.cat.atHardLimit()
		f.store.mu.Unlock()
		if full {
			return i
		}
	}
}

// TestCrashBetweenCutAndCommit (plan 4.2, rows 1-3, bbolt): an index.db
// taken while cut K is not committed holds K-1; a start removes it unread,
// rebuilds and commits a new index from epoch 1, and serves every name.
func TestCrashBetweenCutAndCommit(t *testing.T) {
	f := fixtureFor(t, "os")
	metadataOps(f, 0, 3)
	if err := f.store.flushLayer(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	image := f.image()
	k1, _ := readRecord(t, f.store.idx)
	for _, at := range []string{"cut", "commit-pages"} {
		raw := indexAtGate(t, f, at)
		crashed := filepath.Join(t.TempDir(), "index.db")
		if err := os.WriteFile(crashed, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		ix, err := index.OpenBolt(crashed, index.BoltOptions{Layout: index.V2})
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := readRecord(t, ix); got.Epoch != k1.Epoch {
			t.Fatalf("%s: crashed index at epoch %d, want %d", at, got.Epoch, k1.Epoch)
		}
		_ = ix.Close()
		k1, _ = readRecord(t, f.store.idx)
	}
	setHook(f.store, nil)
	_ = f.store.Close()
	f.reopen(image)
	// The start removed the old index unread and committed the loaded
	// catalog to a new one (B5): its first record.
	if rec, ok := readRecord(t, f.store.idx); !ok || rec.Epoch != 1 {
		t.Fatalf("a start continued the old index: record %v at epoch %d", ok, rec.Epoch)
	}
	for i := range 3 {
		if _, err := f.store.Lookup(t.Context(), f.config.Root, name(i)); err != nil {
			t.Fatal(err)
		}
	}
}

// indexAtGate starts a commit of one probe record, copies the index file
// while the committer waits at hook point at, then lets it finish.
func indexAtGate(t *testing.T, f *fixture, at string) []byte {
	t.Helper()
	g := newGate(at)
	setHook(f.store, g.hook)
	f.store.mu.Lock()
	f.store.cat.current.set(index.Meta, []byte("probe"), []byte(at)) // something to commit
	go func() {
		f.store.mu.Lock()
		_, _ = f.store.startCommit(false)
		f.store.mu.Unlock()
	}()
	f.store.mu.Unlock()
	<-g.reached
	raw, err := os.ReadFile(filepath.Join(f.dataDir, indexFile))
	close(g.open)
	if err != nil {
		t.Fatal(err)
	}
	f.store.waitCommitted()
	return raw
}

// TestCloseCommitsClean: Close cuts once more and commits a record with
// clean set whose totals match the catalog.
func TestCloseCommitsClean(t *testing.T) {
	f := fixtureFor(t, "os")
	metadataOps(f, 0, 4)
	want := recordTotals(f.store.cat.totals)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	ix, err := index.OpenBolt(filepath.Join(f.dataDir, indexFile), index.BoltOptions{Layout: index.V2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ix.Close() }()
	rec, ok := readRecord(t, ix)
	if !ok || !rec.Clean || rec.Totals != want || rec.Totals.Objects != 5 {
		t.Fatalf("record after Close %+v %v, want clean %+v", rec, ok, want)
	}
}

// TestIndexV1FromBeforeS4bIsRebuilt (upgrade, decision P6): a data root
// whose index.db is HFSIDX 1.0, as main wrote it before S4b, opens: the
// 1.0 file is removed unread and a 2.0 index is built. A 2.0 reader
// refuses a 1.0 file, so it could not be reused anyway.
func TestIndexV1FromBeforeS4bIsRebuilt(t *testing.T) {
	f := fixtureFor(t, "os")
	metadataOps(f, 0, 2)
	f.apply(f.write(objectID(1000), 0, []byte("old")))
	image := f.image()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(f.dataDir, indexFile)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	v1, err := index.OpenBolt(path, index.BoltOptions{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	if err = v1.Update(func(w index.Writer) error {
		return w.Put(index.Sum, sumKey(objectID(1000), 0), make([]byte, recordBytes))
	}); err != nil {
		t.Fatal(err)
	}
	_ = v1.Close()
	if _, err = index.OpenBolt(path, index.BoltOptions{Layout: index.V2}); !errors.Is(err, index.ErrVersion) {
		t.Fatalf("a 2.0 reader opened a 1.0 file: %v", err)
	}
	s, err := Open(t.Context(), f.data, f.journal, f.config, image)
	if err != nil {
		t.Fatal(err)
	}
	f.store = s
	if got := f.read(objectID(1000)); string(got) != "old" {
		t.Fatalf("read %q", got)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	v2, err := index.OpenBolt(path, index.BoltOptions{Layout: index.V2})
	if err != nil {
		t.Fatalf("index after the start is not 2.0: %v", err)
	}
	_ = v2.Close()
}

// indexSource reads the index alone (no layers).
type indexSource struct{ ix index.Index }

func (s indexSource) get(bucket string, key []byte) (v []byte, ok bool, err error) {
	err = s.ix.View(func(r index.Reader) (e error) { v, ok, e = r.Get(bucket, key); return })
	return
}

func (s indexSource) each(bucket string, fn func(k, v []byte) error) error {
	return s.ix.View(func(r index.Reader) error { return r.Scan(bucket, nil, nil, maxInt, fn) })
}

// TestExportReadsCommittedIndex (B5, plan 2.2): Export commits the layer
// first and then reads the index alone; the image is the whole catalog.
func TestExportReadsCommittedIndex(t *testing.T) {
	f := fixtureFor(t, "os")
	metadataOps(f, 0, 5)
	want := catalogOf(f.store)
	image, err := f.store.Export(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.store.mu.Lock()
	dirty := f.store.cat.current.keys != 0 || f.store.cat.closing != nil
	f.store.mu.Unlock()
	if dirty {
		t.Fatal("Export left the layer uncommitted")
	}
	c := newMapCatalog(f.config)
	c.load(image)
	got := normCatalog(catalogState{c.objects, c.entries, c.pins, c.retired})
	if !reflect.DeepEqual(got, want) {
		t.Fatal("exported image differs from the catalog")
	}
	if _, err = checkIndex(f.store.idx, f.config.Volume, f.config.Root, nil); err != nil {
		t.Fatalf("index after Export: %v", err)
	}
}

// TestOpenCommitsLoadedCatalog (B5): Open writes the image's catalog
// through to the index, whose checkpoint record matches a recount.
func TestOpenCommitsLoadedCatalog(t *testing.T) {
	f := fixtureFor(t, "os")
	metadataOps(f, 0, 4)
	image := f.image()
	_ = f.store.Close()
	f.reopen(image)
	rec, err := checkIndex(f.store.idx, f.config.Volume, f.config.Root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Totals.Objects != 5 || rec.Totals.Names != 4 {
		t.Fatalf("record after Open: %+v, want 5 objects and 4 names", rec.Totals)
	}
}

// within waits for ch at most 10 s, so a broken wait fails instead of
// hanging until the test timeout.
func within(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("waited 10 s for %s", what)
	}
}

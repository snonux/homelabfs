package normalnode

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review's tests of task 9d5, slice 6c4b (REVIEW-9d5-6c.md, "6c4b").

// Over random histories, with refused commands, retirements and new producers, and with and
// without the key: each manifest that a pass publishes is the one that the capture of 6c4
// makes, which holds every frame of every stream.
func TestR9d56c4bTheManifestOfWholeStreams(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			w := &r9d56c4World{claimWorld: newClaimWorld(t, 98000+seed, 256), rng: rand.New(rand.NewPCG(seed, 9864))}
			key := seed%3 != 0
			retired, passes := uint64(0), 0
			for n := range 34 {
				w.command(n)
				switch pick := w.rng.IntN(6); {
				case pick < 2:
					do := func() { w.wholeStreams(func() { w.mustPass(w.p) }) }
					if passes++; key {
						do()
					} else {
						w.withoutKey(do)
					}
				case pick == 2 && key:
					if o := w.p.observed(); o.ProvenCut > retired {
						w.retire(retired+1, o.ProvenCut)
						retired = o.ProvenCut
					}
				case pick == 3:
					w.restart()
				}
			}
			t.Logf("key %v, %d slots, %d passes, retired to %d; %d manifests compared so far", key, len(w.ledger), passes, retired, compared.Load())
		})
	}
}

var compared atomic.Int64

// wholeStreams runs pass and compares what it published. Nobody writes meanwhile.
func (w *claimWorld) wholeStreams(pass func()) {
	w.t.Helper()
	before, had := w.current()
	pass()
	after, _ := w.current()
	if had && after.Digest == before.Digest {
		return // it was not due
	}
	ctx := w.t.Context()
	a, _, generation, _ := w.p.r.installedAt()
	e, err := w.p.gather(ctx, a, generation)
	if err != nil {
		w.t.Fatal(err)
	}
	view := ckpt.View{Authority: a, Cut: after.Manifest.Cut}
	for _, s := range e.others {
		whole, _, err := readCopy(ctx, s, maxSnapshotOwnBytes)
		if err != nil {
			w.t.Fatal(err)
		}
		view.Streams = append(view.Streams, whole)
	}
	own := ckpt.Stream{Stream: e.own.Stream}
	if own.Anchor, own.Frames, err = readOwn(ctx, e.own.Source, w.closureOfA().serial.Next()); err != nil {
		w.t.Fatal(err)
	}
	view.Streams = append(view.Streams, own)
	m := after.Manifest
	meta := ckpt.Meta{Checkpoint: m.Checkpoint, Promise: m.Promise, Baseline: m.Baseline, Catalog: m.Catalog, Payload: m.Payload, Ledgers: m.Ledgers,
		Archive: m.Archive, Pins: m.Pins, Evidence: m.Evidence}
	if m.Predecessor != nil { // a new producer had no store open before the pass
		p, err := w.p.store.Checkpoint(ctx, *m.Predecessor)
		if err != nil {
			w.t.Fatal(err)
		}
		meta.Predecessor = &p.Manifest
	}
	want, err := ckpt.Capture(view, meta)
	if err != nil {
		w.t.Fatal(err)
	}
	// By their bytes: a decoded manifest has empty lists where a made one has none.
	if digest, err := record.ClosureCheckpointDigest(want); err != nil || digest != after.Digest {
		w.t.Fatalf("slot %d: another manifest than from whole streams: %v", m.Cut.Slot.Serial, err)
	}
	compared.Add(1)
}

func (w *claimWorld) current() (c closurestore.Checkpoint, ok bool) {
	if w.p.store == nil {
		return c, false
	}
	c, ok, err := w.p.store.Current()
	if err != nil {
		w.t.Fatal(err)
	}
	return c, ok
}

// The largest claims a client can make. It logs the bytes of the claim in an artifact.
func TestR9d56c4bLargestClaim(t *testing.T) {
	w := newClaimWorld(t, 98100, 256)
	file := w.file(roleC, "file")
	limit := w.clients[roleC].limit
	try := func(what string, c fsapi.Command) {
		code := w.done(roleC, c).Code
		claims := w.claims()
		raw, err := json.Marshal(claims[len(claims)-1])
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: %v, %d bytes", what, code, len(raw))
	}
	for at := range 3 {
		try(fmt.Sprint("16 KiB at ", at*limit), fsapi.Command{Operation: fsapi.Write, Object: file, Offset: int64(at * limit), Data: bytes.Repeat([]byte{0xff}, limit)})
	}
	try("the longest name", fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(roleC), Name: strings.Repeat("\x01", 255), Mode: 0o644, Flags: clientFlags})
}

// A pass over a growing history, with the store in a real directory and the collector
// stopped, so that only what the pass holds is measured.
func TestR9d56c4bMemoryOverTheHistory(t *testing.T) {
	if !stoppedGC(t) {
		return
	}
	w := newClaimWorld(t, 98300, 2000)
	stopProducer(t, w.p)
	dir, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.p = w.producerAt(roleA, dir, 1)
	copies := copiesFor(w.clientWorld)
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	w.large(file, 15)
	for {
		copies.feedAll() // not beside the pass: it holds whole streams itself
		copies.releases("all", false)
		slots := uint64(len(w.ledger))
		if slots%96 == 0 {
			var m runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&m)
			most := float64(peak(func() { w.mustPass(w.p) })) / 1e6
			// peak collects at 5 % above what is live, and the world's own disks are live.
			t.Logf("slot %d: %.1f MB, of which up to %.1f are garbage beside %.1f MB of the world", slots, most, float64(m.HeapAlloc)/20e6, float64(m.HeapAlloc)/1e6)
		} else {
			w.mustPass(w.p)
		}
		w.retire(1, slots-1)
		if slots == 288 {
			return
		}
		w.large(file, 16)
	}
}

// The worst pass of TestPassMemory with the collector as the daemon has it: what the heap
// takes on top, garbage included. It only logs.
func TestR9d56c4bMemoryWithGarbage(t *testing.T) {
	if os.Getenv("GOGC") != "" {
		t.Skip("GOGC is set")
	}
	w := newClaimWorld(t, 98200, 256)
	stopProducer(t, w.p)
	dir, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.p = w.producerAt(roleA, dir, 1)
	stop := copiesFor(w.clientWorld).beside()
	file := w.file(roleC, "file")
	n := w.untilFull(file, 16<<10)
	r9Heap(t, "the first checkpoint", w.preparedPass())
	w.retire(1, uint64(n))
	w.untilFull(file, 16<<10)
	stopProducer(t, w.p)
	w.p = w.producerAt(roleA, dir, 1)
	r9Heap(t, "over another one", w.preparedPass())
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

// preparedPass is fullPass without its own measurement, which sets another collector.
func (w *claimWorld) preparedPass() (run func()) {
	w.t.Helper()
	ctx := w.t.Context()
	a, _, generation, _ := w.p.r.installedAt()
	e, err := w.p.gather(ctx, a, generation)
	if err != nil {
		w.t.Fatal(err)
	}
	cut, err := w.p.awaitCut(ctx, a, w.closureOfA())
	if err != nil {
		w.t.Fatal(err)
	}
	fillLedger(&cut.state, daemonLedger)
	w.nodes[roleA].r.roles.cfg.Limits.Ledger = daemonLedger
	return func() {
		_, err := barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
			return e.captureBeside(ctx, cut)
		}}.Capture(ctx, a.Closure)
		if err == nil {
			err = w.p.prove(ctx, a, e.store)
		}
		w.nodes[roleA].r.roles.cfg.Limits.Ledger = 256
		if err != nil {
			w.t.Fatal(err)
		}
	}
}

func r9Heap(t *testing.T, what string, do func()) {
	t.Helper()
	runtime.GC()
	runtime.GC()
	var before, after, m runtime.MemStats
	runtime.ReadMemStats(&before)
	var heap, sys atomic.Uint64
	end, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			runtime.ReadMemStats(&m)
			heap.Store(max(heap.Load(), m.HeapAlloc))
			sys.Store(max(sys.Load(), m.HeapInuse))
			select {
			case <-end:
				return
			case <-time.After(200 * time.Microsecond):
			}
		}
	}()
	do()
	close(end)
	<-done
	runtime.ReadMemStats(&after)
	t.Logf("%s: live before %.1f MB; at most %.1f MB more on the heap with garbage (%.1f in use by spans); %.1f MB allocated in all, %d collections",
		what, float64(before.HeapAlloc)/1e6, float64(heap.Load()-before.HeapAlloc)/1e6, float64(sys.Load()-before.HeapInuse)/1e6,
		float64(after.TotalAlloc-before.TotalAlloc)/1e6, after.NumGC-before.NumGC)
}

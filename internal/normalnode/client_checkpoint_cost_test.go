package normalnode

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c4b: what a pass costs as the history grows.

// large writes n slots with the largest write a client may send.
func (w *claimWorld) large(file fsapi.ObjectID, n int) {
	w.t.Helper()
	for range n {
		slot := len(w.ledger) + 1
		data := bytes.Repeat([]byte{byte(slot)}, w.clients[roleC].limit)
		if code := w.done([]int{roleB, roleC}[slot%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: data}).Code; code != fsapi.OK {
			w.t.Fatalf("slot %d: %v", slot, code)
		}
		claims := w.claims()
		w.ledger = append(w.ledger, claims[len(claims)-1])
	}
}

// artifactReads counts the reads of artifacts that do makes.
func artifactReads(d *r9d56c4Disk, do func()) map[string]int {
	reads := map[string]int{}
	count := func(name string) error {
		if strings.Contains(name, "/artifact-") {
			reads[name]++
		}
		return nil
	}
	d.read.Store(&count)
	defer d.read.Store(nil)
	do()
	return reads
}

// Whatever the history, a pass reads each artifact once: the old ones at the look for the
// base and the new ones after they were written.
func TestPassOverALongHistory(t *testing.T) {
	w := newClaimWorld(t, 9800, 1000)
	stop := copiesFor(w.clientWorld).beside()
	d := w.r9d56c4Reads()
	file := w.file(roleC, "file")
	w.ledger = w.claims()
	w.large(file, 15)
	for {
		start := time.Now()
		reads := artifactReads(d, func() { w.mustPass(w.p) })
		took, slots := time.Since(start), len(w.ledger)
		most, total := 0, 0
		for _, n := range reads {
			most, total = max(most, n), total+n
		}
		if most != 1 || len(reads) != slots/16+1+min(1, slots/16-1) { // claims, and the baselines of the old and the new checkpoint
			t.Errorf("slot %d: %d artifacts read %d times, one of them %d times", slots, len(reads), total, most)
		}
		if slots%80 == 0 {
			t.Logf("slot %d: a pass takes %v and reads %d artifacts %d times, one of them %d times", slots, took.Round(time.Millisecond), len(reads), total, most)
		}
		w.retire(1, uint64(slots)-1)
		if slots == 320 {
			break
		}
		w.large(file, 16)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	w.readingRates()
}

// readingRates logs what the claims of the current checkpoint cost the first time and
// later, for the estimate of a pass near a full ledger.
func (w *claimWorld) readingRates() {
	w.t.Helper()
	current, _, err := w.p.store.Current()
	if err != nil {
		w.t.Fatal(err)
	}
	size, known, took := uint64(0), baseline.Decoded{}, [2]time.Duration{}
	for i := range took {
		known.Pass()
		start := time.Now()
		b, err := readContent(w.t.Context(), w.p.store, current.Manifest, &known)
		if took[i] = time.Since(start); err != nil {
			w.t.Fatal(err)
		}
		size = 0
		for _, r := range b.Ranges {
			size += r.Artifact.Length
		}
	}
	rate := func(d time.Duration) float64 { return float64(size) / d.Seconds() / 1e6 }
	w.t.Logf("%.1f MB of claims: %.0f MB/s the first time, %.0f MB/s later", float64(size)/1e6, rate(took[0]), rate(took[1]))
}

// TestPassMemory is the worst case of a pass against what it reserves: the daemon's limits,
// a ledger as full as it gets, as many of the largest writes as the view takes, all of them
// new, and behind them a checkpoint of the same size, which a new producer must decode. The
// store is a real directory, since a simulated disk is memory itself.
func TestPassMemory(t *testing.T) {
	if !stoppedGC(t) {
		return
	}
	for _, size := range []int{12 << 10, 16 << 10} {
		first, next, reserved := passMemory(t, size)
		t.Logf("writes of %d bytes: %.1f MB, and %.1f over another checkpoint; %.1f are reserved", size, float64(first)/1e6, float64(next)/1e6, float64(reserved)/1e6)
		if max(first, next) > reserved {
			t.Errorf("a pass with writes of %d bytes takes more than it reserves", size)
		}
	}
}

func passMemory(t *testing.T, size int) (first, next, reserved uint64) {
	w := newClaimWorld(t, 9810, 256)
	stopProducer(t, w.p)
	dir, err := vfs.NewOS(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.p = w.producerAt(roleA, dir, 1)
	stop := copiesFor(w.clientWorld).beside()
	file := w.file(roleC, "file")
	n := w.untilFull(file, size)
	first = w.fullPass()
	w.retire(1, uint64(n)) // all but the newest slot: slot 1 made the file
	w.untilFull(file, size)
	stopProducer(t, w.p)
	w.p = w.producerAt(roleA, dir, 1)
	next = w.fullPass()
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	return first, next, passBytes(ledgerLimits(daemonLedger))
}

const daemonLedger = 32768

// untilFull writes size bytes at a time until the view takes no more, and says how often.
func (w *claimWorld) untilFull(file fsapi.ObjectID, size int) int {
	w.t.Helper()
	for n := 0; ; n++ {
		code := w.done([]int{roleB, roleC}[n%2], fsapi.Command{Operation: fsapi.Write, Object: file, Data: bytes.Repeat([]byte{byte(n)}, size)}).Code
		if code == fsapi.Unavailable {
			return n
		}
		if code != fsapi.OK {
			w.t.Fatalf("write %d: %v", n, code)
		}
	}
}

// fullPass captures and proves as a pass does, with a ledger that is made full, and
// returns the memory that it took.
func (w *claimWorld) fullPass() uint64 {
	w.t.Helper()
	a, _, generation, _ := w.p.r.installedAt()
	e, err := w.p.gather(w.t.Context(), a, generation)
	if err != nil {
		w.t.Fatal(err)
	}
	cut, err := w.p.awaitCut(w.t.Context(), a, w.closureOfA())
	if err != nil {
		w.t.Fatal(err)
	}
	fillLedger(&cut.state, daemonLedger)
	limits := &w.nodes[roleA].r.roles.cfg.Limits
	defer func(n int) { limits.Ledger = n }(limits.Ledger)
	limits.Ledger = daemonLedger
	most := peak(func() {
		_, err = barrier.ClosureCapturer{Publish: e.Publish, View: func(ctx context.Context, _ record.UUID) (ckpt.View, ckpt.Meta, error) {
			return e.captureBeside(ctx, cut)
		}}.Capture(w.t.Context(), a.Closure)
		if err == nil {
			err = w.p.prove(w.t.Context(), a, e.store)
		}
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return most
}

// The manifest of streams that are read frame by frame is that of the whole streams, at
// the newest cut and at older ones, above which A's grants are unresolved. What is kept are
// the frames of the slots after the checkpoint before, and no acceptance.
func TestReadStreamsGiveTheSameManifest(t *testing.T) {
	w, e, cut := fourMore(t)
	for serial := uint64(4); serial <= 7; serial++ {
		cut.Cut = w.ledger[serial-1].Evidence.Selected
		r := e.reader(cut)
		view := ckpt.View{Authority: e.a, Cut: cut.Cut}
		for _, s := range e.others {
			stream, err := r.copy(t.Context(), s)
			if err != nil {
				t.Fatal(err)
			}
			view.Streams = append(view.Streams, stream)
		}
		whole := view
		whole.Streams = append([]ckpt.Stream(nil), view.Streams...)
		own, err := r.own(t.Context(), e.own, cut.next)
		if err != nil {
			t.Fatal(err)
		}
		all := ckpt.Stream{Stream: e.own.Stream}
		if all.Anchor, all.Frames, err = readOwn(t.Context(), e.own.Source, cut.next); err != nil {
			t.Fatal(err)
		}
		view.Streams, whole.Streams = append(view.Streams, own), append(whole.Streams, all)
		same(t, e, view, whole, int(7-serial))
		keptOnly(t, view, 3)
	}
}

// fourMore is a world with a checkpoint at slot 3 and a cut at slot 7.
func fourMore(t *testing.T) (*claimWorld, *checkpointEvidence, clientCut) {
	t.Helper()
	w := newClaimWorld(t, 9820, 256)
	w.more(3)
	w.mustPass(w.p)
	w.more(4)
	a, _, generation, _ := w.p.r.installedAt()
	e, err := w.p.gather(t.Context(), a, generation)
	if err != nil {
		t.Fatal(err)
	}
	cut, err := w.p.awaitCut(t.Context(), a, w.closureOfA())
	if err != nil {
		t.Fatal(err)
	}
	return w, e, cut
}

// Of what the checkpoint before covers only its unresolved grants can be needed again.
func TestReadStreamsKeepCoveredGrants(t *testing.T) {
	_, e, cut := fourMore(t)
	r := e.reader(cut)
	r.covered[e.own.Stream] = cut.next
	own, err := r.own(t.Context(), e.own, cut.next)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := ckpt.View{Streams: []ckpt.Stream{own}}.Frames()
	if err != nil {
		t.Fatal(err)
	}
	for ref := range frames {
		if ref.Kind != record.NormalGrantKind {
			t.Errorf("a covered frame of kind %d is kept", ref.Kind)
		}
	}
	if len(frames) != 4 {
		t.Errorf("%d of the 4 grants after the checkpoint before are kept", len(frames))
	}
}

// same wants one manifest from both views, with n grants without a result.
func same(t *testing.T, e *checkpointEvidence, read, whole ckpt.View, n int) {
	t.Helper()
	meta := ckpt.Meta{Checkpoint: id(0x41), Predecessor: &e.current.Manifest, Baseline: e.current.Manifest.Baseline, Catalog: record.Hash{1}, Payload: record.Hash{2}, Ledgers: record.Hash{3}}
	want, err := ckpt.Capture(whole, meta)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ckpt.Capture(read, meta)
	if err != nil || !reflect.DeepEqual(got, want) || len(got.Unresolved) != n {
		t.Fatalf("slot %d: another manifest, %d unresolved: %v", read.Cut.Slot.Serial, len(got.Unresolved), err)
	}
	for _, s := range got.Slots {
		if s.Result == nil {
			t.Fatalf("slot %d without its result", s.Serial)
		}
	}
}

// keptOnly wants no frame in memory but what a manifest can name of the slots after before.
func keptOnly(t *testing.T, view ckpt.View, before uint64) {
	t.Helper()
	frames, err := view.Frames()
	if err != nil {
		t.Fatal(err)
	}
	for ref, raw := range frames {
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		slot, named, err := slotOf(r.Payload)
		if p, ok := r.Payload.(record.NormalResult); ok {
			slot, named = p.Selected.Slot, true
		}
		if err != nil || !named || slot.Serial <= before || ref.Kind == record.NormalAcceptanceKind {
			t.Fatalf("a frame of kind %d of slot %d is kept: %v", ref.Kind, slot.Serial, err)
		}
	}
}

// An artifact that this pass has read and then written is read again by the proof: the disk
// may have taken other bytes. No pass of today does that; the cure of D7 will.
func TestWrittenArtifactIsReadAgain(t *testing.T) {
	w := newClaimWorld(t, 9830, 256)
	d := w.r9d56c4Reads()
	w.more(2)
	w.mustPass(w.p)
	a, _, generation, _ := w.p.r.installedAt()
	e, err := w.p.gather(t.Context(), a, generation)
	if err != nil {
		t.Fatal(err)
	}
	read := func() (b baseline.Baseline, n int) {
		reads := artifactReads(d, func() { b, err = readContent(t.Context(), e.store, e.current.Manifest, &w.p.decoded) })
		if err != nil {
			t.Fatal(err)
		}
		return b, len(reads)
	}
	b, n := read()
	if n != 1 {
		t.Fatalf("%d artifacts read, not only the baseline", n)
	}
	e.fresh = w.ledger
	if again, err := e.putClaims(t.Context(), b); err != nil || again.Ranges[0] != b.Ranges[0] {
		t.Fatalf("another artifact: %v", err)
	}
	if _, n = read(); n != 2 {
		t.Fatalf("%d artifacts read after the write", n)
	}
}

// stoppedGC reports whether the collector stops the program for all of its work, and else
// runs the test in a process where it does. Only then is peak what the program holds, and
// about 5 % more: a collector beside the program counts everything as held that is
// allocated while it works, which on a busy machine is as much again.
func stoppedGC(t *testing.T) bool {
	t.Helper()
	const setting = "gcstoptheworld=2"
	if strings.Contains(os.Getenv("GODEBUG"), setting) {
		return true
	}
	c := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v", "-test.count=1")
	c.Env = append(os.Environ(), "GODEBUG="+setting)
	out, err := c.CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Errorf("in a process of its own: %v", err)
	}
	return false
}

// TestCheckpointBytes holds the largest checkpoint against what the archive's limit takes it
// for: a view as full as it gets of the largest writes, without a permanent ledger, where the
// baseline has every claim itself, and with one, which is full.
func TestCheckpointBytes(t *testing.T) {
	size := func(disk *gcDisk) (n uint64) {
		for name, data := range diskFiles(t, disk) {
			if strings.Contains(name, "closure-v3") {
				n += uint64(len(data))
			}
		}
		return n
	}
	check := func(name string, got, most uint64) {
		t.Logf("%s: %d bytes of %d", name, got, most)
		if got > most || got < most/8 {
			t.Errorf("%s: a checkpoint of %d bytes is taken for at most %d", name, got, most)
		}
	}
	plain := newClientWorld(t, 9820, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := plain.producerAt(roleA, disk, 1)
	defer stopProducer(t, p)
	file, code := plain.file(roleC, "file"), fsapi.OK
	for code == fsapi.OK {
		code = plain.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 16<<10)}).Code
	}
	if code != fsapi.NoSpace {
		t.Fatal(code)
	}
	plain.mustPass(p)
	check("without a ledger", size(disk), plain.nodes[roleA].r.largestCheckpoint())

	w := newClaimWorld(t, 9830, 256)
	w.untilFull(w.file(roleC, "file"), 16<<10)
	w.fullPass()
	check("with a full ledger", size(w.disk), checkpointBytes(ledgerLimits(daemonLedger)))

	var unset logicalview.Limits
	if got := checkpointBytes(unset); got != checkpointBytes(unset.WithDefaults()) || got < 1<<20 {
		t.Errorf("without bounds: %d bytes", got)
	}
}

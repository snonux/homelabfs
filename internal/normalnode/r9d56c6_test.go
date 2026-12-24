package normalnode

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// The review of 9d5 slice 6c6: receipts that left the image.

// r9Replay restores k and does again what A's ledger has after it, which must all fit. Then
// the files are A's, and no operation up to there goes a second time, at its own position or
// at the next one.
func (w *retireWorld) r9Replay(k publishedCheckpoint) {
	w.t.Helper()
	view, err := w.restore(k.whole)
	if err != nil {
		w.t.Fatalf("the checkpoint at %d: %v", k.serial(), err)
	}
	ledger := w.everyClaim()
	last := k.serial()
	for _, c := range ledger[k.serial():] {
		if c.Evidence == nil {
			break
		}
		if _, err := view.Stage(w.t.Context(), c.Stage); err != nil {
			w.t.Fatalf("slot %d over the checkpoint at %d: %v", c.Stage.Slot.Serial, k.serial(), err)
		}
		if err := errors.Join(view.Select(w.t.Context(), *c.Evidence), view.Publish(w.t.Context(), *c.Evidence)); err != nil {
			w.t.Fatalf("slot %d is not published again: %v", c.Stage.Slot.Serial, err)
		}
		last = c.Stage.Slot.Serial
	}
	cut := ledger[last-1].Evidence.Selected
	if last == w.published() {
		_, err := w.closureOfA().view.CheckpointState(w.t.Context(), cut)
		if err == nil {
			w.sameAsA(view)
		} else if !errors.Is(err, fsapi.Busy) { // a slot is open at A
			w.t.Fatalf("A at slot %d: %v", last, err)
		}
	}
	state, err := view.CheckpointState(w.t.Context(), cut)
	if err != nil {
		w.t.Fatalf("the restored view at slot %d: %v", last, err)
	}
	at := state.Versions[0].Images[0].Image.Position.Sequence
	for _, c := range ledger[:last] {
		for _, own := range []bool{true, false} {
			again := c.Stage
			again.Slot = cut.Slot
			again.Slot.Serial, again.Previous = last+1, &cut
			again.Operations = slices.Clone(again.Operations)
			if len(again.Operations) > 0 && !own {
				again.Operations[0].Position.Sequence = at + 1
			}
			if _, err := view.Stage(w.t.Context(), again); !errors.Is(err, fsapi.Stale) {
				w.t.Fatalf("slot %d once more, at its own position %v: %v", c.Stage.Slot.Serial, own, err)
			}
		}
	}
}

// A fills the volume with the room of the receipts that left, and is killed at each step of
// the next pass, or the step alone fails. What is on the disk takes every write again.
func TestR9d56c6KilledWithAFullVolume(t *testing.T) {
	for _, dies := range []bool{true, false} {
		t.Run(fmt.Sprint("dies ", dies), func(t *testing.T) {
			t.Parallel()
			for k, more := 0, true; more; k++ {
				w := newRetireWorld(t, 54000+uint64(k), 8)
				file := w.file(roleC, "file")
				w.file(roleB, "of B")
				for range 2 {
					for range 10 {
						if code := w.write(file); code != fsapi.OK {
							t.Fatal(code)
						}
					}
					w.net.settle()
					w.copies.feedAll()
					w.mustPass(w.p)
				}
				w.fill(file, 0)
				w.net.settle()
				w.copies.feedAll()
				seen := 0
				step := func(string) error {
					if seen++; seen == k+1 || dies && seen > k {
						return errInjected
					}
					return nil
				}
				w.disk.step.Store(&step)
				err := w.p.pass(t.Context())
				w.disk.step.Store(nil)
				if more = seen > k; !more && err != nil {
					t.Fatal(err)
				}
				if !dies { // the next pass makes good, and the floor goes up once more
					w.mustPass(w.p)
					if code := w.write(file); code != fsapi.OK {
						t.Fatalf("step %d: %v", k, code)
					}
				}
				w.p.cancel()
				_ = w.p.closeStore()
				w.disk.Crash()
				w.r9Replay(w.newest())
			}
		})
	}
}

// The model of 6c5d, in which every disk fails, now with images that lost receipts: what is
// on A's disk in the end is restored and replayed.
func TestR9d56c6EveryDiskAlone(t *testing.T) {
	var tally r9Tally
	var floored, declined atomic.Int64
	const seeds = 24 // about 25 s; the review ran 60
	enough := func() bool { return floored.Load() > 0 && declined.Load() > 0 }
	// With -race calls time out, and fewer retire twice (one to three floors in 24
	// seeds): then more seeds, never a lower bar.
	for from := uint64(0); from < 4*seeds && !enough(); from += seeds {
		t.Run(fmt.Sprint("seeds from ", from), func(t *testing.T) {
			for seed := from; seed < from+seeds; seed++ {
				t.Run(fmt.Sprint(seed), func(t *testing.T) {
					t.Parallel()
					w := r9History(t, 54100+seed, &tally, 3)
					if live, all := w.live(), w.everyClaim(); len(all) == 0 || len(live) == len(all) {
						return // nothing retired; perhaps no checkpoint
					}
					k := w.newest()
					if k.files.Image.ReceiptFloor > 0 {
						floored.Add(1)
					}
					for _, c := range k.state.Claims {
						if c.Evidence.NoEffect {
							declined.Add(1)
						}
					}
					w.r9Replay(k)
				})
			}
		})
	}
	t.Logf("%d checkpoints with a floor, %d slots without effect", floored.Load(), declined.Load())
	if !enough() {
		t.Error("too little")
	}
}

// Every message that C ever sent comes again when the receipts of its operations are gone
// from the visible image. A says what it said before, and nothing has a second effect.
func TestR9d56c6EverythingAgainWithoutReceipts(t *testing.T) {
	w := newRetireWorld(t, 54200, 3)
	file := w.file(roleC, "file")
	for _, data := range []string{"first", "second"} {
		w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(data)})
	}
	w.writes(roleB, "of B")
	w.net.settle()
	w.copies.feedAll()
	old := w.r9Old()
	w.copies.releases("all", false)
	cancelled, before := w.cancels(), w.r9Repeat(old)
	w.mustPass(w.p)
	w.writes(roleB, "the next candidate")
	w.net.settle()
	if image, _ := w.image(); image.ReceiptFloor != 4 || len(image.Receipts) != 1 {
		t.Fatalf("floor %d, %d receipts", image.ReceiptFloor, len(image.Receipts))
	}
	use := w.use()
	for range 2 { // the second time on another session
		if after := w.r9Repeat(old); !slices.Equal(before, after) {
			t.Fatalf("%q\nthen %q", before, after)
		}
		// The repeats above sent the requests again, so there are more of them to cancel.
		if again := w.cancels(); again != strings.Repeat(cancelled, len(again)/len(cancelled)) {
			t.Errorf("CANCEL: %s then %s", cancelled, again)
		}
		w.away(roleC, w.sessionOf(roleC))
		w.net.settle()
		w.net.open(roleA, roleC)
		w.net.settle()
	}
	if w.published() != 5 || w.use() != use {
		t.Fatalf("slot %d, %+v then %+v", w.published(), use, w.use())
	}
	if r := w.done(roleB, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 64}); string(r.Data) != "second" {
		t.Fatalf("%q", r.Data)
	}
}

// One store with versions 1, 2 and 3. Each can be restored alone, and is replayed to today.
// Then the key goes and comes back, with version 3 as the current one, whole or damaged.
func TestR9d56c6VersionsAndTheKey(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		t.Run(fmt.Sprint("damaged ", damaged), func(t *testing.T) {
			w := newRetireWorld(t, 54300, 2)
			w.fed(2)
			w.withoutKey(func() { w.again(); w.mustPass(w.p) })
			w.again()
			for range 3 {
				w.fed(2)
				w.mustPass(w.p)
			}
			w.fed(2)
			var floors []uint64
			if err := w.p.closeStore(); err != nil {
				t.Fatal(err)
			}
			for _, k := range w.chain(w.disk.Simulator) {
				floors = append(floors, k.files.Image.ReceiptFloor)
				if k.whole.Ranged() {
					w.r9Replay(k)
				}
			}
			if !slices.Equal(floors, []uint64{6, 4, 0, 0}) {
				t.Fatalf("floors %v", floors)
			}
			if damaged {
				damage(t, w.disk.Simulator, w.newestBaseline(), nil)
			}
			before := diskFiles(t, w.disk)
			w.withoutKey(func() {
				w.again()
				for range 2 {
					if err := w.p.pass(t.Context()); err == nil {
						t.Fatal("a pass without the key")
					} else if !damaged && !errors.Is(err, errRetirementKey) {
						t.Fatal(err)
					}
				}
			})
			if !maps.Equal(before, diskFiles(t, w.disk)) {
				t.Fatal("something was written")
			}
			w.keeps("without the key", 9, 10)
			w.again()
			if damaged {
				// Only the lifetime that published knows the list: the claims are not lost, but
				// publishing ends, and nothing is written over.
				if err := w.p.pass(t.Context()); err == nil || !maps.Equal(before, diskFiles(t, w.disk)) {
					t.Fatal(err)
				}
				w.keeps("damaged", 9, 10)
				return
			}
			w.mustPass(w.p)
			w.r9Replay(w.newest())
		})
	}
}

func (w *retireWorld) newestBaseline() string {
	w.t.Helper()
	return w.newest().manifest.Baseline.Name
}

// The newest checkpoint of version 3 is healed to the same bytes: right after its turn, with
// a pending request for the next slot, and after the next candidate has a higher floor.
func TestR9d56c6HealedWithAFloor(t *testing.T) {
	w := newRetireWorld(t, 54400, 2)
	for range 2 {
		w.fed(2)
		w.mustPass(w.p)
	}
	k := w.newest()
	if k.files.Image.ReceiptFloor != 2 {
		t.Fatal(k.files.Image.ReceiptFloor)
	}
	whole := diskFiles(t, w.disk)
	damage(t, w.disk.Simulator, k.manifest.Baseline.Name, nil)
	// A turn has nothing to do; a view that still had claims would ask for the proof.
	current, _, err := w.p.store.Current()
	if err != nil {
		t.Fatal(err)
	}
	harm := w.p.prove(t.Context(), w.authority, w.p.store)
	if !damaged(harm) || w.p.list.of != current.Digest {
		t.Fatal(harm)
	}
	if err := w.p.heal(t.Context(), w.authority, w.closureOfA(), w.p.store, harm); err != nil {
		t.Fatal(err)
	}
	w.sameFiles(whole)
	w.fed(1)
	damage(t, w.disk.Simulator, k.manifest.Baseline.Name, nil)
	w.mustPass(w.p) // the next one replaces it; the list comes from memory
	w.fed(2)
	w.mustPass(w.p)
	w.keeps("after both")
	w.r9Replay(w.newest())
}

// Exactly at each bound: 63 claims, the last entry of the ledger, and a volume in whose way
// only receipts are. The answers, and what a pass changes about them.
func TestR9d56c6AtTheBounds(t *testing.T) {
	t.Run("the ledger", func(t *testing.T) {
		const limit = 40
		c := newLedgerWorld(t, 54500, limit)
		w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: 1})}, copies: copiesFor(c), every: 8}
		w.copies.asInventory()
		w.p = w.producerAt(roleA, w.disk, w.every)
		t.Cleanup(func() { stopProducer(t, w.p) })
		file := w.file(roleC, "file")
		w.file(roleB, "of B")
		for n := 3; n <= limit; n++ {
			if code := w.write(file); code != fsapi.OK {
				t.Fatalf("mutation %d of %d: %v", n, limit, code)
			}
			if n%9 == 0 {
				w.net.settle()
				w.copies.feedAll()
				w.mustPass(w.p)
			}
		}
		w.refuses("the ledger is full", file, fsapi.NoSpace)
		w.net.settle()
		w.copies.feedAll()
		w.mustPass(w.p) // every slot counts now
		w.keeps("at the end")
		w.refuses("for good", file, fsapi.NoSpace)
		k := w.newest()
		if k.serial() != limit {
			t.Fatal(k.serial())
		}
		view, err := w.restore(k.whole)
		if err != nil {
			t.Fatal(err)
		}
		w.sameAsA(view)
		if err := view.AskLedger(id(180)); !errors.Is(err, fsapi.NoSpace) {
			t.Fatal(err)
		}
	})
	t.Run("63 claims", func(t *testing.T) {
		w := newRetireWorld(t, 54510, 16)
		file, _ := w.full()
		for round := range 3 { // the same at any height of the floor
			if round > 0 {
				_, _ = w.fillAgain(file)
			}
			if n := len(w.live()); n != 63 {
				t.Fatalf("%d claims", n)
			}
			w.refuses("63", file, fsapi.Unavailable)
			w.mustPass(w.p)
			w.keeps("a pass")
		}
	})
	t.Run("the volume", func(t *testing.T) {
		w := newRetireWorld(t, 54520, 16)
		file := w.file(roleC, "file")
		w.file(roleB, "of B")
		size := w.fill(file, 0)
		w.net.settle()
		w.copies.feedAll()
		next := fsapi.Command{Operation: fsapi.Write, Object: file, Offset: size, Data: bytes.Repeat([]byte{7}, 256)}
		if code := w.done(roleC, next).Code; code != fsapi.NoSpace {
			t.Fatal(code)
		}
		claims := len(w.live())
		w.every = 1
		w.again()
		w.mustPass(w.p)
		if code := w.done(roleC, next).Code; code != fsapi.OK {
			t.Fatalf("after %d receipts may go: %v", claims, code)
		}
		w.net.settle()
		w.copies.feedAll()
		w.mustPass(w.p)
		w.r9Replay(w.newest())
	})
}

// The changed order in refuseBehind: with a slot open and not late, a finished operation is
// refused at once and leaves nothing, and neither the queue nor the holder feel it.
func TestR9d56c6FinishedOperationAnyTime(t *testing.T) {
	w := newRetireWorld(t, 54600, 1)
	w.writes(roleB, "of B")
	w.writes(roleC, "of C")
	w.net.settle()
	w.copies.feedAll()
	w.mustPass(w.p)
	old := w.r9Old()
	var request []byte
	for _, f := range old {
		if c, err := record.DecodeControl(f.Body); err == nil {
			if _, ok := c.Payload.(record.Request); ok {
				request = f.Body
			}
		}
	}
	c, err := record.DecodeControl(request)
	if err != nil {
		t.Fatal(err)
	}
	use := w.use()
	for n := range 20 {
		b, err := w.create(roleB, fmt.Sprint("b", n))
		if err != nil {
			t.Fatal(err)
		}
		w.r9Forget()
		if err := w.net.send(roleC, roleA, c.Payload); err != nil {
			t.Fatal(err)
		}
		q, err := w.create(roleC, fmt.Sprint("c", n))
		if err != nil {
			t.Fatal(err)
		}
		// With -race a slot can be open for longer than testHolderWait: then try again.
		for i, code := range map[int]fsapi.Errno{roleB: w.code(b), roleC: w.code(q)} {
			for try := 0; code == fsapi.Unavailable && try < 20; try++ {
				time.Sleep(testHolderWait)
				code = w.done(i, fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(i), Name: fmt.Sprint("again", i, n), Mode: 0o644, Flags: clientFlags}).Code
			}
			if code != fsapi.OK {
				t.Fatalf("%d: %v; A: %v", n, code, w.net.carriers[roleA].LastError())
			}
		}
	}
	w.net.settle()
	if now := w.use(); now.IDs != use.IDs+40 || w.published() != 42 {
		t.Fatalf("%+v then %+v, slot %d", use, now, w.published())
	}
	said := 0
	for _, f := range w.r9Sent(roleA, roleC) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if r, ok := m.Payload.(record.RequestReply); ok && r.Code == uint16(fsapi.Stale) {
				said++
			}
		}
	}
	if said != 20 {
		for _, f := range w.r9Sent(roleA, roleC) {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if r, ok := m.Payload.(record.RequestReply); ok {
					t.Logf("%+v; asked %+v", r, c.Payload)
				}
			}
		}
		t.Fatalf("Stale %d times; A: %v", said, w.net.carriers[roleA].LastError())
	}
}

// Passes of two kinds in turn, failed and kept, over a full view: the answer follows the last
// one until the fifth that kept, and one good turn ends it all.
func TestR9d56c6KeptAndFailedInTurn(t *testing.T) {
	w := newRetireWorld(t, 54700, 16)
	file, _ := w.full()
	streams, kept := w.p.o.Streams, 0
	for n := range 14 {
		fails := n%2 == 1
		w.p.o.Streams = beforeListing(streams, func(string) error {
			if fails {
				return errInjected
			}
			return nil
		})
		var err error
		w.without(func() { err = w.p.timed(t.Context()) })
		want := fsapi.Unavailable
		if !fails {
			kept++
		}
		if fails || kept >= keptLimit {
			want = fsapi.NoSpace
		}
		if (err != nil) != (want == fsapi.NoSpace) {
			t.Fatalf("pass %d: %v", n, err)
		}
		w.refuses(fmt.Sprint("pass ", n), file, want)
	}
	w.p.o.Streams = streams
	if err := w.p.timed(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := w.write(file); code != fsapi.OK {
		t.Fatal(code)
	}
	if s := w.nodes[roleA].r.adminRetirement(nil); s.State != "OK" || s.LastPass != "" {
		t.Fatalf("%+v", s)
	}
}

// Clients write while passes run without a pause over a history that is long for a test. A
// pass holds up neither a write nor a read for its own length.
func TestR9d56c6WritesDuringLongPasses(t *testing.T) {
	w := newRetireWorld(t, 54800, 16, rolls)
	file := w.file(roleC, "file")
	w.file(roleB, "of B")
	data := bytes.Repeat([]byte{3}, 1<<10)
	write := func() time.Duration {
		began := time.Now()
		if code := w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: data}).Code; code != fsapi.OK {
			t.Fatal(code)
		}
		return time.Since(began)
	}
	var alone, during []time.Duration
	for range 8 {
		for range 32 {
			alone = append(alone, write())
		}
		w.net.settle()
		w.copies.feedAll()
		w.mustPass(w.p)
	}
	// Slow the pass down where it reads: the disk of the store is a hundred times slower.
	var passes, took atomic.Int64
	d := w.r9d56c4Reads()
	w.p.copyWait = 5 * time.Minute // the test's own feeding is slow with -race
	slow := func(string) error { time.Sleep(20 * time.Millisecond); return nil }
	d.read.Store(&slow)
	for round := range 3 {
		w.net.settle()
		w.copies.feedAll()
		for range 16 {
			write()
		}
		w.net.settle()
		w.copies.feedAll()
		stop := w.copies.beside() // the cut may be of a write that came just now
		ended := make(chan error, 1)
		go func() {
			began := time.Now()
			err := w.p.pass(t.Context())
			passes.Add(1)
			took.Add(int64(time.Since(began)))
			ended <- err
		}()
		for running := true; running; {
			select {
			case err := <-ended:
				if err != nil {
					t.Fatalf("round %d: %v", round, err)
				}
				running = false
			default:
				if len(w.live()) < 60 {
					during = append(during, write())
				} else {
					time.Sleep(time.Millisecond)
				}
			}
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(alone)
	slices.Sort(during)
	pass := time.Duration(took.Load() / passes.Load())
	t.Logf("slot %d: a pass takes %v; a write alone %v (at most %v), beside a pass %v (at most %v), %d of them", w.published(), pass, alone[len(alone)/2], alone[len(alone)-1], during[len(during)/2], during[len(during)-1], len(during))
	if len(during) < 20 || during[len(during)-1] > pass/2 {
		t.Error("a write waited for a pass")
	}
}

// What a pass costs per slot of small writes, for the estimate at a full ledger. It only logs.
func TestR9d56c6PassPerSlot(t *testing.T) {
	c := newLedgerWorld(t, 54850, 4000, rolls)
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: 1})}, copies: copiesFor(c), every: 16}
	w.copies.asInventory()
	w.p = w.producerAt(roleA, w.disk, w.every)
	t.Cleanup(func() { stopProducer(t, w.p) })
	file := w.file(roleC, "file")
	w.file(roleB, "of B")
	var at [2]float64
	const first, last = 160, 480 // the review ran 400 to 1,200
	for n := 3; n <= last; n++ {
		if code := w.write(file); code != fsapi.OK {
			t.Fatal(n, code)
		}
		if n%16 > 0 {
			continue
		}
		w.net.settle()
		w.copies.feedAll()
		began := time.Now()
		w.mustPass(w.p)
		took := time.Since(began).Seconds()
		if n%first == 0 {
			t.Logf("slot %d: %.2f s", n, took)
		}
		if n == first {
			at[0] = took
		}
		at[1] = took
	}
	slope := (at[1] - at[0]) / (last - first)
	t.Logf("%.2f ms a slot: %.0f s at 32,768", slope*1000, slope*32768)
}

// Random restarts of the producer, of the copies and of the healing over random slots: every
// checkpoint that is published joins up, and each version 2 or 3 in the chain is replayed.
func TestR9d56c6RandomPasses(t *testing.T) {
	for seed := range uint64(12) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 6))
			w := newRetireWorld(t, 54900+seed, 1+seed%3)
			w.fed(2)
			for range 14 {
				switch rng.IntN(5) {
				case 0:
					w.again()
				case 1:
					w.without(func() { _ = w.p.pass(t.Context()) })
				case 2:
					at := rng.IntN(14)
					step := func(string) error {
						if at--; at == 0 {
							return errInjected
						}
						return nil
					}
					w.disk.step.Store(&step)
					_ = w.p.pass(t.Context())
					w.disk.step.Store(nil)
				default:
					w.fed(1 + rng.IntN(3))
				}
				if err := w.p.pass(t.Context()); err != nil && !strings.Contains(err.Error(), "store") {
					t.Fatal(err)
				}
			}
			w.fed(3)
			w.mustPass(w.p)
			if err := w.p.closeStore(); err != nil {
				t.Fatal(err)
			}
			floors := 0
			for _, k := range w.chain(w.disk.Simulator) {
				if k.files.Image.ReceiptFloor > 0 {
					floors++
				}
			}
			if floors == 0 {
				t.Error("no floor")
			}
			w.r9Replay(w.newest())
		})
	}
}

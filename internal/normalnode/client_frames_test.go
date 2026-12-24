package normalnode

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Task 9d5, slice 6c5e: which frames A's FrameStore forgets, what A says when one of them is
// asked for, and what a client hears while the view is full.

// stored are the frames in A's FrameStore by slot, and their bytes together.
func (c *clientWorld) stored() (bySlot map[uint64][]record.NormalRef, bytes int) {
	c.t.Helper()
	cl := c.closureOfA()
	bySlot = map[uint64][]record.NormalRef{}
	for _, ref := range cl.frames.Refs() {
		raw, _ := cl.frames.Frame(ref)
		slot, err := originSlot(raw)
		if err != nil {
			c.t.Fatal(err)
		}
		bySlot[slot.Serial], bytes = append(bySlot[slot.Serial], ref), bytes+len(raw)
	}
	return bySlot, bytes
}

// has wants A's FrameStore to have all the frames of these slots, which are 8 for a write, and
// none of another.
func (w *retireWorld) has(what string, serials ...uint64) {
	w.t.Helper()
	bySlot, _ := w.stored()
	for _, serial := range serials {
		if n := len(bySlot[serial]); n != 8 {
			w.t.Fatalf("%s: %d frames of slot %d", what, n, serial)
		}
	}
	if len(bySlot) != len(serials) {
		w.t.Fatalf("%s: frames of %d slots, want %v", what, len(bySlot), serials)
	}
}

// A frame goes if its claim is retired, its slot is below K and this very pass read it from
// A's disk. One that is not on the disk stays, whatever else of its slot goes.
func TestFramesGoOnlyIfReadInThePass(t *testing.T) {
	w := newRetireWorld(t, 10300, 4)
	cl := w.closureOfA()
	w.fed(4)
	w.has("before", 1, 2, 3, 4)
	w.without(func() { w.mustPass(w.p) })
	w.keeps("a memory role that releases nothing", 1, 2, 3, 4)
	w.has("a pass that read all frames and retired nothing", 1, 2, 3, 4)

	_, refs := w.framesOf(2)
	fragment, _ := cl.frames.Frame(refs[0])
	other, unread := remade(t, fragment, refs[0].Sequence)
	if err := cl.frames.Retain(unread, other); err != nil {
		t.Fatal(err)
	}
	w.mustPass(w.p)
	w.keeps("the pass")
	if _, stays := cl.frames.Frame(unread); !stays {
		t.Fatal("a frame that is on no disk is gone: another one of its place was read")
	}
	cl.frames.Forget(unread)
	w.has("the pass", 4)

	// What an earlier pass read counts for none that comes later.
	w.fed(4)
	r := w.prepared()
	for ref := range r.old {
		r.old[ref] = ref.Kind != record.NormalGrantKind
	}
	if err := w.finish(r); err != nil {
		t.Fatal(err)
	}
	bySlot, _ := w.stored()
	for serial, refs := range bySlot {
		if serial < 8 && (len(refs) != 1 || refs[0].Kind != record.NormalGrantKind) {
			t.Fatalf("slot %d keeps %v", serial, refs)
		}
	}
	w.fed(4)
	w.mustPass(w.p)
	w.has("a later pass that read the grants", 12)
}

// The frames of the cut stay until a later cut, for the next slot is built on it. 300
// mutations, and what A holds is no more after the last than after the first.
func TestFramesOfTheNewestCutStay(t *testing.T) {
	limits := ledgerLimits(1000)
	limits.MaxSnapshotBytes = 512 << 10
	c := newClientWorldLimited(t, 10310, ClientOptions{ReadTimeout: time.Second, HolderWait: testHolderWait, Retirement: true}, limits)
	w := &retireWorld{claimWorld: &claimWorld{clientWorld: c, disk: newStoreDisk(t, vfs.Config{Seed: 10310, DataLoss: vfs.Random, NamespaceLoss: vfs.Random})}, copies: copiesFor(c), every: 10}
	w.copies.asInventory()
	w.p = w.producerAt(roleA, w.disk, w.every)
	t.Cleanup(func() { stopProducer(t, w.p) })
	most, bytes, first := 0, 0, 0
	for n := range 30 {
		w.fed(10)
		bySlot, size := w.stored()
		count := 0
		for _, refs := range bySlot {
			count += len(refs)
		}
		if most, bytes = max(most, count), max(bytes, size); n == 1 {
			first = size
		}
		if n%10 == 9 {
			t.Logf("after %d mutations, before the pass: %d frames, %d bytes", (n+1)*10, count, size)
		}
		w.mustPass(w.p)
		w.has("the pass", uint64(n+1)*10)
	}
	if most != 11*8 || bytes > first+first/10 {
		t.Fatalf("at most %d frames and %d bytes; %d bytes in the second round", most, bytes, first)
	}
	w.crashed(300)
}

// What each question for a forgotten frame gets: the same as when the memory role alone had
// let the slot go, except that a DURABLE whose frame is not there waits for it, as one that
// overtook its frame does.
func TestWhatAForgottenFrameGets(t *testing.T) {
	w := newRetireWorld(t, 10320, 4)
	cl := w.closureOfA()
	w.fed(4)
	cancels, first := w.cancels(), w.talks()
	w.mustPass(w.p)
	w.has("the pass", 4)
	header, journal, next := w.net.b.header(roleC, roleA), w.copies.journal(roleC), cl.serial.Next()
	for serial := range first {
		_, refs := w.framesOf(serial)
		for _, ref := range refs {
			if ref.Kind == record.NormalResultKind {
				continue
			}
			durable := record.Durable{Stream: ref.Stream, Through: ref.Sequence, Last: ref}
			data := cl.data(t.Context(), header, ref, journal[ref.Sequence-1])
			said := cl.durable(t.Context(), header, durable)
			if serial == 4 { // K's: as before
				if ref.Kind == record.NormalFragmentKind && !errors.Is(data, memory.ErrState) && !errors.Is(data, memory.ErrOrder) {
					t.Errorf("K's fragment: %v", data)
				}
				continue
			}
			if !errors.Is(data, fsapi.Stale) || said != nil {
				t.Errorf("slot %d, kind %d: %v; its DURABLE: %v", serial, ref.Kind, data, said)
			}
			if err := cl.data(t.Context(), header, ref, journal[ref.Sequence-1]); !errors.Is(err, fsapi.Stale) {
				t.Errorf("slot %d, kind %d, after its DURABLE: %v", serial, ref.Kind, err)
			}
		}
	}
	w.has("the repeats", 4)
	if waits := len(cl.early.node[header.Sender.Node].waiting); waits != 2 {
		t.Errorf("%d DURABLE wait", waits)
	}
	if cl.early.drop(header.Session); len(cl.early.node) != 0 {
		t.Error("a DURABLE outlives its session")
	}
	for serial, before := range first {
		w.clientWorld.again(before, true)
		now := w.talks()[serial]
		if n := len(before.accepted); len(now.accepted) != n+1 || !slices.Equal(now.accepted[n], before.accepted[0]) || now.published[n] != before.published[0] {
			t.Errorf("slot %d: the result again gets another answer", serial)
		}
	}
	if got := w.cancels(); got != cancels {
		t.Errorf("CANCEL gets %s, before %s", got, cancels)
	}
	if err := cl.serial.Sequence(t.Context(), cl.machine.Resend); err != nil || cl.serial.Next() != next {
		t.Errorf("A sends again: %v; its stream goes from %d to %d", err, next, cl.serial.Next())
	}
	w.has("all of it", 4)
	w.fed(1) // and the next slot is built on K
}

// full writes until the view takes no more, and returns what the client heard.
func (w *retireWorld) full() (file fsapi.ObjectID, code fsapi.Errno) {
	w.t.Helper()
	file = w.file(roleC, "file")
	w.file(roleB, "of B") // A lists a copy only once its origin has a frame
	for n := 2; code == fsapi.OK; n++ {
		if code = w.write(file); n > 64 {
			w.t.Fatal("the view is never full")
		}
	}
	w.net.settle()
	w.copies.feedAll()
	return file, code
}

func (w *retireWorld) write(file fsapi.ObjectID) fsapi.Errno {
	w.t.Helper()
	return w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("more")}).Code
}

// refuses wants the full view to answer code, and nothing of the request on A: no grant in
// its journal, no slot, no claim and no entry of the ledger.
func (w *retireWorld) refuses(what string, file fsapi.ObjectID, code fsapi.Errno) {
	w.t.Helper()
	cl := w.closureOfA()
	next, claims, ledger, slot := cl.serial.Next(), len(w.claims()), cl.view.Ledger(), w.published()
	if got := w.write(file); got != code {
		w.t.Fatalf("%s: %v, want %v", what, got, code)
	}
	if cl.serial.Next() != next || len(w.claims()) != claims || cl.view.Ledger() != ledger || w.published() != slot {
		w.t.Fatalf("%s: the refused write left something on A", what)
	}
	if _, open := cl.machine.Holder(); open {
		w.t.Fatalf("%s: a grant is open", what)
	}
}

// A full view says "later" while a pass may still make room: before the pass, during it, and
// after one that keeps the claims for now. After the pass the write goes through. What does
// not depend on room gets the answer of before.
func TestClientFullViewIsUnavailable(t *testing.T) {
	w := newRetireWorld(t, 10330, 16)
	file, code := w.full()
	if code != fsapi.Unavailable {
		t.Fatal(code)
	}
	w.refuses("before any pass", file, fsapi.Unavailable)
	again := w.done(roleB, fsapi.Command{Operation: fsapi.Create, Parent: w.rootOf(roleB), Name: "file", Mode: 0o644, Flags: clientFlags})
	if again.Code != fsapi.Exists {
		t.Errorf("a name that is taken: %v", again.Code)
	}
	if got := w.done(roleC, fsapi.Command{Operation: fsapi.Read, Object: file, Size: 4}); string(got.Data) != "more" {
		t.Errorf("a read: %+v", got)
	}
	w.without(func() {
		if err := w.p.timed(t.Context()); err != nil {
			t.Fatal(err)
		}
	})
	if kept := w.p.observed().Kept; !errors.Is(kept, errKept) {
		t.Fatal(kept)
	}
	w.refuses("after a pass that kept the claims for now", file, fsapi.Unavailable)
	during := false
	step := func(string) error {
		if !during {
			during = true
			w.refuses("during the pass", file, fsapi.Unavailable)
		}
		return nil
	}
	w.p.o.Streams = beforeListing(w.p.o.Streams, step)
	if err := w.p.timed(t.Context()); err != nil || !during {
		t.Fatal(during, err)
	}
	w.keeps("the pass")
	if code := w.write(file); code != fsapi.OK {
		t.Fatal(code)
	}
}

// Only passes in a row over the same newest slot end the "later": a slot that is published
// meanwhile starts the count again, also after a turn that took the claims.
func TestKeptPassesAreCountedOverOneSlot(t *testing.T) {
	w := newRetireWorld(t, 10333, 1)
	w.fed(2)
	keep := func(passes int, fails bool) {
		t.Helper()
		w.without(func() {
			for n := range passes {
				if err := w.p.timed(t.Context()); (err != nil) != (fails && n == passes-1) || !errors.Is(w.p.observed().Kept, errKept) {
					t.Fatalf("pass %d: %v; the turn: %v", n, err, w.p.observed().Kept)
				}
			}
		})
	}
	keep(keptLimit-1, false)
	w.fed(1)
	keep(keptLimit-1, false)
	if err := w.p.timed(t.Context()); err != nil || len(w.live()) != 0 {
		t.Fatal(err, w.live())
	}
	w.fed(1)
	keep(keptLimit, true)
	keep(1, true) // and it goes on failing
	if err := w.p.timed(t.Context()); err != nil || len(w.live()) != 0 {
		t.Fatal(err, w.live())
	}
}

// A full volume gets NoSpace as ever, however the passes go: a retirement makes no room there.
func TestClientFullVolumeIsNotLater(t *testing.T) {
	w := newRetireWorld(t, 10335, 16)
	for n := 0; ; n++ {
		file, next := w.file(roleC, fmt.Sprint("file ", n)), w.closureOfA().serial.Next()
		code := w.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: make([]byte, 12<<10)}).Code
		if code == fsapi.OK {
			continue
		}
		if claims := len(w.claims()); code != fsapi.NoSpace || w.closureOfA().serial.Next() != next || claims > 60 {
			t.Fatal(code, claims)
		}
		return
	}
}

// Without the key a full view is as before, with a producer whose passes are good.
func TestClientFullViewWithoutTheKey(t *testing.T) {
	c := newHolderWorld(t, 10336)
	p := c.producerAt(roleA, newStoreDisk(t, vfs.Config{}), 16)
	defer stopProducer(t, p)
	file := c.file(roleC, "file")
	for n := 2; ; n++ {
		switch code := c.done(roleC, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte("more")}).Code; {
		case code == fsapi.NoSpace && n == 64:
			return
		case code != fsapi.OK:
			t.Fatalf("mutation %d: %v", n, code)
		}
	}
}

// beforeListing calls do each time that a pass asks for the copies.
func beforeListing(streams copyLister, do func(string) error) copyLister {
	return func(ctx context.Context, a record.NormalAuthority) ([]CheckpointStream, error) {
		if err := do("streams"); err != nil {
			return nil, err
		}
		return streams(ctx, a)
	}
}

// After a pass that failed waiting may not help, so the answer is that of before 6c5e, also
// while the next one runs, and the status says why. A good one ends it. The same holds for a
// pass that is late, a producer that is closed, and one that made no room though it failed
// at nothing.
func TestClientFullViewAfterAFailedPassIsNoSpace(t *testing.T) {
	w := newRetireWorld(t, 10340, 16)
	file, _ := w.full()
	why := func() string { return w.nodes[roleA].r.adminRetirement(nil).LastPass }
	if why() != "" {
		t.Fatal(why())
	}
	fault := func(string) error { return errInjected }
	streams := w.p.o.Streams
	w.p.o.Streams = beforeListing(streams, fault)
	if err := w.p.timed(t.Context()); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	w.refuses("after a failed pass", file, fsapi.NoSpace)
	if why() != errInjected.Error() {
		t.Fatalf("the status says %q", why())
	}
	w.p.o.Streams = beforeListing(streams, func(string) error {
		w.refuses("during the next one", file, fsapi.NoSpace)
		return nil
	})
	if err := w.p.timed(t.Context()); err != nil || why() != "" {
		t.Fatal(err, why())
	}
	w.keeps("the good pass")

	_, code := w.fillAgain(file)
	if code != fsapi.Unavailable {
		t.Fatal(code)
	}
	w.p.o.Streams = beforeListing(streams, func(string) error {
		if w.p.tellLate(); why() != errPassLate.Error() {
			t.Errorf("the status says %q", why())
		}
		w.refuses("during a pass that is late", file, fsapi.NoSpace)
		return errInjected
	})
	_ = w.p.timed(t.Context())
	w.p.mu.Lock()
	w.p.obs.Err, w.p.closed = nil, true
	w.p.mu.Unlock()
	w.refuses("without a producer", file, fsapi.NoSpace)
	w.p.mu.Lock()
	w.p.closed, w.p.looked = false, w.p.looked+1
	w.p.mu.Unlock()
	w.refuses("a pass of an earlier slot", file, fsapi.Unavailable)
	w.p.mu.Lock()
	w.p.looked = w.published()
	w.p.mu.Unlock()
	w.refuses("a pass that made no room", file, fsapi.NoSpace)
	w.again()
	w.refuses("a new producer", file, fsapi.Unavailable)
	w.nodes[roleA].r.roles.producer.Store(nil)
	w.refuses("no producer", file, fsapi.NoSpace)
}

func (w *retireWorld) fillAgain(file fsapi.ObjectID) (n int, code fsapi.Errno) {
	w.t.Helper()
	for ; code == fsapi.OK; n++ {
		if code = w.write(file); n > 64 {
			w.t.Fatal("the view is never full")
		}
	}
	w.net.settle()
	w.copies.feedAll()
	return n, code
}

// An operation that was done says so, also to a full view: "later" would let its client do it
// a second time.
func TestClientFullViewKnowsWhatWasDone(t *testing.T) {
	w := newRetireWorld(t, 10350, 16)
	file, _ := w.full()
	cl := w.closureOfA()
	var wire record.Request
	for _, f := range w.r9Sent(roleC, roleA) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if q, ok := m.Payload.(record.Request); ok && cl.view.AskLedger(q.Operation) != nil {
				wire = q
			}
		}
	}
	err := cl.serial.Sequence(t.Context(), func(ctx context.Context) error {
		for _, k := range []struct {
			operation fsapi.UUID
			code      fsapi.Errno
		}{{wire.Operation, fsapi.Stale}, {id(161), fsapi.Unavailable}} {
			q := sequencer.Request{Wire: wire, Launch: w.nodes[roleC].launch, Session: id(1),
				Command: fsapi.Command{Operation: fsapi.Write, Mount: w.authority.Volumes[0].Volume, Object: file, Data: []byte("more")}}
			if q.Wire.Operation = k.operation; cl.machine.Submit(q) != nil {
				t.Fatal("not submitted")
			}
			if e, err := cl.machine.Step(ctx); e.Kind != sequencer.Denied || e.Code != k.code {
				t.Errorf("%v: kind %d, %v, %v", k.operation, e.Kind, e.Code, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

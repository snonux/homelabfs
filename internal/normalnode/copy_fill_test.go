package normalnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/transport"
)

// A's copy of an origin that stopped is filled from A's memory (copy_fill.go).

// gapWorld is a retireWorld in which B's last frames never reached A's disk. Among them are
// two of B's own receiver checkpoints, as a daemon writes them.
type gapWorld struct {
	*retireWorld
	kept      keptProgress
	connected bool
	fails     func(frame []byte) error // before a frame of A's memory reaches the receiver, or nil
	beside    [][]byte                 // B's receiver checkpoints
	from      uint64                   // where A's copy of B ends
	first     *record.NormalRef        // what B's manifest names, or nil
}

func newGapWorld(t *testing.T, seed uint64) *gapWorld {
	t.Helper()
	w := &gapWorld{retireWorld: newRetireWorld(t, seed, 4, rolls)}
	w.p.filler = func() *copyFiller { return w.filler() }
	w.p.copyWait = 500 * time.Millisecond // below copyPatience; on a busy machine a pass fills less
	w.fed(4)
	w.mustPass(w.p)
	w.from = w.end()
	w.checkpointAtB()
	w.more(2)
	w.checkpointAtB()
	w.more(4)
	w.net.settle()
	if err := w.copies.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	if s := w.covered(); s.Through < w.from+8 {
		t.Fatalf("A's copy of B ends at %d and B's journal at %d", w.from, s.Through)
	}
	return w
}

func (w *gapWorld) filler() *copyFiller {
	return &copyFiller{kept: &w.kept, begins: w.begins, limits: w.nodes[roleB].r.roles.cfg.Journals.(*SharedJournals).limits, connected: func(record.Launch) bool { return w.connected },
		through: func(s record.OriginStream) uint64 { return w.copies.rcv.Status(s).Through },
		ingest: func(ctx context.Context, _ uint64, frame []byte) (receiver.Reply, error) {
			if w.fails != nil {
				if err := w.fails(frame); err != nil {
					return receiver.Reply{}, err
				}
			}
			return w.copies.rcv.Ingest(ctx, w.nodes[roleA].launch.Node, frame)
		}}
}

func (w *gapWorld) begins(node record.UUID) (record.NormalRef, bool) {
	if w.first == nil || node != w.nodes[roleB].launch.Node {
		return record.NormalRef{}, false
	}
	return *w.first, true
}

func (w *gapWorld) streamOf(i int) record.OriginStream {
	return originStream(w.authority, w.nodes[i].launch.Node, w.nodes[i].r.roles.cfg.Journal)
}

// checkpointAtB appends to B's journal what B's receiver would.
func (w *gapWorld) checkpointAtB() {
	w.t.Helper()
	j, err := w.nodes[roleB].r.roles.cfg.Journals.(*SharedJournals).Journal(w.t.Context(), w.streamOf(roleB))
	if err != nil {
		w.t.Fatal(err)
	}
	err = j.Exclusive(w.t.Context(), func() error {
		frame, err := record.EncodeNormal(record.NormalRecord{Stream: j.Stream(), Sequence: j.Next(), Operation: record.UUID{0x70, byte(j.Next()), 6: 0x40, 8: 0x80},
			Creator: w.nodes[roleB].launch, Observed: record.Time{Seconds: 1}, Payload: record.NormalFrontier{Stream: w.streamOf(roleA)}})
		if err == nil {
			_, err = j.Append(w.t.Context(), frame)
		}
		w.beside = append(w.beside, frame)
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// hears gives A these of B's receiver checkpoints as PROGRESS.
func (w *gapWorld) hears(frames ...[]byte) {
	for _, frame := range frames {
		w.kept.keep(w.nodes[roleB].launch, frame)
	}
}

func (w *gapWorld) end() uint64 { return w.copies.rcv.Status(w.streamOf(roleB)).Through }

// covered is what A counts as durable of B.
func (w *gapWorld) covered() record.SourceCoverage {
	w.t.Helper()
	for _, s := range w.closureOfA().machine.Coverage() {
		if s.Stream == w.streamOf(roleB) {
			return s
		}
	}
	w.t.Fatal("nothing of B is durable")
	return record.SourceCoverage{}
}

func (w *gapWorld) fill(s record.SourceCoverage) error {
	return w.filler().fill(w.t.Context(), w.closureOfA(), w.generation(), s, time.Now().Add(time.Minute))
}

// stays wants err to say part, and A's copy of B to end where it did.
func (w *gapWorld) stays(err error, part string) {
	w.t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		w.t.Fatalf("%v, want %q", err, part)
	}
	if w.end() != w.from {
		w.t.Fatalf("A's copy went from %d to %d", w.from, w.end())
	}
}

// B is gone, and the next pass gives up every claim. B's frames are on two disks then, also
// after a power cut, and the ones that B itself sends later are the same.
func TestAGapIsFilledFromMemory(t *testing.T) {
	w := newGapWorld(t, 20501)
	w.hears(w.beside...)
	w.mustPass(w.p)
	w.keeps("the pass")
	if w.end() != w.covered().Through {
		t.Fatalf("the copy ends at %d, want %d", w.end(), w.covered().Through)
	}
	if err := w.copies.feed(roleB, nil); err != nil || w.copies.rcv.Status(w.streamOf(roleB)).State != receiver.StateOK {
		t.Fatal(err, w.copies.rcv.Status(w.streamOf(roleB)))
	}
	w.crashed(w.published())
}

// The frame that A never got keeps everything as it was, and the status names it with the
// node and what helps. Once it is there the next pass goes on.
func TestAGapWithAMissingFrameStays(t *testing.T) {
	w := newGapWorld(t, 20502)
	w.hears(w.beside[0])
	ref, err := record.NormalReference(w.beside[1])
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("frame %d of node %s is not in A's memory, only a takeover helps", ref.Sequence, w.nodes[roleB].launch.Node)
	w.stays(w.p.pass(t.Context()), want)
	if len(want)+len("barrier: ") > adminTextBytes {
		t.Fatalf("the status cuts %q", want)
	}
	w.hears(w.beside[1])
	w.mustPass(w.p)
	w.keeps("the pass")
}

// Only what B called durable is written, and only if A has the very frame that B named.
func TestAGapIsFilledOnlyAsFarAsItIsDurable(t *testing.T) {
	w := newGapWorld(t, 20503)
	w.hears(w.beside...)
	all := w.covered()
	short, other, word := all, all, all
	other.Last.SHA256[0]++
	word.Holder = w.nodes[roleA].launch
	w.stays(w.fill(other), "not the one that it called durable")
	w.stays(w.fill(word), "did not itself call")
	frame := w.copies.journal(roleB)[w.from+4]
	last, err := record.NormalReference(frame)
	if err != nil {
		t.Fatal(err)
	}
	short.Through, short.Last = last.Sequence, last
	if err := w.fill(short); err != nil || w.end() != last.Sequence {
		t.Fatalf("the copy ends at %d, want %d: %v", w.end(), last.Sequence, err)
	}
}

// Two frames for one place are not decided, and what B brings later is compared with what
// was filled in: other bytes are a conflict, which the copy keeps.
func TestOtherBytesInAFilledGap(t *testing.T) {
	w := newGapWorld(t, 20504)
	w.hears(w.beside...)
	ref, err := record.NormalReference(w.beside[0])
	if err != nil {
		t.Fatal(err)
	}
	other, _ := remade(t, w.beside[0], ref.Sequence)
	w.hears(other)
	w.stays(w.p.pass(t.Context()), "two different frames")
	w.kept = keptProgress{}
	w.hears(w.beside...)
	w.mustPass(w.p)
	stream := w.streamOf(roleB)
	reply, err := w.copies.rcv.Ingest(t.Context(), stream.Origin, other)
	if err != nil || reply.Action != receiver.Conflict {
		t.Fatal(reply, err)
	}
	kept, err := w.copies.rcv.Quarantined(t.Context(), stream)
	if err != nil || len(kept) != 1 || !bytes.Equal(kept[0], other) {
		t.Fatal(len(kept), err)
	}
	if state, _, refused := w.status(); state != "WARNING(one-disk)" || len(refused) != 1 {
		t.Fatal(state, refused)
	}
}

// A dies behind each frame that it fills in. Its copy is the beginning of B's journal then,
// and the rest goes in behind it.
func TestACrashWhileAGapIsFilled(t *testing.T) {
	for k := range 8 {
		w := newGapWorld(t, 20510+uint64(k))
		w.hears(w.beside...)
		left := k
		w.fails = func([]byte) error {
			if left--; left < 0 {
				return errInjected
			}
			return nil
		}
		if err := w.p.pass(t.Context()); !errors.Is(err, errInjected) {
			t.Fatal(err)
		}
		w.copies.disk.Crash()
		w.copies.reopen()
		if w.end() != w.from+uint64(k) {
			t.Fatalf("the copy ends at %d after %d of its frames, behind %d", w.end(), k, w.from)
		}
		w.fails = nil
		w.mustPass(w.p)
		w.keeps("the pass")
		if err := w.copies.feed(roleB, nil); err != nil || w.copies.rcv.Status(w.streamOf(roleB)).State != receiver.StateOK {
			t.Fatal(err)
		}
	}
}

// While B has a session its delivery comes first. A copy that stands still is filled.
func TestADeliveryIsWaitedFor(t *testing.T) {
	w := newGapWorld(t, 20505)
	w.hears(w.beside...)
	w.connected = true
	w.stays(w.p.pass(t.Context()), "the durable copy of origin")
	still := map[record.OriginStream]standing{w.streamOf(roleB): {w.from, time.Now().Add(-copyPatience)}}
	behind := []record.SourceCoverage{w.covered()}
	if err := w.filler().fillStanding(t.Context(), w.closureOfA(), w.generation(), behind, still, time.Now().Add(time.Minute)); err != nil || w.end() != w.covered().Through {
		t.Fatal(err, w.end())
	}
}

// A full disk, and a pass that has no time left, say so.
func TestAGapThatCannotBeFilledNow(t *testing.T) {
	w := newGapWorld(t, 20506)
	w.hears(w.beside...)
	f := w.filler()
	f.ingest = func(context.Context, uint64, []byte) (receiver.Reply, error) {
		return receiver.Reply{Action: receiver.Blocked}, nil
	}
	end := time.Now().Add(time.Minute)
	w.stays(f.fill(t.Context(), w.closureOfA(), 0, w.covered(), end), "make room on A's disk")
	w.stays(w.filler().fill(t.Context(), w.closureOfA(), 0, w.covered(), time.Now()), "so far")
}

// Nobody else's word is kept, nor more than the bounds; and what the copy has goes.
func TestKeptProgressIsBounded(t *testing.T) {
	w := newGapWorld(t, 20507)
	b, ref := w.nodes[roleB].launch, record.NormalRef{}
	w.kept.keep(w.nodes[roleC].launch, w.beside[0])
	if len(w.kept.streams()) != 0 {
		t.Fatal("C speaks for B's journal")
	}
	at := func(sequence int) []byte {
		frame, r := remade(t, w.beside[0], uint64(sequence))
		ref = r
		return frame
	}
	for i := range 2 * keptFrames {
		w.kept.keep(b, at(i+1))
	}
	count := func() int { return len(w.kept.journals[w.streamOf(roleB)]) }
	if count() != keptFrames {
		t.Fatal(count())
	}
	w.kept.drop(ref.Stream.Epoch, func(record.OriginStream) uint64 { return keptFrames - 5 })
	if count() != 5 {
		t.Fatal(count())
	}
	w.kept.drop(ref.Stream.Epoch+1, nil)
	if len(w.kept.streams()) != 0 {
		t.Fatal("a journal of an older epoch stays")
	}
}

// A node that stops brings its last frames to the copies, though no delivery is due. It waits
// no longer than the limit for their word, and not at all for a node that takes nothing.
func TestAStopHandsTheLastFramesOver(t *testing.T) {
	c := newCatchUpWorldWith(t, 20508, CatchUpOptions{Interval: time.Hour}, catchUpLimits, func(*catchUpWorld) {})
	c.openAll()
	c.write(roleB, 3)
	stream := c.own(roleB).Stream()
	done := make(chan struct{})
	c.until("rounds everywhere", func() bool {
		return !slices.ContainsFunc(c.svc[:], func(s *CatchUp) bool { return s.current() == nil })
	})
	go func() { defer close(done); c.svc[roleB].handOver() }()
	c.until("the end of the hand-over", func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	})
	if o, _ := c.svc[roleB].DeliveryObservation(); o.Passes != 0 {
		t.Fatal("the loop delivered")
	}
	for _, m := range []int{roleA, roleC} {
		if got := c.svc[m].current().receiver.Status(stream).Through; got < 3 {
			t.Errorf("node %d has %d frames of B", m, got)
		}
	}
	c.write(roleB, 1)
	c.svc[roleB].transport.dialer = func(context.Context, fsapi.UUID) (*transport.Conn, error) { return nil, errInjected }
	c.svc[roleB].transport.keepPeers(nil)
	began := time.Now()
	c.svc[roleB].handOver()
	if took := time.Since(began); took > handOverLimit/2 {
		t.Fatal(took)
	}
}

// A node is gone and the volume is idle: A fills its copy without a checkpoint, and only then.
func TestTheCopyOfANodeThatIsGone(t *testing.T) {
	w := newGapWorld(t, 20540)
	gone := func() error {
		whole, err := w.filler().fillGone(t.Context(), w.closureOfA(), w.nodes[roleA].launch.Node, w.generation(), time.Now().Add(time.Minute))
		if !whole {
			t.Errorf("something is left to do: %v", err)
		}
		return err
	}
	w.hears(w.beside...)
	w.connected = true
	if err := gone(); err != nil || w.end() != w.from {
		t.Fatalf("beside a session: %v, %d of %d", err, w.end(), w.from)
	}
	w.connected = false
	whole, late := w.filler().fillGone(t.Context(), w.closureOfA(), w.nodes[roleA].launch.Node, w.generation(), time.Now())
	if whole {
		t.Error("nothing is left to do, without a step")
	}
	w.stays(late, "so far")
	if err := gone(); err != nil || w.end() != w.covered().Through {
		t.Fatalf("%v, %d of %d", err, w.end(), w.covered().Through)
	}
	w.mustPass(w.p)
	w.keeps("the pass")
}

// B is gone in the middle of a write: A certified the choice, and the result never came. The certificate on A's disk names B's choice then, so A
// writes down that one too (finding H2 of the review of disk-fill).
func TestTheCopyOfANodeThatIsGoneInAWrite(t *testing.T) {
	w := newGapWorld(t, 20541)
	w.hears(w.beside...)
	named := make(chan record.NormalRef, 1)
	w.net.lose.set(func(f transport.Frame) bool {
		r, err := record.DecodeNormal(f.Body)
		if err != nil {
			return false
		}
		if s, ok := r.Payload.(record.SlotSelection); ok {
			select {
			case named <- s.Choice:
			default:
			}
		}
		_, result := r.Payload.(record.NormalResult)
		return result && f.Source == w.nodes[roleB].launch.Node
	})
	if _, err := w.create(roleB, "under way"); err != nil {
		t.Fatal(err)
	}
	var choice record.NormalRef
	select {
	case choice = <-named:
	case <-time.After(time.Minute):
		t.Fatal("A certified nothing")
	}
	w.net.settle()
	if choice.Stream != w.streamOf(roleB) || choice.Sequence <= w.covered().Through {
		t.Fatalf("%+v is no write under way", choice)
	}
	if whole, err := w.filler().fillGone(t.Context(), w.closureOfA(), w.nodes[roleA].launch.Node, w.generation(), time.Now().Add(time.Minute)); !whole || err != nil || w.end() != choice.Sequence {
		t.Fatalf("%v, %d of %d", err, w.end(), choice.Sequence)
	}
}

// newWorld is a gapWorld in which A has no copy of B at all. B's journal begins as a takeover
// leaves it if opened.
func newWorld(t *testing.T, seed uint64, opened bool) *gapWorld {
	t.Helper()
	w := &gapWorld{retireWorld: newRetireWorld(t, seed, 4, rolls)}
	w.p.filler = func() *copyFiller { return w.filler() }
	w.p.copyWait = 500 * time.Millisecond // below copyPatience; on a busy machine a pass fills less
	if opened {
		journals := w.nodes[roleB].r.roles.cfg.Journals.(*SharedJournals)
		if err := journals.begin(t.Context(), w.streamOf(roleB), w.nodes[roleB].launch); err != nil {
			t.Fatal(err)
		}
		w.first = &journals.frames.begun(w.streamOf(roleB))[0].Last
	}
	return w
}

// B stops before its first delivery: A makes the copy before it looks which ones there are.
// The opening of B's journal is in no message, and only one that B named is taken.
func TestACopyThatIsNotThereYetIsFilled(t *testing.T) {
	for _, opened := range []bool{false, true} {
		w := newWorld(t, 20530, opened)
		w.more(2)
		w.checkpointAtB()
		w.more(4)
		w.net.settle()
		if err := w.copies.feed(roleC, nil); err != nil {
			t.Fatal(err)
		}
		w.stays(w.p.pass(t.Context()), "is not in A's memory")
		w.hears(w.beside...)
		if opened {
			named := *w.first
			w.first = nil
			w.stays(w.p.pass(t.Context()), "frame 1 of node")
			w.first = &record.NormalRef{}
			*w.first = named
			w.first.SHA256[0]++
			w.stays(w.p.pass(t.Context()), "frame 1 of node")
			w.first = &named
		}
		w.mustPass(w.p)
		w.keeps("the pass")
		if err := w.copies.feed(roleB, nil); err != nil || w.copies.rcv.Status(w.streamOf(roleB)).State != receiver.StateOK {
			t.Fatal(err)
		}
		w.crashed(w.published())
	}
}

// After a takeover B has a journal with one frame. If it stops then, the others write on.
func TestANodeThatOnlyBeganItsJournal(t *testing.T) {
	w := newWorld(t, 20532, true)
	cl := w.closureOfA()
	e := &checkpointEvidence{p: w.p, a: w.authority, generation: w.generation()}
	if err := e.awaitNew(t.Context(), cl); err != nil || w.end() != 1 {
		t.Fatal(err, w.end())
	}
}

// A frame of B's launch before is not one of two different frames.
func TestAFrameOfAnotherLaunch(t *testing.T) {
	w := newGapWorld(t, 20533)
	w.hears(w.beside...)
	s := w.covered()
	s.Holder.Incarnation[0]++
	w.stays(w.fill(s), "is of another launch")
}

// The other nodes write on while a node stops. It hands over what it had then, and ends.
func TestAStopUnderWritesEnds(t *testing.T) {
	// The interval is also the one at which a copy confirms. If its first word covers only a part
	// of the three frames, the hand-over waits for the next, as in the daemon.
	c := newCatchUpWorldWith(t, 20534, CatchUpOptions{Interval: receiver.DefaultInterval / 4}, catchUpLimits, func(*catchUpWorld) {})
	c.openAll()
	c.write(roleB, 3)
	c.until("rounds everywhere", func() bool {
		return !slices.ContainsFunc(c.svc[:], func(s *CatchUp) bool { return s.current() == nil })
	})
	done, wrote := make(chan time.Duration, 1), 0
	go func() {
		began := time.Now()
		c.svc[roleB].handOver()
		done <- time.Since(began)
	}()
	c.until("the end of the hand-over", func() bool {
		select {
		case took := <-done:
			if took >= handOverLimit {
				t.Errorf("it took %v, and %d more frames came", took, wrote)
			}
			return true
		default:
			c.write(roleB, 1)
			wrote++
			return false
		}
	})
	if got := c.svc[roleA].current().receiver.Status(c.own(roleB).Stream()).Through; got < 3 {
		t.Errorf("A has %d frames of B", got)
	}
}

// The frame of a lost Sync is kept until its CANCEL and past it, but only the very one that A
// asked for, and one that comes too late ends nothing.
func TestAFrameOfALostSyncIsKept(t *testing.T) {
	c := newClientWorldLimited(t, 20535, ClientOptions{Barriers: true, HolderWait: time.Hour}, simLimits, rolls)
	c.writes(roleB, "own")
	c.net.settle()
	first := c.sessionOf(roleB)
	var raw []byte
	at := make(chan struct{})
	c.net.lose.set(func(f transport.Frame) bool { // B's frame, and all that follows
		ref, err := record.NormalReference(f.Body)
		if raw == nil && err == nil && ref.Kind == record.NormalBarrierKind {
			raw = bytes.Clone(f.Body)
			close(at)
		}
		return raw != nil && f.Session == first
	})
	q := reviewRootSync(c, roleB)
	<-at
	c.away(roleB, first)
	c.net.settle()
	c.net.lose.set(nil)
	_ = c.code(q)
	ref, err := record.NormalReference(raw)
	if err != nil {
		t.Fatal(err)
	}
	h := record.ControlHeader{Session: id(77), Sender: c.nodes[roleB].launch, Receiver: c.nodes[roleA].launch}
	of := h
	of.Sender = c.nodes[roleC].launch
	r, err := record.DecodeNormal(raw)
	if err != nil {
		t.Fatal(err)
	}
	r.Operation = id(78)
	other, err := record.EncodeNormal(r)
	if err != nil {
		t.Fatal(err)
	}
	otherRef, err := record.NormalReference(other)
	if err != nil {
		t.Fatal(err)
	}
	c.machine(func(cl *closure) {
		late := func(h record.ControlHeader, ref record.NormalRef, raw []byte, want error, held int) {
			t.Helper()
			if err := cl.lostBarrier(h, ref, raw); !errors.Is(err, want) || len(cl.recipient.HeldBarriers()) != held {
				t.Fatalf("%v, %d frames are held", err, len(cl.recipient.HeldBarriers()))
			}
			if cl.syncRoute.request.Operation == (record.UUID{}) {
				t.Fatal("the cut ended without its CANCEL")
			}
		}
		late(of, ref, raw, fsapi.Stale, 0)
		late(h, otherRef, other, nil, 0)
		late(h, ref, raw, nil, 1)
		late(h, ref, raw, nil, 1)
		cl.endSync(h.Sender, cl.syncRoute.request.Operation)
		if err := cl.lostBarrier(h, ref, raw); err != nil || len(cl.recipient.HeldBarriers()) != 1 || !cl.machine.Quiescent() {
			t.Fatal(err)
		}
	})
	c.net.open(roleA, roleB)
	c.writes(roleB, "own again")
}

// A set refuses at once if a copy is not there: nobody writes while its gate is closed.
func TestASetWaitsForNoCopy(t *testing.T) {
	w := newWorld(t, 20536, false)
	w.p.copyWait = time.Hour
	n, gate := withGate(w.clientWorld, w.p)
	w.more(2)
	w.checkpointAtB()
	w.more(1)
	w.net.settle()
	if err := w.copies.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	if err := gate.Close(t.Context(), w.authority.Closure); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := n.CheckpointCapturer(gate.generation).Capture(ctx, w.authority.Closure); err == nil || !strings.Contains(err.Error(), "no stream of admitted node") {
		t.Fatal(err)
	}
}

// A node that was gone is back in another launch before A looked, so A has a session with everybody. A looks then, until nothing is left to do, and
// not again before the launches change.
func TestALookBehindANodeThatIsBackAtOnce(t *testing.T) {
	b, c := record.Launch{Node: id(2), Incarnation: id(21)}, record.Launch{Node: id(3), Incarnation: id(31)}
	again := record.Launch{Node: b.Node, Incarnation: id(22)}
	with := func(all ...record.Launch) map[record.Launch]bool {
		here := map[record.Launch]bool{}
		for _, l := range all {
			here[l] = true
		}
		return here
	}
	var g goneLooks
	for i, x := range []struct {
		here   map[record.Launch]bool
		spared bool
		whole  bool // what a look finds
	}{
		{with(b, c), false, true}, {with(b, c), true, false},
		{with(again, c), false, false}, {with(again, c), false, true}, {with(again, c), true, false},
		{with(c), false, true}, {with(c), false, true}, {with(again, c), false, true}, {with(again, c), true, false},
	} {
		if got := g.spares(x.here, 2); got != x.spared {
			t.Fatalf("step %d: spared %v", i, got)
		}
		if !x.spared {
			g.looked(x.here, x.whole)
		}
	}
}

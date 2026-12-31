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
}

func newGapWorld(t *testing.T, seed uint64) *gapWorld {
	t.Helper()
	w := &gapWorld{retireWorld: newRetireWorld(t, seed, 4, rolls)}
	w.p.filler = func() *copyFiller { return w.filler() }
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
	return &copyFiller{kept: &w.kept, connected: func(record.Launch) bool { return w.connected },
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

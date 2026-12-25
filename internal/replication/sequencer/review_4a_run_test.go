package sequencer_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/memory"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// roomSource is a real source below the real allocator, with room to keep.
type roomSource struct {
	memorySource
	kept int
}

func (s *roomSource) KeepRun(r segment.RunRoom) (func(), error) {
	s.kept += r.Frames
	return func() { s.kept -= r.Frames }, nil
}

// syncedLog knows which frames of an origin are on its disk.
type syncedLog struct {
	pending []record.NormalRef
	durable map[record.OriginStream]uint64
}

func (l *syncedLog) Append(raw []byte) error {
	ref, err := record.NormalReference(raw)
	l.pending = append(l.pending, ref)
	return err
}

func (l *syncedLog) Sync() error {
	for _, ref := range l.pending {
		l.durable[ref.Stream] = max(l.durable[ref.Stream], ref.Sequence)
	}
	l.pending = nil
	return nil
}

func twice(m origintxn.Message) bool {
	return m.Kind != origintxn.MsgDomain && m.Kind != origintxn.MsgReply
}

// Any mixture of writes, renames, barriers, declines, repeated messages, a gate that
// waits or refuses and queued work that is denied gives one chain. A barrier names the
// last protected slot and no frame that its origin has not synced, and the generations
// of both paths grow with the serial.
func TestReviewRandomMixedHistoriesAreOneOrder(t *testing.T) {
	runs, writes, barriers, declined, denied := 0, 0, 0, 0, 0
	for seed := range uint64(25) {
		r := rand.New(rand.NewPCG(seed, 5)) //nolint:gosec // a seeded history
		x := newMixed(t)
		logs := map[record.Launch]*syncedLog{}
		for _, l := range []record.Launch{launchO1, launchO2} {
			logs[l] = &syncedLog{durable: map[record.OriginStream]uint64{}}
			x.org[l] = origintxn.NewOrigin(origintxn.NewStreams(l, x.journal), logs[l])
		}
		x.intercept = func(m origintxn.Message) bool {
			if o := x.org[m.To]; o != nil && m.Kind == origintxn.MsgGrant && !m.Memory && r.IntN(12) == 0 {
				o.Decline = 1
				declined++
			}
			if twice(m) && r.IntN(4) == 0 {
				_ = x.handle(m)
			}
			return false
		}
		x.setup(launchO1)
		x.settle()
		seen, op, number := len(x.net.barriers), byte(0), uint64(0)
		origins := []record.Launch{launchA, launchO1, launchO2}
		for range 25 {
			switch o := origins[r.IntN(3)]; r.IntN(6) {
			case 0, 1:
				op++
				x.write(o, op)
			case 2, 3:
				number++
				x.rename(o, number)
			case 4:
				op++
				x.submitBarrier(o, op)
			case 5:
				if r.IntN(3) == 0 {
					if err := x.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
						t.Fatal(err)
					}
					denied++
				}
			}
			x.gate.wait, x.gate.refuse = r.IntN(4) == 0, nil
			if r.IntN(8) == 0 {
				x.gate.refuse = fsapi.Busy
			}
			for range r.IntN(3) {
				e, err := x.advance()
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				x.finish(e)
			}
		}
		x.gate.wait, x.gate.refuse = false, nil
		x.settle()
		chain := x.chain()
		bySerial := map[uint64]placed{}
		for _, p := range chain {
			bySerial[p.slot.Serial] = p
			if p.kind == record.NormalGrantKind {
				writes++
			}
			if p.kind == record.TxnCompleteKind {
				runs++
			}
		}
		for _, b := range x.net.barriers[seen:] {
			barriers++
			head := b.body.Cuts[0].Selected
			if p, ok := bySerial[head.Slot.Serial]; !ok || p.selected == nil || *p.selected != head {
				t.Fatalf("seed %d: a barrier names %+v, which is not in the chain", seed, head)
			}
			for _, s := range b.body.Sources {
				if l := logs[s.Holder]; l != nil && s.Stream.Journal[0] == 0x77 && s.Through > l.durable[s.Stream] {
					t.Fatalf("seed %d: a barrier covers %d frames, %d are on the disk", seed, s.Through, l.durable[s.Stream])
				}
			}
		}
		requireGrowing(t, x)
		if !x.machine.Quiescent() || x.gate.entered != 0 || x.ledgers[volume].kept+x.ledgers[second].kept != 0 {
			t.Fatalf("seed %d: something is still held", seed)
		}
	}
	t.Logf("%d renames, %d writes, %d barriers, %d declines, %d denials", runs, writes, barriers, declined, denied)
	if runs < 100 || writes < 100 || barriers < 50 || declined < 50 {
		t.Fatal("the histories are too poor")
	}
}

func requireGrowing(t *testing.T, x *mixed) {
	t.Helper()
	last := uint64(0)
	for _, g := range x.plans.published {
		if g <= last {
			t.Fatalf("generation %d after %d", g, last)
		}
		last = g
	}
}

// finish does for one event what settle does.
func (x *mixed) finish(e sequencer.Event) {
	x.t.Helper()
	switch e.Kind {
	case sequencer.Granted:
		x.origin(x.net.last(x.t, "grant").to).complete(true)
	case sequencer.BarrierIssued:
		b := x.net.barriers[len(x.net.barriers)-1]
		if err := x.machine.CompleteBarrier(x.t.Context(), x.origin(b.to).barrier(b.operation)); err != nil {
			x.t.Fatal(err)
		}
	}
}

// F2 of the review of the text, with the real allocator, which refuses a frame of
// another stream: one for each member volume takes a session and two whole renames, one
// of them with O = A.
func TestReviewARunFitsRealAllocators(t *testing.T) {
	x := newMixed(t)
	sources := map[record.UUID]*roomSource{volume: {}, second: {}}
	ledgers := map[record.UUID]sequencer.Ledger{}
	for v, s := range sources {
		a, err := sequencer.NewStreamAllocator(x.journal(launchA.Node, v), 1, s)
		if err != nil {
			t.Fatal(err)
		}
		ledgers[v] = a
	}
	x.reorder(ledgers[volume], ledgers[second])
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	x.rename(launchA, 2)
	x.settle()
	if len(x.replies) != 2 || x.replies[0].State != origintxn.Committed || x.replies[1].State != origintxn.Committed {
		t.Fatalf("replies %+v", x.replies)
	}
	for v, s := range sources {
		if len(s.frames) == 0 || s.kept != 0 {
			t.Fatalf("%d frames in the stream of %v, room for %d still kept", len(s.frames), v, s.kept)
		}
	}
}

// reorder puts another Machine under the same authority, with its engine and M roles, in
// the place of the first. The origins stay.
func (x *mixed) reorder(first, other sequencer.Ledger) {
	x.t.Helper()
	var err error
	x.machine, err = sequencer.New(sequencer.Config{Authority: x.authority, Closure: "closure", Stream: x.stream(launchA.Node), Baseline: sha256.Sum256([]byte("baseline")),
		Planner: x.planner, View: headView{x.view}, Verifier: allow{}, Ledger: first, Frames: x.flaky, Network: x.net, Budget: x.budget})
	if err != nil {
		x.t.Fatal(err)
	}
	if err := x.machine.AllowRuns(x.t, map[record.UUID]sequencer.Ledger{second: other}, mixedBase); err != nil {
		x.t.Fatal(err)
	}
	a := origintxn.NewPlacedStreams(launchA, x.journal, x.machine.PlaceFrame)
	x.mem[launchA], x.org[launchA] = origintxn.NewMemory(a, x.authority), origintxn.NewOrigin(a, frameLog{})
	x.sharePhases(launchA)
	x.seq, err = origintxn.NewSequencer(origintxn.Config{Authority: x.authority, Streams: a, Journals: x.journal, Baseline: sha256.Sum256([]byte("baseline")), Planner: x.plans,
		Domains: []origintxn.Domain{{ID: uid(81), Kind: record.TxnDomainReader}, {ID: uid(82), Kind: record.TxnDomainCache}}, Order: x.machine, Gate: x.gate})
	if err != nil {
		x.t.Fatal(err)
	}
}

// F8: only the old Machine knows that its authority is spent. Built again under it, over
// the same streams, a second one gives serial 1 a second time. So its owner must ask Spent
// before it lets a Machine go. Since 4d-3 the memory holder has the order and refuses that
// grant, so nothing is protected twice.
func TestReviewOnlySpentKnowsThatSerialsWereGiven(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	if !x.machine.Spent() {
		t.Fatal("not spent")
	}
	x.reorder(x.ledgers[volume], x.ledgers[second])
	if x.machine.Spent() {
		t.Fatal("the second Machine knows; then this test and the condition of 4b are out of date")
	}
	x.session.Nonce = uid(62)
	x.setup(launchO1)
	for range 20 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if len(x.failed) == 0 || !errors.Is(x.failed[0], memory.ErrConflict) {
		t.Fatalf("the memory holder says %v", x.failed)
	}
	first, selected := 0, 0
	for _, l := range x.ledgers {
		for _, ref := range l.refs {
			raw, _ := x.frames.Frame(ref)
			r, err := record.DecodeNormal(raw)
			if err != nil {
				t.Fatal(err)
			}
			if p := grantOf(r); p != nil && p.slot.Serial == 1 {
				first++
			}
			if c, ok := r.Payload.(record.SlotSelection); ok && c.Slot.Serial == 1 {
				selected++
			}
		}
	}
	if first != 2 || selected != 1 {
		t.Fatalf("%d grants and %d certificates of serial 1", first, selected)
	}
}

// stuck returns a closure whose run lost its origin in the middle, with a write and
// another rename behind it.
func stuck(t *testing.T) *mixed {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	x.rename(launchO1, 1)
	x.intercept = func(m origintxn.Message) bool { return m.To == launchO1 && m.Grant.Kind == record.TxnBeginKind }
	if _, err := x.advance(); err != nil {
		t.Fatal(err)
	}
	x.write(launchO2, 1)
	x.rename(launchO2, 2)
	return x
}

// An origin that is gone in the middle of a run stops the closure, and what waits behind
// is refused and not kept (DenyQueued, which the node calls after some seconds). The
// refused rename must hear it as the refused write does.
func TestReviewWhatWaitsBehindAStuckRunIsAnswered(t *testing.T) {
	x := stuck(t)
	if err := x.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if n := x.net.count("reply"); n != 1 {
		t.Fatalf("%d writes answered", n)
	}
	if len(x.replies) != 1 {
		t.Errorf("the write is answered, the rename is not: %d replies", len(x.replies))
	}
	x.rename(launchO2, 2) // its client asks again
	x.deliver()
	if n := len(x.replies); n > 0 && x.replies[n-1].State == origintxn.Pending {
		t.Error("the client that asks again hears PENDING")
	}
}

// A run that waits for its gate, or a successor's first run for room, has given out
// nothing. A node that must checkpoint to make room, or wants to close, needs one of the
// two: the closure is between slots, or the run can be taken back.
func TestReviewARunWithoutAGrantDoesNotBlockACheckpoint(t *testing.T) {
	for name, wait := range map[string]func(*mixed){
		"the gate waits": func(x *mixed) { x.gate.wait = true; x.setup(launchO1) },
		"the first run waits for room": func(x *mixed) {
			x.ledgers[second].room = 0
			if _, err := x.machine.SubmitRun(origintxn.RunRequest{Origin: launchA, Volume: volume, Operations: []record.UUID{uid(90)}, Slots: 1, First: true}); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newMixed(t)
			wait(x)
			for range 2 {
				if _, err := x.advance(); err != nil {
					t.Fatal(err)
				}
			}
			if x.machine.Spent() || len(x.chain()) != 0 {
				t.Fatal("something was given out")
			}
			if _, err := x.machine.DenyWaiting(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := x.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
				t.Fatal(err)
			}
			if !x.machine.Between() && !x.machine.Quiescent() {
				t.Fatal("nothing was given out, and the Machine is neither between nor can it be made quiescent")
			}
		})
	}
}

// Withdraw takes back what came on a session that ended, as a grant for a node that is
// gone would hold the closure. A queued rename of the same node must not claim either.
func TestReviewAnEndedSessionTakesItsRunBack(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	before := len(x.chain())
	x.write(launchO2, 1)
	if _, err := x.advance(); err != nil { // the write has the closure
		t.Fatal(err)
	}
	x.rename(launchO1, 1)
	if err := x.machine.Withdraw(uid(231)); err != nil {
		t.Fatal(err)
	}
	x.intercept = func(m origintxn.Message) bool { return m.To == launchO1 } // it is gone
	x.origin(launchO2).complete(true)
	for range 3 {
		if _, err := x.advance(); err != nil {
			t.Fatal(err)
		}
	}
	if chain := x.chain(); len(chain) != before+1 {
		t.Fatalf("the rename of a node that is gone got %d slots and holds the closure", len(chain)-before-1)
	}
}

// A certificate in doubt while an fsync and a write wait: both can be denied, and the
// barrier is never told a cut.
func TestReviewDoubtBesideWaitingWork(t *testing.T) {
	for n := range 60 {
		x := failAt(t, launchO1, n, fsapi.IO)
		x.submitBarrier(launchO2, 2)
		for range 3 {
			_, _ = x.advance()
		}
		if x.seq.Err() == nil || len(x.net.barriers) != 0 {
			t.Fatalf("frame %d: engine %v, %d barriers", n, x.seq.Err(), len(x.net.barriers))
		}
		if err := x.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
			t.Fatal(err)
		}
		if x.net.count("reply") != 1 {
			t.Fatalf("frame %d: the write is not answered", n)
		}
		x.chainOrOpen()
	}
}

// chainOrOpen checks that no serial has two grants in what was written.
func (x *mixed) chainOrOpen() {
	x.t.Helper()
	seen := map[uint64][]byte{}
	for _, l := range x.ledgers {
		for _, ref := range l.refs {
			raw, _ := x.frames.Frame(ref)
			r, err := record.DecodeNormal(raw)
			if err != nil {
				x.t.Fatal(err)
			}
			if p := grantOf(r); p != nil {
				if old := seen[p.slot.Serial]; old != nil && !bytes.Equal(old, raw) {
					x.t.Fatal(fmt.Sprint("two grants for serial ", p.slot.Serial))
				}
				seen[p.slot.Serial] = raw
			}
		}
	}
}

package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// DenyQueued ends every wait behind an open slot and leaves the slot itself: the
// holder still completes it, and the next request gets the next serial.
func TestDenyQueuedKeepsTheSlot(t *testing.T) {
	f := newFixture(t)
	if _, held := f.machine.Holder(); held {
		t.Fatal("a holder without a grant")
	}
	granted := f.submitOn(uid(90), launchO1, 1)
	first := f.step(sequencer.Granted)
	waiting := f.submitOn(uid(91), launchO2, 2)
	if err := f.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil {
		t.Fatal(err)
	}
	if r := f.net.last(t, "reply"); r.to != launchO2 || r.reply.Operation != waiting || r.reply.State != 2 || r.reply.Code != uint16(fsapi.Unavailable) || r.reply.Grant != nil {
		t.Fatalf("reply %+v", r)
	}
	if f.machine.InUse(waiting) || !f.machine.InUse(granted) {
		t.Fatal("the wrong request was denied")
	}
	if h, held := f.machine.Holder(); !held || h.Launch != launchO1 || h.Slot != first.Slot {
		t.Fatalf("holder %+v, %v", h, held)
	}
	replies := f.net.count("reply")
	if err := f.machine.DenyQueued(t.Context(), fsapi.Unavailable); err != nil || f.net.count("reply") != replies {
		t.Fatalf("denied twice: %v", err)
	}
	f.origin(launchO1).complete(true)
	f.step(sequencer.Idle)
	f.submitOn(uid(91), launchO2, 3)
	if e := f.step(sequencer.Granted); e.Slot.Serial != first.Slot.Serial+1 {
		t.Fatalf("serial %d", e.Slot.Serial)
	}
	f.origin(launchO2).complete(true)
}

// A dispatched request that waits for room has no grant: CANCEL withdraws it,
// where it said UNKNOWN before and granted it later. Only its own origin can.
func TestCancelWithdrawsTheWaitingRequest(t *testing.T) {
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	id := f.submitOn(uid(90), launchO1, 1)
	f.step(sequencer.Waiting)
	if _, held := f.machine.Holder(); held {
		t.Fatal("a holder without a grant")
	}
	if r := f.machine.CancelFrom(launchO2, id); r.State != 3 || f.machine.Quiescent() {
		t.Fatalf("another node's cancel: %+v", r)
	}
	if r := f.machine.CancelFrom(launchO1, id); r.State != 1 || r.Grant != nil || !f.machine.Quiescent() {
		t.Fatalf("cancel: %+v", r)
	}
	source.full = false
	f.submitOn(uid(91), launchO2, 2)
	f.step(sequencer.Granted)
	f.origin(launchO2).complete(true)
}

// One whose candidate the view holds cannot be taken back. It is not granted
// yet, so the answer is UNKNOWN; O declines the grant when it comes.
func TestCancelKeepsAStagedRequest(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	id := f.submitOn(uid(90), launchO1, 1)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	if r := f.machine.CancelFrom(launchO1, id); r.State != 3 || !f.machine.InUse(id) {
		t.Fatalf("cancel: %+v", r)
	}
	source.full = false
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(false)
}

// DenyUngranted also denies the dispatched request while it has no grant and nothing of it is
// staged: one that waits for room. A staged one and a
// granted one stay.
func TestDenyUngranted(t *testing.T) {
	denied := func(f *fixture, id fsapi.UUID, want bool) {
		t.Helper()
		behind := f.submitOn(uid(92), launchO2, 2)
		replies := f.net.count("reply")
		if err := f.machine.DenyUngranted(t.Context(), fsapi.Unavailable); err != nil {
			t.Fatal(err)
		}
		n := 1
		if want {
			n++
		}
		if r := f.net.last(t, "reply"); f.net.count("reply") != replies+n || r.reply.State != 2 || r.reply.Code != uint16(fsapi.Unavailable) {
			t.Fatalf("%d replies, the last %+v", f.net.count("reply")-replies, r)
		}
		if f.machine.InUse(behind) || f.machine.InUse(id) == want || f.machine.Quiescent() != want {
			t.Fatal("the wrong request was denied")
		}
	}
	f := newFixture(t)
	source := &fullSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	id := f.submitOn(uid(90), launchO1, 1)
	f.step(sequencer.Waiting)
	denied(f, id, true)

	source.full = false
	id = f.submitOn(uid(93), launchO1, 3)
	f.step(sequencer.Granted)
	denied(f, id, false)

	f = newFixture(t)
	blind := &blindSource{full: true}
	f.shared = newAllocator(t, f, blind)
	f.rebuildMachine(f.shared)
	id = f.submitOn(uid(90), launchO1, 1)
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	denied(f, id, false)
}

// A Machine that is abandoned with a granted slot, a request that waits and a barrier gives all its places back: a later one on the same
// budget gets its turn. The old one does nothing more.
func TestAbandonLetsTheNextMachineGo(t *testing.T) {
	f := newFixture(t)
	f.submitOn(uid(90), launchO1, 1)
	f.step(sequencer.Granted)
	f.submitOn(uid(91), launchO2, 2)
	old, next := f.machine, newFixture(t)
	next.budget = f.budget
	f = next
	f.rebuildMachine(f.ledger)
	f.submitOn(uid(92), launchO1, 3)
	if e, err := f.machine.Step(t.Context()); err != nil || e.Kind == sequencer.Granted {
		t.Fatalf("beside the turn of the old Machine: %+v, %v", e, err)
	}
	for range 2 {
		if err := old.Abandon(); err != nil {
			t.Fatal(err)
		}
	}
	if e, err := f.machine.Step(t.Context()); err != nil || e.Kind == sequencer.Idle {
		t.Fatalf("behind it: %+v, %v", e, err)
	}
	if _, err := old.Step(t.Context()); err == nil {
		t.Fatal("the abandoned Machine goes on")
	}
	if err := old.Submit(sequencer.Request{}); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("it takes a request, whose place in the budget nobody would give back: %v", err)
	}
	if err := old.SubmitBarrier(sequencer.BarrierRequest{}); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("it takes a barrier: %v", err)
	}
}

// Abandon gives back what a run has that was granted something, and what waits behind it: a write, a barrier and another run. The room in the
// streams is free too, and nobody gets a
// grant any more. The run that waited may be told that it had no effect. The one that was granted something may not.
func TestAbandonGivesBackTheRuns(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	before := x.budget.Usage()
	x.rename(launchO1, 1)
	x.intercept = func(m origintxn.Message) bool { return m.To == launchO1 && m.Grant.Kind == record.TxnBeginKind }
	if _, err := x.advance(); err != nil {
		t.Fatal(err)
	}
	x.write(launchO2, 1)
	x.submitBarrier(launchO2, 3)
	x.rename(launchO2, 2)
	kept := 0
	for _, l := range x.ledgers {
		kept += int(l.kept)
	}
	if h, held := x.machine.Holder(); !held || h.Launch != launchO1 || kept == 0 || x.budget.Usage() == before {
		t.Fatalf("%+v %v, %d bytes of room", h, held, kept)
	}
	sent, replies := len(x.chain()), len(x.replies)
	for range 2 {
		if err := x.machine.Abandon(); err != nil {
			t.Fatal(err)
		}
	}
	if after := x.budget.Usage(); after.Used != before.Used || after.Queued != before.Queued || after.Running != before.Running {
		t.Errorf("the budget has %+v, and had %+v", after, before)
	}
	for v, l := range x.ledgers {
		if l.kept != 0 {
			t.Errorf("%d bytes of room are kept in the stream of %v", l.kept, v)
		}
	}
	x.intercept = nil
	for range 3 {
		_, _ = x.advance() // the service may still ask, and is refused
	}
	for _, r := range x.replies[replies:] {
		if r.ID.Request.Number != 2 || r.State != origintxn.Unknown {
			t.Errorf("told %+v", r)
		}
	}
	if len(x.chain()) != sent {
		t.Errorf("%d grants, and there were %d", len(x.chain()), sent)
	}
}

package sequencer_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/origintxn"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The stop of new grants (docs/spec/Takeover/17-moving-a-replica.md, "What I6 stops").

// wantDenied is one Step that answers a request as one that has no effect.
func (f *fixture) wantDenied(why string, operation record.UUID) {
	f.t.Helper()
	n, wrote := f.net.count("reply"), f.aNext()
	e := f.step(sequencer.Denied)
	r := f.net.last(f.t, "reply")
	if e.Operation != operation || e.Code != fsapi.Unavailable || f.net.count("reply") != n+1 || r.reply.State != 2 || r.reply.Code != uint16(fsapi.Unavailable) || f.aNext() != wrote {
		f.t.Fatalf("%s: %+v, %+v, wrote %d frames", why, e, r, f.aNext()-wrote)
	}
}

// writesAgain shows that nothing of a denied request is left: the view and the budget take the
// next write, under a count that is not stopped.
func (f *fixture) writesAgain(ledger sequencer.Ledger) {
	f.t.Helper()
	if !f.machine.Quiescent() {
		f.t.Fatal("something waits")
	}
	f.issued, f.stages = new(sequencer.Issued), nil
	f.rebuildMachine(ledger)
	f.submit(launchO1, 40, resize(5))
	f.step(sequencer.Granted)
	f.origin(launchO1).complete(true)
}

// The slot that is open goes on to its publication, and a barrier behind it too. What waits
// without a grant, and what comes later, is denied, at every Machine of this authority.
func TestAfterTheStopOnlyTheOpenSlotGoesOn(t *testing.T) {
	f := newFixture(t)
	f.stages = stageHook{f.view, func() {
		if f.issued.Stopped() {
			t.Error("a slot was reserved in the view after the stop")
		}
	}}
	f.rebuildMachine(f.ledger)
	f.submit(launchO1, 1, resize(3))
	f.step(sequencer.Granted)
	waits := f.submit(launchO2, 2, resize(1))
	if f.issued.Stopped() {
		t.Fatal("stopped by itself")
	}
	f.issued.Stop()
	f.issued.Stop()
	if !f.issued.Stopped() {
		t.Fatal("not stopped")
	}
	f.step(sequencer.Waiting)
	f.wantIssued("a slot is open", 1)
	f.origin(launchO1).complete(true)
	if got := f.view.Frontiers().Visible; got == nil || got.Slot.Serial != 1 {
		t.Fatal("the open slot was not published", got)
	}
	f.wantDenied("what waited", waits)
	f.wantDenied("a request after the stop", f.submit(launchA, 3, resize(1)))
	f.step(sequencer.Idle)
	f.submitBarrier(launchO1, 9)
	f.step(sequencer.BarrierIssued)
	f.wantIssued("the frontier stands", 1)

	next := newFixture(t)
	next.issued = f.issued
	next.rebuildMachine(next.ledger)
	next.wantDenied("a Machine that follows", next.submit(launchO1, 4, resize(1)))
	next.writesAgain(next.ledger)
}

// stageHook runs at while the view takes a candidate.
type stageHook struct {
	sequencer.View
	at func()
}

func (v stageHook) Stage(ctx context.Context, s logicalview.Stage) (record.Hash, error) {
	defer v.at()
	return v.View.Stage(ctx, s)
}

// A stop between the first look and the grant: no grant is written, and the candidate goes.
func TestAStopWhileARequestIsStaged(t *testing.T) {
	f := newFixture(t)
	f.stages = stageHook{f.view, f.issued.Stop}
	f.rebuildMachine(f.ledger)
	f.wantDenied("stopped in between", f.submit(launchO1, 1, resize(3)))
	f.wantIssued("nothing was granted", 0)
	f.writesAgain(f.ledger)
}

// A candidate that waits for room is no grant either.
func TestAStopWhileAStagedRequestWaitsForRoom(t *testing.T) {
	f := newFixture(t)
	source := &blindSource{full: true}
	f.shared = newAllocator(t, f, source)
	f.rebuildMachine(f.shared)
	operation := f.submit(launchO1, 1, resize(3))
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	source.full = false
	f.issued.Stop()
	f.wantDenied("it waited for room", operation)
	f.wantIssued("nothing was granted", 0)
	f.writesAgain(f.shared)
}

// A grant that is being written when the stop comes counts, is sent and ends like any other.
func TestAStopDuringAnAppend(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(1)
	seen := 0
	p.ledgers[volume].next = func() error {
		if seen++; seen == 1 {
			p.issued.Stop()
			p.wantUnknown("inside the append")
		}
		return nil
	}
	p.writes(1)
	p.wantIssued("the write whose grant ran", 2)
	p.write(launchO1)
	if e := p.step(sequencer.Denied); e.Code != fsapi.Unavailable {
		t.Fatal(e)
	}
	p.wantIssued("the frontier stands", 2)
}

// A run that has no turn yet is refused, and one between two of its grants gets no other. No
// grant is written either way.
func TestTheStopHoldsForRuns(t *testing.T) {
	x := newMixed(t)
	x.setup(launchO1)
	x.settle()
	last := x.machine.Last().Slot.Serial
	turn, err := x.machine.SubmitRun(origintxn.RunRequest{Operations: []record.UUID{x.op(launchO1)}, Slots: 1, Volume: volume, Origin: launchO1})
	if err != nil {
		t.Fatal(err)
	}
	x.issued.Stop()
	if e := x.step(sequencer.Denied); e.Code != fsapi.Unavailable || turn.State() != origintxn.TurnRefused {
		t.Fatal(e, turn.State())
	}
	x.wantIssued("a run that waited", last)

	x = newMixed(t)
	x.setup(launchO1)
	x.settle()
	last = x.machine.Last().Slot.Serial
	x.rename(launchO1, 1)
	x.intercept = func(origintxn.Message) bool {
		x.issued.Stop() // the first message of the run follows its first grant
		return false
	}
	for range 20 {
		_, _ = x.advance()
	}
	x.wantIssued("a run in the middle", last+1)
}

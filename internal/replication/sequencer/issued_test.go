package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

func (f *fixture) wantIssued(why string, want uint64) {
	f.t.Helper()
	if got, err := f.issued.Flush(f.t.Context()); err != nil || got != want {
		f.t.Fatalf("%s: issued %d, %v; want %d", why, got, err, want)
	}
}

func (f *fixture) wantUnknown(why string) {
	f.t.Helper()
	if got, err := f.issued.Flush(f.t.Context()); !errors.Is(err, sequencer.ErrIssuedUnknown) || got != 0 {
		f.t.Fatalf("%s: issued %d, %v; want no answer", why, got, err)
	}
}

func resize(n int64) fsapi.Command {
	return fsapi.Command{Operation: fsapi.Truncate, Object: file, Size: n}
}

// A grant counts once it is written, also one that could not be sent, and what follows changes
// nothing. After an append that failed there is no answer, not even the number before it, and
// not from a Machine that follows either.
func TestTheIssuedFrontierFollowsTheGrants(t *testing.T) {
	f := newFixture(t)
	f.wantIssued("nothing granted", 0)
	f.submit(launchO1, 1, resize(3))
	f.wantIssued("a request", 0)
	f.net.fail = true
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, fsapi.Unavailable) {
		t.Fatal(err)
	}
	f.net.fail = false
	f.wantIssued("written and not sent", 1)
	if err := f.machine.Resend(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.origin(launchO1).complete(true)
	f.wantIssued("published", 1)
	low := newFixture(t)
	low.issued = f.issued
	low.rebuildMachine(low.ledger)
	f.submit(launchO2, 4, resize(4))
	f.step(sequencer.Granted)
	f.origin(launchO2).complete(true)
	low.submit(launchO1, 1, resize(3))
	low.step(sequencer.Granted)
	low.wantIssued("a lower slot of another Machine", 2)

	f.submit(launchO2, 2, resize(1))
	f.ledger.fail = true
	if _, err := f.machine.Step(t.Context()); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatal(err)
	}
	f.wantUnknown("an append that failed")
	next := newFixture(t)
	next.issued = f.issued
	next.rebuildMachine(next.ledger)
	next.submit(launchO1, 3, resize(2))
	next.step(sequencer.Granted)
	next.wantUnknown("a Machine that follows and grants")
}

// While the grant is written it counts, and nobody hears the number before it.
func TestTheIssuedFrontierDuringAnAppend(t *testing.T) {
	p := newPair(t)
	p.word()
	p.writes(1)
	p.wantIssued("one write", 1)
	seen := 0
	p.ledgers[volume].next = func() error {
		if seen++; seen == 1 { // the grant is the first frame
			p.wantUnknown("inside the append")
		}
		return nil
	}
	p.writes(1)
	if seen == 0 {
		t.Fatal("no append")
	}
	p.wantIssued("two writes", 2)

	// A grant that finds no room, or that cannot be kept, is not written: its number is free.
	p.ledgers[volume].next = func() error { return segment.ErrNoRoom }
	p.write(launchO1)
	if _, err := p.machine.Step(t.Context()); !errors.Is(err, segment.ErrNoRoom) {
		t.Fatal(err)
	}
	p.wantIssued("a grant without room", 2)
	p.ledgers[volume].next = nil
	p.flaky.fail = func(ref record.NormalRef) bool { return ref.Kind == record.NormalGrantKind }
	if _, err := p.machine.Step(t.Context()); err == nil || errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatal(err)
	}
	p.wantIssued("a grant that was not kept", 2)
	p.flaky.fail = nil
	if e, err := p.machine.Step(t.Context()); err != nil || e.Kind != sequencer.Granted || e.Slot.Serial != 3 {
		t.Fatal(e, err)
	}
	p.wantIssued("the same grant with room", 3)
}

// The grants of runs count in the same number, and one of theirs with an uncertain end leaves no
// answer.
func TestTheIssuedFrontierOfRuns(t *testing.T) {
	x := newMixed(t)
	x.write(launchO1, 1)
	x.setup(launchO1)
	x.settle()
	last := x.machine.Last().Slot.Serial
	if last < 3 {
		t.Fatal("no run", last)
	}
	x.wantIssued("a write and a run", last)
	x.rename(launchO1, 1)
	x.ledgers[volume].next = func() error { return fsapi.IO }
	for range 100 {
		if _, err := x.advance(); err != nil {
			x.wantUnknown("a run whose grant failed")
			return
		}
	}
	t.Fatal("no grant failed")
}

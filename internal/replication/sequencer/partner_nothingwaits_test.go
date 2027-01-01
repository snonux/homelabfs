package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// While the caller refuses each write before the Machine hears of it, the 5 s of a successor's first run do not pass. They do from the last
// time it said so.
func TestTheTimeForBsWordBeginsWithTheFirstWriteThatMayWait(t *testing.T) {
	p := newPair(t)
	p.machine.NothingWaits() // no run yet
	p.first(false)
	p.machine.NothingWaits() // no step saw it wait yet
	p.step(sequencer.Waiting)
	for range 3 {
		p.now = p.now.Add(sequencer.HolderWait)
		p.machine.NothingWaits()
		p.overdue(false)
	}
	if err := p.machine.RunsOff(); err != nil {
		t.Fatal(err)
	}
	p.write(launchO1)
	p.now = p.now.Add(sequencer.HolderWait - 1)
	p.overdue(false)
	p.now = p.now.Add(1)
	p.overdue(true)
	p.machine.NothingWaits()
	if err := p.machine.RunsOff(); !errors.Is(err, sequencer.ErrTaken) {
		t.Fatal(err)
	}
	p.step(sequencer.Granted)
}

// A first run with a decided COMMIT is never taken back, and what comes behind it is refused at once, whatever the caller says.
func TestNothingWaitsLeavesADecidedFirstRun(t *testing.T) {
	p := newPair(t)
	p.first(true)
	p.write(launchO1)
	p.machine.NothingWaits()
	p.step(sequencer.Denied)
	p.now = p.now.Add(sequencer.HolderWait)
	p.machine.NothingWaits()
	p.overdue(false) // nobody is behind it
	if got := p.replies(); len(got) != 1 || got[0] != unavailable {
		t.Fatalf("replies %v", got)
	}
	if err := p.machine.RunsOff(); err != nil {
		t.Fatal(err)
	}
}

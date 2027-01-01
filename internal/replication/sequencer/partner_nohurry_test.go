package sequencer_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// The 5 s of a successor's first run for B's word do not pass while nobody waits behind it. They do from the last call before a write or a
// barrier came, however often the caller asks meanwhile.
func TestTheTimeForBsWordBeginsWithTheFirstThatWaits(t *testing.T) {
	for name, comes := range map[string]func(p *pair){"a write": func(p *pair) { p.write(launchO1) }, "a barrier": func(p *pair) { p.submitBarrier(launchO2, 2) }} {
		t.Run(name, func(t *testing.T) {
			p := newPair(t)
			p.machine.NoHurry() // no run yet
			p.first(false)
			p.machine.NoHurry() // no step saw it wait yet
			p.step(sequencer.Waiting)
			for range 3 {
				p.now = p.now.Add(sequencer.HolderWait)
				p.machine.NoHurry()
				p.overdue(false)
			}
			if err, _ := p.machine.RunsOff(); err != nil {
				t.Fatal(err)
			}
			comes(p)
			for range 4 {
				p.now = p.now.Add(sequencer.HolderWait / 5)
				p.machine.NoHurry()
				p.overdue(false)
			}
			p.now = p.now.Add(sequencer.HolderWait / 5)
			p.machine.NoHurry()
			p.overdue(true)
			if err, all := p.machine.RunsOff(); !errors.Is(err, sequencer.ErrTaken) || all {
				t.Fatal(err, all)
			}
		})
	}
}

// A first run with a decided COMMIT is never taken back, and what comes behind it is refused at once. If B is lost then, RunsOff says that no
// write goes on.
func TestNoHurryLeavesADecidedFirstRun(t *testing.T) {
	p := newPair(t)
	p.first(true)
	p.write(launchO1)
	p.machine.NoHurry()
	p.step(sequencer.Denied)
	p.now = p.now.Add(sequencer.HolderWait)
	p.machine.NoHurry()
	p.overdue(false) // nobody is behind it
	if got := p.replies(); len(got) != 1 || got[0] != unavailable {
		t.Fatalf("replies %v", got)
	}
	if err, _ := p.machine.RunsOff(); err != nil {
		t.Fatal(err)
	}
	p.b.Phases().Lose()
	p.says(p.b.Known())
	if err, all := p.machine.RunsOff(); !errors.Is(err, sequencer.ErrLost) || !all {
		t.Fatal(err, all)
	}
}

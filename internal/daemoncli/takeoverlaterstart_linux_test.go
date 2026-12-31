//go:build linux

package daemoncli

// Guests that ended by themselves, a panic or a power button, and were started again before the broker recorded how (task ad5). What proves
// their end is the record that the launch guard makes of each later start. The labs are those of takeovercold and takeoverback.

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// panics ends the daemon of node m with its guest, and nobody saw how. The host runs on.
func (l *wholeLab) panics(m int) {
	l.t.Helper()
	l.stopOne(m)
	l.mu.Lock()
	defer l.mu.Unlock()
	g := l.rig.Guest(l.node(m))
	g.Running, g.Unseen = false, true
}

// All three guests end by themselves, and the guard starts each again in the same boot of the host. The cold start waits for no recorded
// stop: only the new guest of A is stopped, as it joined, and each write that a client was told of is there.
func TestAColdStartBehindGuestsThatEndedByThemselves(t *testing.T) {
	l := newColdLab(t)
	for _, m := range []int{0, 1, 2} {
		l.panics(m)
	}
	l.p.ends()
	for m, n := range []byte{40, 41, 42} {
		l.runsAgain(m, n, false)
	}
	l.settled(0, 1, 2)
	attempt := l.cold(2)
	l.theRun(attempt)
	c := l.comesTo(2, "the wait for a stop", func(c *admin.TakeoverController) bool { return c.Approval != nil && c.Approval.Stop })
	if a := c.Approval; a.Launch != l.rig.Guest(l.node(0)).Target.Launch.Launch.String() {
		t.Fatalf("%+v", a)
	}
	l.nowStops(0, 0, 0)
	l.approves(c.Approval, attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0)
	l.servesAgain()
}

// The guest of C ends by itself in the middle of a takeover, and starts again. This is no cold start, and the new command ends the takeover:
// the later start proves the launch of C before, and the one stop is that of the lost guest.
func TestTheControllersGuestEndsByItselfInATakeover(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	first := l.begins(2)
	l.waitsForAPerson()
	l.panics(2)
	l.mu.Lock()
	l.rig.Boot(l.node(2), 10, false)
	l.mu.Unlock()
	l.boots(2, l.configs[2].AllOriginTakeoverGuestLaunch)
	l.startOne(2, l.opts())
	var attempt string
	l.p.await("a command that is taken", func() bool { // behind a start C knows its journals only a moment later
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--stops-recorded", "--supersede", first)...)
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0)
	l.p.await("the pair READY", func() bool {
		return l.serves[1].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil
	})
}

// The daemon of C is started again in its guest, which runs on, in the middle of a takeover. The daemon that runs says itself that the one
// before it is over, so the new command ends the takeover, and the one stop is that of A.
func TestADaemonThatWasStartedAgainInItsGuest(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	first := l.begins(2)
	l.waitsForAPerson()
	l.stopOne(2)
	l.startOne(2, l.opts())
	var attempt string
	l.p.await("a command that is taken", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--supersede", first)...)
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0)
}

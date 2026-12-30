//go:build linux

package daemoncli

// A cold start behind a power cut of the whole host (task ad5): nobody saw how any guest ended, so the broker has no stop. All that
// proves it is that the launch guard recorded each start in the boot before. The lab is that of takeovercold_linux_test.go.

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// hostDies ends all three daemons, and their guests with the host. The host starts again, and no guest does by itself.
func (l *coldLab) hostDies() {
	l.t.Helper()
	for _, m := range []int{0, 1, 2} {
		l.stopOne(m)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rig.PowerCut()
}

// The host dies under all three guests. B and C start again, one command at C gives the successor, and each write that a client was told of
// is there. No stop is recorded, none is ordered, and the approval names only the run. Then the host dies once more, behind the close.
func TestAColdStartBehindAPowerCutOfTheHost(t *testing.T) {
	l := newColdLab(t)
	l.hostDies()
	l.p.ends()
	l.runsAgain(1, 41, false)
	l.runsAgain(2, 42, false)
	l.settled(1, 2)
	first := l.cold(2)
	l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })

	l.stopOne(1)
	l.stopOne(2)
	l.mu.Lock()
	l.rig.PowerCut()
	l.mu.Unlock()
	l.runsAgain(2, 43, false)
	l.runsAgain(1, 44, false)
	l.joined(1, 2)
	attempt := l.cold(2, "--supersede", first)
	l.theRun(attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(0, 0, 0)
	l.servesAgain()
}

// The same with a launch guard from before the record of the boot: nothing says in which boot the launches ran, so the attempt waits, and
// nobody serves.
func TestAPowerCutWithAnOlderGuardWaits(t *testing.T) {
	l := newColdLab(t)
	l.mu.Lock()
	l.rig.Forget()
	l.mu.Unlock()
	l.hostDies()
	l.p.ends()
	l.runsAgain(1, 41, false)
	l.runsAgain(2, 42, false)
	l.settled(1, 2)
	l.theRun(l.cold(2))
	c := l.comesTo(2, "the wait for a proof", func(c *admin.TakeoverController) bool { return strings.HasPrefix(c.State, "WAITING(close:") })
	if c.Step != "C3" || c.Over {
		t.Fatalf("%+v", c)
	}
	l.noneServes(1, 2)
	l.nowStops(0, 0, 0)
}

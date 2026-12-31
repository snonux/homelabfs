//go:build linux

package daemoncli

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// What hfs-lab power-off and power-on do with the guests, before the real state machine of the broker. All three end by a shutdown, which nobody
// recorded and nobody saw. The start brings up the guest of A too, without its daemon: only that proves that A's launch before is over. The
// takeover then asks for one stop, that of the new launch, and with it the attempt ends well. The review of mv3 found that without A's guest it
// asks for the stop of a guest that is down (finding 1).
func TestTheStartBehindAPowerOffNeedsAsGuest(t *testing.T) {
	for name, unseen := range map[string]bool{"seen": false, "unseen": true} {
		t.Run(name, func(t *testing.T) {
			l := newColdLab(t)
			for _, m := range []int{0, 1, 2} {
				l.panics(m)
				l.mu.Lock()
				l.rig.Guest(l.node(m)).Unseen = unseen
				l.mu.Unlock()
			}
			l.p.ends()
			l.runsAgain(1, 41, false)
			l.runsAgain(2, 42, false)
			l.mu.Lock()
			l.rig.Boot(l.node(0), 43, false)
			l.mu.Unlock()
			l.settled(1, 2)
			attempt := l.cold(2)
			l.theRun(attempt)
			c := l.comesTo(2, "the stop of A's guest", func(c *admin.TakeoverController) bool {
				return c.Over || c.Approval != nil && c.Approval.Stop
			})
			if a := c.Approval; a == nil || a.Node != l.configs[0].NodeID || a.Launch != l.rig.Guest(l.node(0)).Target.Launch.Launch.String() {
				t.Fatalf("%+v, %+v", c, a)
			}
			l.noneServes(1, 2)
			l.approves(c.Approval, attempt)
			if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
				t.Fatalf("%+v", c)
			}
			l.servesAgain()
		})
	}
}

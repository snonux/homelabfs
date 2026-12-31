//go:build linux

package daemoncli

// A cold start (task ad5, T15): all three daemons were down, and their guests are in new launches. The rest is as in
// takeoverwhole_linux_test.go: a real etcd, the real state machine of the broker, and a host that only pretends to have guests.

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/normalnode"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

type coldLab struct {
	*wholeLab
	root fsapi.ObjectID
}

func newColdLab(t *testing.T) *coldLab {
	t.Helper()
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.root = l.p.root(2)
	l.p.moves(1)
	l.p.moves(2)
	return l
}

// goesDown ends the daemon of node m, and the broker records the stop of its guest, as a person has it do before a guest starts again.
func (l *coldLab) goesDown(m int) {
	l.t.Helper()
	l.stopOne(m)
	l.isRecorded(m)
}

func (l *coldLab) isRecorded(m int) {
	l.t.Helper()
	a := l.p.auth
	v := a.Volumes[0]
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rig.Fence(l.node(m), record.Authority{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Owner: a.Sequencer.Node, Partner: a.OwnerPartner.Node,
		Members: v.Replicas, CoordinatorTerm: 1, OwnerIncarnation: a.Sequencer.Incarnation, PartnerIncarnation: a.OwnerPartner.Incarnation})
}

// rises starts the guest of node m in its launch n under a grant of the broker, and the daemon in it.
func (l *coldLab) rises(m int, n byte) {
	l.t.Helper()
	l.runsAgain(m, n, true)
}

// runsAgain is rises, also without that grant.
func (l *coldLab) runsAgain(m int, n byte, granted bool) {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), n, granted)
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
	l.startsHere(m)
}

// startsHere starts the daemon of node m again in the guest launch that is there.
func (l *coldLab) startsHere(m int) {
	l.t.Helper()
	l.p.ontoCopy(m)
	l.startOne(m, l.opts())
	l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
}

// noneServes: the nodes that run take no write, and their gates are shut.
func (l *coldLab) noneServes(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		if _, err := l.p.call(m, clientRoot, createCommand(l.root, "too-early-"+itoa(m))); err == nil {
			l.t.Fatalf("daemon %d takes a write", m)
		}
		if _, err := l.p.call(m, clientRoot, fsapi.Command{Operation: fsapi.Lookup, Parent: l.root, Name: "of1", Unreferenced: true}); err == nil {
			l.t.Fatalf("daemon %d answers a read", m)
		}
		if err := l.serves[m].node.Replication().Ready(); err == nil {
			l.t.Fatalf("daemon %d is ready", m)
		}
	}
}

// cold begins the attempt of a cold start at daemon m, once nothing passes by itself any more that stands against it.
func (l *coldLab) cold(m int, more ...string) (attempt string) {
	l.t.Helper()
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(m, "takeover-start", append(append(l.named(), "--cold"), more...)...)
		for _, x := range r.Refused {
			if !strings.HasPrefix(x.Name, "WAITING(") {
				l.t.Fatalf("%+v", x)
			}
		}
		attempt = r.Attempt
		return err == nil
	})
	return attempt
}

// pairServes waits until B and C serve each other and etcd's word is at C.
func (l *coldLab) pairServes() {
	l.t.Helper()
	l.p.await("the pair serves", func() bool {
		return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open &&
			l.serves[1].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil && l.serves[1].node.Replication().FirstWriteWait() == nil
	})
}

// servesAgain: B and C serve the successor, C takes writes, and it has each one that a client was told of before.
func (l *coldLab) servesAgain() {
	l.t.Helper()
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: l.t, s: l.serveCluster}, p: l.p}}}
	l.pairServes()
	x.goesOn()
	x.kept()
}

// All three daemons end, the broker has the stop of each guest, and B and C start again. Nobody serves by itself. One command at C makes
// the volume serve again, with every write that a client was told of, and no guest is stopped for it.
func TestOneCommandRunsAColdStart(t *testing.T) {
	l := newColdLab(t)
	for _, m := range []int{0, 1, 2} {
		l.goesDown(m)
	}
	l.p.ends()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.p.await("the refusal of a start that is not said to be a cold one", func() bool {
		r, _, err := l.give(2, "takeover-start", l.named()...)
		return refusedWith(r, err, takeover.BlockOtherLaunch)
	})
	attempt := l.cold(2)
	l.theRun(attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 1)
	l.servesAgain()
	l.p.showsAll(1, 2, "shown by both", 2)
}

// settled: every node that runs is under the old authority again, and still nobody serves.
func (l *coldLab) settled(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("daemon "+itoa(m)+" under the old authority", func() bool { return l.serves[m].node.Replication().Installed() })
	}
	l.noneServes(nodes...)
}

// joined: another node has the join record of each of these launches. Behind the close of an attempt no launch is under the old authority any
// more, so settled would wait for good, and a command that comes before the record is refused.
func (l *coldLab) joined(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		l.p.await("the join record of daemon "+itoa(m), func() bool {
			h := l.serves[m].node.AdminNotInstalled()
			return h != nil && h.Reason == normalnode.HeldClosed && !slices.ContainsFunc(h.Also, func(a admin.HeldAlso) bool { return a.Reason == normalnode.HeldJoin })
		})
	}
}

// theRun is the first approval. It names the run of the broker, and stops nothing.
func (l *coldLab) theRun(attempt string) {
	l.t.Helper()
	c := l.comesTo(l.at, "the run of the broker", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	if c.Approval.Stop {
		l.t.Fatalf("a stop is to be approved: %+v", c.Approval)
	}
	l.approves(c.Approval, attempt)
}

func (l *coldLab) leads(m int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.at = m
}

// Every order of the starts, with A among them, and the command at the first of the two others. The new launch of A joined under the old
// authority, so its guest is stopped once more: that is the second approval, and the only one that stops anything.
func TestAColdStartInEveryOrder(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		t.Run(itoa(order[0])+itoa(order[1])+itoa(order[2]), func(t *testing.T) {
			l := newColdLab(t)
			for _, m := range order {
				l.goesDown(m)
			}
			l.p.ends()
			for i, m := range order {
				l.rises(m, byte(41+i))
				l.noneServes(order[:i+1]...)
			}
			l.settled(order[:]...)
			l.leads(order[0])
			if order[0] == 0 {
				l.leads(order[1])
			}
			attempt := l.cold(l.at)
			l.theRun(attempt)
			c := l.comesTo(l.at, "the wait for a stop", func(c *admin.TakeoverController) bool { return c.Approval != nil && c.Approval.Stop })
			if a := c.Approval; a.Number != 2 || a.Launch != l.rig.Guest(l.node(0)).Target.Launch.Launch.String() {
				t.Fatalf("%+v", a)
			}
			l.nowStops(1, 1, 1)
			l.approves(c.Approval, attempt)
			if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
				t.Fatalf("%+v", c)
			}
			l.nowStops(2, 1, 1)
			l.servesAgain()
		})
	}
}

// The guest of B was started again without a stop that the broker recorded, and by an older launch guard, which records no start. Nothing
// proves its end: the attempt waits by the name of B, orders no stop of the pair, and nobody serves.
func TestAColdStartWaitsForARecordedStop(t *testing.T) {
	l := newColdLab(t)
	for _, m := range []int{0, 1, 2} {
		l.stopOne(m)
		if m != 1 {
			l.isRecorded(m)
		}
	}
	l.p.ends()
	l.rig.OldGuard = true // no daemon runs that could look at it
	l.runsAgain(1, 41, false)
	l.rig.OldGuard = false
	l.rises(2, 42)
	l.settled(1, 2)
	attempt := l.cold(2)
	l.theRun(attempt)
	c := l.comesTo(2, "the wait for B", func(c *admin.TakeoverController) bool { return strings.HasPrefix(c.State, "WAITING(close:") })
	if c.State != "WAITING(close:"+l.configs[1].NodeID+")" || c.Step != "C3" || c.Over {
		t.Fatalf("%+v", c)
	}
	l.noneServes(1, 2)
	l.nowStops(1, 0, 1)
}

// Only the daemons ended, and their guests run on. No stop of the guest of B is possible beside a pair that lives in it, so the command is
// refused before anything is written.
func TestNoColdStartInALivingGuest(t *testing.T) {
	l := newColdLab(t)
	for _, m := range []int{0, 1, 2} {
		l.stopOne(m)
	}
	l.p.ends()
	for _, m := range []int{1, 2} {
		l.startsHere(m)
	}
	l.settled(1, 2)
	l.p.await("the refusal", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--cold")...)
		return refusedWith(r, err, takeover.BlockCannotFence)
	})
	l.nowStops(0, 0, 0)
	if got := l.reserved(2); got != "" {
		t.Fatalf("attempt %s was reserved", got)
	}
}

// B lives, so the start is no cold one, whatever the operator says.
func TestNoColdStartBesideALivingB(t *testing.T) {
	l := newColdLab(t)
	l.goesDown(0)
	l.p.await("the refusal", func() bool {
		r, _, err := l.give(2, "takeover-start", append(l.named(), "--cold")...)
		return refusedWith(r, err, takeover.BlockNotCold)
	})
}

// The guest of the controller goes down behind the close, and so does that of B. The next cold start needs their stops too, takes over
// what the first one did, and finishes.
func TestAColdStartBehindAColdStart(t *testing.T) {
	l := newColdLab(t)
	for _, m := range []int{0, 1, 2} {
		l.goesDown(m)
	}
	l.p.ends()
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	first := l.cold(2)
	l.comesTo(2, "C3", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	l.goesDown(2)
	l.goesDown(1)
	l.rises(2, 43)
	l.rises(1, 44)
	l.joined(1, 2)
	second := l.cold(2, "--supersede", first)
	l.theRun(second)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != second {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 2, 2)
	l.servesAgain()
}

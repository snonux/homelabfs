//go:build linux

package daemoncli

// A cold start (task ad5, T15): all three daemons were down, and their guests are in new launches. The rest is as in
// takeoverwhole_linux_test.go: a real etcd, the real state machine of the broker, and a host that only pretends to have guests.

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/etcdgate"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// goesDown ends the daemon of node m, and the broker records the stop of its guest, as a person has it do before a guest starts again.
func (l *wholeLab) goesDown(m int) {
	l.t.Helper()
	l.stopOne(m)
	a := l.p.auth
	v := a.Volumes[0]
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rig.Fence(l.node(m), record.Authority{Volume: v.Volume, Generation: v.Generation, Configuration: v.Configuration, Epoch: v.Epoch, Owner: a.Sequencer.Node, Partner: a.OwnerPartner.Node,
		Members: v.Replicas, CoordinatorTerm: 1, OwnerIncarnation: a.Sequencer.Incarnation, PartnerIncarnation: a.OwnerPartner.Incarnation})
}

// rises starts the guest of node m in its launch n under a grant of the broker, and the daemon in it.
func (l *wholeLab) rises(m int, n byte) {
	l.t.Helper()
	l.mu.Lock()
	l.rig.Boot(l.node(m), n, true)
	l.mu.Unlock()
	l.boots(m, l.configs[m].AllOriginTakeoverGuestLaunch)
	l.p.ontoCopy(m)
	l.startOne(m, l.opts())
	l.p.lives[m] = append(l.p.lives[m], launchOf(l.serves[m]))
}

// noneServes: the nodes that run take no write, and their gates are shut.
func (l *wholeLab) noneServes(nodes ...int) {
	l.t.Helper()
	for _, m := range nodes {
		if _, err := l.p.call(m, clientRoot, createCommand(l.p.root(m), "too-early-"+itoa(m))); err == nil {
			l.t.Fatalf("daemon %d takes a write", m)
		}
		if err := l.serves[m].node.Replication().Ready(); err == nil {
			l.t.Fatalf("daemon %d is ready", m)
		}
	}
}

// cold begins the attempt of a cold start at daemon m, once nothing passes by itself any more that stands against it.
func (l *wholeLab) cold(m int) (attempt string) {
	l.t.Helper()
	l.p.await("the start of the attempt", func() bool {
		r, _, err := l.give(m, "takeover-start", append(l.named(), "--cold")...)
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

// servesAgain: B and C serve the successor, C takes writes, and it has each one that a client was told of before.
func (l *wholeLab) servesAgain() {
	l.t.Helper()
	p := l.p
	x := &activated{surveying: &surveying{lead: &lead{controller: &controller{t: l.t, s: l.serveCluster}, p: p}}}
	p.await("the pair serves", func() bool {
		return l.serves[2].etcdGate.keeper.Status().State == etcdgate.Open &&
			l.serves[1].node.Replication().Ready() == nil && l.serves[2].node.Replication().Ready() == nil && l.serves[1].node.Replication().FirstWriteWait() == nil
	})
	x.goesOn()
	x.kept()
}

// All three daemons end, the broker has the stop of each guest, and B and C start again. Nobody serves by itself. One command at C makes
// the volume serve again, with every write that a client was told of, and no guest is stopped for it.
func TestOneCommandRunsAColdStart(t *testing.T) {
	l := newWholeLab(t)
	l.p.moves(1)
	l.p.moves(2)
	for _, m := range []int{0, 1, 2} {
		l.goesDown(m)
	}
	l.p.ends()
	l.rises(1, 41)
	l.rises(2, 42)
	l.p.await("both follow the old authority", func() bool {
		return l.serves[1].node.Replication().Installed() && l.serves[2].node.Replication().Installed()
	})
	l.noneServes(1, 2)
	l.p.await("the refusal of a start that is not said to be a cold one", func() bool {
		r, _, err := l.give(2, "takeover-start", l.named()...)
		return refusedWith(r, err, takeover.BlockOtherLaunch)
	})
	attempt := l.cold(2)
	c := l.comesTo(2, "the run of the broker", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	if c.Approval.Stop {
		t.Errorf("a stop is to be approved: %+v", c.Approval)
	}
	l.approves(c.Approval, attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 1, 1)
	l.servesAgain()
}

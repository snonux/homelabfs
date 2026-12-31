package exclusion_test

// C3 behind a power cut of the host (task ad5; docs/spec/Takeover/04-rc14-rc15-rc04-accept-loss.md, "Exclusion after a cold reboot").

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion/exclusiontest"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

var newB, newC = launch(nodeB, 43), launch(nodeC, 44)

// dark cuts the power of the host. The guests of B and C start again, with a daemon in each.
func (b *bench) dark() {
	b.rig.PowerCut()
	b.rises(nodeB, 13, newB)
	b.rises(nodeC, 14, newC)
}

func (b *bench) rises(node, n byte, daemon record.Launch) {
	b.rig.Boot(id(node), n, false)
	b.joins(daemon, target(b, node))
}

// cold is an attempt behind it: every launch of the authority is open, and the pair is the new ones.
func (b *bench) cold(n byte) takeover.Case {
	b.t.Helper()
	return b.coldly(b.attempt(n, daemonB, daemonC))
}

func (b *bench) coldly(c takeover.Case) takeover.Case {
	c.Cold, c.Pair = true, [2]record.Launch{newB, newC}
	c.Successors[0].OwnerIncarnation, c.Successors[0].PartnerIncarnation = newB.Incarnation, newC.Incarnation
	return c
}

// ends: C3 has the proof of all three, by a restart, and each later step takes it. No guest was stopped.
func (b *bench) ends(c takeover.Case) {
	b.t.Helper()
	b.finish(c)
	for _, n := range []byte{nodeB, nodeC} {
		b.rig.Clock.Advance(2 * time.Hour)
		if out, err := b.exc.Exclude(b.t.Context(), c, id(n)); err != nil || len(out.Evidence) != 1 {
			b.t.Fatal(out, err)
		}
	}
	b.counts(3, 0, 0)
}

// Nobody saw how any guest ended, and nobody has to: the host is in another boot.
func TestAPowerCutOfTheHostProvesEachEnd(t *testing.T) {
	b := newBench(t)
	b.dark()
	c := b.cold(9)
	b.ends(c)
	ev, err := b.again(c)
	if err != nil || len(ev) != 3 {
		t.Fatal(ev, err)
	}
	b.open() // and a later process of the node reads all of it
	if ok, err := b.exc.Verify(t.Context(), c.Attempt, record.UUID{}, ev); err != nil || !ok {
		t.Fatal(ok, err)
	}
	b.rig.PowerCut() // the next one
	b.end(9)
	b.runs = b.runs[:3]
	b.rises(nodeB, 15, newB)
	b.rises(nodeC, 16, newC)
	b.finish(b.cold(10))
	b.rig.Before = func(string, any) error { return errAway }
	b.finish(b.coldly(b.request(10, daemonB, daemonC))) // the log has it all
}

// All daemons were down, and the host never was: the guests of B and C are over by their later starts, and that of A, which nobody started again, is
// stopped.
func TestAColdStartInOneBootOfTheHost(t *testing.T) {
	b := newBench(t)
	b.endsAndRises(nodeB, 13, newB)
	b.endsAndRises(nodeC, 14, newC)
	b.finish(b.cold(9))
	b.counts(3, 1, 1)
	if slices.ContainsFunc(b.rig.Asked, func(q codec.StopQuestion) bool { return !q.HostBoot || !q.LaterStart }) {
		t.Fatal("a cold start takes both")
	}
}

// The same without the word of the operator: C3 does not take a restart for an end, and the broker is not even asked for one.
func TestOnlyAColdStartTakesARestart(t *testing.T) {
	b := newBench(t)
	b.dark()
	c := b.cold(9)
	c.Cold = false
	b.waits(c, 2, waitB, "recorded no completed stop")
	if slices.ContainsFunc(b.rig.Asked, func(q codec.StopQuestion) bool { return q.HostBoot }) {
		t.Fatal("it was asked for")
	}
	b.counts(2, 0, 0)
	// A broker that says it all the same is not believed.
	other := b.rig.Client()
	b.rig.After = func(call string, _ []byte, _ error) ([]byte, error) {
		b.rig.After = nil
		q := b.rig.Asked[len(b.rig.Asked)-1]
		q.HostBoot = true
		return other.RecordedStop(t.Context(), q)
	}
	b.waits(c, 1, waitB, "no proof")
}

// What is not proven waits, by the name of its node, and no guest of the pair is stopped for it.
func TestAPowerCutThatProvesNothing(t *testing.T) {
	for name, x := range map[string]struct {
		do   func(*bench)
		says string
	}{
		"a store of an older guard":      {func(b *bench) { b.rig.Forget(); b.dark() }, "no start of launch"},
		"the records of another machine": {func(b *bench) { b.dark(); b.rig.Kernel.Host = record.Hash{8} }, "another machine"},
		"somebody started B's guest beside the guard": {func(b *bench) {
			b.dark()
			b.rig.Guest(id(nodeB)).Target.Launch = exclusiontest.Launch(id(nodeB), 99)
		}, "look anew"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			x.do(b)
			b.waits(b.cold(9), 2, waitB, x.says)
			b.counts(2, 0, 0)
		})
	}
}

// The join record of a daemon is of the launch before, and the guest is in another one by now: that launch is over, and the daemon is not.
func TestAStaleJoinRecordBehindAPowerCut(t *testing.T) {
	b := newBench(t)
	b.dark()
	b.runs = b.runs[:4] // C's new daemon has no record of its new guest launch, but one of the old
	b.joins(newC, b.runs[2].Guest)
	c := b.cold(9)
	b.waits(c, 1, takeover.NewCommand+id(nodeC).String(), "in which the pair")
	b.runs[4].Guest = codec.Target{VM: b.runs[2].Guest.VM, Launch: exclusiontest.Launch(id(nodeC), 77)}
	b.waits(c, 2, "discovery", "no join record names that")
}

// A store that was put back, to before the starts behind the power cut: what the node accepted is not in it, and without that the inventory
// names a launch that it does not know.
func TestAStoreThatWasPutBackBehindAPowerCut(t *testing.T) {
	b := newBench(t)
	if _, err := b.rig.Run(t.Context(), id(8), codec.Target{}); err != nil {
		t.Fatal(err)
	}
	old := b.rig.Keep()
	b.dark()
	now := b.rig.Keep()
	b.rig.PutBack(old)
	c := b.cold(9)
	b.waits(c, 2, waitB, "look anew")
	b.rig.PutBack(now)
	b.finish(c)
	b.rig.PutBack(old)
	if _, err := b.again(c); takeover.WaitReason(err) == "" {
		t.Fatal("I5 takes the old store:", err)
	}
	b.end(9)
	d := b.cold(10)
	b.waits(d, 2, waitB, "does not hold")
	b.rig.PutBack(now)
	b.finish(d)
}

// A's guest runs again in the next boot, under a launch that joined: the one before is over by the restart, and this one is stopped as ever.
func TestALivingABehindAPowerCut(t *testing.T) {
	b := newBench(t)
	b.dark()
	newA := launch(nodeA, 42)
	b.rises(nodeA, 12, newA)
	b.wrote = append(b.wrote, newA)
	b.finish(b.coldly(b.attempt(9, daemonB, daemonC, newA)))
	if b.rig.Stops(id(nodeA)) != 1 || b.rig.Stops(id(nodeB)) != 0 || b.rig.Stops(id(nodeC)) != 0 {
		t.Fatal("stops:", b.rig.Stops(id(nodeA)))
	}
	if got := b.rig.Sent; len(got) != 1 {
		t.Fatal(len(got), "requests")
	}
}

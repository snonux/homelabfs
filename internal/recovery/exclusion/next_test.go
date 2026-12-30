package exclusion_test

// The guest of A is in another launch by now, and no join record names that: its daemon came behind the close (JOINS_CLOSED).

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/recovery/fence"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
)

// overAndBack is a bench whose A was stopped by an earlier attempt, and is in launch 40 now.
func overAndBack(t *testing.T) (*bench, takeover.Case, codec.Target) {
	t.Helper()
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	was := target(b, nodeA)
	b.rig.Boot(id(nodeA), 40, true)
	return b, b.attempt(10), was
}

func (b *bench) provenIn(c takeover.Case, t codec.Target) bool {
	b.t.Helper()
	all, err := b.asks.Exchanges(c.Attempt)
	if err != nil {
		b.t.Fatal(err)
	}
	return slices.ContainsFunc(all, func(x participant.Exchange) bool { return x.Target == t && len(x.Proof) > 0 })
}

// The stop of the launch that nobody knows needs its question, its stored request and its approval, as any other one.
func TestAGuestOfAThatCameBackIsStopped(t *testing.T) {
	b, c, was := overAndBack(t)
	now := target(b, nodeA)
	b.waits(c, 1, waitA, "is stored and will be sent")
	if stored, err := b.exc.StoredBytes(t.Context(), c.Attempt, id(nodeA)); err != nil || len(stored) != 1 || b.rig.Stops(id(nodeA)) != 1 {
		t.Fatal("it has no INTENT to name, or was sent at once", stored, err)
	}
	if b.provenIn(c, was) || b.provenIn(c, now) {
		t.Fatal("a proof before the end")
	}
	b.open() // the process ends between the two
	b.finish(c)
	if r := decoded(t, b.rig.Sent[1]); r.Target != now || b.rig.Stops(id(nodeA)) != 2 || !b.provenIn(c, was) || !b.provenIn(c, now) {
		t.Fatalf("%+v", r)
	}
}

// The broker recorded the end of the second launch as well, as when a person had it stopped: nothing is ordered.
func TestAGuestOfAThatCameBackAndWasStopped(t *testing.T) {
	b, c, _ := overAndBack(t)
	b.rig.Refuse = errAway
	b.waits(c, 2, waitA, "which no join record names")
	b.rig.Fence(id(nodeA), c.Predecessors[0])
	b.finish(c)
	if n := b.rig.Stops(id(nodeA)); n != 2 {
		t.Fatal(n, "stops")
	}
}

// It starts once more while the first stop waits for its approval, or behind that stop: the last launch counts.
func TestAGuestOfAThatComesBackAgain(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		b, c, _ := overAndBack(t)
		b.rig.Refuse = errAway
		b.waits(c, 1, waitA, "which no join record names")
		if stopped {
			b.rig.Fence(id(nodeA), c.Predecessors[0])
		}
		b.rig.Boot(id(nodeA), 41, true)
		b.waits(c, 1, waitA, "which no join record names")
		b.rig.Refuse = nil
		b.finish(c)
		if b.rig.Guest(id(nodeA)).Running || !b.provenIn(c, target(b, nodeA)) {
			t.Fatal("A runs in its last launch")
		}
	}
}

// The reply about its stop is lost, and the daemon of the controller starts again: the same bytes go again, and there is one stop.
func TestALostReplyAboutTheNextLaunch(t *testing.T) {
	b, c, _ := overAndBack(t)
	b.waits(c, 1, waitA, "is stored")
	b.rig.After = func(call string, raw []byte, err error) ([]byte, error) {
		if call == "submit" {
			return nil, errAway
		}
		return raw, err
	}
	b.waits(c, 1, waitA, "")
	b.open()
	b.waits(c, 2, waitA, "")
	b.rig.After = nil
	b.finish(c)
	if n := b.rig.Stops(id(nodeA)); n != 2 {
		t.Fatal(n, "stops")
	}
}

// A guest of the pair is never stopped, also if its join record is stale.
func TestTheNextLaunchOfThePairIsNotStopped(t *testing.T) {
	b := newBench(t)
	b.finish(b.attempt(9))
	b.end(9)
	b.rig.Fence(id(nodeC), b.attempt(10).Predecessors[0])
	b.end(10)
	b.rig.Boot(id(nodeC), 44, true)
	stale := codec.Target{VM: target(b, nodeC).VM, Launch: target(b, nodeC).Launch}
	stale.Launch.Launch = id(99)
	newC := launch(nodeC, 44)
	b.joins(newC, stale)
	c := b.attempt(11, daemonC)
	c.Pair[1] = newC
	c.Open = slices.DeleteFunc(c.Open, func(d fence.Domain) bool { return d.Launch == newC })
	b.waits(c, 3, "discovery", "no join record names that")
	if n := len(b.rig.Sent); n != 1 {
		t.Fatal(n, "requests")
	}
}

// Between two questions, up to an hour, the attempt says what it waits for all the same, and an approval that is there counts at once.
func TestAnApprovalNeedsNoFurtherQuestion(t *testing.T) {
	b := newBench(t)
	c := b.attempt(9)
	b.rig.Refuse = takeover.WaitFor(takeover.WaitsForApproval+"A", errAway)
	b.waits(c, 1, takeover.WaitsForApproval+"A", "")
	for range 3 {
		if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); takeover.WaitReason(err) != takeover.WaitsForApproval+"A" {
			t.Fatal(err)
		}
	}
	b.rig.Refuse = nil
	for _, says := range []string{"is stored and will be sent", ""} {
		if _, err := b.exc.Exclude(t.Context(), c, id(nodeA)); !strings.Contains(errText(err), says) || (says == "") != (err == nil) {
			t.Fatal(err)
		}
	}
	b.counts(1, 1, 1)
}

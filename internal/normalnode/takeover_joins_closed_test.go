package normalnode

// Behind C1 no new launch of the lost node joins (task ad5, T12; docs/spec/Takeover/11-broker-process.md, "The join record at the nodes").

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// promises is C1 at node m.
func (w *fenceWorld) promises(n *Node, m byte) {
	w.t.Helper()
	h := w.hosts[m]
	p, err := record.DecodeTransitionPromise(h.promise(5))
	if err != nil {
		w.t.Fatal(err)
	}
	if r, err := n.Promises().Promise(w.t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		w.t.Fatal(r, err)
	}
}

// brings is the join record of launch l of node m, as it comes to n.
func (w *fenceWorld) brings(n *Node, m byte, l record.Launch) record.FenceSaid {
	w.t.Helper()
	j := participant.Join{Authority: w.hosts[2].hash(), Daemon: l, Guest: w.rig.Guest(id(m)).Target, Generation: l.Incarnation}
	raw, err := participant.EncodeJoin(id(1), j)
	if err != nil {
		w.t.Fatal(err)
	}
	return n.tellFence(w.t.Context(), record.ControlHeader{Authority: j.Authority, Sender: l}, record.FenceAsk{What: record.FenceJoin, Bytes: raw})
}

// Both nodes of the pair have promised. A daemon of A that starts again is let in by neither, stays held by name and has no right, and what C3
// reads does not change. The record of before is still confirmed, C can be started again, and the launch of A joins under the successor.
func TestNoNewLaunchOfAJoinsBehindThePromise(t *testing.T) {
	w := newFenceWorld(t)
	a, b, c := w.start(3), w.start(4), w.start(2)
	for _, n := range []*Node{a, b, c} {
		w.installs(n)
	}
	first := a.repl.local
	w.stop[3]()
	w.promises(b, 4)
	w.waitsUntilJoined(w.start(3)) // one that has not promised is enough
	w.stop[3]()
	w.promises(c, 2)
	runs := func() int {
		got, err := c.TakeoverRuns(w.route(c))(t.Context(), w.hosts[2].auth)
		for end := time.Now().Add(20 * time.Second); err != nil && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			got, err = c.TakeoverRuns(w.route(c))(t.Context(), w.hosts[2].auth) // the other node can just open a session of its own
		}
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	before := runs()

	again := w.start(3)
	w.waits(again, "JOINS_CLOSED")
	if again.repl.Installed() || runs() != before {
		t.Fatalf("%d launches, before %d", runs(), before)
	}
	for _, n := range []*Node{b, c} {
		if said := w.brings(n, 3, again.repl.local); said.State != record.FenceNotSaid {
			t.Fatalf("%+v", said)
		}
	}
	if !slices.ContainsFunc([]*Node{b, c}, func(n *Node) bool { return w.brings(n, 3, first).State == record.FenceTold }) {
		t.Fatal("the record of the launch that had rights is not confirmed any more")
	}

	next := w.hosts[2].auth // the successor: another thread brings it to A
	next.ManifestVersion++
	next.Sequencer, next.OwnerPartner = b.repl.local, c.repl.local
	if err := again.join(t.Context(), next, ptHash(t, next)); err != nil {
		t.Fatal("under the successor:", err)
	}

	w.stop[2]()
	c = w.start(2)
	_, _ = c.InstallAuthority() // the promise holds it, and it can take part in the next attempt
	if err := c.takeover.fence.mayHaveRights(w.hosts[2].hash()); err != nil {
		t.Fatal(err)
	}
	if got := runs(); got != before+1 {
		t.Fatalf("%d launches, before %d", got, before)
	}
}

func (w *fenceWorld) waitsUntilJoined(n *Node) {
	w.t.Helper()
	_, _ = n.InstallAuthority()
	if err := n.takeover.fence.mayHaveRights(w.hosts[2].hash()); err != nil {
		w.t.Fatal(err)
	}
}

// A controller hears of a launch of A that has a session and no record only as long as it can still join, for the attempt waits for its record.
// One that it heard of joins also behind the promise. Of B every session counts.
func TestAControllerHearsOfNoLaunchThatNeverJoins(t *testing.T) {
	w := newFenceWorld(t)
	c := w.start(2)
	w.start(4)
	w.installs(c)
	h := w.hosts[2]
	a1, a2, b2 := record.Launch{Node: id(3), Incarnation: id(77)}, record.Launch{Node: id(3), Incarnation: id(78)}, record.Launch{Node: id(4), Incarnation: id(79)}
	hears := func(l record.Launch) bool {
		f := planFacts{authority: h.auth, hash: h.hash(), peers: map[record.UUID]record.Launch{l.Node: l}, disk: c.factsDisk(t.Context(), h.auth, h.hash())}
		return slices.Contains(c.factsLaunches(f), l)
	}
	if !hears(a1) {
		t.Fatal("a launch of A that can join")
	}
	w.promises(c, 2)
	if !hears(a1) || hears(a2) || !hears(b2) {
		t.Fatal(hears(a1), hears(a2), hears(b2))
	}
	if said := w.brings(c, 3, a2); said.State != record.FenceNotSaid {
		t.Fatalf("%+v", said)
	}
	if said := w.brings(c, 3, a1); said.State != record.FenceTold {
		t.Fatalf("the attempt waits for it: %+v", said)
	}
	if got := w.joins(c); !slices.ContainsFunc(got, func(j participant.Join) bool { return j.Daemon == a1 }) {
		t.Fatalf("%+v", got)
	}
}

// Behind a second takeover the last promise names another authority. What the node keeps of the activation has the first one still.
func TestJoinsStayClosedUnderASuccessor(t *testing.T) {
	w := newFenceWorld(t)
	c := w.start(2)
	h := w.hosts[2]
	if err := c.closedToJoins(h.hash(), id(3)); err != nil {
		t.Fatal(err)
	}
	next := nextPair(h.auth, 2)
	seen := sawActive(t, next, h.auth, 7)
	if err := c.takeover.successors.Store(next, []record.Hash{h.hash()}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.takeover.successors.KeepActivation(seen); err != nil {
		t.Fatal(err)
	}
	for _, m := range []byte{2, 3, 4} {
		if err := c.closedToJoins(h.hash(), id(m)); !errors.Is(err, ErrJoinsClosed) {
			t.Fatal(m, err)
		}
	}
	if err := c.closedToJoins(seen.Authority, id(3)); err != nil {
		t.Fatal(err)
	}
}

// asksToReplace is D3 of the attempt that the promise of w is of, in which A stays.
func (w *fenceWorld) asksToReplace(n *Node, m byte) {
	w.t.Helper()
	ask := w.hosts[m].ask(n, participant.StepGate)
	ask.Trigger, ask.Key.Attempt, ask.Key.Instance = transition.TriggerReplace, id(90), id(m) // that of the promise
	ctx := context.WithValue(context.WithValue(w.t.Context(), askedAttempt{}, ask.Key.Attempt), ownerStays{}, true)
	if _, err := w.hosts[m].steps(n).Ask(ctx, w.hosts[2].auth.Sequencer, ask); err != nil {
		w.t.Fatal(err)
	}
}

// A stays and B is the lost node. Behind both promises no new launch of B joins, C still can, and at C that is over with its promise of a
// takeover without A: a cold start of B and C needs the record of B.
func TestNoNewLaunchOfTheLostPartnerJoinsBehindThePromise(t *testing.T) {
	w := newFenceWorld(t)
	a, b, c := w.start(3), w.start(4), w.start(2)
	for _, n := range []*Node{a, b, c} {
		w.installs(n)
	}
	first := b.repl.local
	w.stop[4]()
	w.promises(a, 3) // A leads only such an attempt, and C knows it by what it answered at D3
	w.promises(c, 2)
	w.stop[2]()
	c = w.start(2) // here only a node that is held has steps
	_, _ = c.InstallAuthority()
	w.asksToReplace(c, 2)
	runs := func() int {
		got, err := a.TakeoverRuns(w.route(a))(t.Context(), w.hosts[2].auth)
		for end := time.Now().Add(20 * time.Second); err != nil && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			got, err = a.TakeoverRuns(w.route(a))(t.Context(), w.hosts[2].auth)
		}
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}
	before := runs()
	again := w.start(4)
	w.waits(again, "JOINS_CLOSED")
	if again.repl.Installed() || runs() != before {
		t.Fatalf("%d launches, before %d", runs(), before)
	}
	for _, n := range []*Node{a, c} {
		if said := w.brings(n, 4, again.repl.local); said.State != record.FenceNotSaid {
			t.Fatalf("%+v", said)
		}
		if said := w.brings(n, 4, first); said.State != record.FenceTold {
			t.Fatalf("the record of the launch that had rights is not confirmed any more: %+v", said)
		}
		if said := w.brings(n, 2, record.Launch{Node: id(2), Incarnation: id(77)}); said.State != record.FenceTold {
			t.Fatalf("C cannot be started again: %+v", said)
		}
		if of, err := n.joinsEndOf(w.hosts[2].auth, w.hosts[2].hash()); of != id(4) || !errors.Is(err, ErrJoinsClosed) {
			t.Fatalf("%v, %v", of, err)
		}
	}
	later := w.hosts[2]
	p, err := record.DecodeTransitionPromise(later.promiseOf(laterAttempt, 6, later.auth.RegistryRevision))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.Promises().Promise(t.Context(), later.auth, p, later.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if said := w.brings(c, 4, again.repl.local); said.State != record.FenceTold {
		t.Fatalf("behind the promise of a takeover without A: %+v", said)
	}
}

package normalnode

// Attacks of the review of ad5, "a daemon started again in its guest" (docs/reviews/REVIEW-ad5-restart.md).

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// replaceIdentity puts the same node.json there as another file, as a person does who restores it from a snapshot. The lock of a daemon that
// runs stays on the old one.
func (w *fenceWorld) replaceIdentity(m byte) {
	w.t.Helper()
	name := filepath.Join(w.host(m).cfg.ControlDir, "node.json")
	raw, err := os.ReadFile(name)
	if err = errors.Join(err, os.WriteFile(name+".new", raw, 0o600), os.Rename(name+".new", name)); err != nil {
		w.t.Fatal(err)
	}
}

// Beside a daemon that runs, the locks of the stores still keep a second one out, so it says nothing of the first.
func TestReviewRestartAReplacedIdentityBesideADaemonThatRuns(t *testing.T) {
	w := newFenceWorld(t)
	w.start(4)
	w.installs(w.start(2))
	w.replaceIdentity(2)
	if n, err := Start(t.Context(), w.host(2).cfg); err == nil {
		_ = n.Close()
		t.Fatal("two daemons on one control root")
	} else {
		t.Log(err)
	}
}

type neverDrained struct{}

func (neverDrained) Close() error { return errors.New("not drained") }

// A daemon whose end was not certain keeps the lifetime lock, but not those of the stores. Behind a replaced node.json the next one starts,
// and calls it over. This is the known gap of finding R4: turn it round once the directory itself is locked.
func TestReviewRestartAReplacedIdentityBesideAnUncertainEnd(t *testing.T) {
	w := newFenceWorld(t)
	w.start(4)
	first := w.host(2).start()
	w.installs(first)
	if err := first.Attach(neverDrained{}); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err == nil {
		t.Fatal("the end was certain")
	}
	if n, err := Start(t.Context(), w.host(2).cfg); err == nil {
		_ = n.Close()
		t.Fatal("the lock did not hold")
	}
	w.replaceIdentity(2)
	n, err := Start(t.Context(), w.host(2).cfg)
	if err != nil {
		t.Skip("closed since:", err)
	}
	defer func() { _ = n.Close() }()
	got, err := n.takeover.fence.endedHere(t.Context(), w.hosts[2].hash())
	if err != nil || len(got) != 1 || got[0].Daemon.Incarnation != first.Identity().Incarnation {
		t.Fatal(got, err)
	}
	t.Log("known gap: a launch that was never seen to drain is called over")
}

// A control root that was made anew for the node, in the same guest: its daemon says nothing of a launch on the root before, although the
// other node has that record.
func TestReviewRestartOnAnotherControlRoot(t *testing.T) {
	w := newFenceWorld(t)
	b, first := w.start(4), w.start(2)
	w.installs(b)
	w.installs(first)
	old := w.joinOf(first, 2)
	w.stop[2]()
	delete(w.hosts, 2)
	n := w.start(2)
	w.installs(n)
	if err := n.takeover.fence.joins.Keep(t.Context(), old, nil); err != nil {
		t.Fatal(err)
	}
	for _, x := range []*Node{n, b} {
		if got, err := x.TakeoverEnded(w.route(x))(t.Context(), w.hosts[2].auth, id(2)); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	}
}

// The word that a node is gone is false: its floor was the higher one. This node gets the lower one, the gone node keeps its own, and nothing
// that is there is lowered by a second command.
func TestReviewRestartAFalseWordThatANodeIsGone(t *testing.T) {
	w := newFenceWorld(t)
	c, b, a := w.start(2), w.start(4), w.start(3)
	vm := w.rig.Guest(id(4)).Target.VM
	low := w.stopped(4)
	a4, err := codec.OpenRecordedStop(low, w.rig.Key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	a4.Guard.Revision, a4.Guard.SHA256 = 5, record.Hash{9}
	high, err := codec.SignRecordedStop(a4, w.rig.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(b.takeover.fence.floors.Settle(t.Context(), vm, [2][]byte{}), a.takeover.fence.floors.Settle(t.Context(), vm, [2][]byte{}),
		b.takeover.fence.floors.Keep(t.Context(), vm, low), a.takeover.fence.floors.Keep(t.Context(), vm, high)); err != nil {
		t.Fatal(err)
	}
	w.stop[3]()
	settle := func(words FloorWords) error { return c.TakeoverSettleFloors(w.route(c))(t.Context(), words) }
	// Also with the word that the guests are new, which is false for this one: the floor of the third node is taken all the same.
	if err := settle(FloorWords{New: true, Gone: id(3)}); err != nil {
		t.Fatal(err)
	}
	if got, err := c.takeover.fence.floors.Floor(t.Context(), vm); err != nil || string(got) != string(low) {
		t.Fatal(err)
	}
	if err := c.takeover.fence.floors.Keep(t.Context(), vm, high); err != nil {
		t.Fatal("the higher one is not taken any more:", err)
	}
	if err := c.takeover.fence.floors.Keep(t.Context(), vm, low); err != nil && !errors.Is(err, participant.ErrFloorConflict) {
		t.Log(err)
	}
	if got, err := c.takeover.fence.floors.Floor(t.Context(), vm); err != nil || string(got) != string(high) {
		t.Fatal("lowered", err)
	}
}

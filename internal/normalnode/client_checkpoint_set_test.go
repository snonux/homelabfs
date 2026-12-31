package normalnode

import (
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/vfs"
)

// setWorld is a clientWorld whose A has the snapshot gate, open, and a producer beside clients.
func setWorld(t *testing.T, seed, slots uint64) (*clientWorld, *gcDisk, *Node, SnapshotGate) {
	c := newClientWorld(t, seed, time.Second)
	disk := newStoreDisk(t, vfs.Config{})
	p := c.producerAt(roleA, disk, slots)
	t.Cleanup(func() { stopProducer(t, p) })
	n, gate := withGate(c, p)
	return c, disk, n, gate
}

// withGate gives A the snapshot gate, open.
func withGate(c *clientWorld, p *checkpointer) (*Node, SnapshotGate) {
	a := c.nodes[roleA].r
	a.attachSnapshotGate(nil, nil)
	_, _, generation, _ := a.installedAt()
	a.snapshot.generation = generation
	a.AdmitSnapshots(generation)
	return &Node{repl: a, checkpoints: p}, a.SnapshotGate(generation)
}

// The barrier gets a checkpoint of all that is published, though none is due for the loop. It has no part of the gated producer: no archive
// and no slots. While the gate is held the loop leaves it the current one.
func TestSetCaptureBesideClients(t *testing.T) {
	c, disk, n, gate := setWorld(t, 8900, 3)
	p, id := n.checkpoints, c.authority.Closure
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	capturer := n.CheckpointCapturer(gate.generation)
	if _, err := capturer.Capture(t.Context(), id); err == nil {
		t.Fatal("captured through an open gate")
	}
	if len(c.chain(disk.Simulator)) != 0 {
		t.Fatal("an open gate, and a checkpoint")
	}
	if err := gate.Close(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	got, err := capturer.Capture(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	k := c.chain(disk.Simulator)[0]
	if c.holds(k, c.claims()); k.serial() != 2 || got.Checkpoint != digestOf(t, k.manifest) || got.Cuts[0].Selected != k.manifest.Cut || len(got.Floors) != roles {
		t.Fatalf("captured %+v at %d", got, k.serial())
	}
	if _, err := n.CheckpointCapturer(gate.generation+1).Capture(t.Context(), id); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("another install: %v", err)
	}
	p.slots = 1 // now each slot makes one due, but the set holds the gate
	files := len(diskFiles(t, disk))
	c.mustPass(p)
	if now := len(diskFiles(t, disk)); now != files {
		t.Fatalf("%d files under the barrier, then %d", files, now)
	}
	if err := gate.Open(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	c.writes(roleC, "three")
	c.mustPass(p)
	if chain := c.chain(disk.Simulator); len(chain) != 2 || chain[0].serial() != 3 || *chain[0].manifest.Predecessor != got.Checkpoint {
		t.Fatalf("%d checkpoints behind the release", len(chain))
	}
}

// Nothing was written since the current checkpoint: the set gets that one, as no second one can name the same slots. It is read back for it,
// written again if it is damaged, and no set gets it while its disk does not answer.
func TestSetCaptureOfTheCurrentCheckpoint(t *testing.T) {
	w := newRetireWorld(t, 8905, 1)
	n, gate := withGate(w.clientWorld, w.p)
	id := w.authority.Closure
	w.fed(2)
	w.mustPass(w.p)
	if err := gate.Close(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	capturer := n.CheckpointCapturer(gate.generation)
	same := func(what string) {
		t.Helper()
		got, err := capturer.Capture(t.Context(), id)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		chain := w.chain(w.disk.Simulator)
		if k := chain[0]; len(chain) != 1 || got.Checkpoint != digestOf(t, k.manifest) || got.Cuts[0].Selected != k.manifest.Cut {
			t.Fatalf("%s: %d checkpoints, captured %+v", what, len(chain), got)
		}
	}
	files := diskFiles(t, w.disk)
	same("the current one")
	same("again, as for the next set")
	if now := diskFiles(t, w.disk); !maps.Equal(now, files) {
		t.Fatalf("%d files, then %d or others", len(files), len(now))
	}
	damage(t, w.disk.Simulator, w.fileOf("baseline", nil), nil)
	fail := func(string) error { return errInjected }
	w.disk.step.Store(&fail)
	got, err := capturer.Capture(t.Context(), id)
	w.disk.step.Store(nil)
	if err == nil || got.Checkpoint != ([32]byte{}) {
		t.Fatalf("a damaged one that could not be written again: %+v, %v", got, err)
	}
	same("a damaged one")
	w.sameFiles(files)
}

// A full view may expect room behind a release: the turns under the barrier retired nothing, so they do not count as a look.
func TestAFullViewWaitsBehindASet(t *testing.T) {
	c, _, n, gate := setWorld(t, 8901, 200)
	p := n.checkpoints
	c.writes(roleC, "one")
	c.writes(roleB, "two")
	room := func() (ok bool) {
		a := n.repl
		c.machine(func(cl *closure) { ok = a.roles.makesRoom(cl) })
		return ok
	}
	if !room() {
		t.Fatal("no room to be expected before any turn")
	}
	if err := gate.Close(t.Context(), c.authority.Closure); err != nil {
		t.Fatal(err)
	}
	if err := p.pass(t.Context()); err != nil || !room() {
		t.Fatalf("a turn under the barrier takes away the hope for room: %v", err)
	}
	if err := gate.Open(t.Context(), c.authority.Closure); err != nil {
		t.Fatal(err)
	}
	c.mustPass(p) // control: a turn that looked, and left nothing to try
	if room() {
		t.Fatal("room is still expected behind a turn that looked")
	}
}

// A capture whose disk fails at any step gives the barrier no checkpoint, and a later one succeeds.
func TestSetCaptureFailureAtEveryStep(t *testing.T) {
	steps := 0
	for ; setFailAt(t, steps); steps++ {
	}
	if steps < 9 {
		t.Fatalf("only %d steps", steps)
	}
	t.Logf("%d steps", steps)
}

func setFailAt(t *testing.T, k int) bool {
	t.Helper()
	c, disk, n, gate := setWorld(t, 8910+uint64(k), 1)
	c.writes(roleC, "one")
	c.mustPass(n.checkpoints)
	c.writes(roleB, "two")
	id := c.authority.Closure
	if err := gate.Close(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	seen := 0
	step := func(string) error {
		if seen++; seen == k+1 {
			return fmt.Errorf("step %d: %w", k, errInjected)
		}
		return nil
	}
	disk.step.Store(&step)
	got, err := n.CheckpointCapturer(gate.generation).Capture(t.Context(), id)
	disk.step.Store(nil)
	if seen <= k {
		if err != nil {
			t.Fatal(err)
		}
		return false
	}
	if err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("step %d: %v", k, err)
	}
	if err != nil {
		if got.Checkpoint != ([32]byte{}) {
			t.Fatalf("step %d: a checkpoint beside %v", k, err)
		}
		if got, err = n.CheckpointCapturer(gate.generation).Capture(t.Context(), id); err != nil {
			t.Fatalf("step %d, again: %v", k, err)
		}
	}
	last := c.chain(disk.Simulator)[0]
	if c.holds(last, c.claims()); digestOf(t, last.manifest) != got.Checkpoint || last.serial() != 2 {
		t.Fatalf("step %d: current at %d is not the captured one", k, last.serial())
	}
	if r, err := c.create(roleC, "late"); err != nil || c.code(r) != fsapi.Busy {
		t.Fatalf("step %d: a write under the barrier: %v %v", k, c.code(r), err)
	}
	return true
}

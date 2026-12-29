package normalnode

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// The resync beside the steps (resync_run.go).

// stuckHolder has the manifest of a checkpoint and gives it once, to the driver. The next
// request, the first one of AdvanceResync, gets no answer until its ctx ends.
type stuckHolder struct {
	manifestHolder
	calls, waiting, most atomic.Int32
}

func (h *stuckHolder) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if h.calls.Add(1)%2 == 1 {
		return h.manifestHolder.Fetch(ctx, req)
	}
	h.most.Store(max(h.most.Load(), h.waiting.Add(1)))
	defer h.waiting.Add(-1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// stuckWorld is a catchUpWorld in which A has a policy for B, and B's transfer of its
// checkpoint hangs.
type stuckWorld struct {
	*catchUpWorld
	holder *stuckHolder
}

func newStuckWorld(t *testing.T, seed uint64) *stuckWorld {
	t.Helper()
	covered := newCoveredWorld(t, seed)
	h, m, err := storeHolder(t.Context(), covered.disk, covered.authority)
	if err != nil || h == nil {
		t.Fatal(h, err)
	}
	raw, err := record.EncodeClosureCheckpoint(m)
	if err != nil {
		t.Fatal(err)
	}
	var policy replicaCapacity
	o := CatchUpOptions{Interval: time.Millisecond, Space: roomy}
	w := &stuckWorld{holder: &stuckHolder{manifestHolder: manifestHolder{d: h.Checkpoint(), raw: raw}}}
	w.catchUpWorld = newCatchUpWorldWith(t, seed, o, catchUpLimits, func(c *catchUpWorld) {
		_, hash, _, _ := c.w.nodes[roleB].r.installedAt()
		policy = replicaCapacity{authority: hash, digest: record.Hash{1}}
		c.w.nodes[roleB].r.roles.cfg.runs = &runsConfig{capacity: policy}
	})
	w.svc[roleB].holders = []receiver.StageSource{w.holder}
	w.openAll()
	w.writePolicy(m, h.Checkpoint(), policy)
	w.hangs()
	return w
}

func (w *stuckWorld) writePolicy(m record.ClosureCheckpoint, d record.Hash, policy replicaCapacity) {
	t, a := w.w.t, w.w.authority
	t.Helper()
	own := w.own(roleA)
	err := own.Exclusive(t.Context(), func() error {
		raw, err := encodePolicy(own, w.w.nodes[roleA].launch, a, m, d, w.w.nodes[roleB].launch.Node, policyAt{}, policy.digest)
		if err != nil {
			return err
		}
		_, err = own.Append(t.Context(), raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (w *stuckWorld) hangs() {
	w.w.t.Helper()
	w.until("the transfer that hangs", func() bool { return w.holder.waiting.Load() == 1 })
}

// install installs the authority again. Runs would need the recovery that these roles do not
// have, so B has none meanwhile. The transfer that hangs has read its policy.
func (w *stuckWorld) install() {
	b := w.w.nodes[roleB].r.roles
	runs := b.cfg.runs
	b.cfg.runs = nil
	w.w.install()
	b.cfg.runs = runs
}

// quick wants do to end at once, though a transfer hangs.
func (w *stuckWorld) quick(what string, do func()) {
	w.w.t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); do() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		w.w.t.Fatalf("%s waits for the transfer", what)
	}
}

// While a transfer hangs in the receiver, B takes C's new frames, writes their checkpoint
// and tells C, all of it in steps.
func TestStepsGoOnBesideATransfer(t *testing.T) {
	w := newStuckWorld(t, 4590)
	r := w.svc[roleB].current()
	w.write(roleC, 5)
	w.quick("a step", func() {
		w.until("B's checkpoint of C's frames at C", func() bool { return w.through(roleC, roleB) >= 5 })
	})
	if w.holder.waiting.Load() != 1 || w.holder.most.Load() != 1 || r != w.svc[roleB].current() {
		t.Fatalf("%d transfers hang, %d at once", w.holder.waiting.Load(), w.holder.most.Load())
	}
}

// Another install ends the round and the transfer in it. The next round starts its own.
func TestAnInstallEndsATransfer(t *testing.T) {
	w := newStuckWorld(t, 4591)
	svc := w.svc[roleB]
	old := svc.current()
	run := old.resync
	w.install()
	w.quick("the end of the round", func() { svc.step(t.Context()) })
	if !run.over() {
		t.Fatal("the run of the round before goes on")
	}
	if r := svc.current(); r == nil || r == old || r.resync == run {
		t.Fatal("no round of its own after the install")
	}
	w.openAll()
	w.hangs()
	if w.holder.most.Load() != 1 {
		t.Fatal("two transfers at once")
	}
	if w.reported(roleB, "replica resync: context canceled") {
		t.Fatal("the end of a round was reported as a failure")
	}
}

// Close ends a hanging transfer, and nothing of the service stays.
func TestCloseEndsATransfer(t *testing.T) {
	w := newStuckWorld(t, 4592)
	svc := w.svc[roleB]
	run := svc.current().resync
	w.quick("Close", func() { _ = svc.Close() })
	if !run.over() {
		t.Fatal("the run outlives the service")
	}
	if n := w.holder.waiting.Load(); n != 0 || svc.current() != nil {
		t.Fatalf("%d transfers after Close", n)
	}
}

// A node that may append nothing any more installs nothing either.
func TestALostPermissionEndsATransfer(t *testing.T) {
	w := newStuckWorld(t, 4593)
	svc := w.svc[roleB]
	run := svc.current().resync
	launch := svc.self
	svc.self.Incarnation = id(77) // a launch that the authority does not permit
	w.quick("the step", func() { svc.step(t.Context()) })
	if !run.over() {
		t.Fatal("the transfer goes on without permission")
	}
	svc.self = launch
}

// failingFirst fails its first requests.
type failingFirst struct {
	receiver.StageSource
	fails atomic.Int32
}

func (h *failingFirst) Fetch(ctx context.Context, req receiver.StageRequest) ([]receiver.StageChunk, error) {
	if h.fails.Add(-1) >= 0 {
		return nil, errInjected
	}
	time.Sleep(time.Millisecond)
	return h.StageSource.Fetch(ctx, req)
}

// Each run reports its end under the name that a step used: the failure, and nil after the
// success. A whole transfer runs beside all that a step asks of the receiver.
func TestARunReportsItsEndAndDisturbsNoStep(t *testing.T) {
	w, b, own, stream, covered := review4m5PinWorld(t, 4594)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, own)
	r := c.round
	copyJournalsTo(t, w, r.receiver)
	requireResyncPolicy(t, c, stream, covered)
	h, _, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(h, err)
	}
	holder := &failingFirst{StageSource: h}
	holder.fails.Store(1)
	c.holders = []receiver.StageSource{holder}
	var mu sync.Mutex
	var ends []error
	c.o.Report = func(op string, _ record.UUID, err error) {
		mu.Lock()
		defer mu.Unlock()
		if op == "replica resync" {
			ends = append(ends, err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	for range 2 {
		c.startResync(ctx, r, w.authority)
		for run := r.resync; !run.over(); {
			c.lookPin(ctx, r.receiver)
			if _, err := r.receiver.Checkpoints(); err != nil {
				t.Fatal(err)
			}
			r.receiver.Status(stream)
			if err := r.receiver.FlushIn(ctx, func(turn func() error) error { return turn() }); err != nil {
				t.Fatal(err)
			}
			if c.startResync(ctx, r, w.authority); r.resync != run && !run.over() {
				t.Fatal("a second run beside the first one")
			}
		}
		r.stopResync()
	}
	if len(ends) < 2 || !errors.Is(ends[0], receiver.ErrNoHolder) || ends[len(ends)-1] != nil {
		t.Fatalf("reports %v", ends)
	}
	if why, held := pinWhy(t, b, stream, covered+9); held {
		t.Fatal(why)
	}
}

// The end of a round closes a connection that a fetch opened, whether delivery took it or
// not.
func TestTheEndOfARoundClosesAFetchsConnection(t *testing.T) {
	w := newStuckWorld(t, 4595)
	svc, a := w.svc[roleB], w.w.nodes[roleA].launch
	w.until("delivery's connection", func() bool { return svc.transport.peerTo(a.Node) != nil })
	_ = svc.transport.peerTo(a.Node).Close()
	w.await("a fetch", func() bool { // A has no place for a connection before it has noticed the end of the last one
		_, err := (&bulkHolder{c: svc, peer: a}).Fetch(t.Context(), manifestRequest())
		return err == nil
	})
	p := svc.transport.peerTo(a.Node)
	if p.over() {
		t.Fatal("no connection after a fetch")
	}
	if err := svc.end(); err != nil {
		t.Fatal(err)
	}
	if !p.over() || svc.transport.peerTo(a.Node) != nil {
		t.Fatal("the connection outlives the round")
	}
}

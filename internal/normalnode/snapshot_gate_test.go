package normalnode

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/snapshot/barrier"
)

var _ barrier.Gate = SnapshotGate{}

// gateWorld is the three-node world with the snapshot gate on A, connected.
type gateWorld struct {
	*roleBus
	a    *Replication
	in   SnapshotInstall
	gate SnapshotGate
	id   record.UUID
}

func newGateWorld(t *testing.T, before ...func(*simWorld)) *gateWorld {
	t.Helper()
	w, b := newRoleWorld(t, 1)
	g := &gateWorld{roleBus: b, a: w.nodes[roleA].r}
	g.a.attachSnapshotGate(nil, nil)
	for _, edit := range before {
		edit(w)
	}
	w.install()
	b.connectAll()
	in, ok := g.a.SnapshotInstalled()
	if !ok {
		t.Fatal("no install")
	}
	g.in, g.gate, g.id = in, g.a.SnapshotGate(in.Generation), in.Authority.Closure
	return g
}

// submit delivers C's create of name to A and returns A's event code.
func (g *gateWorld) submit(name string) fsapi.Errno {
	g.w.t.Helper()
	q, p := g.claim(roleC, name)
	e, err := g.a.Request(g.w.t.Context(), record.NormalControl{Header: g.header(roleC, roleA), Payload: q}, p)
	if err != nil {
		g.w.t.Fatal(err)
	}
	return e.Code
}

func (g *gateWorld) settle() {
	g.w.t.Helper()
	if err := g.drain(); err != nil {
		g.w.t.Fatal(err)
	}
}

func (g *gateWorld) wantRefused(name string, refused bool) {
	g.w.t.Helper()
	n := len(g.replies)
	code := g.submit(name)
	if refused && (code != fsapi.Busy || len(g.replies) != n+1 || g.replies[n].State != replyBusy || g.replies[n].Code != 0) || !refused && (code != fsapi.OK || len(g.replies) != n) {
		g.w.t.Fatalf("%s: refused %v wanted, code %v, replies %v", name, refused, code, g.replies[n:])
	}
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

// Admission is closed from the install until AdmitSnapshots of that install,
// again after a re-install of the identical authority, and an earlier
// generation cannot admit.
func TestSnapshotGateHoldsEveryInstall(t *testing.T) {
	g := newGateWorld(t)
	g.wantRefused("early", true)
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("admitted", false)
	g.settle()
	if err := g.a.Install(g.in.Authority); err != nil {
		t.Fatal(err)
	}
	g.connectAll()
	if err := g.a.SnapshotCurrent(g.in.Generation); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("the earlier install is still current: %v", err)
	}
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("stale admit", true)
	in, _ := g.a.SnapshotInstalled()
	if err := g.a.SnapshotCurrent(in.Generation); err != nil || in.Generation == g.in.Generation {
		t.Fatalf("install %d after %d: %v", in.Generation, g.in.Generation, err)
	}
	g.a.AdmitSnapshots(in.Generation)
	g.wantRefused("admitted again", false)
	select {
	case <-g.a.SnapshotChanged():
	default:
		t.Fatal("an install was not signalled")
	}
}

// wantNoCutYet wants a cut at the held gate to wait for A's accepted work until
// its context ends.
func (g *gateWorld) wantNoCutYet(state string) {
	g.w.t.Helper()
	ctx, stop := context.WithTimeout(g.w.t.Context(), 30*time.Millisecond)
	defer stop()
	if _, err := g.a.SnapshotCut(ctx, g.in.Generation, g.id); !errors.Is(err, context.DeadlineExceeded) {
		g.w.t.Fatalf("cut read %s: %v", state, err)
	}
}

// Close refuses new work at once and returns nil only when the accepted
// request is published. The session survives, so the origin can finish it.
func TestSnapshotGateDrainsAcceptedWork(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("accepted", false)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if err := g.gate.Close(ctx, g.id); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("closed over an outstanding grant: %v", err)
	}
	g.wantRefused("while draining", true)
	g.wantNoCutYet("before the drain")
	g.settle()
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.wantRefused("closed", true)
	if err := g.gate.Open(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.wantRefused("reopened", false)
}

// Gate.Open never ends another owner's closing (task 9b5).
func TestSnapshotGateOpenKeepsOtherHolds(t *testing.T) {
	g := newGateWorld(t)
	if err := g.gate.Open(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.wantRefused("install hold", true)
	g.a.AdmitSnapshots(g.in.Generation)
	g.a.snapshot.hold("another owner")
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := g.gate.Open(t.Context(), g.id); err != nil {
			t.Fatal(err)
		}
		g.wantRefused("another owner's hold", true)
	}
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.a.snapshot.end("another owner")
	g.wantRefused("the barrier's hold", true)
	if err := g.gate.Open(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.wantRefused("no hold", false)
}

// Close returns with its context while the stream lock is held elsewhere,
// starts no second step, keeps the hold, and StopSnapshots waits for the
// step that outlived it. An ended context poisons nothing.
func TestSnapshotGateCloseHonorsItsContext(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	cl.serial.mu.Lock()
	for range 3 {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		if err := g.gate.Close(ctx, g.id); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("close over a busy stream: %v", err)
		}
		cancel()
	}
	cl.serial.mu.Unlock()
	g.a.StopSnapshots()
	if err := g.gate.Close(canceled(), g.id); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	g.a.StopSnapshots()
	g.wantRefused("held", true)
	if err := g.gate.Open(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	g.wantRefused("open", false)
	g.settle()
}

// queue submits C's create of name to A's Machine and grants nothing.
func (g *gateWorld) queue(name string) *closure {
	g.w.t.Helper()
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		g.w.t.Fatal(err)
	}
	q, p := g.claim(roleC, name)
	err = cl.serial.Sequence(g.w.t.Context(), func(context.Context) error {
		return cl.machine.Submit(sequencer.Request{Wire: q, Launch: g.w.nodes[roleC].launch, Command: p.Command, Cred: p.Cred, Allocation: p.Allocation})
	})
	if err != nil {
		g.w.t.Fatal(err)
	}
	return cl
}

// leaveStep closes gate over a stream whose lock the caller holds, and ends the context once the
// drain step runs: the step is left behind. A context with a time of its own could end before the
// step began, and then there was none to wait for.
func leaveStep(t *testing.T, gate SnapshotGate, closureID record.UUID) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	closed := make(chan error, 1)
	go func() { closed <- gate.Close(ctx, closureID) }()
	for end := time.Now().Add(gcWait); len(gate.r.snapshot.draining) == 0; time.Sleep(time.Millisecond) {
		if len(closed) > 0 || time.Now().After(end) {
			t.Fatal("no drain step begins")
		}
	}
	cancel()
	if err := <-closed; !errors.Is(err, context.Canceled) {
		t.Errorf("close over a busy stream: %v", err)
	}
}

// abandon leaves a drain step behind, waiting for the stream lock that it returns.
func (g *gateWorld) abandon(cl *closure) (unlock func()) {
	g.w.t.Helper()
	cl.serial.mu.Lock()
	leaveStep(g.w.t, g.gate, g.id)
	return cl.serial.mu.Unlock
}

// Queued work is not drained: a drain step grants it, also after its caller
// left, whose ended context does not poison the Machine.
func TestSnapshotGateGrantsQueuedWork(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	cl := g.queue("queued")
	g.abandon(cl)()
	g.a.StopSnapshots()
	g.settle()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := g.gate.Close(ctx, g.id); err != nil {
		t.Fatal(err)
	}
	if cut, ok := cl.published.Newest(); !ok || cut.Slot.Serial != 1 {
		t.Fatalf("drained without the queued request: %+v", cut)
	}
}

// StopSnapshots returns only after the abandoned drain step ended.
func TestStopSnapshotsWaitsForTheStep(t *testing.T) {
	g := newGateWorld(t)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	unlock := g.abandon(cl)
	stopped := make(chan struct{})
	go func() { g.a.StopSnapshots(); close(stopped) }()
	select {
	case <-stopped:
		t.Error("stopped while a step still runs")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	<-stopped
}

// A poisoned Machine never drains, so Close fails at once.
func TestSnapshotGateReportsAPoisonedMachine(t *testing.T) {
	g := newGateWorld(t)
	set := g.in.Authority.Registry
	b := record.SnapshotBarrier{Closure: g.id, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	if _, err := g.a.SnapshotLink(g.in).Place(canceled(), set, b); err == nil {
		t.Fatal("placed with an ended context")
	}
	g.queue("behind an uncertain write")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := g.gate.Close(ctx, g.id); !errors.Is(err, sequencer.ErrPoisoned) {
		t.Fatalf("close: %v", err)
	}
}

// N1 of the fourth bb5 review: a frame refused for want of room was surely not
// written, so Place returns none and the book has no doubt about it.
func TestSnapshotPlaceWithoutRoom(t *testing.T) {
	g := newGateWorld(t)
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	alloc, err := sequencer.NewStreamAllocator(cl.serial.Stream(), 1, &roomySource{})
	if err != nil {
		t.Fatal(err)
	}
	if cl.serial, err = NewSerialStream(alloc); err != nil {
		t.Fatal(err)
	}
	set := g.in.Authority.Registry
	b := record.SnapshotBarrier{Closure: g.id, Set: set, Phase: record.SnapshotRequested, Request: record.Hash{1}, GateMS: 1, CutMS: 1, HoldMS: 1}
	if frame, err := g.a.SnapshotLink(g.in).Place(t.Context(), set, b); !errors.Is(err, segment.ErrNoRoom) || frame != nil {
		t.Fatalf("frame of %d bytes, %v", len(frame), err)
	}
}

// The repeat of an accepted request is not answered BUSY by a closed gate.
func TestSnapshotGateKnowsAcceptedWork(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("accepted", false)
	g.a.snapshot.hold(holdBarrier)
	q, p := g.claim(roleC, "accepted")
	e, _ := g.a.Request(t.Context(), record.NormalControl{Header: g.header(roleC, roleA), Payload: q}, p)
	if len(g.replies) != 0 || e.Code == fsapi.Busy {
		t.Fatalf("the repeat: %+v, replies %v", e, g.replies)
	}
	g.settle()
}

// The holds exist before the first install, and an earlier install of the
// identical authority closes and reads nothing.
func TestSnapshotGateBindsOneInstall(t *testing.T) {
	w, _ := newRoleWorld(t, 1)
	r := w.nodes[roleA].r
	r.attachSnapshotGate(nil, nil)
	if h := r.SnapshotHolds(); !slices.Equal(h, []string{holdInstall}) {
		t.Fatalf("before an install: %v", h)
	}
	g := newGateWorld(t)
	if err := g.a.Install(g.in.Authority); err != nil {
		t.Fatal(err)
	}
	if err := g.gate.Close(t.Context(), g.id); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("the earlier install: %v", err)
	}
}

// N1 of the 9b5 review: what ends a running barrier, and what refuses a new
// one. A promise is seen as the loss of this node's roles; a transition over
// this closure counts from its attach until SERVING.
func TestSnapshotCurrentAndConflict(t *testing.T) {
	g := newGateWorld(t)
	n := &Node{repl: g.a, readiness: &ReadinessGate{}}
	check := func(state string, current, conflict bool) {
		t.Helper()
		if err := n.SnapshotCurrent(g.in); (err == nil) != current {
			t.Fatalf("%s: current %v", state, err)
		}
		if err := n.SnapshotConflict(); (err != nil) != conflict {
			t.Fatalf("%s: conflict %v", state, err)
		}
	}
	attach := func(closure record.UUID, state string) {
		if err := n.AttachTransition(closure, fixedTransition{transition.Status{State: state}}); err != nil {
			t.Fatal(err)
		}
	}
	check("installed", true, false)
	attach(g.id, "SERVING")
	attach(g.in.Authority.Registry, "RECOVERING")
	check("a finished and a foreign transition", true, false)
	attach(g.id, "RECOVERING")
	check("a running transition", false, true)
	n.transitions = nil
	g.a.CloseSession(g.sessions[[2]int{roleA, roleB}])
	check("no session with B", true, true)
	g.a.Authorizer().Uninstall()
	check("roles lost to a promise", false, true)
}

// A gate of an earlier install, another closure or a failed install closes
// nothing it could report as drained.
func TestSnapshotGateRefusesAnotherInstall(t *testing.T) {
	g := newGateWorld(t)
	if err := g.gate.Close(t.Context(), g.in.Authority.Registry); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("another closure: %v", err)
	}
	bad := g.in.Authority
	second := bad.Volumes[0]
	second.Volume = record.UUID{0xff, 0xff}
	bad.Volumes = append([]record.NormalVolume{bad.Volumes[0]}, second)
	if err := g.a.Install(bad); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("an authority with two volumes: %v", err)
	}
	if _, ok := g.a.SnapshotInstalled(); ok || g.a.SnapshotCurrent(g.in.Generation) == nil {
		t.Fatal("a failed install left the earlier one current")
	}
	if err := g.gate.Close(t.Context(), g.id); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("after a failed install: %v", err)
	}
}

// The cut at the closed gate is A's newest published one, and A's own stream
// is read back from its journal up to its end. With C's durable stream the
// view captures; a missing or shorter copy is refused.
func TestSnapshotCutCaptures(t *testing.T) {
	g := newGateWorld(t)
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err == nil {
		t.Fatal("cut read through an open gate")
	}
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err == nil || !strings.Contains(err.Error(), "nothing is published") {
		t.Fatalf("empty closure: %v", err)
	}
	_ = g.gate.Open(t.Context(), g.id)
	g.a.AdmitSnapshots(g.in.Generation)
	for _, name := range []string{"one", "two"} {
		g.wantRefused(name, false)
		g.settle()
	}
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err == nil || !strings.Contains(err.Error(), "outside a closed gate") {
		t.Fatalf("cut read without the hold: %v", err)
	}
	g.wantRefused("three", false)
	g.a.snapshot.hold(holdBarrier)
	g.wantNoCutYet("before the drain")
	g.settle()
	if err := g.gate.Close(t.Context(), g.id); err != nil {
		t.Fatal(err)
	}
	cut, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id)
	if err != nil {
		t.Fatal(err)
	}
	if cut.Cut.Slot.Serial != 3 || cut.Own.Anchor != 1 || len(cut.Covered) != 1 {
		t.Fatalf("cut %+v, anchor %d, covered %+v", cut.Cut.Slot, cut.Own.Anchor, cut.Covered)
	}
	cl, err := g.a.roles.closureFor(g.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	if n := uint64(len(cut.Own.Frames)); n == 0 || n != cl.serial.Next()-1 {
		t.Fatalf("%d frames of A's stream, which goes on at %d", n, cl.serial.Next())
	}
	other := g.originStream(roleC)
	short := other
	short.Frames = short.Frames[:len(short.Frames)-1]
	for name, streams := range map[string][]ckpt.Stream{"missing": nil, "short": {short}, "own twice": {other, cut.Own}} {
		if _, err := cut.View(streams); err == nil {
			t.Fatalf("%s: view accepted", name)
		}
	}
	e := &fakeEvidence{streams: []ckpt.Stream{other}}
	c, err := g.a.SnapshotCapturer(g.in.Generation, e).Capture(t.Context(), g.id)
	if err != nil || len(c.Cuts) != 1 || c.Cuts[0].Selected != cut.Cut || len(c.Floors) != 2 || c.Checkpoint != e.digest || e.digest == (record.Hash{}) {
		t.Fatalf("capture: %+v, published %x, %v", c, e.digest, err)
	}
	if m, err := record.DecodeClosureCheckpoint(e.manifest); err != nil || m.Cut != cut.Cut {
		t.Fatalf("published manifest: %+v %v", m.Cut, err)
	}
	e.fail = errors.New("not durable")
	if _, err := g.a.SnapshotCapturer(g.in.Generation, e).Capture(t.Context(), g.id); !errors.Is(err, e.fail) {
		t.Fatalf("capture without a published manifest: %v", err)
	}
}

// A hold alone is no drained gate: with accepted work left there is no cut,
// although an earlier one is published.
func TestSnapshotCutNeedsADrainedGate(t *testing.T) {
	g := newGateWorld(t)
	g.a.AdmitSnapshots(g.in.Generation)
	g.wantRefused("published", false)
	g.settle()
	g.wantRefused("accepted", false)
	g.a.snapshot.hold(holdBarrier)
	g.wantNoCutYet("with accepted work left")
	g.settle()
	if _, err := g.a.SnapshotCut(t.Context(), g.in.Generation, g.id); err != nil {
		t.Fatal(err)
	}
}

// fakeEvidence is the checkpoint producer the daemon does not have yet.
type fakeEvidence struct {
	streams  []ckpt.Stream
	fail     error
	digest   record.Hash
	manifest []byte
}

func (e *fakeEvidence) Streams(context.Context, SnapshotCut) ([]ckpt.Stream, error) {
	return e.streams, nil
}

func (e *fakeEvidence) Meta(context.Context, ckpt.View) (ckpt.Meta, error) {
	h := record.Hash{1}
	return ckpt.Meta{Checkpoint: record.UUID{0x0c}, Baseline: record.ArtifactRef{Name: "baseline", Length: 1, SHA256: h, ChunkSize: record.ClosureChunkSize, ChunkRoot: h}, Catalog: h, Payload: h, Ledgers: h}, nil
}

func (e *fakeEvidence) Publish(_ context.Context, digest record.Hash, manifest []byte) error {
	if e.fail == nil {
		e.digest, e.manifest = digest, manifest
	}
	return e.fail
}

// originStream reads role's durable origin stream from its journal.
func (g *gateWorld) originStream(role int) ckpt.Stream {
	g.w.t.Helper()
	r := g.w.nodes[role].r
	source := r.roles.origin.source.source
	stream := originStream(g.in.Authority, g.w.nodes[role].launch.Node, r.roles.cfg.Journal)
	_, next, err := r.roles.cfg.Journals.Open(g.w.t.Context(), stream)
	if err != nil {
		g.w.t.Fatal(err)
	}
	anchor, frames, err := readOwn(g.w.t.Context(), source, next)
	if err != nil {
		g.w.t.Fatal(err)
	}
	return ckpt.Stream{Stream: stream, Anchor: anchor, Frames: frames}
}

// Without the option Start builds no gate, and the option needs roles.
func TestSnapshotGateIsOffByDefault(t *testing.T) {
	w, b := newRoleWorld(t, 1)
	w.install()
	b.connectAll()
	r := w.nodes[roleA].r
	if _, ok := r.SnapshotInstalled(); ok || r.snapshot != nil || r.SnapshotChanged() != nil {
		t.Fatal("a gate exists without its option")
	}
	if err := r.SnapshotGate(1).Close(t.Context(), w.authority.Closure); err == nil {
		t.Fatal("closed without a gate")
	}
	r.AdmitSnapshots(1)
	r.StopSnapshots()
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{SnapshotGate: true}
	if _, err := Start(t.Context(), cfg); err == nil {
		t.Fatal("gate without the wiring accepted")
	}
	cfg, _ = setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, SnapshotGate: true, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600)}
	if _, err := Start(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "role state") {
		t.Fatalf("gate without roles: %v", err)
	}
}

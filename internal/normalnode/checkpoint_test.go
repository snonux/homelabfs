package normalnode

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/origin"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// readHook runs a function before each file of a journal is opened to be read.
type readHook struct {
	segment.Backend
	read *atomic.Pointer[func(name string)]
}

func (h readHook) Open(ctx context.Context, name string, flag int, mode fs.FileMode) (vfs.File, error) {
	if f := h.read.Load(); f != nil && flag == os.O_RDONLY {
		(*f)(name)
	}
	return h.Backend.Open(ctx, name, flag, mode)
}

// unlocked lets a test look into a store that a producer has open.
type unlocked struct{ *vfs.Simulator }

func (unlocked) LockDir(context.Context, string) (io.Closer, error) { return io.NopCloser(nil), nil }

// rollingJournals are SegmentJournals whose instances seal every three frames.
// With bounded, a stream has that many instances and keeps retention's reserve.
type rollingJournals struct {
	SegmentJournals
	bounded int
}

func (j rollingJournals) Open(ctx context.Context, stream record.OriginStream) (origin.Source, uint64, error) {
	if _, _, err := j.SegmentJournals.Open(ctx, stream); err != nil && !errors.Is(err, segment.ErrLimit) {
		return nil, 0, err // it made the directories
	}
	instances := 64
	if j.bounded > 0 {
		instances = j.bounded
	}
	src, err := segment.OpenRollingOriginSource(ctx, j.Backend, stream, segment.OriginLimits{Instance: segment.Limits{Segments: 3}, Instances: instances})
	if err != nil {
		return nil, 0, err
	}
	if j.bounded > 0 {
		if err := src.ReserveRelease(ctx, []record.UUID{}); err != nil {
			return nil, 0, err
		}
	}
	return src, nextSeq(src), nil
}

// checkpointWorld is the gate world with rolling journals and a producer on
// A whose store lies on its own disk, so a crash of it leaves the world alone.
type checkpointWorld struct {
	*gateWorld
	disk *gcDisk
	p    *checkpointer
	read *atomic.Pointer[func(name string)] // of every node's journal
	edit func([]CheckpointStream) []CheckpointStream
	own  *gcDisk // A's journal
	// leases, when set, gives every producer a new lease holder, leaser.
	leases *CheckpointLeaserOptions
	leaser *CheckpointLeaser
	// space is what the disk of the archive answers; nil is a large empty one.
	space func() (vfs.Space, error)
}

func newCheckpointWorld(t *testing.T) *checkpointWorld {
	t.Helper()
	return newBoundedCheckpointWorld(t, 0)
}

// newBoundedCheckpointWorld bounds A's stream to instances (rollingJournals).
func newBoundedCheckpointWorld(t *testing.T, instances int) *checkpointWorld {
	t.Helper()
	read, own := &atomic.Pointer[func(string)]{}, &gcDisk{}
	w, b := newRoleWorldWith(t, 1, func(role int, c *RoleConfig) {
		j := rollingJournals{SegmentJournals: c.Journals.(SegmentJournals)}
		if role == roleA {
			j.bounded = instances
			own.faultDisk = &faultDisk{Simulator: j.Backend.(*vfs.Simulator)}
			j.Backend = own
		}
		j.Backend = readHook{j.Backend, read}
		c.Journals = j
	})
	g := &gateWorld{roleBus: b, a: w.nodes[roleA].r}
	g.a.attachSnapshotGate(nil, nil)
	w.install()
	b.connectAll()
	in, ok := g.a.SnapshotInstalled()
	if !ok {
		t.Fatal("no install")
	}
	g.in, g.gate, g.id = in, g.a.SnapshotGate(in.Generation), in.Authority.Closure
	g.a.AdmitSnapshots(in.Generation)
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	c := &checkpointWorld{gateWorld: g, read: read, own: own, disk: &gcDisk{faultDisk: &faultDisk{Simulator: sim}}, edit: func(s []CheckpointStream) []CheckpointStream { return s }}
	c.disk.inTrim.Store(true) // its steps are always counted here
	c.producer()
	return c
}

// producer starts over with a new producer, as a restart does.
func (c *checkpointWorld) producer() {
	c.w.t.Helper()
	if c.p != nil && c.p.store != nil {
		if err := c.p.store.Close(); err != nil {
			c.w.t.Fatal(err)
		}
	}
	c.leaser = nil
	if c.leases != nil {
		var err error
		if c.leaser, err = NewCheckpointLeaser(*c.leases); err != nil {
			c.w.t.Fatal(err)
		}
	}
	p, err := newCheckpointer(c.a, CheckpointOptions{Backend: c.disk, Drain: gcWait, Leaser: c.leaser,
		Space: func(context.Context) (vfs.Space, error) {
			if c.space != nil {
				return c.space()
			}
			return vfs.Space{Total: 1 << 40, Free: 1 << 40}, nil
		},
		Promise: func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return nil, nil },
		Streams: func(context.Context, record.NormalAuthority) ([]CheckpointStream, error) {
			var out []CheckpointStream
			for _, role := range []int{roleB, roleC} {
				r := c.w.nodes[role].r
				out = append(out, CheckpointStream{Stream: originStream(c.in.Authority, c.w.nodes[role].launch.Node, r.roles.cfg.Journal),
					Source: r.roles.origin.source.source.(CheckpointSource)})
			}
			return c.edit(out), nil
		}})
	if err != nil {
		c.w.t.Fatal(err)
	}
	c.p = p
}

func (c *checkpointWorld) create(names ...string) {
	c.w.t.Helper()
	for _, name := range names {
		c.wantRefused(name, false)
		c.settle()
	}
}

func (c *checkpointWorld) pass() {
	c.w.t.Helper()
	if err := c.p.pass(c.w.t.Context()); err != nil {
		c.w.t.Fatal(err)
	}
}

// current opens the disk's store anew and verifies everything the published
// checkpoint names: the manifest against its inputs, the baseline, and every
// stream's archive. It returns no checkpoint when there is none.
func (c *checkpointWorld) current(why string) (m record.ClosureCheckpoint, ok bool) {
	t := c.w.t
	t.Helper()
	s, err := closurestore.Open(t.Context(), unlocked{c.disk.Simulator}, c.in.Authority.Cluster, c.id)
	if err != nil {
		t.Fatalf("%s: %v", why, err)
	}
	cur, ok, err := s.Current()
	if err != nil {
		t.Fatalf("%s: %v", why, err)
	}
	if !ok {
		return m, false
	}
	in := ckpt.Inputs{Authority: c.in.Authority}
	if cur.Manifest.Predecessor != nil {
		pred, err := s.Checkpoint(t.Context(), *cur.Manifest.Predecessor)
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		in.Predecessor = &pred.Manifest
	}
	if m, err = ckpt.VerifyObject(cur.Object, cur.Digest, in); err != nil {
		t.Fatalf("%s: %v", why, err)
	}
	raw, err := s.Get(t.Context(), m.Baseline)
	if err != nil {
		t.Fatalf("%s: %v", why, err)
	}
	if b, err := baseline.Decode(m, raw); err != nil || b.Cut != m.Cut {
		t.Fatalf("%s: baseline: %v", why, err)
	}
	for i, a := range m.Archive {
		if i+1 < len(m.Archive) && m.Archive[i+1].Stream == a.Stream {
			continue
		}
		if err := s.VerifyArchive(t.Context(), a.Stream, 1, a.Last); err != nil {
			t.Fatalf("%s: %v", why, err)
		}
	}
	return m, true
}

// The loop publishes A's closure at its newest cut and then nothing until
// something new is sealed; the next checkpoint succeeds the first and shares
// its archives. Admission is open again after each.
func TestCheckpointPublishesClosure(t *testing.T) {
	c := newCheckpointWorld(t)
	c.pass()
	if _, ok := c.current("nothing published"); ok {
		t.Fatal("a checkpoint of an empty closure")
	}
	c.create("one", "two")
	open := func(op string) error { // admission waits for no write of a checkpoint
		if c.a.snapshot.held(holdCheckpoint) {
			t.Errorf("%s with the gate closed", op)
		}
		return nil
	}
	c.disk.step.Store(&open)
	reads := 0
	openRead := func(name string) { reads++; _ = open("read " + name) } // nor for a disk that is slow or hangs
	c.read.Store(&openRead)
	c.pass()
	c.read.Store(nil)
	if reads == 0 {
		t.Fatal("no journal was read")
	}
	first, ok := c.current("first")
	if !ok || first.Cut.Slot.Serial != 2 || len(first.Slots) != 2 || len(first.Sources) != 3 || first.Predecessor != nil || len(first.Archive) == 0 {
		t.Fatalf("first: %+v", first)
	}
	if o := c.p.obs; o.Published != 1 || o.Current == (record.Hash{}) {
		t.Fatalf("observation %+v", o)
	}
	c.pass()
	if again, _ := c.current("idle"); again.Checkpoint != first.Checkpoint {
		t.Fatal("published again without anything new")
	}
	c.create("three", "four")
	c.producer() // a restarted producer goes on from the disk
	c.pass()
	second, _ := c.current("second")
	if second.Predecessor == nil || second.Cut.Slot.Serial != 4 || len(second.Slots) != 2 || len(second.Archive) <= len(first.Archive) {
		t.Fatalf("second: %+v", second)
	}
	for _, a := range first.Archive {
		if !slices.Contains(second.Archive, a) {
			t.Fatalf("archive %+v was not carried on", a)
		}
	}
	c.create("open")
}

// One failed step at every step of a succeeding publication, live and with a
// crash of the store's disk: the old or the new checkpoint is current and
// whole, admission is open, and a later pass publishes.
func TestCheckpointFailureAtEveryStep(t *testing.T) {
	for _, crash := range []bool{false, true} {
		steps := 0
		for failAt(t, steps, crash) {
			steps++
		}
		if steps < 12 {
			t.Fatalf("crash %v: only %d steps", crash, steps)
		}
	}
}

// failAt fails step k of the second publication; false if it has no step k.
func failAt(t *testing.T, k int, crash bool) bool {
	t.Helper()
	why := fmt.Sprintf("step %d, crash %v", k, crash)
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.pass()
	old, _ := c.current(why)
	c.create("three", "four")
	seen := 0
	step := func(string) error {
		if seen++; seen == k+1 {
			return errInjected
		}
		return nil
	}
	c.disk.step.Store(&step)
	err := c.p.pass(t.Context())
	c.disk.step.Store(nil)
	if seen <= k {
		if err != nil {
			t.Fatalf("%s: %v", why, err)
		}
		return false
	}
	if err != nil && !errors.Is(err, errInjected) {
		t.Fatalf("%s: %v", why, err)
	}
	c.create("after")
	if crash {
		c.disk.Crash()
		c.producer()
	}
	now, _ := c.current(why)
	if now.Checkpoint != old.Checkpoint && (now.Predecessor == nil || *now.Predecessor != digestOf(t, old)) {
		t.Fatalf("%s: neither the old nor the new checkpoint", why)
	}
	c.create("more", "again")
	c.pass()
	if next, _ := c.current(why + ", again"); next.Cut.Slot.Serial != 7 {
		t.Fatalf("%s: the next pass published %+v", why, next.Cut.Slot)
	}
	return true
}

func digestOf(t *testing.T, m record.ClosureCheckpoint) record.Hash {
	t.Helper()
	d, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// An Install at any step of a publication stops it before it returns, or
// waits for a pointer that is moving; the store stays sound either way.
func TestCheckpointYieldsToInstallAtEveryStep(t *testing.T) {
	stopped := 0
	for k := 0; ; k++ {
		c := newCheckpointWorld(t)
		c.create("one", "two")
		installed := make(chan error, 1)
		seen := 0
		step := func(string) error {
			if seen++; seen == k+1 {
				go func() { installed <- c.a.Install(c.in.Authority) }()
				waitChange(t, c.a)
				select {
				case err := <-installed:
					t.Errorf("step %d: installed under a capture: %v", k, err)
				default:
				}
			}
			return nil
		}
		c.disk.step.Store(&step)
		err := c.p.pass(t.Context())
		c.disk.step.Store(nil)
		if seen <= k {
			if stopped < 8 {
				t.Fatalf("only %d steps were stopped", stopped)
			}
			return
		}
		if err := <-installed; err != nil {
			t.Fatal(err)
		}
		switch _, ok := c.current(fmt.Sprint("step ", k)); {
		case err == nil && !ok, err != nil && !errors.Is(err, errAuthorityChange), errors.Is(err, closurestore.ErrUncertain):
			t.Fatalf("step %d: %v, published %v", k, err, ok)
		case err != nil:
			stopped++
		}
		if !c.a.snapshot.held(holdInstall) || c.a.snapshot.held(holdCheckpoint) {
			t.Fatalf("step %d: holds after the install: %v", k, c.a.snapshot.holds)
		}
	}
}

// waitChange returns once a change of the authority waits for the holder.
func waitChange(t *testing.T, r *Replication) {
	t.Helper()
	for deadline := time.Now().Add(gcWait); ; time.Sleep(time.Millisecond) {
		r.lease.mu.Lock()
		n := r.lease.changes
		r.lease.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no change arrived")
		}
	}
}

// An authority that is no longer permitted right before the pointer moves
// publishes nothing.
func TestCheckpointChecksTheInstallLast(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	step := func(op string) error {
		if op == "write" { // the last one before the pointer included
			c.a.auth.Uninstall()
		}
		return nil
	}
	c.disk.step.Store(&step)
	if err := c.p.pass(t.Context()); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("published for a closed authority: %v", err)
	}
	c.disk.step.Store(nil)
	if _, ok := c.current("closed"); ok {
		t.Fatal("the pointer moved")
	}
}

// Accepted work that does not drain ends the pass after Drain, publishes
// nothing and leaves admission as it was; so does a barrier's own hold.
func TestCheckpointDrainIsBounded(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.wantRefused("outstanding", false)
	c.p.o.Drain = 50 * time.Millisecond
	start := time.Now()
	if err := c.p.pass(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("captured over an outstanding grant: %v", err)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("the pass drained for %v", d)
	}
	c.p.o.Drain = gcWait // a stalled machine fails no sound pass
	if _, ok := c.current("not drained"); ok {
		t.Fatal("published")
	}
	c.settle()
	c.create("open again")
	if err := c.gate.Close(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	c.pass()
	c.wantRefused("the barrier's hold", true)
	_ = c.gate.Open(t.Context(), c.id)
	c.create("open at last")
}

// An inventory that is not complete, or a copy that is not, refuses.
func TestCheckpointNeedsTheWholeInventory(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	all := c.edit
	short := newOriginCopy(t, c, 1)
	for name, x := range map[string]struct {
		edit func([]CheckpointStream) []CheckpointStream
		want string
	}{
		"missing node": {func(s []CheckpointStream) []CheckpointStream { return s[1:] }, "no stream of admitted node"},
		"no copy":      {func(s []CheckpointStream) []CheckpointStream { s[0].Source = nil; return s }, "no copy"},
		"twice":        {func(s []CheckpointStream) []CheckpointStream { return append(s, s[1]) }, "twice"},
		"short copy":   {func(s []CheckpointStream) []CheckpointStream { s[1].Source = short; return s }, "durable copy"},
	} {
		c.edit = x.edit
		if err := c.p.pass(t.Context()); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	c.edit = all
	c.pass()
	// A stream the current checkpoint covers must be listed for good.
	c.create("three", "four")
	c.edit = func(s []CheckpointStream) []CheckpointStream { s[1].Stream.Journal = record.UUID{1}; return s }
	if err := c.p.pass(t.Context()); err == nil || !strings.Contains(err.Error(), "current checkpoint covers") {
		t.Fatalf("a covered stream vanished: %v", err)
	}
}

// newOriginCopy is a copy of C's stream that holds its first n frames only.
func newOriginCopy(t *testing.T, c *checkpointWorld, n int) CheckpointSource {
	t.Helper()
	full := c.originStream(roleC)
	sim, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	src, _, err := rollingJournals{SegmentJournals: SegmentJournals{Backend: sim}}.Open(t.Context(), full.Stream)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range full.Frames[:n] {
		if _, err := src.Append(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
	}
	return src.(CheckpointSource)
}

// A's view is not known to continue a checkpoint of another authority.
func TestCheckpointRefusesAnotherLineage(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.pass()
	m, _ := c.current("ours")
	other, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	s, err := closurestore.Open(t.Context(), other, c.in.Authority.Cluster, c.id)
	if err != nil {
		t.Fatal(err)
	}
	m.Authority, m.Archive, m.Slots = record.Hash{9}, nil, nil
	m.Cut.Slot.Authority = m.Authority
	if m.Baseline, err = s.Put(t.Context(), []byte("theirs")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Publish(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c.disk.Simulator = other
	c.producer()
	if err := c.p.pass(t.Context()); !errors.Is(err, errCheckpointLineage) {
		t.Fatalf("succeeded another lineage: %v", err)
	}
	// By takeovers the authority came of others, and then of that one. Its first checkpoint follows theirs by name, from its own first slot.
	hash := ptHash(t, c.in.Authority)
	c.a.roles.inherited.Store(&succession{hash: hash, before: []record.Hash{{7}, {8}}})
	if err := c.p.pass(t.Context()); !errors.Is(err, errCheckpointLineage) {
		t.Fatalf("succeeded one that it did not come of: %v", err)
	}
	c.a.roles.inherited.Store(&succession{hash: hash, before: []record.Hash{{7}, {9}}})
	theirs, err := record.ClosureCheckpointDigest(m)
	if err != nil {
		t.Fatal(err)
	}
	c.pass()
	n, _ := c.current("ours again")
	if n.Authority != hash || n.Predecessor == nil || *n.Predecessor != theirs || len(n.Slots) == 0 || n.Slots[0].Serial != 1 {
		t.Fatalf("the first one of this authority: %+v", n)
	}
	c.create("three", "four")
	c.pass()
	if next, _ := c.current("and the next"); next.Authority != hash || next.Predecessor == nil || *next.Predecessor == theirs || next.Slots[0].Serial != n.Cut.Slot.Serial+1 {
		t.Fatalf("the second one: %+v", next)
	}
}

// The barrier's capturer publishes at the barrier's closed gate, always a new
// checkpoint, waits for a retention pass, and refuses another install.
func TestCheckpointCapturerServesTheBarrier(t *testing.T) {
	c := newCheckpointWorld(t)
	n := &Node{repl: c.a, checkpoints: c.p}
	c.create("one", "two")
	c.pass()
	first, _ := c.current("loop")
	capturer := n.CheckpointCapturer(c.in.Generation)
	if _, err := capturer.Capture(t.Context(), c.id); err == nil {
		t.Fatal("captured through an open gate")
	}
	if err := c.gate.Close(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	_, release, err := c.a.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := capturer.Capture(ctx, c.id); !errors.Is(err, errAuthorityLeased) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("captured beside a retention pass: %v", err)
	}
	time.AfterFunc(20*time.Millisecond, release)
	got, err := capturer.Capture(t.Context(), c.id)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := c.current("barrier")
	if got.Checkpoint != digestOf(t, m) || *m.Predecessor != digestOf(t, first) || m.Cut != first.Cut || len(m.Slots) != 0 || got.Cuts[0].Selected != m.Cut {
		t.Fatalf("captured %+v", got)
	}
	c.wantRefused("still closed", true)
	if _, err := n.CheckpointCapturer(c.in.Generation+1).Capture(t.Context(), c.id); !errors.Is(err, ErrSnapshotAuthority) {
		t.Fatalf("another install: %v", err)
	}
	if o, on := n.CheckpointObservation(); !on || o.Published != 2 || o.Current != got.Checkpoint {
		t.Fatalf("%+v", o)
	}
}

// The loop runs on its own and Close ends it.
func TestCheckpointLoop(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	n := &Node{repl: c.a}
	o := c.p.o
	o.Interval = time.Millisecond
	if err := n.startCheckpoints(ReplicationConfig{Checkpoints: &o}); err == nil || !strings.Contains(err.Error(), "promise") || n.checkpoints != nil {
		t.Fatalf("started without the promise floor: %v", err)
	}
	if err := n.startCheckpoints(ReplicationConfig{Checkpoints: &o, Promises: &PromiseOptions{}}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(gcWait); ; time.Sleep(time.Millisecond) {
		if o, _ := n.CheckpointObservation(); o.Published == 1 && o.Err == nil && o.Passes > 1 {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("%+v", o)
		}
	}
	if err := errors.Join(n.checkpoints.Close(), n.checkpoints.Close()); err != nil {
		t.Fatal(err)
	}
	c.current("closed")
}

// Without the option nothing is built; it refuses a node that cannot run it.
func TestCheckpointsAreOffByDefault(t *testing.T) {
	n := &Node{}
	if err := n.startCheckpoints(ReplicationConfig{}); err != nil || n.checkpoints != nil || len(n.services) != 0 {
		t.Fatal("built without the option")
	}
	if _, on := n.CheckpointObservation(); on || n.CheckpointCapturer(1) != nil {
		t.Fatal("a producer that is off answers")
	}
	cfg, _ := setup(t)
	cfg.Replication = ReplicationConfig{Checkpoints: &CheckpointOptions{}}
	if _, err := Start(t.Context(), cfg); err == nil {
		t.Fatal("accepted without the wiring")
	}
	cfg, _ = setup(t)
	cfg.Replication = ReplicationConfig{Enabled: true, Checkpoints: &CheckpointOptions{}, AuthorityFile: writeAuthority(t, cfg, id(1), 0o600)}
	if _, err := Start(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "snapshot gate") {
		t.Fatalf("accepted without the gate: %v", err)
	}
	c := newCheckpointWorld(t)
	for name, edit := range map[string]func(*CheckpointOptions){"backend": func(o *CheckpointOptions) { o.Backend = nil }, "streams": func(o *CheckpointOptions) { o.Streams = nil },
		"promise": func(o *CheckpointOptions) { o.Promise = nil }, "space": func(o *CheckpointOptions) { o.Space = nil }, "interval": func(o *CheckpointOptions) { o.Interval = -1 }, "drain": func(o *CheckpointOptions) { o.Drain = -1 }} {
		o := c.p.o
		edit(&o)
		if _, err := newCheckpointer(c.a, o); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// trim releases and unlinks C's first sealed instance with the real trim,
// after the store proved its archive as a retention lease must; it reports the
// stream and the released prefix. The world creates nothing at C afterwards:
// the release frame went behind its origin's back.
func (c *checkpointWorld) trim(archived bool) (record.OriginStream, uint64) {
	c.w.t.Helper()
	return c.trimOf(roleC, archived)
}

// trimOf is trim for the stream of A or C.
func (c *checkpointWorld) trimOf(role int, archived bool) (record.OriginStream, uint64) {
	t := c.w.t
	t.Helper()
	ctx := t.Context()
	n := c.w.nodes[role]
	backend := n.r.roles.cfg.Journals.(rollingJournals).Backend
	src := c.ownSource()
	if role != roleA {
		src = n.r.roles.origin.source.source.(*segment.OriginSource)
	}
	stream := originStream(c.in.Authority, n.launch.Node, n.r.roles.cfg.Journal)
	through, end := src.Instances()[0].Last, nextSeq(src)-1
	s, err := closurestore.Open(ctx, unlocked{c.disk.Simulator}, c.in.Authority.Cluster, c.id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyArchive(ctx, stream, 1, through); archived != (err == nil) {
		t.Fatalf("archived %v: %v", archived, err)
	}
	cur, _, err := s.Current()
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.Mkdir(ctx, "reclaim-test", 0o700); err != nil {
		t.Fatal(err)
	}
	floors := make([]record.CategoryFloor, record.RetentionCategories)
	for i := range floors {
		floors[i] = record.CategoryFloor{Category: uint16(i + 1), State: record.FloorNone}
	}
	res, err := retention.Trim(ctx, retention.TrimConfig{Self: n.launch, Own: src, OwnStream: stream, Target: src, TargetStream: stream, Backend: backend,
		Intents: backend.(vfs.FS), IntentDir: "reclaim-test", Through: through,
		Leases: passLease{retention.Grant{Lease: record.UUID{0x51, 6: 0x40, 8: 0x80}, Authority: c.a.hash, Checkpoint: cur.Digest,
			Streams: []retention.StreamGrant{{Stream: stream, Checkpoint: end, Floors: floors}}}},
		Discharge: retention.DischargeFunc(func(context.Context, record.NormalRef) ([]record.Launch, error) { return nil, nil })})
	if err != nil || res.Through != through || len(res.Reclaimed) == 0 {
		t.Fatalf("trim: %+v, %v", res, err)
	}
	if err := src.Reopen(ctx); err != nil {
		t.Fatal(err)
	}
	return stream, through
}

// barrier captures at the barrier's gate, which needs nothing new.
func (c *checkpointWorld) barrier() error {
	c.w.t.Helper()
	if err := c.gate.Close(c.w.t.Context(), c.id); err != nil {
		c.w.t.Fatal(err)
	}
	defer func() { _ = c.gate.Open(c.w.t.Context(), c.id) }()
	_, err := (checkpointCapturer{c.p, c.in.Generation}).Capture(c.w.t.Context(), c.id)
	return err
}

// Frames a trim released stay reachable through the chain: the next
// checkpoint keeps the chain's anchor, and the archive verifies from it.
func TestCheckpointAfterATrim(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two", "three", "four")
	c.pass()
	stream, through := c.trim(true)
	for range 2 {
		if err := c.barrier(); err != nil {
			t.Fatal(err)
		}
		m, _ := c.current("after the trim")
		i := slices.IndexFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == stream })
		if m.Sources[i].Anchor != 1 || slices.ContainsFunc(m.Archive, func(a record.ArchiveRef) bool { return a.Stream == stream && a.First <= through }) {
			t.Fatalf("source %+v, archive %+v", m.Sources[i], m.Archive)
		}
		s, err := closurestore.Open(t.Context(), unlocked{c.disk.Simulator}, c.in.Authority.Cluster, c.id)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.VerifyArchive(t.Context(), stream, 1, through); err != nil {
			t.Fatal(err)
		}
	}
}

// Released frames that no checkpoint archived stop the producer.
func TestCheckpointRefusesAnUnarchivedGap(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one")
	c.pass()
	first, _ := c.current("first")
	c.create("two", "three", "four")
	c.trim(false)
	if err := c.barrier(); err == nil {
		t.Fatal("published over a gap")
	} else {
		t.Log(err)
	}
	if now, _ := c.current("gap"); now.Checkpoint != first.Checkpoint {
		t.Fatal("published over a gap")
	}
}

// A node that is not A checkpoints nothing and reports no failure.
func TestCheckpointOnlyAtA(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	r := c.w.nodes[roleB].r
	r.attachSnapshotGate(nil, nil)
	p, err := newCheckpointer(r, c.p.o)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.current("at B"); ok {
		t.Fatal("B published")
	}
}

// Close waits for a gate step that outlived its pass.
func TestCheckpointCloseWaitsForTheGate(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	gate := SnapshotGate{r: c.a, generation: c.in.Generation, owner: holdCheckpoint}
	cl.serial.mu.Lock()
	leaveStep(t, gate, c.id)
	close(c.p.done)
	closed := make(chan error, 1)
	go func() { closed <- c.p.Close() }()
	select {
	case err := <-closed:
		t.Errorf("closed over a running step: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	cl.serial.mu.Unlock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}

// New slots alone justify a checkpoint only in number; copies are bounded.
func TestCheckpointBounds(t *testing.T) {
	// The current checkpoint lists the one stream of the inventory, A's own.
	e := &checkpointEvidence{current: &closurestore.Checkpoint{Manifest: record.ClosureCheckpoint{Sources: []record.SourceCut{{}}}}}
	for serial, want := range map[uint64]bool{checkpointSlots - 1: false, checkpointSlots: true} {
		var k record.SelectedRef
		k.Slot.Serial = serial
		if e.useful(k) != want {
			t.Errorf("%d new slots: %v", serial, !want)
		}
	}
	c := newCheckpointWorld(t)
	c.create("one")
	full := c.originStream(roleC)
	size := 0
	for _, raw := range full.Frames {
		size += len(raw)
	}
	copied := CheckpointStream{Stream: full.Stream, Source: newOriginCopy(t, c, len(full.Frames))}
	if got, n, err := readCopy(t.Context(), copied, size); err != nil || n != size || len(got.Frames) != len(full.Frames) {
		t.Fatalf("at the bound: %d of %d, %v", n, size, err)
	}
	if _, _, err := readCopy(t.Context(), copied, size-1); err == nil {
		t.Fatal("read past the bound")
	}
}

// promiseFloor closes every authority once a promise is accepted.
type promiseFloor struct{ accepted atomic.Bool }

func (f *promiseFloor) Closed(record.NormalAuthority) error {
	if f.accepted.Load() {
		return errors.New("closed")
	}
	return nil
}

// A promise that closes the authority, with no install, stops a capture: one
// accepted before it writes nothing, one accepted during it publishes nothing
// unless the pointer is already being renamed.
func TestCheckpointStopsOnAPromise(t *testing.T) {
	for k := -1; ; k++ {
		c := newCheckpointWorld(t)
		c.create("one", "two")
		floor := &promiseFloor{}
		if err := c.a.Authorizer().SetPromiseFloor(floor); err != nil {
			t.Fatal(err)
		}
		floor.accepted.Store(k < 0)
		seen, renames, moving := 0, 0, false
		step := func(op string) error {
			if strings.HasPrefix(op, "rename") && strings.HasSuffix(op, "/CURRENT") {
				renames++
				moving = renames == 2 // the first one creates the empty store
			}
			if seen == k {
				floor.accepted.Store(true)
			}
			seen++
			return nil
		}
		c.disk.step.Store(&step)
		err := c.p.pass(t.Context())
		c.disk.step.Store(nil)
		if k >= 0 && moving {
			if err != nil || k < 8 {
				t.Fatalf("step %d: %v", k, err)
			}
			return
		}
		if !errors.Is(err, ErrSnapshotAuthority) || k < 0 && seen != 0 {
			t.Fatalf("step %d of %d: %v", k, seen, err)
		}
		if _, ok := c.current("promised"); ok {
			t.Fatalf("step %d: published", k)
		}
		if c.a.snapshot.held(holdCheckpoint) {
			t.Fatalf("step %d: still holds the gate", k)
		}
	}
}

// A promise interrupts the lease holder: a capture stops at its next step and
// says why. A change of the floor that closes nothing costs only a retry.
func TestCheckpointIsInterruptedByAPromise(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	seen := 0
	step := func(string) error {
		if seen++; seen == 3 {
			c.a.lease.interrupt(errAuthorityFloor)
		}
		return nil
	}
	c.disk.step.Store(&step)
	if err := c.p.pass(t.Context()); !errors.Is(err, errAuthorityFloor) {
		t.Fatalf("interrupted: %v", err)
	}
	c.disk.step.Store(nil)
	if _, ok := c.current("interrupted"); ok || c.a.snapshot.held(holdCheckpoint) {
		t.Fatalf("published %v, or holds the gate", ok)
	}
	c.pass()
	if _, ok := c.current("retry"); !ok {
		t.Fatal("the retry published nothing")
	}
}

// The state can be read while the disk hangs in the open of the store.
func TestCheckpointObservationWhileTheDiskHangs(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	n := &Node{repl: c.a, checkpoints: c.p}
	entered, hung := make(chan struct{}), make(chan struct{})
	var once sync.Once
	step := func(string) error { once.Do(func() { close(entered); <-hung }); return nil }
	c.disk.step.Store(&step)
	passed := make(chan error, 1)
	go func() { passed <- c.p.pass(t.Context()) }()
	<-entered
	seen := make(chan CheckpointObservation, 1)
	go func() { o, _ := n.CheckpointObservation(); seen <- o }()
	select {
	case <-seen:
	case <-time.After(gcWait): // what is at fault here never ends, so only a loaded machine felt a shorter wait
		t.Error("the observation waits for the disk")
	}
	close(hung)
	if err := <-passed; err != nil {
		t.Fatal(err)
	}
}

// Close cancels a barrier's capture too and waits for it: nothing touches the
// disk or publishes afterwards, and a later capture is refused.
func TestCheckpointCloseEndsABarrierCapture(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	if err := c.gate.Close(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	entered, hung := make(chan struct{}), make(chan struct{})
	var once sync.Once
	step := func(string) error { once.Do(func() { close(entered); <-hung }); return nil }
	c.disk.step.Store(&step)
	capturer := checkpointCapturer{c.p, c.in.Generation}
	captured := make(chan error, 1)
	go func() { _, err := capturer.Capture(t.Context(), c.id); captured <- err }()
	<-entered
	close(c.p.done) // no loop runs here
	closed := make(chan error, 1)
	go func() { closed <- c.p.Close() }()
	select {
	case err := <-closed:
		t.Errorf("closed over a capture of the barrier: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	close(hung)
	if err := <-captured; !errors.Is(err, context.Canceled) {
		t.Errorf("the capture went on: %v", err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	c.disk.step.Store(nil)
	if _, ok := c.current("closed"); ok {
		t.Error("published after Close")
	}
	if _, err := capturer.Capture(t.Context(), c.id); !errors.Is(err, errCheckpointClosed) {
		t.Errorf("captured after Close: %v", err)
	}
}

// Admission opens after the bound even if nobody opens it, and a bound that
// runs out late ends no later hold.
func TestCheckpointAdmissionBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var ended atomic.Int32
		end := func() { ended.Add(1) }
		open := openAfter(time.Second, end)
		time.Sleep(time.Second - 1)
		if synctest.Wait(); ended.Load() != 0 {
			t.Fatal("opened early")
		}
		time.Sleep(time.Nanosecond)
		if synctest.Wait(); ended.Load() != 1 {
			t.Fatal("not opened by the bound")
		}
		if open(); ended.Load() != 1 {
			t.Fatal("opened twice")
		}
		openAfter(time.Second, end)()
		time.Sleep(2 * time.Second)
		if synctest.Wait(); ended.Load() != 2 {
			t.Fatal("opened again after the capture")
		}
	})
}

// The bound holds where the capture uses it: with the stream lock taken right
// after the drain, admission opens although the capture hangs, and what comes
// after the lock publishes nothing.
func TestCheckpointHangAfterTheDrainOpensAdmission(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	locked, passed := make(chan struct{}), make(chan error, 1)
	c.p.drained = func() { cl.serial.mu.Lock(); close(locked) }
	c.p.o.Drain = 50 * time.Millisecond
	for reached := false; !reached; {
		go func() { passed <- c.p.pass(t.Context()) }()
		select {
		case <-locked:
			reached = true
		case err := <-passed: // a stalled machine did not drain in time
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("not hung: %v", err)
			}
			c.p.o.Drain *= 2
		}
	}
	for deadline := time.Now().Add(gcWait); c.a.snapshot.held(holdCheckpoint); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("admission stays closed while the capture hangs")
			break
		}
	}
	cl.serial.mu.Unlock()
	if err := <-passed; err == nil || !strings.Contains(err.Error(), "outside a closed") {
		t.Fatalf("captured at an open gate: %v", err)
	}
	if _, ok := c.current("hung"); ok {
		t.Fatal("published")
	}
	c.p.drained, c.p.o.Drain = nil, gcWait
	c.pass()
}

// The gate may open between the cut and the copy of the view. A request can
// have reserved something in the view by then, so the copy is not used.
func TestCheckpointViewNeedsTheClosedGate(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	k, _ := cl.published.Newest()
	for _, owner := range []string{holdCheckpoint, holdBarrier} {
		e, err := c.p.prepare(t.Context(), c.in.Authority, c.in.Generation, owner)
		if err != nil {
			t.Fatal(err)
		}
		other := map[string]string{holdCheckpoint: holdBarrier, holdBarrier: holdCheckpoint}[owner]
		c.a.snapshot.hold(other) // not this capture's
		if _, err := e.Streams(t.Context(), SnapshotCut{Cut: k}); err == nil || !strings.Contains(err.Error(), "opened") {
			t.Errorf("%s: the view was taken at an open gate: %v", owner, err)
		}
		c.a.snapshot.end(other)
		c.a.snapshot.hold(owner)
		if _, err := e.Streams(t.Context(), SnapshotCut{Cut: k}); err != nil {
			t.Errorf("%s: %v", owner, err)
		}
		c.a.snapshot.end(owner)
	}
}

// The observation shows an install that waits for a capture on a hung disk.
func TestCheckpointObservationShowsWaitingChanges(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	n := &Node{repl: c.a, checkpoints: c.p}
	entered, hung := make(chan struct{}), make(chan struct{})
	var once sync.Once
	step := func(string) error { once.Do(func() { close(entered); <-hung }); return nil }
	c.disk.step.Store(&step)
	passed := make(chan error, 1)
	go func() { passed <- c.p.pass(t.Context()) }()
	<-entered
	if o, _ := n.CheckpointObservation(); o.ChangesWaiting != 0 {
		t.Errorf("%d changes wait before any began", o.ChangesWaiting)
	}
	installed := make(chan error, 1)
	go func() { installed <- c.a.Install(c.in.Authority) }()
	waitChange(t, c.a)
	if o, _ := n.CheckpointObservation(); o.ChangesWaiting != 1 {
		t.Errorf("%d changes wait, want 1", o.ChangesWaiting)
	}
	close(hung)
	if err := <-passed; !errors.Is(err, errAuthorityChange) {
		t.Error(err)
	}
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	if o, _ := n.CheckpointObservation(); o.ChangesWaiting != 0 {
		t.Errorf("%d changes still wait", o.ChangesWaiting)
	}
}

// The producer has its store to itself until Close.
func TestCheckpointCloseGivesTheStoreBack(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	c.pass()
	if _, err := closurestore.Open(t.Context(), c.disk, c.in.Authority.Cluster, c.id); !errors.Is(err, vfs.ErrLocked) {
		t.Fatalf("a second store: %v", err)
	}
	close(c.p.done) // no loop runs here
	if err := c.p.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := closurestore.Open(t.Context(), c.disk, c.in.Authority.Cluster, c.id)
	if err != nil {
		t.Fatalf("after Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// While a barrier holds the gate the loop's turn publishes nothing, whatever is new: the
// storage snapshots of the set must find the checkpoint of its CUT. It opens nothing either.
func TestCheckpointLoopStandsStillUnderABarrier(t *testing.T) {
	c := newCheckpointWorld(t)
	c.create("one", "two")
	if err := c.gate.Close(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	c.pass()
	if _, ok := c.current("held"); ok {
		t.Fatal("the loop published under a barrier")
	}
	if !c.a.snapshot.held(holdBarrier) || c.a.snapshot.held(holdCheckpoint) {
		t.Fatalf("holds %v", c.a.SnapshotHolds())
	}
	if err := c.gate.Open(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	c.pass()
	if m, ok := c.current("released"); !ok || m.Cut.Slot.Serial != 2 {
		t.Fatalf("after the barrier: %v %v", m.Cut, ok)
	}
}

// The loop tells the end of every pass. A failure that wrote makes the next pause
// longer, since each try may leave a file; one that wrote nothing does not.
func TestCheckpointLoopReports(t *testing.T) {
	for _, wrote := range []bool{false, true} {
		t.Run(fmt.Sprintf("wrote=%v", wrote), func(t *testing.T) {
			c := newCheckpointWorld(t)
			broken, told := errors.New("broken"), make(chan error, 64)
			o := c.p.o
			o.Interval, o.Report = 5*time.Millisecond, func(err error) { told <- err }
			p, err := newCheckpointer(c.a, o)
			if err != nil {
				t.Fatal(err)
			}
			var passes []time.Time
			p.turn = func(context.Context) error {
				passes = append(passes, time.Now())
				if len(passes) > 5 {
					return nil
				}
				p.wrote = wrote
				return broken
			}
			go p.run(p.ctx)
			for i := range 6 {
				if err := <-told; !errors.Is(err, broken) && i < 5 || err != nil && i == 5 {
					t.Fatalf("pass %d told %v", i, err)
				}
			}
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			if pause := passes[5].Sub(passes[4]); wrote && pause < 32*o.Interval {
				t.Fatalf("the pause after five failures that wrote was %v", pause)
			}
		})
	}
}

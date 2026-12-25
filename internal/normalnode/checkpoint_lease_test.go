package normalnode

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	ckpt "git.buetow.org/homelabfs/internal/checkpoint/closure"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/replication/delivery"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/retention"
	"git.buetow.org/homelabfs/internal/vfs"
)

// leaseWorld is a checkpoint world whose A trims its own full stream with the
// real retention pass, the real producer's checkpoints and real receivers at B
// and C. Only the sources nobody has yet are supplied, all empty.
type leaseWorld struct {
	*checkpointWorld
	g     *retentionGC
	peers map[record.UUID]*leasePeer
}

type leasePeer struct {
	mu   sync.Mutex
	from record.UUID
	rcv  *receiver.Receiver
}

func (p *leasePeer) Deliver(ctx context.Context, frame []byte) (delivery.Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rep, err := p.rcv.Ingest(ctx, p.from, frame)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.progress(ctx, rep.Stream, rep.Through, rep.HoleAt)
}

func (p *leasePeer) Need(ctx context.Context, s record.OriginStream) (delivery.Progress, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	rep, err := p.rcv.Need(ctx, s)
	if err != nil {
		return delivery.Progress{}, err
	}
	return p.progress(ctx, s, rep.Through, 0)
}

func (p *leasePeer) progress(ctx context.Context, s record.OriginStream, through, hole uint64) (delivery.Progress, error) {
	if err := p.rcv.Flush(ctx); err != nil {
		return delivery.Progress{}, err
	}
	need, err := p.rcv.Need(ctx, s)
	return delivery.Progress{Checkpoint: need.Checkpoint, Received: through, HoleAt: hole}, err
}

func (p *leasePeer) Close() error { return nil }

func emptySurvey(context.Context, record.NormalAuthority) ([]retention.Pin, error) { return nil, nil }

func emptyLeaserOptions() *CheckpointLeaserOptions {
	o := &CheckpointLeaserOptions{Snapshots: func() ([]retention.Pin, error) { return nil, nil }, Surveys: map[retention.Category]CheckpointSurvey{}, Holds: gcNoHolds{}}
	for _, c := range suppliedSurveys {
		o.Surveys[c] = emptySurvey
	}
	return o
}

// newLeaseWorld fills A's bounded stream and publishes a checkpoint of it.
func newLeaseWorld(t *testing.T) *leaseWorld {
	t.Helper()
	c := &leaseWorld{checkpointWorld: newBoundedCheckpointWorld(t, boundedInstances), peers: map[record.UUID]*leasePeer{}}
	c.own.inTrim.Store(true) // its steps are counted when a test sets step
	c.leases = emptyLeaserOptions()
	c.producer()
	if err := c.own.Mkdir(t.Context(), gcIntents, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := c.own.SyncDir(t.Context(), "."); err != nil {
		t.Fatal(err)
	}
	for _, role := range []int{roleB, roleC} {
		c.peer(role)
	}
	c.retention()
	c.create("one", "two", "three")
	c.wantFull("before the trim", 15)
	c.pass()
	return c
}

func (c *leaseWorld) peer(role int) {
	t := c.w.t
	t.Helper()
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	launch := c.w.nodes[role].launch
	stream := originStream(c.in.Authority, launch.Node, id(50))
	src, _, err := rollingJournals{SegmentJournals: SegmentJournals{Backend: disk}}.Open(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Unix(1000, 0)
	rcv, err := receiver.Open(t.Context(), receiver.Config{Backend: disk, Self: launch, Authority: c.in.Authority, Volume: stream.Volume,
		Own: src.(*segment.OriginSource), OwnStream: stream, Interval: time.Second,
		Now: func() time.Time { clock = clock.Add(time.Hour); return clock }})
	if err != nil {
		t.Fatal(err)
	}
	c.peers[launch.Node] = &leasePeer{from: c.a.local.Node, rcv: rcv}
}

func (c *leaseWorld) stream() record.OriginStream {
	return originStream(c.in.Authority, c.a.local.Node, c.a.roles.cfg.Journal)
}

// retention builds the pass over A's present source, as a start does.
func (c *leaseWorld) retention() {
	t := c.w.t
	t.Helper()
	budget, err := admission.New(admission.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	src := c.ownSource()
	sender, err := delivery.NewSender(delivery.SenderConfig{Self: c.a.local, Volume: c.stream().Volume, Credits: budget,
		Replicas: []record.Launch{c.w.nodes[roleB].launch, c.w.nodes[roleC].launch}, Held: []delivery.Held{{Stream: c.stream(), Source: src}},
		Dial: func(_ context.Context, l record.Launch) (delivery.Peer, error) { return c.peers[l.Node], nil }})
	if err != nil {
		t.Fatal(err)
	}
	c.g = &retentionGC{src: src, self: c.a.local, repl: c.a, sender: sender, o: RetentionOptions{Stream: c.stream(), Journal: c.stream().Journal,
		Backend: c.own, Intents: c.own, IntentDir: gcIntents, Leases: c.leaser, ReleaseTimeout: gcWait,
		Exclusive: func(_ context.Context, trim func() error) error {
			cl, err := c.a.roles.closureFor(c.a.hash)
			if err != nil {
				return err
			}
			cl.serial.mu.Lock()
			defer cl.serial.mu.Unlock()
			return trim()
		}}}
}

// deliver brings both replicas up to date.
func (c *leaseWorld) deliver() {
	c.w.t.Helper()
	for range 8 {
		rep, err := c.g.sender.Pass(c.w.t.Context())
		if err != nil {
			c.w.t.Fatal(err)
		}
		if rep.Converged() {
			return
		}
	}
	c.w.t.Fatal("delivery did not converge")
}

// restart is a new lifetime of A's disks and its producer: both crash, and an
// install opens A's stream anew.
func (c *leaseWorld) restart(crash bool) {
	t := c.w.t
	t.Helper()
	c.own.step.Store(nil)
	c.disk.step.Store(nil)
	if crash {
		c.own.Crash()
		c.disk.Crash()
	}
	before := c.ownSource()
	// An install of the identical authority keeps the closure and its journal.
	c.a.roles.mu.Lock()
	c.a.roles.closure, c.a.roles.cfg.Budget = nil, viewBudget(t)
	c.a.roles.mu.Unlock()
	if err := c.a.Install(c.in.Authority); err != nil {
		t.Fatal(err)
	}
	if c.ownSource() == before {
		t.Fatal("the restart kept A's open journal")
	}
	c.in, _ = c.a.SnapshotInstalled()
	c.gate = c.a.SnapshotGate(c.in.Generation)
	c.a.AdmitSnapshots(c.in.Generation)
	c.producer()
	c.retention()
}

// releases returns the release frames A's stream still has.
func (c *leaseWorld) releases() (out []record.SourceRelease) {
	t := c.w.t
	t.Helper()
	cursor, err := c.ownSource().Cursor(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for {
		raw, _, err := cursor.Next(t.Context())
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		r, err := record.DecodeNormal(raw)
		if err != nil {
			t.Fatal(err)
		}
		if rel, ok := r.Payload.(record.SourceRelease); ok {
			out = append(out, rel)
		}
	}
}

// acquire takes a lease as a pass does and calls use before both are released.
func (c *leaseWorld) acquire(use func(RetentionLease)) error {
	c.w.t.Helper()
	ctx, release, err := c.a.lease.take(c.w.t.Context())
	if err != nil {
		return err
	}
	defer release()
	lease, err := c.leaser.Acquire(ctx, c.stream().Volume)
	if err != nil {
		return err
	}
	if use != nil {
		use(lease)
	}
	return lease.Release(ctx)
}

// given is the checkpoint a pass would get now.
func (c *leaseWorld) given() (d record.Hash) {
	c.w.t.Helper()
	if err := c.acquire(func(l RetentionLease) { d = l.Evidence().Checkpoint }); err != nil {
		c.w.t.Fatal(err)
	}
	return d
}

// wantUntouched checks that A's stream has no release, anchor or missing frame.
func (c *leaseWorld) wantUntouched(why string) {
	c.w.t.Helper()
	if n := len(c.releases()); n != 0 || c.own.unlinks.Load() != 0 || len(c.ownSource().Anchors()) != 0 {
		c.w.t.Fatalf("%s: %d releases, %d unlinks", why, n, c.own.unlinks.Load())
	}
}

// wantTrimmed runs the second pass of a release and checks that it unlinked
// under want, which needed exactly one release frame.
func (c *leaseWorld) wantTrimmed(why string, want record.Hash) {
	t := c.w.t
	t.Helper()
	c.deliver()
	p := c.g.pass(t.Context())
	if p.err != nil || p.stop != nil || len(p.trim.Reclaimed) == 0 || !p.trim.Reused {
		t.Fatalf("%s: %+v", why, p)
	}
	if rel := c.releases(); len(rel) != 1 || rel[0].Checkpoint != want || rel[0].Through != p.trim.Through {
		t.Fatalf("%s: releases %+v, want one under %x", why, rel, want)
	}
	if st := c.ownSource().Reserve(); st.Full {
		t.Fatalf("%s: still full: %+v", why, st)
	}
}

// The whole way: the producer's checkpoint, the survey, a release in the first
// pass and the unlink in the second, although the barrier published another
// checkpoint in between, the producer restarted, or both disks crashed. Then
// the newest checkpoint counts again.
func TestLeaseTrimsUnderOneCheckpoint(t *testing.T) {
	for name, between := range map[string]func(*leaseWorld){
		"live":     func(*leaseWorld) {},
		"producer": func(c *leaseWorld) { c.producer(); c.g.o.Leases = c.leaser },
		"crash":    func(c *leaseWorld) { c.restart(true) },
	} {
		t.Run(name, func(t *testing.T) {
			c := newLeaseWorld(t)
			first := c.given()
			c.deliver()
			if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) || c.own.unlinks.Load() != 0 {
				t.Fatalf("first pass: %+v", p)
			}
			for range 2 { // the chain grows by more than one
				if err := c.barrier(); err != nil {
					t.Fatal(err)
				}
			}
			between(c)
			m, _ := c.current("published in between")
			if digestOf(t, m) == first || c.given() != first {
				t.Fatal("the lease did not keep the checkpoint of the release")
			}
			c.wantTrimmed(name, first)
			if got := c.given(); got != digestOf(t, m) {
				t.Fatalf("after the release: %x, not the current checkpoint", got)
			}
		})
	}
}

// A stream that is full at an install has no cut to capture, but the leaser
// trims it against the checkpoint from before ("Not done" 10).
func TestLeaseFreesAStreamThatIsFullAtAnInstall(t *testing.T) {
	c := newLeaseWorld(t)
	first := c.given()
	c.restart(true)
	c.wantFull("installed again", 15)
	c.deliver()
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("first pass: %+v", p)
	}
	c.wantTrimmed("full at the install", first)
}

// One failed step at every step on A's journal disk and on the store's in both
// passes, live and with a crash and restart: nothing is lost, the stream opens,
// and later passes finish.
func TestLeaseFailureAtEveryStep(t *testing.T) {
	for _, crash := range []bool{false, true} {
		steps := 0
		for leaseFailAt(t, steps, crash) {
			steps++
		}
		if steps < 20 {
			t.Fatalf("crash %v: only %d steps", crash, steps)
		}
	}
}

func leaseFailAt(t *testing.T, k int, crash bool) bool {
	t.Helper()
	why := fmt.Sprintf("step %d, crash %v", k, crash)
	c := newLeaseWorld(t)
	c.producer() // the store is opened again within the first pass
	c.g.o.Leases = c.leaser
	c.deliver()
	seen := 0
	step := func(string) error {
		if seen++; seen == k+1 {
			return errInjected
		}
		return nil
	}
	both := func(f *func(string) error) { c.own.step.Store(f); c.disk.step.Store(f) }
	both(&step)
	p := c.g.pass(t.Context())
	if p.stop == nil && !errors.Is(p.err, errInjected) {
		both(nil)
		c.deliver()
		both(&step)
		p = c.g.pass(t.Context())
	}
	both(nil)
	if seen <= k {
		if p.err != nil || len(p.trim.Reclaimed) == 0 {
			t.Fatalf("%s: %+v", why, p)
		}
		return false
	}
	if crash || p.stop != nil {
		c.restart(crash)
	}
	for n := 0; ; n++ {
		if c.own.unlinks.Load() > 0 && !c.ownSource().Remnant() && len(c.ownSource().LowerInstances()) == 0 && !c.ownSource().Reserve().Full {
			break
		}
		if n == 6 {
			t.Fatalf("%s: never finished: %v, stop %v, trim %+v", why, p.err, p.stop, p.trim.Reclaimed)
		}
		if c.deliver(); n > 0 && p.err != nil && !errors.Is(p.err, retention.ErrNotDischarged) {
			c.restart(false) // an uncertain append closed the source
			c.deliver()
		}
		p = c.g.pass(t.Context())
	}
	c.current(why) // the checkpoint and its archives verify from the disk
	return true
}

// Each source that is missing keeps its category UNKNOWN; one that fails or
// speaks for another category refuses. Nothing is written either way.
func TestLeaseNeedsEverySource(t *testing.T) {
	drop := map[retention.Category]func(*CheckpointLeaserOptions){
		retention.CategorySnapshot: func(o *CheckpointLeaserOptions) { o.Snapshots = nil },
		retention.CategoryBackup:   func(o *CheckpointLeaserOptions) { o.Snapshots = nil },
		retention.CategoryRecovery: func(o *CheckpointLeaserOptions) { o.Holds = nil },
	}
	for _, x := range suppliedSurveys {
		drop[x] = func(o *CheckpointLeaserOptions) { delete(o.Surveys, x) }
	}
	c := newLeaseWorld(t)
	c.deliver()
	with := func(edit func(*CheckpointLeaserOptions)) gcPass {
		c.leases = emptyLeaserOptions()
		edit(c.leases)
		c.producer()
		c.g.o.Leases = c.leaser
		return c.g.pass(t.Context())
	}
	unknown := func(p gcPass, x retention.Category) bool {
		return slices.ContainsFunc(p.blocked, func(r retention.Reason) bool { return r.Category == x && r.Unknown })
	}
	for x, edit := range drop {
		if p := with(edit); p.err != nil || !unknown(p, x) {
			t.Errorf("without %v: %+v", x, p)
		}
	}
	for _, x := range suppliedSurveys {
		for name, f := range map[string]CheckpointSurvey{
			"fails": func(context.Context, record.NormalAuthority) ([]retention.Pin, error) { return nil, errInjected },
			"another category": func(context.Context, record.NormalAuthority) ([]retention.Pin, error) {
				return []retention.Pin{{}}, nil
			},
		} {
			if p := with(func(o *CheckpointLeaserOptions) { o.Surveys[x] = f }); p.err == nil {
				t.Errorf("%v %s: %+v", x, name, p)
			}
		}
	}
	// What this node has by itself, and what it has not.
	p := with(func(o *CheckpointLeaserOptions) { *o = CheckpointLeaserOptions{} })
	for _, x := range []retention.Category{retention.CategoryCheckpoint, retention.CategoryHome, retention.CategoryTransaction, retention.CategoryResult} {
		if unknown(p, x) {
			t.Errorf("%v has a source: %+v", x, p.blocked)
		}
	}
	if len(p.blocked) == 0 || p.err != nil {
		t.Errorf("without any supplied source: %+v", p)
	}
	c.wantUntouched("sources")
	for _, x := range []retention.Category{retention.CategoryHome, retention.CategorySnapshot, retention.CategoryCheckpoint, retention.CategoryRecovery} {
		if _, err := NewCheckpointLeaser(CheckpointLeaserOptions{Surveys: map[retention.Category]CheckpointSurvey{x: emptySurvey}}); err == nil {
			t.Errorf("a supplied survey of %v accepted", x)
		}
	}
	if _, err := NewCheckpointLeaser(CheckpointLeaserOptions{Surveys: map[retention.Category]CheckpointSurvey{retention.CategoryPITR: nil}}); err == nil {
		t.Error("a nil survey accepted")
	}
}

// The snapshot pins are read only without a hold of the barrier or an install,
// a failed read refuses, and a set's pin keeps the stream.
func TestLeaseReadsTheSnapshotPins(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	reads := 0
	var pins []retention.Pin
	var fail error
	c.leases.Snapshots = func() ([]retention.Pin, error) { reads++; return pins, fail }
	c.producer()
	c.g.o.Leases = c.leaser
	for _, owner := range []string{holdBarrier, holdInstall} {
		c.a.snapshot.hold(owner)
		if p := c.g.pass(t.Context()); !errors.Is(p.err, errLeaseBarrier) || reads != 0 {
			t.Fatalf("%s: %+v after %d reads", owner, p, reads)
		}
		c.a.snapshot.end(owner)
	}
	fail = errInjected
	if p := c.g.pass(t.Context()); !errors.Is(p.err, errInjected) || reads != 1 {
		t.Fatalf("unknown pins: %+v", p)
	}
	fail = nil
	for _, x := range []retention.Category{retention.CategorySnapshot, retention.CategoryBackup} {
		pins = []retention.Pin{{Category: x, Stream: c.stream(), From: 1, ID: "set"}}
		p := c.g.pass(t.Context())
		if p.err != nil || !slices.ContainsFunc(p.blocked, func(r retention.Reason) bool { return r.Category == x && r.Keep == 1 && r.ID == "set" }) {
			t.Fatalf("a %v pin: %+v", x, p)
		}
	}
	pins = []retention.Pin{{Category: retention.CategoryHome, Stream: c.stream(), From: 1}}
	if p := c.g.pass(t.Context()); p.err == nil {
		t.Fatal("a pin of another category accepted")
	}
	c.wantUntouched("snapshot pins")
	pins = nil
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("no pins: %+v", p)
	}
}

// A barrier that starts right after the pins were read cannot get past its
// capture, so not to its CUT either, before the pass has ended (review N5).
func TestLeaseKeepsABarrierFromItsCut(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	captured := make(chan error, 1)
	c.leases.Snapshots = func() ([]retention.Pin, error) {
		if err := c.gate.Close(t.Context(), c.id); err != nil {
			t.Error(err)
		}
		go func() {
			_, err := (checkpointCapturer{c.p, c.in.Generation}).Capture(t.Context(), c.id)
			captured <- err
		}()
		return nil, nil
	}
	c.producer()
	c.g.o.Leases = c.leaser
	exclusive := c.g.o.Exclusive
	c.g.o.Exclusive = func(ctx context.Context, trim func() error) error {
		select {
		case err := <-captured:
			t.Errorf("captured within the pass: %v", err)
		case <-time.After(5 * leasePoll):
		}
		return exclusive(ctx, trim)
	}
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("%+v", p)
	}
	if err := <-captured; err != nil {
		t.Fatal(err)
	}
}

// Who may not have a lease, and that a refusal leaves none behind.
func TestLeaseRefusals(t *testing.T) {
	c := newLeaseWorld(t)
	volume := c.stream().Volume
	unbound, err := NewCheckpointLeaser(CheckpointLeaserOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unbound.Acquire(t.Context(), volume); !errors.Is(err, errLeaseUnbound) {
		t.Errorf("unbound: %v", err)
	}
	if err := c.leaser.bind(c.p); err == nil {
		t.Error("bound twice")
	}
	if _, err := c.leaser.Acquire(t.Context(), volume); !errors.Is(err, errLeaseOutside) {
		t.Errorf("outside a pass: %v", err)
	}
	var old RetentionLease
	seen := map[record.UUID]bool{}
	for range 2 {
		if err := c.acquire(func(l RetentionLease) {
			old = l
			seen[l.Evidence().Lease] = true
			if _, err := c.leaser.Acquire(t.Context(), volume); !errors.Is(err, errLeaseHeld) {
				t.Errorf("a second lease: %v", err)
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 2 {
		t.Error("a lease ID came twice")
	}
	if err := old.VerifyArchive(t.Context(), c.stream(), 1, 3); !errors.Is(err, errLeaseReleased) {
		t.Errorf("used after its release: %v", err)
	}
	_, release, err := c.a.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.leaser.Acquire(t.Context(), record.UUID{1}); !errors.Is(err, errLeaseNotA) {
		t.Errorf("another volume: %v", err)
	}
	release()
	c.given() // no refusal kept the lease

	c.disk.Simulator = func() *vfs.Simulator {
		d, err := vfs.NewSimulator(vfs.Config{})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}()
	c.producer()
	if err := c.acquire(nil); !errors.Is(err, errLeaseNone) {
		t.Errorf("nothing published: %v", err)
	}
	c.p.mu.Lock()
	c.p.closed = true
	c.p.mu.Unlock()
	if err := c.acquire(nil); !errors.Is(err, errCheckpointClosed) {
		t.Errorf("a closed producer: %v", err)
	}

	b := c.w.nodes[roleB].r
	b.attachSnapshotGate(nil, nil)
	atB, err := NewCheckpointLeaser(*emptyLeaserOptions())
	if err != nil {
		t.Fatal(err)
	}
	o := c.p.o
	o.Leaser = atB
	if _, err := newCheckpointer(b, o); err != nil {
		t.Fatal(err)
	}
	_, release, err = b.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := atB.Acquire(t.Context(), volume); !errors.Is(err, errLeaseNotA) {
		t.Errorf("at B: %v", err)
	}
}

// Close waits for a call of the leaser and ends its context.
func TestLeaseCloseEndsTheSurvey(t *testing.T) {
	c := newLeaseWorld(t)
	entered := make(chan struct{})
	c.leases.Surveys[retention.CategoryPITR] = func(ctx context.Context, _ record.NormalAuthority) ([]retention.Pin, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	c.producer()
	got := make(chan error, 1)
	go func() { got <- c.acquire(nil) }()
	<-entered
	close(c.p.done) // the loop never ran
	if err := c.p.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, context.Canceled) {
		t.Fatalf("the survey: %v", err)
	}
}

// An install that arrives during the survey ends the pass before it writes.
func TestLeaseYieldsToAnInstall(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	installed := make(chan error, 1)
	c.leases.Surveys[retention.CategoryPITR] = func(ctx context.Context, _ record.NormalAuthority) ([]retention.Pin, error) {
		go func() { installed <- c.a.Install(c.in.Authority) }()
		<-ctx.Done()
		return nil, nil // it ignores the end
	}
	c.producer()
	c.g.o.Leases = c.leaser
	if p := c.g.pass(t.Context()); !errors.Is(p.err, errAuthorityChange) {
		t.Fatalf("%+v", p)
	}
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	c.wantUntouched("an install")
}

// flip changes one byte in the middle of a file of the store.
func (c *leaseWorld) flip(ref record.ArtifactRef) (restore func()) {
	t := c.w.t
	t.Helper()
	name := path.Join(closurestore.Root, c.in.Authority.Cluster.String(), c.id.String(), "artifact-"+ref.Name)
	at := int64(ref.Length / 2)
	change := func() {
		f, err := c.disk.Simulator.Open(t.Context(), name, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Close() }()
		b := make([]byte, 1)
		if _, err := f.ReadAt(t.Context(), b, at); err != nil {
			t.Fatal(err)
		}
		b[0] ^= 1
		if _, err := f.WriteAt(t.Context(), b, at); err != nil {
			t.Fatal(err)
		}
	}
	change()
	return change
}

// The baseline and the archive are read again before anything goes; a range the
// leased checkpoint does not cover is refused.
func TestLeaseVerifiesWhatItPromised(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	m, _ := c.current("whole")
	i := slices.IndexFunc(m.Archive, func(a record.ArchiveRef) bool { return a.Stream == c.stream() })
	for name, ref := range map[string]record.ArtifactRef{"baseline": m.Baseline, "archive": m.Archive[i].Artifact} {
		restore := c.flip(ref)
		if p := c.g.pass(t.Context()); !errors.Is(p.err, closurestore.ErrCorrupt) {
			t.Errorf("a damaged %s: %+v", name, p)
		}
		restore()
	}
	c.wantUntouched("damage")
	if err := c.acquire(func(l RetentionLease) {
		cut := m.Sources[slices.IndexFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == c.stream() })]
		if err := l.VerifyArchive(t.Context(), c.stream(), 1, m.Archive[i].Last); err != nil {
			t.Error(err)
		}
		if err := l.VerifyArchive(t.Context(), c.stream(), 1, cut.Through+1); err == nil || !strings.Contains(err.Error(), "leased checkpoint does not cover") {
			t.Errorf("beyond the leased cut: %v", err)
		}
		if err := l.VerifyArchive(t.Context(), m.Sources[(slices.Index(m.Sources, cut)+1)%len(m.Sources)].Stream, 1, 1); err == nil {
			t.Error("verified another node's stream")
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// remnantJournal is a journal whose first instance a trim left in part.
type remnantJournal struct{ ownJournal }

func (remnantJournal) Remnant() bool { return true }

// A release whose last instance is only partly unlinked is not finished, though
// no whole instance below its end is left.
func TestLeaseARemnantIsNotFinished(t *testing.T) {
	c := newLeaseWorld(t)
	first := c.given()
	c.trimmedRoom()
	for partly, src := range map[bool]ownJournal{false: c.ownSource(), true: remnantJournal{c.ownSource()}} {
		got, err := surveyOwn(t.Context(), c.stream(), src)
		if err != nil || (got.unfinished != nil) != partly || partly && got.unfinished.Checkpoint != first {
			t.Errorf("partly unlinked %v: %+v, %v", partly, got.unfinished, err)
		}
	}
}

// A frame of a kind the baseline is not known to cover leaves HOME, TRANSACTION
// and RESULT unsurveyed.
func TestLeaseSurveysOnlyFramesItKnows(t *testing.T) {
	grant := func(kind uint16) record.NormalRef { return record.NormalRef{Kind: kind} }
	for _, x := range []struct {
		payload any
		plain   bool
	}{
		{record.OriginOpen{}, true}, {record.NormalGrant{}, true}, {record.SnapshotBarrier{}, true}, {record.SourceRelease{}, true},
		{record.OriginSeal{}, true}, {record.NormalFrontier{}, true}, {record.NormalBarrier{}, true}, {record.ReplicaPolicy{}, true},
		{record.SnapshotHoldAck{}, true}, {record.BackupRelease{}, true},
		{record.OriginChoice{Grant: grant(record.NormalGrantKind)}, true}, {record.OriginChoice{Grant: grant(record.TxnBeginKind)}, false},
		{record.MemoryAcceptance{Grant: grant(record.NormalGrantKind)}, true}, {record.MemoryAcceptance{Grant: grant(record.TxnPreparedKind)}, false},
		{record.SlotSelection{Grant: grant(record.NormalGrantKind)}, true}, {record.SlotSelection{Grant: grant(record.TxnDecisionKind)}, false},
		{record.NormalResult{Grant: grant(record.NormalGrantKind)}, true}, {record.NormalResult{Grant: grant(record.TxnResultKind)}, false},
		{record.OriginFragment{GrantBytes: []byte("no grant")}, false}, {record.TxnClaim{}, false}, {record.TxnHome{}, false}, {record.TxnLifetime{}, false},
		{record.TxnSession{}, false}, {record.NormalRecovery{}, false}, {record.TransitionPromise{}, false}, {nil, false},
	} {
		if got := plainFrame(x.payload); got != x.plain {
			t.Errorf("%T: %v", x.payload, got)
		}
	}
	c := newLeaseWorld(t)
	c.trimmedRoom()
	last, err := c.lastRef()
	if err != nil {
		t.Fatal(err)
	}
	c.place(record.TransitionPromise{Transition: id(8), PredecessorAuthority: record.Hash{1}, RegistryRevision: 1, Epoch: 1, Term: 1, Exclusions: []record.NormalRef{last}})
	c.wantUnsurveyed("a frame of an unknown kind")
}

// Every retained frame counts, not only the last one: an open transaction stays
// where its frame is, whatever is appended after it.
func TestLeaseSurveysEveryFrame(t *testing.T) {
	c := newLeaseWorld(t)
	c.trimmedRoom()
	cause, err := c.lastRef()
	if err != nil {
		t.Fatal(err)
	}
	cause.Kind = record.TxnInstallKind // in name only: the survey follows no reference
	other := c.w.nodes[roleC]
	c.place(record.TxnLifetime{Header: record.TxnSlot{Authority: c.in.Authority, Slot: record.OrderedSlot{Authority: c.a.hash, Sequencer: c.a.local, Serial: 1},
		Baseline: record.Hash{1}, Origin: originStream(c.in.Authority, other.launch.Node, other.r.roles.cfg.Journal), OriginLaunch: other.launch, Recipient: c.a.local,
		NoEffectResult: record.GrantResult{Code: 1}, Dependencies: []record.NormalRef{cause}},
		Object: record.ObjectID{Home: c.stream().Volume, Allocation: id(9)}, State: record.TxnLinked, Nlink: 2, Cause: cause})
	c.wantUnsurveyed("a transaction's frame at the end")
	last := c.place(record.ReplicaPolicy{Authority: c.a.hash, Volume: c.stream().Volume, Replica: c.w.nodes[roleB].launch.Node, Serial: 1,
		Policy: record.PolicyIncremental, Reason: record.PolicyReasonOperator, Approval: record.Hash{2}})
	if got, err := c.lastRef(); err != nil || got != last || !plainFrame(record.ReplicaPolicy{}) {
		t.Fatalf("the stream does not end with a plain frame: %+v, %v", got, err)
	}
	c.wantUnsurveyed("a transaction's frame before a plain one")

	c.retention() // its delivery starts from the present end
	c.deliver()
	unlinks := c.own.unlinks.Load()
	p := c.g.pass(t.Context())
	if p.err != nil || c.own.unlinks.Load() != unlinks || !slices.ContainsFunc(p.blocked, func(r retention.Reason) bool { return r.Category == retention.CategoryTransaction && r.Unknown }) {
		t.Fatalf("a pass over a transaction's frame: %+v", p)
	}
}

// place appends one frame to A's stream as A's roles do.
func (c *leaseWorld) place(payload any) record.NormalRef {
	c.w.t.Helper()
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		c.w.t.Fatal(err)
	}
	ref, err := cl.serial.Place(c.w.t.Context(), func(at uint64) ([]byte, error) {
		return record.EncodeNormal(record.NormalRecord{Stream: c.stream(), Sequence: at, Operation: id(7), Creator: c.a.local, Payload: payload})
	})
	if err != nil {
		c.w.t.Fatalf("%T: %v", payload, err)
	}
	return ref
}

// wantUnsurveyed checks that the survey says nothing of what a baseline holds.
func (c *leaseWorld) wantUnsurveyed(why string) {
	c.w.t.Helper()
	if err := c.acquire(func(l RetentionLease) {
		for _, x := range []retention.Category{retention.CategoryHome, retention.CategoryTransaction, retention.CategoryResult} {
			if slices.Contains(l.Evidence().Surveyed, x) {
				c.w.t.Errorf("%s: %v surveyed", why, x)
			}
		}
	}); err != nil {
		c.w.t.Fatal(err)
	}
}

// A baseline whose bytes are whole but which is not the leased checkpoint's is
// refused: reading it is not enough.
func TestLeaseDecodesTheBaseline(t *testing.T) {
	c := newLeaseWorld(t)
	if err := c.acquire(func(l RetentionLease) {
		lease := l.(*checkpointLease)
		ref, err := lease.e.store.Put(t.Context(), []byte("whole, but no baseline"))
		if err != nil {
			t.Fatal(err)
		}
		good := lease.given.Manifest.Baseline
		lease.given.Manifest.Baseline = ref
		for range 2 { // a refusal is not remembered as a success
			if err := l.VerifyArchive(t.Context(), c.stream(), 1, 3); !errors.Is(err, baseline.ErrInvalid) {
				t.Errorf("no baseline: %v", err)
			}
		}
		lease.given.Manifest.Baseline = good
		if err := l.VerifyArchive(t.Context(), c.stream(), 1, 3); err != nil {
			t.Error(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// A baseline of version 2 is whole only with the claim artifacts that it names (Y4).
func TestLeaseReadsTheClaimArtifacts(t *testing.T) {
	c := newLeaseWorld(t)
	if err := c.acquire(func(l RetentionLease) {
		lease := l.(*checkpointLease)
		m, store := &lease.given.Manifest, lease.e.store
		b, err := readContent(t.Context(), store, *m, &baseline.Decoded{})
		if err != nil {
			t.Fatal(err)
		}
		claims := slices.SortedFunc(slices.Values(b.State.Claims), func(x, y logicalview.Claim) int { return cmp.Compare(x.Stage.Slot.Serial, y.Stage.Slot.Serial) })
		raw, r, err := baseline.EncodeClaims(b.Cluster, b.Closure, claims)
		if err != nil {
			t.Fatal(err)
		}
		if r.Artifact, err = store.Put(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
		if b, err = b.WithRanges([]baseline.Range{r}); err != nil {
			t.Fatal(err)
		}
		raw, s, err := b.Encode()
		if err != nil {
			t.Fatal(err)
		}
		m.Catalog, m.Payload, m.Ledgers = s.Catalog, s.Payload, s.Ledgers
		if m.Baseline, err = store.Put(t.Context(), raw); err != nil {
			t.Fatal(err)
		}
		restore := c.flip(r.Artifact)
		for range 2 {
			if err := l.VerifyArchive(t.Context(), c.stream(), 1, 3); !errors.Is(err, closurestore.ErrCorrupt) || !strings.Contains(err.Error(), r.Artifact.Name) {
				t.Errorf("a damaged claim artifact: %v", err)
			}
		}
		restore()
		if err := l.VerifyArchive(t.Context(), c.stream(), 1, 3); err != nil {
			t.Error(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// The latest promise is a fact for the verifier: a checkpoint from before it is
// refused, and so is a lease while the promise is not known.
func TestLeaseGivesThePromise(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	promise, err := c.lastRef()
	if err != nil {
		t.Fatal(err)
	}
	latest, fail := &promise, error(nil)
	c.p.o.Promise = func(context.Context, record.NormalAuthority) (*record.NormalRef, error) { return latest, fail }
	if p := c.g.pass(t.Context()); p.err == nil || !strings.Contains(p.err.Error(), string(ckpt.RulePromise)) {
		t.Fatalf("a checkpoint from before the promise: %+v", p)
	}
	latest, fail = nil, errInjected
	if p := c.g.pass(t.Context()); !errors.Is(p.err, errInjected) {
		t.Fatalf("an unknown promise: %+v", p)
	}
	c.wantUntouched("the promise")
	fail = nil
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("no promise: %+v", p)
	}
}

// hookedStore is a store's disk whose reads a test sees.
type hookedStore struct {
	readHook
	vfs.Locker
}

// Close waits for a running check of the archive, and none starts after it.
func TestLeaseCloseWaitsForTheArchive(t *testing.T) {
	c := newLeaseWorld(t)
	c.producer()
	var hook atomic.Pointer[func(string)]
	c.p.o.Backend = hookedStore{readHook{c.disk, &hook}, c.disk}
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	if err := c.acquire(func(l RetentionLease) {
		hang := func(string) { once.Do(func() { close(entered); <-release }) }
		hook.Store(&hang)
		verified, closed := make(chan error, 1), make(chan error, 1)
		go func() { verified <- l.VerifyArchive(t.Context(), c.stream(), 1, 3) }()
		<-entered
		close(c.p.done) // the loop never ran
		go func() { closed <- c.p.Close() }()
		<-c.p.ctx.Done()
		select {
		case err := <-closed:
			t.Errorf("closed over a running check: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
		close(release)
		if err := <-verified; err != nil { // refused or not: its context has ended
			t.Logf("the check that ran: %v", err)
		}
		if err := <-closed; err != nil {
			t.Error(err)
		}
		if err := l.VerifyArchive(t.Context(), c.stream(), 1, 3); !errors.Is(err, errCheckpointClosed) {
			t.Errorf("after Close: %v", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
}

// The walk back ends at the release's own prefix, so it reads no more of the
// chain, and a release of another stream is not this stream's.
func TestLeaseWalksNoFurtherThanTheRelease(t *testing.T) {
	c := newLeaseWorld(t)
	if err := c.barrier(); err != nil {
		t.Fatal(err)
	}
	c.producer()
	c.g.o.Leases = c.leaser
	var hook atomic.Pointer[func(string)]
	c.p.o.Backend = hookedStore{readHook{c.disk, &hook}, c.disk}
	if err := c.acquire(func(l RetentionLease) {
		e := l.(*checkpointLease).e
		m := e.current.Manifest
		i := slices.IndexFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == c.stream() })
		reads := 0
		count := func(string) { reads++ }
		hook.Store(&count)
		for beyond, want := range map[uint64]int{0: 1, 1: 0} { // no checkpoint has this digest
			reads = 0
			_, ok, err := e.earlier(t.Context(), record.SourceRelease{Stream: c.stream(), Through: m.Sources[i].Through + beyond, Checkpoint: record.Hash{1}})
			if ok || err != nil || reads != want {
				t.Errorf("%d beyond the cut: found %v after %d reads, want %d, %v", beyond, ok, reads, want, err)
			}
		}
		hook.Store(nil)
	}); err != nil {
		t.Fatal(err)
	}
	c.trimmedRoom()
	other := c.stream()
	other.Journal = id(78)
	if got, err := surveyOwn(t.Context(), other, remnantJournal{c.ownSource()}); err != nil || got.unfinished != nil {
		t.Errorf("another stream's release: %+v, %v", got.unfinished, err)
	}
}

// trimmedRoom trims A's full stream and installs again, so that A's role takes
// its next position from the disk.
func (c *leaseWorld) trimmedRoom() {
	c.w.t.Helper()
	first := c.given()
	c.deliver()
	if p := c.g.pass(c.w.t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		c.w.t.Fatalf("%+v", p)
	}
	c.wantTrimmed("room", first)
	c.restart(false)
}

func (c *leaseWorld) lastRef() (ref record.NormalRef, err error) {
	cursor, err := c.ownSource().Cursor(c.w.t.Context(), nil)
	for err == nil {
		var next record.NormalRef
		if _, next, err = cursor.Next(c.w.t.Context()); err == nil {
			ref = next
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	return ref, err
}

// A new stream in the inventory, such as an origin's new lifetime, makes every
// older checkpoint fail the inventory rule. So the loop publishes one that
// lists it, although nothing is sealed and a full stream publishes no slot.
func TestLeaseNewStreamMakesACheckpoint(t *testing.T) {
	c := newLeaseWorld(t)
	c.deliver()
	first := c.given()
	c.pass()
	if c.given() != first {
		t.Fatal("a checkpoint without a reason")
	}
	stream := c.newStream()
	if p := c.g.pass(t.Context()); p.err == nil || !strings.Contains(p.err.Error(), "obligation") {
		t.Fatalf("trimmed against a checkpoint without the stream: %+v", p)
	}
	c.wantUntouched("a new stream")
	c.pass()
	m, _ := c.current("with the new stream")
	if !slices.ContainsFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == stream }) {
		t.Fatal("the loop published no checkpoint that lists the new stream")
	}
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("%+v", p)
	}
	c.wantTrimmed("with the new stream", digestOf(t, m))
}

// newStream adds an empty stream to the inventory.
func (c *leaseWorld) newStream() record.OriginStream {
	t := c.w.t
	t.Helper()
	stream := originStream(c.in.Authority, c.w.nodes[roleC].launch.Node, id(77))
	disk, err := vfs.NewSimulator(vfs.Config{})
	if err != nil {
		t.Fatal(err)
	}
	src, _, err := rollingJournals{SegmentJournals: SegmentJournals{Backend: disk}}.Open(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	c.edit = func(s []CheckpointStream) []CheckpointStream {
		return append(s, CheckpointStream{Stream: stream, Source: src.(CheckpointSource)})
	}
	return stream
}

// The lease does not keep the older checkpoint for its unfinished release when
// the older one no longer verifies.
func TestLeaseAfterANewStream(t *testing.T) {
	c := newLeaseWorld(t)
	first := c.given()
	c.deliver()
	if p := c.g.pass(t.Context()); !errors.Is(p.err, retention.ErrNotDischarged) {
		t.Fatalf("%+v", p)
	}
	stream := c.newStream()
	if p := c.g.pass(t.Context()); p.err == nil || !strings.Contains(p.err.Error(), "obligation") {
		t.Fatalf("trimmed against a checkpoint without the stream: %+v", p)
	}
	c.pass()
	m, _ := c.current("with the new stream")
	if !slices.ContainsFunc(m.Sources, func(s record.SourceCut) bool { return s.Stream == stream }) {
		t.Fatal("the loop published no checkpoint that lists the new stream")
	}
	if got := c.given(); got == first || got != digestOf(t, m) {
		t.Fatalf("the lease names %x", got)
	}
}

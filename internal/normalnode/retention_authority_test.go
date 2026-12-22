package normalnode

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
)

// installAt makes the first step of a trim that when picks start an Install
// of a and wait until that trim is told to stop. An Install that returns while
// that trim or its reopen still runs is an error. installed gets its result.
func (f *gcFixture) installAt(t *testing.T, a record.NormalAuthority, when func(op string) bool) (attach func(*Node), installed chan error) {
	var node atomic.Pointer[Node]
	var fired atomic.Bool
	started, installed := make(chan struct{}), make(chan error, 1)
	step := func(op string) error {
		if !when(op) || !fired.CompareAndSwap(false, true) {
			return nil
		}
		<-started
		trim, returned := f.trimCtx.Load(), make(chan struct{})
		go func() {
			err := node.Load().repl.Install(a)
			if f.disk.inTrim.Load() && f.trimCtx.Load() == trim {
				t.Errorf("Install returned inside the trim it met at %q", op)
			}
			close(returned)
			installed <- err
		}()
		select {
		case <-(*trim).Done():
		case <-returned:
		}
		return nil
	}
	f.disk.step.Store(&step)
	return func(n *Node) { node.Store(n); close(started) }, installed
}

// An Install at any step of a trim stops that trim between two steps, takes
// effect only after it has ended, its reopen included, and leaves a journal
// that takes appends, opens (live and after a crash) and is trimmed on.
func TestRetentionInstallAtAnyStep(t *testing.T) {
	eachStep(t, func(t *testing.T, k int64, crash bool) bool {
		f := newGCFixture(t, 9, 7)
		var seen atomic.Int64
		attach, installed := f.installAt(t, testAuthorityValue(), func(string) bool { return seen.Add(1) == k+1 })
		n := f.start(t)
		attach(n)
		waitGC(t, n, func(o RetentionObservation) bool {
			return (seen.Load() <= k || len(installed) > 0) && o.Err == nil && f.trimmed()
		})
		reached := seen.Load() > k
		if reached {
			if err := <-installed; err != nil {
				t.Fatal(err)
			}
		}
		if o, _ := n.RetentionObservation(); o.Stopped != nil {
			t.Fatalf("an install broke the source: %v", o.Stopped)
		}
		f.write(1)
		waitObservation(t, n, func(o DeliveryObservation) bool { return o.Converged })
		if err := n.Close(); err != nil {
			t.Fatal(err)
		}
		f.disk.step.Store(nil)
		f.wantUsable(t, crash)
		return reached
	})
}

// A successor authority installed at the second unlink: nothing more goes
// under the old one, nor under the new one, whose history the stream is not.
func TestRetentionSuccessorStopsUnlinks(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	successor := testAuthorityValue()
	successor.RegistryRevision, successor.Volumes[0].Epoch = 2, 2
	var unlinks atomic.Int64
	attach, installed := f.installAt(t, successor, func(op string) bool {
		return strings.HasPrefix(op, "unlink ") && strings.HasSuffix(op, ".hfsn") && unlinks.Add(1) == 2
	})
	n := f.start(t)
	attach(n)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	gone := f.disk.unlinks.Load()
	if o := morePasses(t, n, 4); o.Err == nil || o.Stopped != nil || f.disk.unlinks.Load() != gone || gone > 2 {
		t.Fatalf("%d unlinks, then %d: %+v", gone, f.disk.unlinks.Load(), o)
	}
	f.write(1)
}

// An Install while the evidence is gathered cancels the pass before anything
// is written, says so, and the next pass trims.
func TestRetentionInstallCancelsEvidence(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	var node atomic.Pointer[Node]
	started, installed := make(chan struct{}), make(chan error, 1)
	var once atomic.Bool
	f.leases.onAcquire = func(ctx context.Context) {
		if !once.CompareAndSwap(false, true) {
			return
		}
		<-started
		go func() { installed <- node.Load().repl.Install(testAuthorityValue()) }()
		<-ctx.Done()
		if nextSeq(f.src) != 9 {
			t.Error("release frame written")
		}
	}
	n := f.start(t)
	node.Store(n)
	close(started)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	waitGC(t, n, func(o RetentionObservation) bool { return o.Trims == 1 })
}

// The lease alone: one holder, none while a change waits or runs, and a
// change that gives up waiting leaves no trace.
func TestAuthorityLease(t *testing.T) {
	ctx := context.Background()
	var l authorityLease
	held, release, err := l.take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := l.take(ctx); !errors.Is(err, errAuthorityLeased) {
		t.Fatalf("second holder: %v", err)
	}
	gone, cancel := context.WithCancel(ctx)
	given := make(chan error, 1)
	go func() { _, err := l.change(gone); given <- err }()
	<-held.Done()
	if !errors.Is(context.Cause(held), errAuthorityChange) {
		t.Fatalf("cause %v", context.Cause(held))
	}
	cancel()
	if err := <-given; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled change: %v", err)
	}
	changed := make(chan func(), 1)
	go func() {
		done, err := l.change(ctx)
		if err != nil {
			t.Error(err)
		}
		changed <- done
	}()
	select {
	case <-changed:
		t.Fatal("changed beside a holder")
	default:
	}
	release()
	done := <-changed
	second, err := l.change(ctx) // changes do not exclude each other
	if err != nil {
		t.Fatal(err)
	}
	done()
	done() // idempotent
	if _, _, err := l.take(ctx); !errors.Is(err, errAuthorityChange) {
		t.Fatalf("holder beside a change: %v", err)
	}
	second()
	held, release, err = l.take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if held.Err() != nil {
		t.Fatal("fresh lease is canceled")
	}
	release()
}

// leaseProbe is a replaced A's roles that try to take the lease in the middle
// of I3, after the successor's install.
type leaseProbe struct {
	r     *Replication
	taken []error
}

func (p *leaseProbe) SeedReplacedA([]record.NormalAuthority, []record.SourceCoverage) error {
	_, release, err := p.r.lease.take(context.Background())
	if err == nil {
		release()
	}
	p.taken = append(p.taken, err)
	return nil
}

func (p *leaseProbe) Trust(record.SelectedRef) error { return nil }

// I3 is one change from the install to its readiness report: no pass starts
// between the successor's install and the seeding of a replaced A. It waits
// for a running pass, and one whose caller gives up changes nothing.
func TestTransitionParticipantTakesLease(t *testing.T) {
	ctx := context.Background()
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptW, ptB)
	r, _ := gatedServing(t, ptW, pred)
	probe := &leaseProbe{r: r}
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{Sequencer: probe, Verifier: probe})
	if err != nil {
		t.Fatal(err)
	}
	inst := transition.Installation{Attempt: id(90), Authority: succ, Predecessors: []record.NormalAuthority{pred}, Promise: ptPromise(id(90), pred, 2),
		Manifests: []record.NormalRef{ptManifest(ptW), ptManifest(ptB)}, Expected: []record.Launch{ptW, ptB, ptA}}
	send := func(ctx context.Context) error {
		_, err := p.Send(ctx, i3(id(90), ptW.Node), ptW, transition.InstallRequest{Installation: &inst})
		return err
	}
	held, release, err := r.lease.take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gone, cancel := context.WithCancel(ctx)
	sent := make(chan error, 1)
	go func() { sent <- send(gone) }()
	select {
	case <-held.Done():
	case err := <-sent:
		t.Fatalf("I3 beside a retention pass: %v", err)
	}
	cancel()
	if err := <-sent; !errors.Is(err, context.Canceled) {
		t.Fatalf("I3 given up: %v", err)
	}
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, pred) || len(probe.taken) != 0 {
		t.Fatal("an I3 given up while waiting changed the node")
	}
	release()
	if err := send(ctx); err != nil {
		t.Fatal(err)
	}
	if len(probe.taken) != 1 || !errors.Is(probe.taken[0], errAuthorityChange) {
		t.Fatalf("lease in the middle of I3: %v", probe.taken)
	}
	if _, release, err = r.lease.take(ctx); err != nil {
		t.Fatalf("lease after I3: %v", err)
	}
	release()
}

// The canceled pass itself says that the authority is changing, whatever its
// step returned; so does one that a promise cancels.
func TestRetentionCanceledPassSaysWhy(t *testing.T) {
	for _, cause := range []error{errAuthorityChange, errAuthorityFloor} {
		f := newGCFixture(t, 8, 7)
		cfg, _ := setup(t)
		cfg.Replication = f.config(t)
		cfg.Replication.Retention.Interval = time.Hour // only the pass below
		cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
		n, err := Start(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = n.Close() })
		installed := make(chan error, 1)
		f.leases.onAcquire = func(ctx context.Context) {
			if cause == errAuthorityFloor {
				installed <- acceptPromise(n)
			} else {
				go func() { installed <- n.repl.Install(testAuthorityValue()) }()
			}
			<-ctx.Done()
		}
		p := n.retention.pass(context.Background())
		if err := <-installed; err != nil {
			t.Fatal(err)
		}
		if !errors.Is(p.err, cause) || !errors.Is(p.err, context.Canceled) {
			t.Errorf("canceled pass: %v, want %v", p.err, cause)
		}
	}
}

// AttachReads keeps passes out until it has uninstalled the authority: the
// read source that fails it runs before that.
func TestAttachReadsHoldsLease(t *testing.T) {
	a := testAuthorityValue()
	r, err := NewReplication(a.Sequencer, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Install(a); err != nil {
		t.Fatal(err)
	}
	var taken error
	if err := r.AttachReads(ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
		_, release, err := r.lease.take(context.Background())
		if err == nil {
			release()
		}
		taken = err
		return sequencer.ReadConfig{}, errInjected
	})); !errors.Is(err, errInjected) || r.Installed() {
		t.Fatalf("attach: %v", err)
	}
	if !errors.Is(taken, errAuthorityChange) {
		t.Fatalf("lease in the middle of AttachReads: %v", taken)
	}
}

// A failed AttachReads uninstalls the authority, so it waits as well.
func TestAttachReadsTakesLease(t *testing.T) {
	a := testAuthorityValue()
	r, err := NewReplication(a.Sequencer, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Install(a); err != nil {
		t.Fatal(err)
	}
	held, release, err := r.lease.take(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	attached := make(chan error, 1)
	go func() {
		attached <- r.AttachReads(ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
			return sequencer.ReadConfig{}, errInjected
		}))
	}()
	select {
	case <-held.Done():
	case err := <-attached:
		t.Fatalf("uninstalled beside a retention pass: %v", err)
	}
	if !r.Installed() {
		t.Fatal("uninstalled before the pass ended")
	}
	release()
	if err := <-attached; !errors.Is(err, errInjected) || r.Installed() {
		t.Fatalf("attach: %v", err)
	}
}

// No pass starts while an Install is at work: the read source runs in the
// middle of it.
func TestInstallHoldsLease(t *testing.T) {
	a := testAuthorityValue()
	r, err := NewReplication(a.Sequencer, nil)
	if err != nil {
		t.Fatal(err)
	}
	var taken []error
	if err := r.AttachReads(ReadSourceFunc(func(record.NormalAuthority) (sequencer.ReadConfig, error) {
		_, release, err := r.lease.take(context.Background())
		if err == nil {
			release()
		}
		taken = append(taken, err)
		return sequencer.ReadConfig{}, errInjected
	})); err != nil {
		t.Fatal(err)
	}
	if err := r.Install(a); !errors.Is(err, errInjected) {
		t.Fatal(err)
	}
	if len(taken) != 1 || !errors.Is(taken[0], errAuthorityChange) {
		t.Fatalf("lease in the middle of Install: %v", taken)
	}
	_, release, err := r.lease.take(context.Background())
	if err != nil {
		t.Fatalf("lease after a failed install: %v", err)
	}
	release()
}

package normalnode

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// checkedCtx runs then once, after its first Err found it alive: what waits
// next passed the entry check.
type checkedCtx struct {
	context.Context
	once sync.Once
	then func()
}

func (c *checkedCtx) Err() error {
	err := c.Context.Err()
	c.once.Do(c.then)
	return err
}

// endsAfterCheck is a context that ends right after the first check of it.
func endsAfterCheck() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	return &checkedCtx{Context: ctx, then: cancel}
}

// prompt waits for what must not wait for the retention pass.
func prompt(t *testing.T, what string, got <-chan error, want error) {
	t.Helper()
	select {
	case err := <-got:
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", what, err, want)
		}
	case <-time.After(gcWait): // what is at fault here never ends, so only a loaded machine felt a shorter wait
		t.Errorf("%s still waits for the pass", what)
	}
}

// Review of fb5, B1: an I3 whose caller gave up while it waited behind another
// I3 never installs, and Answer and V1 keep their deadline meanwhile.
func TestTransitionParticipantCanceledBehindAnotherI3(t *testing.T) {
	ctx := context.Background()
	pred, first, second := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB), ptAuthority(3, ptA, ptB)
	r, g := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	x, y := ptInstallation(id(90), first, pred), ptInstallation(id(91), second, pred)
	send := func(ctx context.Context, inst transition.Installation) error {
		_, err := p.Send(ctx, i3(inst.Attempt, ptB.Node), ptB, transition.InstallRequest{Installation: &inst})
		return err
	}
	held, release, err := r.lease.take(ctx) // step 1: X waits for the pass
	if err != nil {
		t.Fatal(err)
	}
	xDone := make(chan error, 1)
	go func() { xDone <- send(ctx, x) }()
	<-held.Done()

	alive, cancel := context.WithCancel(ctx) // step 2: Y waits behind X
	waits, yDone := make(chan struct{}), make(chan error, 1)
	go func() { yDone <- send(&checkedCtx{Context: alive, then: func() { close(waits) }}, y) }()
	<-waits
	cancel() // step 3: Y's caller gives up
	prompt(t, "canceled I3", yDone, context.Canceled)

	ref := ptManifest(ptB)
	for what, call := range map[string]func(context.Context) error{
		"Answer": func(ctx context.Context) error {
			_, _, err := p.Answer(ctx, i3(x.Attempt, ptB.Node), ptB)
			return err
		},
		"V1": func(ctx context.Context) error {
			_, err := p.Send(ctx, v1(x.Attempt, ptB.Node), ptB, transition.InstallRequest{Serve: &ref})
			return err
		},
	} {
		short, stop := context.WithTimeout(ctx, 50*time.Millisecond)
		defer stop()
		done := make(chan error, 1)
		go func() { done <- call(short) }()
		prompt(t, what, done, context.DeadlineExceeded)
	}

	release() // step 4: the pass ends, X installs
	if err := <-xDone; err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // what still waits would install now
	if _, h, _ := r.InstalledAuthority(); h != ptHash(t, first) {
		t.Error("the canceled I3 installed over the one that was answered")
	}
	if _, err := p.Send(ctx, v1(x.Attempt, ptB.Node), ptB, transition.InstallRequest{Serve: &ref}); err != nil || !g.ServingReady(first.Closure, ptHash(t, first)) {
		t.Errorf("V1 of the installed attempt: %v", err)
	}
}

// A change that waits for a pass is visible while it waits, and only then.
func TestRetentionObservesWaitingChange(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	var once sync.Once
	entered, hung := make(chan struct{}), make(chan struct{})
	f.leases.onAcquire = func(context.Context) { once.Do(func() { close(entered); <-hung }) }
	n := f.start(t)
	<-entered
	if o, _ := n.RetentionObservation(); o.ChangesWaiting != 0 {
		t.Errorf("%d changes wait before any began", o.ChangesWaiting)
	}
	installed := make(chan error, 1)
	go func() { installed <- n.repl.Install(testAuthorityValue()) }()
	seen := false
	for end := time.Now().Add(gcWait); !seen && time.Now().Before(end); time.Sleep(time.Millisecond) { // what is at fault here never ends, so only a loaded machine felt a shorter wait
		o, _ := n.RetentionObservation()
		seen = o.ChangesWaiting == 1
	}
	if !seen {
		t.Error("the waiting Install is not reported")
	}
	close(hung)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	if o, _ := n.RetentionObservation(); o.ChangesWaiting != 0 {
		t.Errorf("%d changes still wait", o.ChangesWaiting)
	}
}

// A leaser whose Release hangs holds an Install up only for ReleaseTimeout.
// The pass reports it, and a lease that may still be held lets nothing go.
func TestRetentionReleaseIsBounded(t *testing.T) {
	f := newGCFixture(t, 8, 7)
	stop, entered := make(chan struct{}), make(chan struct{}, 1)
	f.leases.onRelease = func(ctx context.Context) error {
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-stop:
			return errInjected
		}
	}
	cfg, _ := setup(t)
	cfg.Replication = f.config(t)
	cfg.Replication.Retention.ReleaseTimeout = 50 * time.Millisecond
	cfg.Replication.AuthorityFile = writeAuthority(t, cfg, id(1), 0o600)
	n, err := Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = n.Close() })
	<-entered
	installed := make(chan error, 1)
	go func() { installed <- n.repl.Install(testAuthorityValue()) }()
	prompt(t, "Install beside a hung Release", installed, nil)
	close(stop)
	waitGC(t, n, func(o RetentionObservation) bool { return o.Passes > 0 && o.Err != nil })
	morePasses(t, n, 3)
	f.wantIntact("a lease that may still be held")
}

// Every wait of I3 looks at the context again, also when the wait succeeded:
// the participant's lock, the change of the lease and Replication's lock.
func TestAuthorityChangeRechecksContext(t *testing.T) {
	pred, succ := ptAuthority(1, ptA, ptB), ptAuthority(2, ptA, ptB)
	r, _ := gatedServing(t, ptB, pred)
	p, err := NewTransitionParticipant(r, TransitionParticipantConfig{})
	if err != nil {
		t.Fatal(err)
	}
	inst := ptInstallation(id(90), succ, pred)
	unchanged := func(what string) {
		t.Helper()
		if _, h, _ := r.InstalledAuthority(); h != ptHash(t, pred) {
			t.Fatalf("%s: a canceled I3 installed", what)
		}
		_, release, err := r.lease.take(context.Background())
		if err != nil {
			t.Fatalf("%s: left a change behind: %v", what, err)
		}
		release()
	}
	for range 50 { // the lock is free and the context has ended: either may win
		if _, err := p.Send(endsAfterCheck(), i3(id(90), ptB.Node), ptB, transition.InstallRequest{Installation: &inst}); !errors.Is(err, context.Canceled) {
			t.Fatalf("I3: %v", err)
		}
		if _, _, err := p.Answer(endsAfterCheck(), i3(id(90), ptB.Node), ptB); !errors.Is(err, context.Canceled) {
			t.Fatalf("Answer: %v", err)
		}
	}
	unchanged("participant lock")

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.lease.change(gone); !errors.Is(err, context.Canceled) {
		t.Fatalf("change without a pass: %v", err)
	}
	unchanged("change without a pass")
	for range 50 { // the pass has ended and so has the context
		_, release, err := r.lease.take(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		ended := make(chan struct{})
		ctx, cancel := context.WithCancel(context.Background())
		r.lease.mu.Lock()
		r.lease.holder.cancel = func(error) { cancel(); release(); close(ended) }
		r.lease.mu.Unlock()
		_, err = r.lease.change(ctx)
		<-ended
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("change after a pass: %v", err)
		}
	}
	unchanged("change after a pass")

	before := r.generation
	if err := (&replicationAuthz{ctx: gone, r: r}).Install(succ); !errors.Is(err, context.Canceled) || r.generation != before {
		t.Fatalf("install after Replication's lock: %v", err)
	}
	unchanged("Replication's lock")
}

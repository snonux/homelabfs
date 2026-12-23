package promise

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/coord"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// blockingGrants blocks every GetGrant until release is closed, then answers
// from inner.
type blockingGrants struct {
	inner   *grants
	entered chan struct{}
	release chan struct{}
}

func (b *blockingGrants) GetGrant(ctx context.Context, v fsapi.UUID) (coord.Allocation, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.release
	return b.inner.GetGrant(ctx, v)
}

func counterFloored(t *testing.T) (*Store, *grants) {
	g := noGrants()
	g.set(vol1, id(0x50), 9, 9)
	return openReady(t, newSim(t, 0, 1), g, vol1), g
}

func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("%s BLOCKED while Promise waits in GetGrant", what)
	}
}

// TestClosedDoesNotBlockOnGrantRead is review round 1's BLOCKING case: a
// counter-floor Promise waiting on etcd must not stall Closed, Floor or a
// Startup of another volume.
func TestClosedDoesNotBlockOnGrantRead(t *testing.T) {
	s, g := counterFloored(t)
	pred := authority(5, vol1)
	b := &blockingGrants{inner: g, entered: make(chan struct{}, 1), release: make(chan struct{})}
	res := make(chan Result, 1)
	go func() {
		r, _ := s.Promise(context.Background(), pred, promiseFor(t, pred, 9, 9, 9, 1), b)
		res <- r
	}()
	<-b.entered
	within(t, "Closed", func() {
		if err := s.Closed(pred); !errors.Is(err, ErrClosed) {
			t.Errorf("Closed: %v", err)
		}
	})
	within(t, "Floor", func() { _, _ = s.Floor(l1) })
	within(t, "Startup", func() { _, _ = s.Startup(context.Background(), Lineage{cluster1, gen1, vol2}, nil, noGrants()) })
	close(b.release)
	if r := <-res; r.Outcome != Accepted {
		t.Fatalf("promise after grant read: %v", r.Outcome)
	}
}

// TestOnChange: the hook runs before the promise is answered and sees the new
// floor without blocking, also when a failed write closes everything. A caller
// that gave up before the decision changes nothing, so the hook does not run. It
// is bound once.
func TestOnChange(t *testing.T) {
	root := &syncHook{Root: newSim(t, 0, 1), hook: func() {}}
	s := openReady(t, root, noGrants(), vol1)
	pred := authority(5, vol1)
	var seen []error
	if err := s.OnChange(func() { seen = append(seen, s.Closed(pred)) }); err != nil {
		t.Fatal(err)
	}
	if s.OnChange(nil) == nil || s.OnChange(func() {}) == nil {
		t.Fatal("absent or second hook accepted")
	}
	within(t, "Promise", func() { mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted) })
	if len(seen) != 1 || !errors.Is(seen[0], ErrClosed) {
		t.Fatalf("after a promise: %v", seen)
	}
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Duplicate) // no change
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Promise(gone, pred, promiseFor(t, pred, 8, 7, 7, 1), nil); !errors.Is(err, context.Canceled) || errors.Is(err, ErrFailed) {
		t.Fatalf("a caller that gave up: %v", err)
	}
	if len(seen) != 1 {
		t.Fatalf("after a caller that gave up: %v", seen)
	}
	root.fail = errors.New("disk fault")
	if _, err := s.Promise(context.Background(), pred, promiseFor(t, pred, 8, 7, 7, 1), nil); !errors.Is(err, ErrFailed) {
		t.Fatalf("failed write: %v", err)
	}
	if len(seen) != 2 || !errors.Is(seen[1], ErrFailed) {
		t.Fatalf("after a failed write: %v", seen)
	}
}

// TestPromiseRechecksFloorAfterGrantRead: the floor rises while the grant
// read is in flight; the promise is decided again and superseded.
func TestPromiseRechecksFloorAfterGrantRead(t *testing.T) {
	s, g := counterFloored(t)
	pred := authority(5, vol1)
	b := &blockingGrants{inner: g, entered: make(chan struct{}, 1), release: make(chan struct{})}
	res := make(chan Result, 1)
	go func() {
		r, _ := s.Promise(context.Background(), pred, promiseFor(t, pred, 9, 9, 9, 1), b)
		res <- r
	}()
	<-b.entered
	higher := noGrants()
	higher.set(vol1, id(0x52), 10, 10)
	within(t, "Startup raise", func() {
		if st, err := s.Startup(context.Background(), l1, nil, higher); err != nil || st != StartupRecoveryOnly {
			t.Errorf("concurrent raise: %v %v", st, err)
		}
	})
	close(b.release)
	r := <-res
	if r.Outcome != Superseded || r.Epoch != 10 {
		t.Fatalf("promise over a raised floor: %v (%d,%d)", r.Outcome, r.Epoch, r.Term)
	}
	if f, _ := s.Floor(l1); f.Promise != nil {
		t.Fatal("promise written over a raised floor")
	}
}

// TestStartupRechecksAfterGrantRead: the volume is quarantined while a
// Startup waits in GetGrant; that Startup must not complete the floor.
func TestStartupRechecksAfterGrantRead(t *testing.T) {
	pred := authority(5, vol1)
	s := openReady(t, newSim(t, 0, 1), noGrants(), vol1)
	mustPromise(t, s, pred, promiseFor(t, pred, 9, 6, 6, 1), nil, Accepted)
	s2, err := Open(context.Background(), s.root, cfg)
	if err != nil {
		t.Fatal(err)
	}
	b := &blockingGrants{inner: noGrants(), entered: make(chan struct{}, 1), release: make(chan struct{})}
	res := make(chan StartupState, 1)
	go func() {
		st, _ := s2.Startup(context.Background(), l1, nil, b)
		res <- st
	}()
	<-b.entered
	within(t, "quarantining Startup", func() {
		_, _ = s2.Startup(context.Background(), l1, []record.TransitionPromise{promiseFor(t, pred, 9, 7, 7, 1)}, noGrants())
	})
	close(b.release)
	if st := <-res; st != StartupQuarantined {
		t.Fatalf("startup after concurrent quarantine: %v", st)
	}
	if err := s2.Closed(authority(6, vol1)); !isQuarantined(err) {
		t.Fatalf("closed: %v", err)
	}
}

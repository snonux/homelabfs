package registry

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"testing"

	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/vfs"
)

var errCrash = errors.New("simulated crash")

// crashClock counts sync boundaries (file Sync, DataSync and SyncDir) of
// every wrapped filesystem and kills the process view after the n-th one:
// that operation completes, every later operation fails.
type crashClock struct {
	mu    sync.Mutex
	n     int
	count int
	dead  bool
}

func (c *crashClock) boundary() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return errCrash
	}
	c.count++
	if c.n > 0 && c.count == c.n {
		c.dead = true
	}
	return nil
}

func (c *crashClock) alive() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return errCrash
	}
	return nil
}

type crashFS struct {
	fs    vfs.FS
	clock *crashClock
}

type crashFile struct {
	vfs.File
	clock *crashClock
}

func (f crashFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := f.clock.alive(); err != nil {
		return nil, err
	}
	file, err := f.fs.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return crashFile{File: file, clock: f.clock}, nil
}

func (f crashFS) Rename(ctx context.Context, a, b string) error {
	if err := f.clock.alive(); err != nil {
		return err
	}
	return f.fs.Rename(ctx, a, b)
}

func (f crashFS) Unlink(ctx context.Context, name string) error {
	if err := f.clock.alive(); err != nil {
		return err
	}
	return f.fs.Unlink(ctx, name)
}

func (f crashFS) Mkdir(ctx context.Context, name string, perm fs.FileMode) error {
	if err := f.clock.alive(); err != nil {
		return err
	}
	return f.fs.Mkdir(ctx, name, perm)
}

func (f crashFS) SyncDir(ctx context.Context, name string) error {
	if err := f.clock.alive(); err != nil {
		return err
	}
	if err := f.fs.SyncDir(ctx, name); err != nil {
		return err
	}
	return f.clock.boundary()
}

func (f crashFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.clock.alive(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, off)
}

func (f crashFile) Sync(ctx context.Context) error {
	if err := f.clock.alive(); err != nil {
		return err
	}
	if err := f.File.Sync(ctx); err != nil {
		return err
	}
	return f.clock.boundary()
}

func (f crashFile) DataSync(ctx context.Context) error { return f.Sync(ctx) }

type simPair struct {
	host, audit *vfs.Simulator
}

func newSimPair(t *testing.T, cfg vfs.Config) simPair {
	t.Helper()
	h, err := vfs.NewSimulator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Seed++
	a, err := vfs.NewSimulator(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return simPair{host: h, audit: a}
}

func (s simPair) world(t *testing.T, clock *crashClock) *world {
	return newWorld(t, NewVFSStore(crashFS{fs: s.host, clock: clock}), NewVFSStore(crashFS{fs: s.audit, clock: clock}))
}

func (s simPair) crash() {
	s.host.Crash()
	s.audit.Crash()
}

// TestCrashAtEverySyncBoundary enrolls and publishes one INTENT on the
// simulator, crashing after every sync boundary in turn and under each loss
// mode. After the crash the registry reopens to exactly the old or the new
// record (a pending CAS reconciles forward only), never a lower frontier, and
// the identical retry then succeeds.
func TestCrashAtEverySyncBoundary(t *testing.T) {
	modes := []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Random}
	for _, mode := range modes {
		for seed := uint64(1); seed <= 3; seed++ {
			if mode != vfs.Random && seed > 1 {
				continue
			}
			cfg := vfs.Config{Seed: seed, DataLoss: mode, NamespaceLoss: mode}
			t.Run(fmt.Sprintf("mode%d/seed%d/enroll", mode, seed), func(t *testing.T) { crashEnroll(t, cfg) })
			t.Run(fmt.Sprintf("mode%d/seed%d/cas", mode, seed), func(t *testing.T) { crashCAS(t, cfg) })
		}
	}
}

func crashEnroll(t *testing.T, cfg vfs.Config) {
	for n := 1; ; n++ {
		sims := newSimPair(t, cfg)
		clock := &crashClock{n: n}
		w := sims.world(t, clock)
		_, err := Enroll(t.Context(), w.config(), genesis(), guard(1))
		if err == nil && clock.alive() == nil {
			if n < 10 {
				t.Fatalf("enrollment crossed only %d sync boundaries", n-1)
			}
			return
		}
		sims.crash()
		w = sims.world(t, &crashClock{})
		r, err := w.open()
		switch {
		case errors.Is(err, ErrNotEnrolled):
			if _, err := Enroll(t.Context(), w.config(), genesis(), guard(1)); err != nil {
				t.Fatalf("boundary %d: re-enroll: %v", n, err)
			}
		case err != nil:
			t.Fatalf("boundary %d: open: %v", n, err)
		default:
			reconcileTo(t, r, n, 1)
		}
	}
}

func reconcileTo(t *testing.T, r *Registry, n int, revisions ...uint64) em.Control {
	t.Helper()
	if _, _, err := r.Current(); errors.Is(err, ErrPending) {
		if err := r.Reconcile(t.Context()); err != nil {
			t.Fatalf("boundary %d: reconcile: %v", n, err)
		}
	}
	c, _, err := r.Current()
	if err != nil {
		t.Fatalf("boundary %d: current: %v", n, err)
	}
	for _, rev := range revisions {
		if c.Revision == rev {
			return c
		}
	}
	t.Fatalf("boundary %d: revision %d, want one of %v", n, c.Revision, revisions)
	return c
}

func crashCAS(t *testing.T, cfg vfs.Config) {
	for n := 1; ; n++ {
		sims := newSimPair(t, cfg)
		clock := &crashClock{}
		w := sims.world(t, clock)
		r := w.enroll()
		c, ref := current(t, r)
		p := w.intent(c, ref, 0x03, 0x23).proposal
		clock.mu.Lock()
		clock.n, clock.count = n, 0
		clock.mu.Unlock()
		_, err := r.CAS(t.Context(), p)
		if err == nil && clock.alive() == nil {
			if n < 12 {
				t.Fatalf("CAS crossed only %d sync boundaries", n-1)
			}
			return
		}
		sims.crash()
		w = sims.world(t, &crashClock{})
		w.boot = 0x64 // a new host boot after the crash
		r, err = w.open()
		if err != nil {
			t.Fatalf("boundary %d: open: %v", n, err)
		}
		reconcileTo(t, r, n, 1, 2)
		got, err := r.CAS(t.Context(), p)
		if err != nil {
			t.Fatalf("boundary %d: retry: %v", n, err)
		}
		c, cref := current(t, r)
		if c.Revision != 2 || cref != got {
			t.Fatalf("boundary %d: after retry revision %d", n, c.Revision)
		}
		if _, err := w.open(); err != nil {
			t.Fatalf("boundary %d: reopen after retry: %v", n, err)
		}
	}
}

package promise

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

var errCrash = errors.New("injected crash")

// crashFS crashes the simulator at the armed mutating operation (Open, WriteAt,
// Truncate, Sync, Rename, Unlink, Mkdir, SyncDir): that operation and every
// later one fail, as if the process died there. With endOnly only the process
// dies: the disk keeps what a later power cut may still take.
type crashFS struct {
	*vfs.Simulator
	at, n   int
	fired   bool
	endOnly bool
}

func (c *crashFS) step() error {
	if c.fired {
		return errCrash
	}
	if c.at == 0 {
		return nil
	}
	c.n++
	if c.n == c.at {
		c.fired = true
		if !c.endOnly {
			c.Crash()
		}
		return errCrash
	}
	return nil
}

func (c *crashFS) Open(ctx context.Context, name string, flag int, perm fs.FileMode) (vfs.File, error) {
	if err := c.step(); err != nil {
		return nil, err
	}
	f, err := c.Simulator.Open(ctx, name, flag, perm)
	if err != nil {
		return nil, err
	}
	return &crashFile{File: f, c: c}, nil
}
func (c *crashFS) Rename(ctx context.Context, a, b string) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.Rename(ctx, a, b)
}
func (c *crashFS) Unlink(ctx context.Context, a string) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.Unlink(ctx, a)
}
func (c *crashFS) Mkdir(ctx context.Context, a string, p fs.FileMode) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.Mkdir(ctx, a, p)
}
func (c *crashFS) SyncDir(ctx context.Context, a string) error {
	if err := c.step(); err != nil {
		return err
	}
	return c.Simulator.SyncDir(ctx, a)
}

type crashFile struct {
	vfs.File
	c *crashFS
}

func (f *crashFile) WriteAt(ctx context.Context, p []byte, off int64) (int, error) {
	if err := f.c.step(); err != nil {
		return 0, err
	}
	return f.File.WriteAt(ctx, p, off)
}
func (f *crashFile) Truncate(ctx context.Context, n int64) error {
	if err := f.c.step(); err != nil {
		return err
	}
	return f.File.Truncate(ctx, n)
}
func (f *crashFile) Sync(ctx context.Context) error {
	if err := f.c.step(); err != nil {
		return err
	}
	return f.File.Sync(ctx)
}
func (f *crashFile) DataSync(ctx context.Context) error { return f.Sync(ctx) }

var lossModes = []vfs.LossMode{vfs.Lose, vfs.Keep, vfs.Tear, vfs.Random}

// crashEvery runs op against a fresh setup with a crash at every mutating
// operation in turn, until op completes. check sees the restarted store and
// whether op was acknowledged.
func crashEvery(t *testing.T, setup func(t *testing.T, c *crashFS) *Store, op func(*Store) (bool, error), check func(t *testing.T, s *Store, acked bool)) {
	for _, mode := range lossModes {
		for seed := uint64(1); seed <= 4; seed++ {
			for at := 1; ; at++ {
				name := fmt.Sprintf("mode%d/seed%d/at%d", mode, seed, at)
				c := &crashFS{Simulator: newSim(t, mode, seed)}
				s := setup(t, c)
				c.at, c.n = at, 0
				acked, err := op(s)
				if !c.fired {
					if err != nil || !acked {
						t.Fatalf("%s: uncrashed op failed: %v", name, err)
					}
				} else if acked {
					t.Fatalf("%s: acknowledged although the crash fired first", name)
				}
				c.at, c.fired = 0, false
				s2, err := Open(context.Background(), c, cfg)
				if err != nil {
					t.Fatalf("%s: reopen: %v", name, err)
				}
				t.Run(name, func(t *testing.T) { check(t, s2, acked) })
				if !c.fired && acked {
					if at < 3 {
						t.Fatalf("%s: op completed with only %d mutating steps", name, at)
					}
					break
				}
			}
		}
	}
}

// TestCrashAtEverySyncBoundary: the floor after any crash is the old or the
// new promise, never lower and never quarantined; an acknowledged promise is
// always durable; a retry is idempotent; the old epoch is always refused.
func TestCrashAtEverySyncBoundary(t *testing.T) {
	pred0 := authority(4, vol1, vol2)
	pred := authority(6, vol1, vol2)
	first := promiseFor(t, pred0, 7, 6, 6, 1)
	next := promiseFor(t, pred, 9, 8, 8, 2)
	setup := func(t *testing.T, c *crashFS) *Store {
		s := openReady(t, c, noGrants(), vol1, vol2)
		mustPromise(t, s, pred0, first, nil, Accepted)
		return s
	}
	op := func(s *Store) (bool, error) {
		r, err := s.Promise(context.Background(), pred, next, nil)
		return err == nil && r.Outcome == Accepted, err
	}
	check := func(t *testing.T, s *Store, acked bool) {
		for _, v := range []([16]byte){vol1, vol2} {
			if st, err := s.Startup(context.Background(), Lineage{cluster1, gen1, v}, nil, noGrants()); err != nil || st != StartupReady {
				t.Fatalf("startup %v: %v %v", v, st, err)
			}
			e, term := effective(t, s, v)
			if (e != 6 || term != 6) && (e != 8 || term != 8) {
				t.Fatalf("floor (%d,%d)", e, term)
			}
			if acked && e != 8 {
				t.Fatalf("acknowledged promise lost on %v", v)
			}
		}
		if err := s.Closed(pred0); !errors.Is(err, ErrClosed) {
			t.Fatalf("old epoch admitted: %v", err)
		}
		mustPromise(t, s, pred0, promiseFor(t, pred0, 5, 5, 5, 1), nil, Superseded)
		r, err := s.Promise(context.Background(), pred, next, nil)
		if err != nil || r.Outcome != Accepted && r.Outcome != Duplicate || acked && r.Outcome != Duplicate {
			t.Fatalf("retry: %v %v", r.Outcome, err)
		}
		if err := s.Closed(pred); !errors.Is(err, ErrClosed) {
			t.Fatalf("closed predecessor admitted after retry: %v", err)
		}
	}
	crashEvery(t, setup, op, check)
}

// TestCrashFirstPromise covers directory creation on an empty root.
func TestCrashFirstPromise(t *testing.T) {
	pred := authority(4, vol1)
	p := promiseFor(t, pred, 7, 6, 6, 1)
	setup := func(t *testing.T, c *crashFS) *Store { return openReady(t, c, noGrants(), vol1) }
	op := func(s *Store) (bool, error) {
		r, err := s.Promise(context.Background(), pred, p, nil)
		return err == nil && r.Outcome == Accepted, err
	}
	check := func(t *testing.T, s *Store, acked bool) {
		if st, err := s.Startup(context.Background(), l1, nil, noGrants()); err != nil || st != StartupReady {
			t.Fatalf("startup %v %v", st, err)
		}
		e, _ := effective(t, s, vol1)
		if acked && e != 6 || e != 0 && e != 6 {
			t.Fatalf("floor epoch %d", e)
		}
		r, err := s.Promise(context.Background(), pred, p, nil)
		if err != nil || r.Outcome != Accepted && r.Outcome != Duplicate {
			t.Fatalf("retry %v %v", r.Outcome, err)
		}
	}
	crashEvery(t, setup, op, check)
}

// TestCrashCounterFloor crashes while startup writes a counter floor.
func TestCrashCounterFloor(t *testing.T) {
	pred := authority(4, vol1)
	g := noGrants()
	g.set(vol1, id(0x50), 9, 9)
	setup := func(t *testing.T, c *crashFS) *Store {
		s, err := Open(context.Background(), c, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	op := func(s *Store) (bool, error) {
		st, err := s.Startup(context.Background(), l1, nil, g)
		return err == nil && st == StartupRecoveryOnly, err
	}
	check := func(t *testing.T, s *Store, acked bool) {
		st, err := s.Startup(context.Background(), l1, nil, g)
		// An unacknowledged counter file may still be durable (Ready).
		if err != nil || st != StartupRecoveryOnly && st != StartupReady {
			t.Fatalf("restart startup %v %v", st, err)
		}
		if e, term := effective(t, s, vol1); e != 9 || term != 9 {
			t.Fatalf("floor (%d,%d)", e, term)
		}
		if err := s.Closed(pred); !errors.Is(err, ErrClosed) {
			t.Fatalf("old authority admitted: %v", err)
		}
	}
	crashEvery(t, setup, op, check)
}

package activation

import (
	"context"
	"errors"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

var errCrash = errors.New("simulated crash")

// crashClock counts every durable write of every wrapped store. At the
// n-th write the process dies: with after=false that write is lost, with
// after=true it completes and its acknowledgement is lost. Every later
// operation fails until the world is rebuilt.
type crashClock struct {
	mu    sync.Mutex
	n     int
	after bool
	count int
	dead  bool
}

func (c *crashClock) write(op func() error) error {
	c.mu.Lock()
	if c.dead {
		c.mu.Unlock()
		return errCrash
	}
	c.count++
	hit := c.count == c.n
	if hit {
		c.dead = true
	}
	c.mu.Unlock()
	if hit && !c.after {
		return errCrash
	}
	if err := op(); err != nil {
		return err
	}
	if hit {
		return errCrash
	}
	return nil
}

func (c *crashClock) read() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead {
		return errCrash
	}
	return nil
}

type crashStore struct {
	s     registry.Store
	clock *crashClock
}

func (s crashStore) CreateObject(ctx context.Context, ref em.ObjectRef, b []byte) error {
	return s.clock.write(func() error { return s.s.CreateObject(ctx, ref, b) })
}

func (s crashStore) ReadObject(ctx context.Context, ref em.ObjectRef) ([]byte, error) {
	if err := s.clock.read(); err != nil {
		return nil, err
	}
	return s.s.ReadObject(ctx, ref)
}

func (s crashStore) ReadPointer(ctx context.Context, name string) ([]byte, error) {
	if err := s.clock.read(); err != nil {
		return nil, err
	}
	return s.s.ReadPointer(ctx, name)
}

func (s crashStore) ReplacePointer(ctx context.Context, name string, b []byte) error {
	return s.clock.write(func() error { return s.s.ReplacePointer(ctx, name, b) })
}

type crashSteps struct {
	s     StepStore
	clock *crashClock
}

func (s crashSteps) Load(ctx context.Context, tr em.UUID) (Record, error) {
	if err := s.clock.read(); err != nil {
		return Record{}, err
	}
	return s.s.Load(ctx, tr)
}

func (s crashSteps) Save(ctx context.Context, r Record) error {
	return s.clock.write(func() error { return s.s.Save(ctx, r) })
}

type crashMirror struct {
	m     Mirror
	clock *crashClock
}

func (m crashMirror) InstallMirror(ctx context.Context, p em.Plan, ref em.ObjectRef) error {
	return m.clock.write(func() error { return m.m.InstallMirror(ctx, p, ref) })
}

type crashLocal struct {
	l     LocalDurable
	clock *crashClock
}

func (l crashLocal) SyncImports(ctx context.Context, im Imports) error {
	return l.clock.write(func() error { return l.l.SyncImports(ctx, im) })
}

type crashActivator struct {
	a     Activator
	clock *crashClock
}

func (a crashActivator) Activate(ctx context.Context, tr em.UUID, sel []em.ObjectRef) error {
	return a.clock.write(func() error { return a.a.Activate(ctx, tr, sel) })
}

// crashRun applies req in a world whose writes die at write n, then
// rebuilds the process from the surviving stores and repeats the identical
// apply. It reports whether the crash fired.
func crashRun(t *testing.T, n int, after bool) (*world, bool) {
	t.Helper()
	w := newWorld(t)
	req, _ := w.request()
	clock := &crashClock{n: n, after: after}
	cfg := w.config()
	reg, err := registry.Open(t.Context(), w.registryConfig(crashStore{w.host, clock}, crashStore{w.audit, clock}))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Registry, cfg.Objects = reg, crashStore{w.host, clock}
	cfg.Steps = crashSteps{w.steps, clock}
	cfg.Mirror = crashMirror{w.policy, clock}
	cfg.Local = crashLocal{w.local, clock}
	cfg.Activator = crashActivator{w.activator, clock}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Apply(t.Context(), req)
	if err != nil && !errors.Is(err, errCrash) {
		t.Fatalf("crash %d/%v: unexpected error %v", n, after, err)
	}
	// Restart: a new process opens the registry from the surviving stores.
	reg, err = registry.Open(t.Context(), w.registryConfig(w.host, w.audit))
	if err != nil {
		t.Fatalf("crash %d/%v: reopen: %v", n, after, err)
	}
	w.reg = reg
	if !clock.dead {
		return w, false
	}
	if _, err := w.controller().Apply(t.Context(), req); err != nil {
		t.Fatalf("crash %d/%v: identical retry after restart: %v", n, after, err)
	}
	return w, true
}

// TestE01CrashAtEveryStepResumes crashes before and after every durable
// write of the whole activation and checks that the identical retry
// resumes the same attempt to the same final record.
func TestE01CrashAtEveryStepResumes(t *testing.T) {
	ref := newWorld(t)
	req, plan := ref.request()
	if _, err := ref.controller().Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	_, want := ref.current()
	crashes := 0
	for _, after := range []bool{false, true} {
		for n := 1; ; n++ {
			w, crashed := crashRun(t, n, after)
			c, got := w.current()
			if got != want || c.Transition != plan.Transition || c.Phase != em.PhaseEmergencyActive {
				t.Fatalf("crash %d/%v: final control %x phase %d, want %x", n, after, got.SHA256[:4], c.Phase, want.SHA256[:4])
			}
			if w.policy.installs != 1 || len(w.local.syncs) != 1 || len(w.activator.activated) != 1 {
				t.Fatalf("crash %d/%v: installs %d syncs %d activations %d", n, after,
					w.policy.installs, len(w.local.syncs), len(w.activator.activated))
			}
			if !crashed {
				break
			}
			crashes++
		}
	}
	if crashes < 20 {
		t.Fatalf("only %d crash points exercised", crashes)
	}
}

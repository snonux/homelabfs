package recovery_test

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery"
)

func inventoryConfig(w *world, h *harness, hints recovery.Hints) recovery.Config {
	return recovery.Config{Cluster: w.authority.Cluster, Closure: w.authority.Closure, Previous: w.previous(), Successor: w.current(), Attempt: uid(0xda),
		Admitted: w.authority.Admitted, Hints: hints, Observed: func() record.Time { return record.Time{Seconds: 3} },
		Excluder: h.excl, Discovery: h.disc, Disk: h.disk, Sequencer: h.seq, Frontend: frontend{w}, Store: store{w}}
}

func TestRestartInventoryAfterEveryExclusion(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{Pointer: &recovery.Pointer{Authority: w.hash, Sequencer: nodeC, Partner: nodeB}}
	h := w.harness(hints)
	delete(h.excl.reach, nodeA)
	h.excl.local = false
	cfg := inventoryConfig(w, h, hints)
	trouble := errors.New("second inventory unavailable")
	calls := 0
	cfg.ListStreams = func(context.Context) ([]record.OriginStream, error) {
		calls++
		if calls == 2 {
			return nil, trouble
		}
		return []record.OriginStream{w.stream}, nil
	}
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := m.Run(w.ctx); err != nil || s.Phase != recovery.Excluding || calls != 0 {
		t.Fatalf("before exclusion: %v %v %d", s, err, calls)
	}
	h.excl.local = true
	if s, err := m.Run(w.ctx); err != nil || s.Phase != recovery.Discovering || calls != 1 {
		t.Fatalf("first pass: %v %v %d", s, err, calls)
	}
	h.excl.reach[nodeA] = w.authority.Sequencer
	if s, err := m.Run(w.ctx); !errors.Is(err, trouble) || s.Phase != recovery.LocalVerify || s.RecoveryReady || calls != 2 || contains(w.log, "reconcile") {
		t.Fatalf("after exclusion at A: %v %v %d %v", s, err, calls, w.log)
	}
	if s, err := m.Run(w.ctx); err != nil || s.Phase != recovery.Serving || calls != 3 {
		t.Fatalf("retry: %v %v %d", s, err, calls)
	}
}

func TestRestartInventoryInvalid(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{Pointer: w.pointer()}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	wrong := w.stream
	wrong.Origin = nodeA
	for _, streams := range [][]record.OriginStream{nil, {wrong}, {w.stream, w.stream}} {
		cfg.ListStreams = func(context.Context) ([]record.OriginStream, error) { return streams, nil }
		m, err := recovery.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if s, err := m.Run(w.ctx); err == nil || s.Phase != recovery.LocalVerify || s.RecoveryReady || contains(w.log, "scan") {
			t.Fatalf("%v: %v %v %v", streams, s, err, w.log)
		}
	}
	cfg.Streams = []record.OriginStream{w.stream}
	if _, err := recovery.New(cfg); err == nil {
		t.Fatal("accepted both static and disk inventory")
	}
}

func TestRestartInventoryOtherEpoch(t *testing.T) {
	w := newWorld(t)
	w.crash()
	hints := recovery.Hints{Candidate: &w.authority, Pointer: w.pointer()}
	h := w.harness(hints)
	cfg := inventoryConfig(w, h, hints)
	wrong := w.stream
	wrong.Epoch++
	cfg.ListStreams = func(context.Context) ([]record.OriginStream, error) { return []record.OriginStream{wrong}, nil }
	m, err := recovery.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if s, err := m.Run(w.ctx); err == nil || s.Phase != recovery.LocalVerify || s.RecoveryReady || contains(w.log, "scan") {
		t.Fatalf("foreign epoch accepted: %v %v %v", s, err, w.log)
	}
}

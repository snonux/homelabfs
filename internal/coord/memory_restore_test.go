package coord

import (
	"errors"
	"testing"
	"time"
)

// The test-only revision-restore hook (SN11, S02): an etcd snapshot restore
// to an older revision while every client stays connected. The keyspace and
// the revision roll back, open watches end, and the next allocation reissues
// the epoch and the store revision of the first one after the snapshot.
func TestMemoryRestoreRevisionRollsBackKeyspace(t *testing.T) {
	memory, op, ctl, daemon := restoreFixture(t)
	ctx := t.Context()
	s, err := op.PutPolicy(ctx, 0, policy(op.cluster))
	if err != nil {
		t.Fatal(err)
	}
	r0 := memory.SaveRevision()
	if r0.Revision() != s.Revision {
		t.Fatalf("saved revision %d, want %d", r0.Revision(), s.Revision)
	}
	req := Request{Volume: id(5), Owner: id(3), Incarnation: id(9), PolicyRevision: s.Revision}
	first, err := ctl.Allocate(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	watch, err := daemon.WatchPolicy(ctx, s.WatchRevision)
	if err != nil {
		t.Fatal(err)
	}
	if err := memory.RestoreRevision(r0); err != nil {
		t.Fatal(err)
	}
	if ev, ok := nextEvent(watch, 5*time.Second); !ok || !errors.Is(ev.Err, ErrCompacted) {
		t.Fatalf("watch across the restore: %+v (received %v)", ev, ok)
	}
	if _, err := daemon.GetGrant(ctx, req.Volume); !errors.Is(err, ErrNotFound) {
		t.Fatalf("grant after the restore: %v", err)
	}
	if got, err := daemon.GetPolicy(ctx); err != nil || got.Revision != s.Revision {
		t.Fatalf("policy after the restore: %+v %v", got, err)
	}
	again, err := ctl.Allocate(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	h, g := first.Grant.History, again.Grant.History
	if again.Revision != first.Revision || g.Epoch != h.Epoch || g.CoordinatorTerm != h.CoordinatorTerm || g.Configuration == h.Configuration {
		t.Fatalf("reissued %+v at %d, first %+v at %d", g, again.Revision, h, first.Revision)
	}
}

// The restored history is the copy's: a watch from R0 replays nothing that
// was committed after R0 and then sees the next commit at R0+1.
func TestMemoryRestoreRevisionRollsBackHistory(t *testing.T) {
	memory, op, _, daemon := restoreFixture(t)
	ctx := t.Context()
	p := policy(op.cluster)
	s, err := op.PutPolicy(ctx, 0, p)
	if err != nil {
		t.Fatal(err)
	}
	r0 := memory.SaveRevision()
	p.Registry.Revision++
	if _, err := op.PutPolicy(ctx, s.Revision, p); err != nil {
		t.Fatal(err)
	}
	if err := memory.RestoreRevision(r0); err != nil {
		t.Fatal(err)
	}
	watch, err := daemon.WatchPolicy(ctx, s.WatchRevision)
	if err != nil {
		t.Fatal(err)
	}
	if ev, ok := nextEvent(watch, 100*time.Millisecond); ok {
		t.Fatalf("watch from R0 replayed a commit after R0: %+v", ev)
	}
	if _, err := op.PutPolicy(ctx, s.Revision, p); err != nil {
		t.Fatal(err)
	}
	if ev, ok := nextEvent(watch, 5*time.Second); !ok || ev.Err != nil || ev.Snapshot.Revision != r0.Revision()+1 {
		t.Fatalf("first commit after the restore: %+v (received %v)", ev, ok)
	}
}

// nextEvent waits a bounded time for one watch event.
func nextEvent(watch <-chan Event, wait time.Duration) (Event, bool) {
	select {
	case ev, ok := <-watch:
		return ev, ok
	case <-time.After(wait):
		return Event{}, false
	}
}

func restoreFixture(t *testing.T) (memory *Memory, op, ctl, daemon *Client) {
	memory, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	connect := func(c Capability) *Client {
		mc, err := memory.Connect(c)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = mc.Close() })
		return mc.Client
	}
	return memory, connect(Operator), connect(Controller), connect(Daemon)
}

// A saved revision is a deep copy: later commits do not leak into it, and a
// zero value is refused without touching the keyspace.
func TestMemoryRestoreRevisionIsolatedAndRefusesZero(t *testing.T) {
	memory, err := NewMemory(id(1))
	if err != nil {
		t.Fatal(err)
	}
	mc, err := memory.Connect(Operator)
	if err != nil {
		t.Fatal(err)
	}
	op := mc.Client
	ctx := t.Context()
	empty := memory.SaveRevision()
	s, err := op.PutPolicy(ctx, 0, policy(op.cluster))
	if err != nil {
		t.Fatal(err)
	}
	if err := memory.RestoreRevision(MemoryRevision{}); err == nil {
		t.Fatal("zero revision restored")
	}
	if got, err := op.GetPolicy(ctx); err != nil || got.Revision != s.Revision {
		t.Fatalf("policy after a refused restore: %+v %v", got, err)
	}
	if err := memory.RestoreRevision(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := op.GetPolicy(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("policy leaked into the earlier copy: %v", err)
	}
}

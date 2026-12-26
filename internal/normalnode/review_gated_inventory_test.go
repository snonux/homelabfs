package normalnode

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// An admitted origin with no copy cannot disappear behind a healthy
// inventory. An older lost journal need not be open in this round.
func TestReviewInventoryMissingHistory(t *testing.T) {
	c := newCatchUpWorld(t, 18712)
	s := c.svc[roleA]
	s.step(t.Context()) // the fixture cancels its service before the first round can open
	n := &Node{repl: s.repl}
	n.catchUp.Store(s)
	ctx, release, err := s.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	a := c.w.authority
	entries, err := n.gatedInventory(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	self := c.own(roleA)
	e := checkpointEvidence{a: a, own: CheckpointStream{Stream: self.Stream(), Source: self}, others: entries}
	if err := e.complete(); err == nil || !strings.Contains(err.Error(), "no stream of admitted node") {
		t.Fatalf("no copies of B and C: %v", err)
	}
	gone := c.own(roleB).Stream()
	gone.Journal = id(208)
	s.mu.Lock()
	s.lost = map[record.OriginStream]receiver.LostCopy{gone: {Stream: gone, Through: 2, Confirmed: 6}}
	s.mu.Unlock()
	if got, err := n.gatedInventory(ctx, a); !errors.Is(err, ErrCopyUnknown) || len(got) != 0 {
		t.Fatalf("lost journal %v yielded %d streams: %v", gone, len(got), err)
	}
	s.mu.Lock()
	s.lost = nil
	s.mu.Unlock()
	s.repl.retired.through(5, map[record.NormalRef]bool{{Stream: gone, Sequence: 6}: true})
	if got, err := n.gatedInventory(ctx, a); !errors.Is(err, ErrCopyUnknown) || len(got) != 0 {
		t.Fatalf("retired claim without a copy yielded %d streams: %v", len(got), err)
	}
}

// An owner can still have a context after an interruption. Neither that
// context nor the context of a later lease on a different node can work.
func TestReviewInventoryLeaseScope(t *testing.T) {
	c := newCatchUpWorld(t, 17365)
	s := c.svc[roleA]
	s.step(t.Context()) // the fixture cancels its service before the first round can open
	a := c.w.authority
	n := &Node{repl: s.repl}
	n.catchUp.Store(s)
	old, release, err := s.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	s.repl.lease.interrupt(errAuthorityFloor)
	if !errors.Is(old.Err(), context.Canceled) {
		t.Fatal("lease not interrupted")
	}
	if _, err := n.gatedInventory(old, a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("interrupted lease: %v", err)
	}
	release()
	current, end, err := s.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	if _, err := n.gatedInventory(old, a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("superseded lease: %v", err)
	}
	b := c.svc[roleB]
	peer := &Node{repl: b.repl}
	peer.catchUp.Store(b)
	bCtx, endB, err := b.repl.lease.take(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer endB()
	if _, err := peer.gatedInventory(bCtx, a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("B as sequencer: %v", err)
	}
	if _, err := n.gatedInventory(bCtx, a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("another node's lease: %v", err)
	}
	n.catchUp.Store(b)
	if _, err := n.gatedInventory(current, a); !errors.Is(err, ErrNotReady) {
		t.Fatalf("another receiver: %v", err)
	}
}

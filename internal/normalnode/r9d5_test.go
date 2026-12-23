package normalnode

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
	"git.buetow.org/homelabfs/internal/transport"
)

// Tests of the independent review of 9d5, slice 1. r9Hold keeps the envelopes
// that match, and delivers them when told.
type r9Hold struct {
	c     *clientWorld
	match func(transport.Frame) bool

	mu   sync.Mutex
	held []transport.Frame
}

func (c *clientWorld) hold(match func(transport.Frame) bool) *r9Hold {
	h := &r9Hold{c: c, match: match}
	c.net.lose = func(f transport.Frame) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.match == nil || !h.match(f) {
			return false
		}
		h.held = append(h.held, f)
		return true
	}
	return h
}

func (h *r9Hold) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.held)
}

func (h *r9Hold) wait(n int) {
	h.c.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); h.count() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			h.c.t.Fatalf("%d envelopes held, want %d", h.count(), n)
		}
	}
}

func (h *r9Hold) release() {
	h.mu.Lock()
	held := h.held
	h.held, h.match = nil, nil
	h.mu.Unlock()
	for _, f := range held {
		_ = h.c.deliver(f)
	}
}

// deliver gives one envelope to its receiver's carrier.
func (c *clientWorld) deliver(f transport.Frame) error {
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		return err
	}
	for i, n := range c.nodes {
		if n.launch.Node == f.Destination {
			return c.net.carriers[i].Deliver(f.Class, wire)
		}
	}
	return errors.New("no such node")
}

func r9Kind(f transport.Frame) uint16 {
	if ref, err := record.NormalReference(f.Body); err == nil {
		return ref.Kind
	}
	return 0
}

// result waits for a request at most d; false when it does not complete.
func r9Result(r *fsapi.Request, d time.Duration) (fsapi.Errno, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	out, err := r.Completion().Wait(ctx)
	return out.Code, err == nil
}

func (c *clientWorld) claims() []logicalview.Claim {
	a := c.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		c.t.Fatal(err)
	}
	out := cl.view.Claims()
	slices.SortFunc(out, func(x, y logicalview.Claim) int { return int(x.Stage.Slot.Serial) - int(y.Stage.Slot.Serial) })
	return out
}

// C's REQUEST waits at A behind B's slot and C goes away for good before A
// granted it. B did nothing wrong and lost nothing.
func TestR9d5QueuedRequestOfALostNode(t *testing.T) {
	c := newClientWorld(t, 902, time.Second)
	h := c.hold(func(f transport.Frame) bool { return r9Kind(f) == record.NormalGrantKind })
	first, err := c.create(roleB, "b1")
	if err != nil {
		t.Fatal(err)
	}
	h.wait(1)
	queued, err := c.create(roleC, "c1")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); c.net.requestsSent() < 2 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	c.net.settle()
	c.nodes[roleC].r.CloseSession(c.ac)
	c.nodes[roleA].r.CloseSession(c.ac)
	code, done := r9Result(queued, 5*time.Second)
	t.Logf("C's call: %v, %v", code, done)
	h.release()
	code, done = r9Result(first, 5*time.Second)
	c.net.settle()
	t.Logf("B's call: %v, done %v; published %d; A's carrier: %v", code, done, c.published(), c.net.carriers[roleA].LastError())
	for _, cl := range c.claims() {
		t.Logf("slot %d of B %v: resolved %v", cl.Stage.Slot.Serial, cl.Stage.Origin.Origin == c.nodes[roleB].launch.Node, cl.Evidence != nil)
	}
	if code != fsapi.OK {
		t.Errorf("B's published write was answered with %v", code)
	}
	next, err := c.create(roleB, "b2")
	if err != nil {
		t.Fatalf("B's next write is not admitted: %v", err)
	}
	if code, done := r9Result(next, 3*time.Second); !done || code != fsapi.OK {
		t.Errorf("B's next write: %v, done %v", code, done)
	}
}

// B's REQUEST waits at A behind C's slot, and B's session ends before A granted
// it. "Closing a session withdraws its queued ungranted requests."
func TestR9d5QueuedRequestOfALostSession(t *testing.T) {
	c := newClientWorld(t, 901, time.Second)
	h := c.hold(func(f transport.Frame) bool { return r9Kind(f) == record.NormalGrantKind })
	first, err := c.create(roleC, "c1")
	if err != nil {
		t.Fatal(err)
	}
	h.wait(1)
	queued, err := c.create(roleB, "b1")
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); c.net.requestsSent() < 2 && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	c.net.settle()
	ab := c.net.b.sessions[[2]int{roleA, roleB}]
	c.nodes[roleB].r.CloseSession(ab)
	c.nodes[roleA].r.CloseSession(ab)
	code, done := r9Result(queued, 5*time.Second)
	t.Logf("B's call: %v, %v", code, done)
	// A without B is not READY without the readiness gate: B returns at once.
	c.net.open(roleA, roleB)
	h.release()
	code, done = r9Result(first, 5*time.Second)
	c.net.settle()
	t.Logf("C's call, which nothing disturbed: %v, done %v; published %d", code, done, c.published())
	for _, cl := range c.claims() {
		t.Logf("slot %d of node %v: resolved %v", cl.Stage.Slot.Serial, cl.Stage.Origin.Origin == c.nodes[roleC].launch.Node, cl.Evidence != nil)
	}
	t.Logf("A's carrier: %v", c.net.carriers[roleA].LastError())
	if code != fsapi.OK {
		t.Errorf("C's published write was answered with %v", code)
	}
	next, err := c.create(roleC, "c2")
	if err != nil {
		t.Fatalf("C's next write is not admitted: %v", err)
	}
	if code, done := r9Result(next, 3*time.Second); !done || code != fsapi.OK {
		t.Errorf("C's next write: %v, done %v", code, done)
	}
}

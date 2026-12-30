package normalnode

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// Task 9d5, review finding F1: what happens to one node does not end the step
// of another. B's slot is open at A, C's request waits behind it, and C goes
// away.

// pausedWrite lets node i create "first" and keeps A's grant for it back. The
// returned function delivers that grant.
func (c *clientWorld) pausedWrite(i int) (r *fsapi.Request, resume func()) {
	c.t.Helper()
	held, deliver := c.keepGrant(i)
	r, err := c.create(i, "first")
	if err != nil {
		c.t.Fatal(err)
	}
	f := <-held
	return r, func() { c.t.Helper(); deliver(f) }
}

// keepGrant keeps A's next grant for node i back. The channel gets it, and the
// returned function delivers it.
func (c *clientWorld) keepGrant(i int) (<-chan transport.Frame, func(transport.Frame)) {
	held := make(chan transport.Frame, 1)
	var once atomic.Bool // a later grant passes
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Destination != c.nodes[i].launch.Node || !isGrant(f) || once.Swap(true) {
			return false
		}
		held <- f
		return true
	})
	return held, func(f transport.Frame) {
		c.t.Helper()
		wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
		if err == nil {
			err = c.net.carriers[i].Deliver(f.Class, wire)
		}
		if err != nil {
			c.t.Fatal(err)
		}
	}
}

func isGrant(f transport.Frame) bool {
	ref, err := record.NormalReference(f.Body)
	return f.Kind == transport.Data && err == nil && ref.Kind == record.NormalGrantKind
}

func isPublished(f transport.Frame) bool {
	c, err := record.DecodeControl(f.Body)
	if err != nil {
		return false
	}
	_, ok := c.Payload.(record.Published)
	return ok
}

// queue lets node i create name and waits until A's Machine has the request, behind
// the open slot, or has answered it already. That it was sent is not enough: a later
// request of another node could still overtake it.
func (c *clientWorld) queue(i int, name string) *fsapi.Request {
	c.t.Helper()
	sent := c.net.requestsSent()
	r, err := c.create(i, name)
	if err != nil {
		c.t.Fatal(err)
	}
	c.until("the REQUEST is sent", func() bool { return c.net.requestsSent() > sent })
	operation := c.lastRequest(i).Operation
	c.until("A has the REQUEST", func() (has bool) {
		c.machine(func(cl *closure) { has = cl.machine.InUse(operation) })
		return has || completed(r)
	})
	c.net.settle()
	return r
}

// completed reports whether r has its result.
func completed(r *fsapi.Request) bool {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.Completion().Wait(ctx) // a result that is there wins over the cancelled context
	return err == nil
}

// machine runs fn on A's Machine inside the stream lock.
func (c *clientWorld) machine(fn func(*closure)) {
	c.t.Helper()
	a := c.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err == nil {
		err = cl.serial.Sequence(c.t.Context(), func(context.Context) error { fn(cl); return nil })
	}
	if err != nil {
		c.t.Fatal(err)
	}
}

// goesOn checks that B's paused write succeeds, that its next one does too, and
// that A has nothing open afterwards: no slot was given to anyone else.
func (c *clientWorld) goesOn(first *fsapi.Request) {
	c.t.Helper()
	if code := c.code(first); code != fsapi.OK {
		c.t.Fatalf("B's published write: %v; A: %v", code, c.net.carriers[roleA].LastError())
	}
	next, err := c.create(roleB, "next")
	if err != nil {
		c.t.Fatalf("B's next write is not admitted: %v", err)
	}
	if code := c.code(next); code != fsapi.OK {
		c.t.Fatalf("B's next write: %v", code)
	}
	c.net.settle()
	c.machine(func(cl *closure) {
		if !cl.machine.Quiescent() {
			c.t.Error("A still has work open")
		}
	})
	if n := c.published(); n != 2 {
		c.t.Fatalf("A published %d slots, want B's two", n)
	}
}

// "Closing a session withdraws its queued ungranted requests"
// (Replication-protocol, cancellation).
func TestClientQueuedRequestEndsWithItsSession(t *testing.T) {
	c := newClientWorld(t, 800, time.Second)
	first, resume := c.pausedWrite(roleB)
	queued := c.queue(roleC, "queued")
	for _, i := range []int{roleC, roleA} {
		c.nodes[i].r.CloseSession(c.ac)
	}
	if code := c.code(queued); code != fsapi.IO {
		t.Fatalf("C's call on the closed session: %v", code)
	}
	resume()
	c.goesOn(first)
}

// A denial that cannot be sent to C any more, while its session looks alive at A.
// B's step ends well all the same, and C's session ends: C's call would wait for
// ever for an answer that is lost.
func TestClientLostDenialEndsOnlyItsOwnSession(t *testing.T) {
	c := newClientWorld(t, 810, time.Second)
	first, resume := c.pausedWrite(roleB)
	queued := c.queue(roleC, "first") // exists once B's write is published
	c.net.refuse.set(func(f transport.Frame) error {
		if f.Session == c.ac && f.Source == c.nodes[roleA].launch.Node {
			return errors.New("the connection broke")
		}
		return nil
	})
	resume()
	c.goesOn(first)
	if c.nodes[roleA].r.SessionReady(c.ac) {
		t.Fatal("A keeps a session that lost a message")
	}
	c.nodes[roleC].r.CloseSession(c.ac) // the broken connection ends C's side too
	if code := c.code(queued); code != fsapi.IO {
		t.Fatalf("C's call: %v", code)
	}
}

// The same with a grant. C's slot is then open and stays so by the protocol, but
// B's published write is answered.
func TestClientLostGrantDoesNotEndAnotherStep(t *testing.T) {
	c := newClientWorld(t, 820, time.Second)
	first, resume := c.pausedWrite(roleB)
	c.queue(roleC, "queued")
	c.net.refuse.set(func(f transport.Frame) error {
		if f.Session == c.ac && isGrant(f) {
			return errors.New("the connection broke")
		}
		return nil
	})
	resume()
	if code := c.code(first); code != fsapi.OK {
		t.Fatalf("B's published write: %v; A: %v", code, c.net.carriers[roleA].LastError())
	}
	c.net.settle()
	if !c.nodes[roleA].r.SessionReady(c.net.b.sessions[[2]int{min(roleA, roleB), max(roleA, roleB)}]) {
		t.Fatal("B's session ended")
	}
	if c.nodes[roleA].r.SessionReady(c.ac) {
		t.Fatal("A keeps a session that lost a grant")
	}
}

// C's session closes while A is inside B's step, which dispatches C's request
// next (review finding R1). The closing waits for that step's lock, so the step
// itself must know: C gets no slot.
func TestClientSessionClosedInsideAnotherStep(t *testing.T) {
	c := newClientWorld(t, 825, time.Second)
	first, resume := c.pausedWrite(roleB)
	queued := c.queue(roleC, "queued")
	a := c.nodes[roleA].r
	closed := make(chan struct{})
	var once atomic.Bool
	c.net.sending.set(func(_ context.Context, f transport.Frame) {
		m, err := record.DecodeControl(f.Body)
		if err != nil || f.Source != c.nodes[roleA].launch.Node {
			return
		}
		if _, ok := m.Payload.(record.Published); !ok || once.Swap(true) {
			return
		}
		go func() { a.CloseSession(c.ac); close(closed) }()
		for deadline := time.Now().Add(gcWait); time.Now().Before(deadline); time.Sleep(time.Millisecond) { // what is at fault here never ends, so only a loaded machine felt a shorter wait
			if _, err := c.net.carriers[roleA].link(c.nodes[roleC].launch); err != nil {
				return // the link is gone; the step goes on
			}
		}
		t.Error("the link to C stays")
	})
	resume()
	c.goesOn(first)
	<-closed
	c.nodes[roleC].r.CloseSession(c.ac)
	if code := c.code(queued); code != fsapi.IO {
		t.Fatalf("C's call: %v", code)
	}
}

// Without the client path no request waits at A, and closing a session does not
// wait for A's stream lock.
func TestCloseSessionWithoutTheClientPathTakesNoStreamLock(t *testing.T) {
	w, n := newCarrierWorld(t, 826, true)
	w.install()
	n.open(roleA, roleB)
	ac := n.open(roleA, roleC)
	a := w.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	err = cl.serial.Sequence(t.Context(), func(context.Context) error {
		closed := make(chan struct{})
		go func() { a.CloseSession(ac); close(closed) }()
		select {
		case <-closed:
			return nil
		case <-time.After(gcWait): // what is at fault here never ends, so only a loaded machine felt a shorter wait
			return errors.New("closing a session waits for the stream lock")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// A request can pass admission just before its session closes and reach the
// queue just after the withdrawal. It is taken back then.
func TestRequestQueuedAfterItsSessionClosed(t *testing.T) {
	c := newClientWorld(t, 830, time.Second)
	_, _ = c.pausedWrite(roleB)
	a := c.nodes[roleA].r
	cl, err := a.roles.closureFor(a.hash)
	if err != nil {
		t.Fatal(err)
	}
	launch := c.nodes[roleC].launch
	stream := originStream(c.authority, launch.Node, sim.UUID(830, "journal"))
	root, err := c.clients[roleC].Root()
	if err != nil {
		t.Fatal(err)
	}
	command := fsapi.Command{Operation: fsapi.Create, Mount: stream.Volume, Parent: root, Name: "late", Mode: 0o644, Flags: clientFlags}
	late := func(session fsapi.UUID) record.UUID {
		wire, _, err := c.clients[roleC].claim(clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: command}, stream, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.enqueue(t.Context(), cl, sequencer.Request{Wire: wire, Launch: launch, Session: session, Command: command}); err != nil {
			t.Fatal(err)
		}
		return wire.Operation
	}
	alive := late(c.ac)
	c.machine(func(cl *closure) {
		if !cl.machine.InUse(alive) {
			t.Error("a request on a live session was withdrawn")
		}
	})
	a.CloseSession(c.ac)
	gone := late(c.ac)
	c.machine(func(cl *closure) {
		if cl.machine.InUse(alive) || cl.machine.InUse(gone) {
			t.Error("a request outlived its session")
		}
	})
}

// onDone runs end when a call derives its waiting context: after the call took
// its session, and before it is registered as waiting on it.
type onDone struct {
	context.Context
	end func()
}

func (o onDone) Done() <-chan struct{} { o.end(); return o.Context.Done() }

// The session ends after a call took it and before the call waits on it, so the
// end cannot wake the call. The call asks once more, and sends nothing: "no
// effect" stays the true answer.
func TestClientSessionEndsBeforeTheCallWaits(t *testing.T) {
	for _, operation := range []fsapi.Operation{fsapi.Create, fsapi.Getattr} {
		c := newClientWorld(t, 850, time.Second)
		r := c.nodes[roleC].r
		root, err := c.clients[roleC].Root()
		if err != nil {
			t.Fatal(err)
		}
		before := len(c.net.sent)
		ended := false
		k := &Client{repl: r, carrier: c.net.carriers[roleC], view: c.clients[roleC].view, limit: 1 << 10, timeout: time.Second,
			replies: clientReplies{waiting: map[fsapi.UUID]*waiter{}}}
		k.ctx = onDone{t.Context(), func() {
			r.mu.Lock() // the first step of CloseSession; its hooks have yet to run
			delete(r.sessions, c.ac)
			r.mu.Unlock()
			ended = true
		}}
		call := clientCall{request: fsapi.NewRequest(fsapi.Cred{}), command: fsapi.Command{Operation: operation, Mount: c.authority.Volumes[0].Volume, Object: root}}
		run := k.read
		if operation == fsapi.Create {
			call.command = fsapi.Command{Operation: operation, Mount: call.command.Mount, Parent: root, Name: "file", Mode: 0o644, Flags: clientFlags}
			run = k.mutate
		}
		got := make(chan fsapi.Result, 1)
		go func() { got <- run(call) }()
		select {
		case result := <-got:
			if !ended || result.Code != fsapi.Unavailable {
				t.Errorf("operation %d: %v; the session ended: %v", operation, result.Code, ended)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("operation %d waits on a session that is gone", operation)
		}
		if sent := len(c.net.sent) - before; sent != 0 {
			t.Errorf("operation %d: %d messages on a session that is gone", operation, sent)
		}
	}
}

// A serves C's writes without B (Takeover, "Losing B while A stays continuous"):
// C's disk and A's memory hold them. Owner-origin work still needs B.
func TestClientWritesWithoutB(t *testing.T) {
	c := newClientWorld(t, 840, time.Second)
	c.nodes[roleA].r.CloseSession(c.net.b.sessions[[2]int{min(roleA, roleB), max(roleA, roleB)}])
	r, err := c.create(roleC, "file")
	if err != nil || c.code(r) != fsapi.OK || c.published() != 1 {
		t.Fatalf("C's write without B: %v; A: %v", err, c.net.carriers[roleA].LastError())
	}
	if err := c.nodes[roleA].r.OwnerOriginReady(); !errors.Is(err, ErrNotReady) {
		t.Fatalf("owner-origin work without B: %v", err)
	}
	if r, err := c.create(roleA, "own"); !errors.Is(err, fsapi.Unsupported) {
		t.Fatalf("A's own write: %v, %v", r, err)
	}
}

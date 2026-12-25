package normalnode

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/admission"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/replication/sequencer"
	"git.buetow.org/homelabfs/internal/transport"
)

// A denied request on the client path (docs/spec/Checkpoints-W3-daemon-wiring.md, "A denied
// request").

// fill takes all that A's admission still has for requests, and returns how to give it back.
func (c *clientWorld) fill() (free func()) {
	c.t.Helper()
	var leases []*admission.Lease
	for {
		l, err := c.closureOfA().budget.Reserve(admission.Request{Peer: "other", Volume: "other", Closure: "other", Class: admission.Live, Cost: admission.Resources{Operations: 1}})
		if err != nil {
			l, err = c.closureOfA().budget.Reserve(admission.Request{Peer: "more", Volume: "more", Closure: "more", Class: admission.Live, Cost: admission.Resources{Operations: 1}})
		}
		if err != nil {
			break
		}
		leases = append(leases, l)
	}
	return func() {
		for _, l := range leases {
			if err := l.Release(); err != nil {
				c.t.Error(err)
			}
		}
	}
}

func (c *clientWorld) creates(i int, name string) fsapi.Errno {
	c.t.Helper()
	r, err := c.create(i, name)
	if err != nil {
		c.t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(c.t.Context(), 5*time.Second)
	defer cancel()
	result, err := r.Completion().Wait(ctx)
	if err != nil {
		c.t.Fatalf("%s: no answer: %v", name, err)
	}
	return result.Code
}

// A has no room for a request in its admission. It says BUSY; before, it ended the session,
// and the client heard "in doubt" for a write that never had a grant.
func TestClientAdmissionIsFull(t *testing.T) {
	c := newClientWorld(t, 9700, time.Second)
	free := c.fill()
	for _, name := range []string{"one", "two", "three"} {
		if code := c.creates(roleC, name); code != fsapi.Busy {
			t.Errorf("%s: %v, want busy", name, code)
		}
	}
	c.net.settle()
	if !c.nodes[roleC].r.SessionReady(c.ac) || !c.nodes[roleA].r.SessionReady(c.ac) {
		t.Fatal("the session ended")
	}
	if n := c.published(); n != 0 {
		t.Errorf("%d slots", n)
	}
	free()
	if code := c.creates(roleC, "one"); code != fsapi.OK {
		t.Errorf("with room again: %v", code)
	}
}

// The BUSY itself is lost. The client cannot know and hears "in doubt"; on the next session
// the origin learns that A has nothing, and the REQUEST is not sent again.
func TestClientDenialIsLost(t *testing.T) {
	c := newClientWorld(t, 9701, time.Second)
	free := c.fill()
	c.net.lose.set(func(f transport.Frame) bool {
		m, err := record.DecodeControl(f.Body)
		if err != nil || f.Session != c.ac {
			return false
		}
		_, reply := m.Payload.(record.RequestReply)
		if reply {
			for _, i := range []int{roleA, roleC} {
				go c.nodes[i].r.CloseSession(c.ac)
			}
		}
		return reply
	})
	if code := c.creates(roleC, "one"); code != fsapi.IO {
		t.Errorf("%v, want in doubt", code)
	}
	free()
	c.ac = c.net.open(roleA, roleC)
	c.net.settle()
	if code := c.creates(roleC, "two"); code != fsapi.OK {
		t.Errorf("after the loss: %v", code)
	}
	if n, slots := c.net.requestsSent(), c.published(); n != 2 || slots != 1 {
		t.Errorf("%d REQUESTs, %d slots", n, slots)
	}
}

// A has the operation already, granted, and its admission is full too. A denial would deny what
// can still be done, so A sends none and the error ends the session (SessionCarrier.fail).
func TestRequestInUseIsNotDenied(t *testing.T) {
	c := newClientWorld(t, 9702, time.Second)
	c.net.lose.set(func(f transport.Frame) bool { // C never answers the grant
		ref, err := record.NormalReference(f.Body)
		return err == nil && ref.Kind == record.NormalGrantKind
	})
	if _, err := c.create(roleC, "one"); err != nil {
		t.Fatal(err)
	}
	var again record.NormalControl
	for end := time.Now().Add(gcWait); again.Payload == nil && time.Now().Before(end); time.Sleep(time.Millisecond) {
		for _, f := range c.r9Sent(roleC, roleA) {
			if m, err := record.DecodeControl(f.Body); err == nil {
				if _, ok := m.Payload.(record.Request); ok {
					again = m
				}
			}
		}
	}
	c.net.settle()
	defer c.fill()()
	a := c.nodes[roleA].r
	p, err := c.clients[roleA].plan(t.Context(), again)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Request(t.Context(), again, p); !errors.Is(err, fsapi.Exists) {
		t.Errorf("%v, want exists", err)
	}
	for _, f := range c.r9Sent(roleA, roleC) {
		if m, err := record.DecodeControl(f.Body); err == nil {
			if r, ok := m.Payload.(record.RequestReply); ok {
				t.Errorf("A denied what it granted: %+v", r)
			}
		}
	}
	// Nor does it deny a request that keeps no rule.
	q := again.Payload.(record.Request)
	q.Operation = fsapi.UUID{}
	again.Payload = q
	if _, err := a.Request(t.Context(), again, p); !errors.Is(err, fsapi.Invalid) {
		t.Errorf("without an operation: %v", err)
	}
}

// The origin hears of a denial first, and that alone ends the call's wait. The answer must not
// depend on whether the reply reaches the call in time.
func TestClientDenialFromTheOrigin(t *testing.T) {
	c := newClientWorld(t, 9703, time.Second)
	defer c.fill()()
	c.net.settle()
	c.net.carriers[roleC].observe = func(record.NormalControl) {} // the reply comes too late
	if code := c.creates(roleC, "one"); code != fsapi.Busy {
		t.Errorf("%v, want busy", code)
	}
	if o, ids := c.ofC(); len(ids) != 1 {
		t.Errorf("%d requests", len(ids))
	} else if _, known := o.Status(ids[0]); known {
		t.Error("the origin still has the denied operation")
	}
}

// A says that its admission is full: a count that misses none, and a line until a request gets
// room. A request that is wrong in itself, or one that A has already, says nothing about room.
func TestClientAdmissionFullIsTold(t *testing.T) {
	c := newClientWorld(t, 9704, time.Second)
	a, other := c.nodes[roleA].r, c.nodes[roleC].r
	want := func(when string, denied uint64, waits bool) {
		t.Helper()
		err := a.AdmissionWait()
		if got := a.AdmissionDenied(); got != denied || (err != nil) != waits {
			t.Errorf("%s: %d denied, %v", when, got, err)
		}
		if err != nil && !strings.HasPrefix(err.Error(), "WAITING(admission-full): ") {
			t.Errorf("%s: %v", when, err)
		}
		if other.AdmissionDenied() != 0 || other.AdmissionWait() != nil {
			t.Errorf("%s: a node that is not A tells of its admission", when)
		}
	}
	want("at first", 0, false)
	if code := c.creates(roleC, "one"); code != fsapi.OK {
		t.Fatal(code)
	}
	want("with room", 0, false)
	free := c.fill()
	for range 2 {
		if code := c.creates(roleC, "two"); code != fsapi.Busy {
			t.Fatal(code)
		}
	}
	want("full", 2, true)
	if _, _, err := c.closureOfA().submit(t.Context(), sequencer.Request{}); !errors.Is(err, fsapi.Invalid) {
		t.Fatalf("an empty request: %v", err)
	}
	want("after a wrong request", 2, true)
	free()
	if code := c.creates(roleC, "two"); code != fsapi.OK {
		t.Fatal(code)
	}
	want("with room again", 2, false)
}

// replication-lag of A has the count.
func TestAdminCountsAFullAdmission(t *testing.T) {
	w := newRetireWorld(t, 9705, 3).copies
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(145)
	want := func(n uint64) {
		t.Helper()
		if lag, err := c.AdminReplicationLag(t.Context()); err != nil || lag.AdmissionFull != n {
			t.Errorf("%d denied, %v, want %d", lag.AdmissionFull, err, n)
		}
	}
	want(0)
	defer w.fill()()
	if code := w.creates(roleC, "two"); code != fsapi.Busy {
		t.Fatal(code)
	}
	want(1)
}

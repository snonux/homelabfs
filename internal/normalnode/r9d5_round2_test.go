package normalnode

import (
	"errors"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// C's session closes at A (as a socket reader closes it) while A is still in the
// step that publishes B's write. C's queued request was not granted before the
// close, so it must be withdrawn.
func TestR9d5ClosedDuringAnothersStep(t *testing.T) {
	c := newClientWorld(t, 860, time.Second)
	first, resume := c.pausedWrite(roleB)
	queued := c.queue(roleC, "queued")
	a := c.nodes[roleA].r
	var once sync.Once
	var granted []fsapi.UUID // sessions
	closedFirst := false
	c.net.refuse = func(f transport.Frame) error {
		if f.Source != c.nodes[roleA].launch.Node {
			return nil
		}
		if isGrant(f) {
			granted = append(granted, f.Session)
		}
		m, err := record.DecodeControl(f.Body)
		if err != nil {
			return nil
		}
		if _, ok := m.Payload.(record.Published); ok {
			once.Do(func() {
				go a.CloseSession(c.ac)
				for i := 0; i < 1000; i++ {
					if _, err := c.net.carriers[roleA].link(c.nodes[roleC].launch); err != nil {
						closedFirst = true
						return
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		return nil
	}
	resume()
	code, done := r9Result(first, 3*time.Second)
	t.Logf("B's write: %v, done %v; C's session closed before the step went on: %v", code, done, closedFirst)
	c.net.settle()
	c.nodes[roleC].r.CloseSession(c.ac)
	code, done = r9Result(queued, 3*time.Second)
	t.Logf("C's call: %v, done %v", code, done)
	c.machine(func(cl *closure) {
		if !cl.machine.Quiescent() {
			t.Errorf("A granted a slot to a session that had closed: %+v", errors.Unwrap(c.net.carriers[roleA].LastError()))
		}
	})
	next, err := c.create(roleB, "next")
	if err != nil {
		t.Fatal(err)
	}
	code, done = r9Result(next, 3*time.Second)
	if !done || code != fsapi.OK {
		t.Errorf("B's next write: %v, done %v", code, done)
	}
}

// C reconnects to A while its old request is queued: Open drops the old session.
func TestR9d5ReconnectWithdraws(t *testing.T) {
	c := newClientWorld(t, 870, time.Second)
	first, resume := c.pausedWrite(roleB)
	_ = c.queue(roleC, "queued")
	c.nodes[roleC].r.CloseSession(c.ac)
	c.nodes[roleA].r.CloseSession(c.ac)
	c.nodes[roleA].r.CloseSession(c.ac) // the second reader of the session
	resume()
	c.goesOn(first)
}

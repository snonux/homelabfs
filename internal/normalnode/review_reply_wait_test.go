package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// A has made the file visible. O still needs PUBLISHED to claim success.
// A late delivery must complete the original operation, without reopening O.
func TestReviewWaitAfterPublication(t *testing.T) {
	c := newClientWorldWith(t, 7212, ClientOptions{ReplyTimeout: 500 * time.Millisecond})
	held := holdReviewPublication(c)
	first, err := c.create(roleC, "visible")
	if err != nil {
		t.Fatal(err)
	}
	c.until("PUBLISHED in transit", func() bool { return len(held) != 0 })
	if code := c.code(first); code != fsapi.IO {
		t.Fatalf("no publication receipt: %v", code)
	}
	read := fsapi.Command{Operation: fsapi.Lookup, Parent: c.rootOf(roleB), Name: "visible", Unreferenced: true}
	if r := c.done(roleB, read); r.Code != fsapi.OK {
		t.Fatalf("independent read: %v", r.Code)
	}
	if _, err := c.dispatch(roleC, read); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("origin read: %v", err)
	}
	if c.net.requestsSent() != 1 || !c.nodes[roleC].r.SessionReady(c.ac) {
		t.Fatal("retried the mutation or lost the session")
	}
	c.net.lose.set(nil)
	f := <-held
	wire, err := transport.EncodeNormalFrame(f, transport.MaxMessage, runtimeCapability)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.net.carriers[roleC].Deliver(f.Class, wire); err != nil {
		t.Fatal(err)
	}
	id := c.lastRequest(roleC).Operation
	o, err := c.nodes[roleC].r.Origin()
	if err != nil {
		t.Fatal(err)
	}
	c.until("the original operation replied", func() bool { _, ok := o.Outcome(id); return ok })
	if _, err := c.create(roleC, "after"); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("admission after late reply: %v", err)
	}
	if c.code(first) != fsapi.IO {
		t.Fatal("changed the original answer")
	}
}

func holdReviewPublication(c *clientWorld) <-chan transport.Frame {
	held := make(chan transport.Frame, 1)
	c.net.lose.set(func(f transport.Frame) bool {
		if f.Session != c.ac || f.Destination != c.nodes[roleC].launch.Node || !isPublished(f) {
			return false
		}
		select {
		case held <- f:
		default:
		}
		return true
	})
	return held
}

// Submit outlives the reply timeout. A denial still gives BUSY and
// leaves admission open for the next operation.
func TestReviewWaitBusyDuringSlowSend(t *testing.T) {
	c := newClientWorldWith(t, 7213, ClientOptions{ReplyTimeout: time.Second})
	free := c.fill()
	c.net.sending.set(func(ctx context.Context, f transport.Frame) {
		m, err := record.DecodeControl(f.Body)
		if _, ok := m.Payload.(record.Request); err == nil && ok && f.Session == c.ac {
			select {
			case <-time.After(1250 * time.Millisecond):
			case <-ctx.Done():
				t.Errorf("send interrupted: %v", ctx.Err())
			}
		}
	})
	if code := c.creates(roleC, "refused"); code != fsapi.Busy {
		t.Fatalf("denied: %v", code)
	}
	c.net.sending.set(nil)
	free()
	c.writes(roleC, "accepted")
}

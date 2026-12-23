package normalnode

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A request that waits for room must not hold up the checkpoint that alone can
// make room: the closing gate answers it BUSY, ungranted, and the capture
// publishes. The trim it allows gives the room back.
func TestCheckpointOfAFullStreamWithAWaitingRequest(t *testing.T) {
	c := newBoundedCheckpointWorld(t, boundedInstances)
	c.create("one", "two", "three")
	c.wantRefused("four", false)
	c.wantRefused("five", false)
	c.wantFull("requests wait", 15)
	n := len(c.replies)
	c.pass()
	m, ok := c.current("full")
	if !ok || m.Cut.Slot.Serial != 3 {
		t.Fatalf("published %v at %+v", ok, m.Cut.Slot)
	}
	if got := c.replies[n:]; len(got) != 2 || got[0].State != replyBusy || got[1].State != replyBusy || got[0].Operation == got[1].Operation {
		t.Fatalf("replies %+v", got)
	}
	c.wantFull("captured", 15)
	c.wantRefused("six", false) // admission is open again; it waits
	c.trimOf(roleA, true)
	if st := c.ownSource().Reserve(); st.Full || st.Owed != 0 {
		t.Fatalf("after the trim: %+v", st)
	}
}

// A drain step that outlives its capture finds admission open again. No capture
// follows it, so it refuses nothing: the request goes on waiting for room.
func TestLateDrainStepLeavesAWaitingRequest(t *testing.T) {
	c := newBoundedCheckpointWorld(t, boundedInstances)
	c.create("one", "two", "three")
	c.wantRefused("four", false)
	n := len(c.replies)
	cl, err := c.a.roles.closureFor(c.a.hash)
	if err != nil {
		t.Fatal(err)
	}
	cl.serial.mu.Lock() // the step waits for it and cannot be called back
	c.p.o.Drain = 50 * time.Millisecond
	err = c.p.pass(t.Context())
	held := c.a.snapshot.held(holdCheckpoint)
	cl.serial.mu.Unlock()
	if !errors.Is(err, context.DeadlineExceeded) || held {
		t.Fatalf("the pass: %v, gate held %v", err, held)
	}
	c.a.StopSnapshots() // the step is over
	if got := c.replies[n:]; len(got) != 0 {
		t.Fatalf("refused at an open gate: %+v", got)
	}
	c.p.o.Drain = gcWait
	c.pass()
	if got := c.replies[n:]; len(got) != 1 || got[0].State != replyBusy {
		t.Fatalf("replies to the capture that follows: %+v", got)
	}
}

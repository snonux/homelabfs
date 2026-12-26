package normalnode

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Keep the session open and hold a real grant. A bounded wait ends the
// caller's interest only. The protocol is still entitled to commit.
func TestClientReplyTimeoutPreservesLateGrant(t *testing.T) {
	c := newClientWorldWith(t, 7210, ClientOptions{ReplyTimeout: 250 * time.Millisecond})
	first, resume := c.pausedWrite(roleC)
	next, err := c.create(roleC, "queued")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if got, err := first.Completion().Wait(ctx); err != nil || got.Code != fsapi.IO {
		t.Fatalf("submitted without a reply: %v %v", got.Code, err)
	}
	if code := c.code(next); code != fsapi.Unavailable {
		t.Fatalf("queued: %v", code)
	}
	if _, err := c.create(roleC, "new"); !errors.Is(err, fsapi.Unavailable) {
		t.Fatalf("new admission: %v", err)
	}
	resume()
	c.until("the original grant completes", c.quiescent)
	if got := c.slots(); !slices.Equal(got, []string{"first"}) {
		t.Fatalf("resolved slots %q", got)
	}
}

func TestClientReplyWaitUnboundedByDefault(t *testing.T) {
	c := newClientWorldWith(t, 7211, ClientOptions{HolderWait: testHolderWait})
	first, resume := c.pausedWrite(roleC)
	ctx, cancel := context.WithTimeout(t.Context(), 3*testHolderWait)
	defer cancel()
	if _, err := first.Completion().Wait(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the holder bound ended the call: %v", err)
	}
	resume()
	if code := c.code(first); code != fsapi.OK {
		t.Fatalf("late reply: %v", code)
	}
}

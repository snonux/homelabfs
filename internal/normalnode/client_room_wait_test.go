package normalnode

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Put the first periodic tick six minutes away and move only the clock read
// under the stream lock. The network still runs as for a real client.
func roomWaitWorld(t *testing.T, seed uint64) (*clientWorld, *fullLedger, func(time.Duration)) {
	t.Helper()
	start := time.Unix(100, 0)
	c := newClientWorldWith(t, seed, ClientOptions{HolderWait: time.Hour, BoundRoomWait: true, now: clockAt(start)})
	c.writes(roleC, "before")
	ledger := c.fillLedger()
	cl := c.closureOfA()
	return c, ledger, func(elapsed time.Duration) {
		t.Helper()
		if err := cl.checkHolder(clockAt(start.Add(elapsed)), time.Hour); err != nil {
			t.Fatal(err)
		}
		c.net.settle()
	}
}

func TestClientRoomWaitAnswersOnlyUngrantedWrites(t *testing.T) {
	c, ledger, look := roomWaitWorld(t, 3470)
	first := c.queue(roleC, "no room")
	second := c.queue(roleB, "behind")
	look(0)
	look(time.Hour - 1)
	if completed(first) || completed(second) {
		t.Fatal("answered before the bound")
	}
	look(time.Hour)
	if !c.quiescent() {
		t.Fatal("writes still wait for journal room after the bound")
	}
	if a, b := c.code(first), c.code(second); a != fsapi.Busy || b != fsapi.Unavailable {
		t.Fatalf("head %v, behind %v", a, b)
	}
	ledger.full.Store(false)
	c.writes(roleB, "after")
	if names := c.slots(); !slices.Equal(names, []string{"before", "after"}) {
		t.Fatalf("slots %q", names)
	}
}

func TestClientRoomWaitEndsAtGrant(t *testing.T) {
	c, ledger, look := roomWaitWorld(t, 3480)
	held, resume := c.keepGrant(roleC)
	first := c.queue(roleC, "granted")
	second := c.queue(roleB, "behind")
	look(0)
	ledger.full.Store(false)
	look(time.Hour - 1)
	c.until("C's grant", func() bool { return len(held) == 1 })
	look(time.Hour)
	look(2*time.Hour - 1)
	if completed(first) || completed(second) {
		t.Fatal("time waiting for room counted against the grant")
	}
	look(2 * time.Hour)
	if completed(first) || c.code(second) != fsapi.Unavailable {
		t.Fatal("only the ungranted write must be refused")
	}
	resume(<-held)
	if code := c.code(first); code != fsapi.OK {
		t.Fatalf("the granted write: %v", code)
	}
	if names := c.slots(); !slices.Equal(names, []string{"before", "granted"}) {
		t.Fatalf("slots %q", names)
	}
}

package normalnode

import "testing"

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

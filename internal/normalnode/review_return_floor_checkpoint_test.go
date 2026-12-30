package normalnode

import "testing"

// Review of 9d5: A's receiver writes its checkpoints into A's own stream, and one behind A's
// seal, before that is installed, would end the return of a C that has done nothing wrong. So
// it waits from the latch on until the return is complete.
func TestReviewReceiverCheckpointWaitsForAReturn(t *testing.T) {
	w := newReleaseWorld(t, 9960)
	w.writes(roleC, "one")
	w.net.settle()
	c := w.lifetime(141)
	if err := w.feed(roleC, nil); err != nil {
		t.Fatal(err)
	}
	next := c.round.own.Next()
	c.repl.excluded.Store(&restartLatch{node: w.nodes[roleC].launch.Node})
	if w.confirms(c); c.round.own.Next() != next {
		t.Fatal("a checkpoint of the receiver during a return")
	}
	c.repl.excluded.Store(nil)
	if w.confirms(c); c.round.own.Next() == next {
		t.Fatal("no checkpoint of the receiver after the return")
	}
}

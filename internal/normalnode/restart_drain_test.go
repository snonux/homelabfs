package normalnode

import (
	"errors"
	"testing"
)

// The reader goroutine has removed the session. A's sole worker is
// still finishing one of its messages outside the session lock.
func TestOrderedRestartWaitsForDispatch(t *testing.T) {
	c, _, x, _ := firstSealInput(t, 10022)
	n := c.hosts[roleA]
	s := RestartSessions{Node: n}
	peer := c.nodes[roleC].identity()
	peer.Incarnation = x.successor.Incarnation
	desc, err := s.Advertise()
	if err != nil {
		t.Fatal(err)
	}
	c.away(roleC, c.ac)
	c.net.settle()
	n.carrier.dispatching.Store(&carrierLink{launch: x.old})
	if err := s.Negotiate(peer, id(117), desc); !errors.Is(err, ErrNotReady) || n.repl.excluding(peer.Node) {
		t.Fatalf("confirmed before dispatch finished: %v", err)
	}
	n.carrier.dispatching.Store(nil)
	if err := s.Negotiate(peer, id(118), desc); err != nil || !n.repl.excluding(peer.Node) {
		t.Fatalf("after drain: %v", err)
	}
}

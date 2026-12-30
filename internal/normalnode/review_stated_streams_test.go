package normalnode

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// One origin names streams that do not exist. Another origin's first DURABLE goes on.
func TestReviewStatedStreamsOfOneNode(t *testing.T) {
	c := newClientWorldLimited(t, 9301, ClientOptions{}, simLimits, rolls, withRights)
	c.writes(roleC, "first")
	c.net.settle()
	a, old := c.closureOfA(), c.nodes[roleC].launch
	var own record.OriginStream
	for _, ref := range a.frames.Refs() {
		if ref.Creator == old {
			own = ref.Stream
		}
	}
	for i := range maxStated {
		s := own
		s.Journal = id(byte(100 + i))
		last := record.NormalRef{Stream: s, Sequence: 1, Creator: old, Kind: record.NormalFragmentKind, SHA256: record.Hash{1}}
		_ = a.durable(t.Context(), record.ControlHeader{Sender: old, Session: id(77)}, record.Durable{Stream: s, Through: 1, Last: last})
	}
	b := c.nodes[roleB].launch
	s := own
	s.Origin, s.Journal = b.Node, id(250)
	last := record.NormalRef{Stream: s, Sequence: 1, Creator: b, Kind: record.NormalFragmentKind, SHA256: record.Hash{2}}
	if err := a.durable(t.Context(), record.ControlHeader{Sender: b, Session: id(78)}, record.Durable{Stream: s, Through: 1, Last: last}); err != nil {
		t.Fatalf("C's words shut B out: %v", err)
	}
}

package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// This node's sessions have no place for a takeover's messages: their capability is not
// taken, and on a READY session with every role each of the kinds 49 to 51 is denied.
func TestStepKindsAreDenied(t *testing.T) {
	takeover, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 18})
	if err != nil {
		t.Fatal(err)
	}
	for _, admit := range []func(*Authorizer){func(*Authorizer) {}, (*Authorizer).AdmitTransactionRequests, func(a *Authorizer) { a.AdmitTransactionRequests(); a.AdmitOneOrder() }} {
		a := installedFor(t, nodeA)
		admit(a)
		if offered, err := a.Advertise(); err != nil || string(offered) == string(takeover) {
			t.Fatalf("offers %x, %v", offered, err)
		}
		if err := a.Negotiate(ident(nodeB), id(0xd1), takeover); err == nil {
			t.Fatal("a takeover session was negotiated")
		}
	}
	a, session := installedFor(t, nodeA), id(0xd2)
	negotiate(t, a, nodeB, session)
	ready(t, a, nodeB, session)
	good := control(t, "ready", nodeB, nodeA, session)
	if err := a.Check(ident(nodeB), good, transport.Incoming); err != nil {
		t.Fatalf("the session itself: %v", err)
	}
	for _, p := range []any{
		record.StepAsk{Ask: id(1), Attempt: id(2), Step: 19, To: nodeA, Trigger: 1, Closes: []record.StepClose{{Predecessor: authHash(t)}}},
		record.StepAnswer{Ask: id(1), Answer: append([]byte("HFSNTPA\x00"), make([]byte, 32)...)},
		record.StepRefusal{Ask: id(1), Attempt: id(2), Step: 19, Verdict: record.StepBusy},
	} {
		for direction, ends := range map[transport.Direction][2]record.Launch{transport.Incoming: {nodeB, nodeA}, transport.Outgoing: {nodeA, nodeB}} {
			if ask, ok := p.(record.StepAsk); ok {
				ask.To = ends[1]
				p = ask
			}
			b, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: authority().Closure, Sender: ends[0], Receiver: ends[1], Session: session}, Payload: p})
			if err != nil {
				t.Fatal(err)
			}
			for _, class := range []transport.Class{transport.Control, transport.Live, transport.Bulk} {
				if a.Check(ident(nodeB), frame(ends[0], ends[1], session, transport.NormalControl, class, b), direction) == nil {
					t.Errorf("%T passed on class %d, direction %v", p, class, direction)
				}
			}
		}
	}
}

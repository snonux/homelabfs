package authz

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

// Each test pins one rule that review round 1 could delete without failure.

func TestProgressNeedsReady(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe4)
	negotiate(t, a, nodeO, s)
	frontier := record.NormalRecord{Stream: stream(nodeO.Node), Sequence: 2, Operation: id(0x70), Creator: nodeO, Payload: record.NormalFrontier{Stream: stream(nodeO.Node), Received: 1, Durable: 1}}
	for _, kind := range []transport.Kind{transport.Progress, transport.StatusReply} {
		f := normal(t, kind, transport.Control, nodeO, nodeA, s, frontier)
		if err := a.Check(ident(nodeO), f, transport.Incoming); err == nil {
			t.Fatalf("%v before READY accepted", kind)
		}
	}
	if err := a.Declare(s, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []transport.Kind{transport.Progress, transport.StatusReply} {
		if err := a.Check(ident(nodeO), normal(t, kind, transport.Control, nodeO, nodeA, s, frontier), transport.Incoming); err != nil {
			t.Fatalf("%v after READY denied: %v", kind, err)
		}
	}
}

func TestAcceptanceForAnotherOriginDenied(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe5)
	ready(t, a, nodeO, s)
	f := normal(t, transport.Accepted, transport.Control, nodeA, nodeO, s, acceptRecord(t, nodeA, nodeC))
	if err := a.Check(ident(nodeO), f, transport.Outgoing); err == nil {
		t.Fatal("acceptance of C's stream sent to O")
	}
}

func TestHistoricalNeedsDeclaredForwarderAfterReady(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe6)
	negotiate(t, a, nodeO, s)
	if err := a.Declare(s, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	f := normal(t, transport.Data, transport.Bulk, nodeO, nodeA, s, openRecord(nodeC))
	if err := a.Check(ident(nodeO), f, transport.Incoming); err == nil {
		t.Fatal("forwarding without the declared FORWARDER role")
	}
	if err := a.Declare(s, Sequencer, Origin|Forwarder); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), f, transport.Incoming); err != nil {
		t.Fatalf("declared forwarder denied: %v", err)
	}
}

// The codec binds Durable.Stream.Origin to the header sender, and the
// authorizer binds the header sender to the frame source: a Durable for
// another origin's stream cannot even be encoded.
func TestDurableForForeignStreamUnencodable(t *testing.T) {
	_, err := record.EncodeControl(record.NormalControl{Header: record.ControlHeader{Authority: authHash(t), Closure: id(4), Sender: nodeO, Receiver: nodeA, Session: id(0xe7)},
		Payload: record.Durable{Stream: stream(nodeC.Node), Through: 1, Last: ref(nodeC, 1, record.NormalOpen)}})
	if err == nil {
		t.Fatal("durable for a foreign stream encoded")
	}
}

func TestControlHeaderAuthorityAndClosure(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe8)
	ready(t, a, nodeO, s)
	other := authHash(t)
	other[0] ^= 1
	for name, h := range map[string]record.ControlHeader{
		"authority": {Authority: other, Closure: id(4), Sender: nodeO, Receiver: nodeA, Session: s},
		"closure":   {Authority: authHash(t), Closure: id(5), Sender: nodeO, Receiver: nodeA, Session: s},
	} {
		b, err := record.EncodeControl(record.NormalControl{Header: h, Payload: record.Cancel{Operation: id(0x70)}})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.Check(ident(nodeO), frame(nodeO, nodeA, s, transport.NormalControl, transport.Live, b), transport.Incoming); err == nil {
			t.Errorf("control header with another %s accepted", name)
		}
	}
}

// Reinstalling the same authority (same hash) still drops every session.
func TestInstallDropsSessionsWithSameHash(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xe9)
	ready(t, a, nodeO, s)
	if err := a.Install(authority()); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, s), transport.Incoming); err == nil {
		t.Fatal("session survived Install of the same authority")
	}
}

func TestControlClassFixedByKind(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xea)
	ready(t, a, nodeO, s)
	for kind, class := range map[string]transport.Class{"durable": transport.Live, "cancel": transport.Control, "manifest": transport.Bulk} {
		f := control(t, kind, nodeO, nodeA, s)
		f.Class = class
		if err := a.Check(ident(nodeO), f, transport.Incoming); err == nil {
			t.Errorf("%s on class %d accepted", kind, class)
		}
	}
}

// The local launch is never checked against an expectation, so authority
// alone must refuse a local stale A or B lifetime.
func TestLocalStaleLifetimeHasNoRoles(t *testing.T) {
	for _, l := range []record.Launch{staleA, staleB} {
		a := installedFor(t, l)
		if a.Permitted(l) != 0 {
			t.Errorf("local stale %x has roles", l.Node[15])
		}
		d, _ := a.Advertise()
		if err := a.Negotiate(ident(nodeO), id(0xeb), d); err == nil {
			t.Errorf("local stale %x negotiated", l.Node[15])
		}
	}
}

// A grant needs READY and the declared ORIGIN role on the receiving session.
func TestGrantNeedsReadyAndDeclaredOrigin(t *testing.T) {
	a := installedFor(t, nodeA)
	s := id(0xec)
	negotiate(t, a, nodeO, s)
	grant := normal(t, transport.Data, transport.Live, nodeA, nodeO, s, grantRecord(t, authority(), nodeO))
	if err := a.Check(ident(nodeO), grant, transport.Outgoing); err == nil {
		t.Fatal("grant before READY")
	}
	if err := a.Declare(s, Sequencer, Reader); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), grant, transport.Outgoing); err == nil {
		t.Fatal("grant to a peer that did not declare ORIGIN")
	}
	if err := a.Declare(s, Sequencer, Origin); err != nil {
		t.Fatal(err)
	}
	if err := a.MarkReady(s); err != nil {
		t.Fatal(err)
	}
	if err := a.Check(ident(nodeO), grant, transport.Outgoing); err != nil {
		t.Fatalf("grant to a READY origin denied: %v", err)
	}
}

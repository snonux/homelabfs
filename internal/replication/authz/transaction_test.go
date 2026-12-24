package authz

import (
	"bytes"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/transport"
)

func transactionFrame(t *testing.T, sender, receiver record.Launch, session record.UUID, payload any) transport.Frame {
	t.Helper()
	b, err := record.EncodeControl(record.NormalControl{Header: voteHeader(t, sender, receiver, session), Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	return frame(sender, receiver, session, transport.NormalControl, transport.Live, b)
}

func transactionPayloads() (asks, answers []any) {
	r := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: id(0x60), Subject: "u"}, Anchor: id(0x61), Nonce: id(0x62)}, Number: 1}
	end := record.Endpoint{Volume: id(0x61), View: id(0x63), Components: []string{"a"}}
	ask := id(0x64)
	return []any{
		record.TransactionExecute{Ask: ask, Operation: ask, Original: record.OriginalRequest{Version: 1, ID: r, Operation: 1, Source: end, Destination: end, Replacement: 1}},
		record.TransactionCancel{Ask: ask, ID: r},
		record.TransactionStatus{Ask: ask, ID: r},
		record.TransactionSession{Ask: ask, Op: record.TransactionRegister, Operations: []record.UUID{ask, r.Session.Nonce}, Session: r.Session},
	}, []any{
		record.TransactionAnswer{Ask: ask, ID: r, State: uint8(fsapi.RetiredID)},
		record.TransactionSessionAnswer{Ask: ask, Session: r.Session, State: uint8(fsapi.SessionReady)},
		record.TransactionRefusal{Ask: ask, Kind: record.ControlTransactionExecuteKind, Reason: record.TransactionNoService},
	}
}

// Asks go from an origin to the installed sequencer, answers back, only on a
// READY session that both sides negotiated with the transaction feature.
func TestTransactionRules(t *testing.T) {
	session := id(0xda)
	asks, answers := transactionPayloads()
	peers := func(on bool) (atA, atB, atC *Authorizer) {
		atA, atB, atC = installedFor(t, nodeA), installedFor(t, nodeB), installedFor(t, nodeC)
		for _, a := range []*Authorizer{atA, atB, atC} {
			if on {
				a.AdmitTransactionRequests()
			}
		}
		for _, p := range []struct {
			a    *Authorizer
			peer record.Launch
		}{{atA, nodeC}, {atC, nodeA}, {atB, nodeC}} {
			ready(t, p.a, p.peer, session)
		}
		return atA, atB, atC
	}
	for _, on := range []bool{false, true} {
		atA, atB, atC := peers(on)
		for _, p := range asks {
			f := transactionFrame(t, nodeC, nodeA, session, p)
			if err := atC.Check(ident(nodeA), f, transport.Outgoing); (err == nil) != on {
				t.Fatalf("%T out of C, negotiated %v: %v", p, on, err)
			}
			if err := atA.Check(ident(nodeC), f, transport.Incoming); (err == nil) != on {
				t.Fatalf("%T into A, negotiated %v: %v", p, on, err)
			}
			if atC.Check(ident(nodeA), transactionFrame(t, nodeA, nodeC, session, p), transport.Incoming) == nil {
				t.Fatalf("%T from A", p)
			}
			if atB.Check(ident(nodeC), transactionFrame(t, nodeC, nodeB, session, p), transport.Incoming) == nil {
				t.Fatalf("%T to B", p)
			}
		}
		for _, p := range answers {
			f := transactionFrame(t, nodeA, nodeC, session, p)
			if err := atA.Check(ident(nodeC), f, transport.Outgoing); (err == nil) != on {
				t.Fatalf("%T out of A, negotiated %v: %v", p, on, err)
			}
			if err := atC.Check(ident(nodeA), f, transport.Incoming); (err == nil) != on {
				t.Fatalf("%T into C, negotiated %v: %v", p, on, err)
			}
			if atA.Check(ident(nodeC), transactionFrame(t, nodeC, nodeA, session, p), transport.Incoming) == nil {
				t.Fatalf("%T from C", p)
			}
		}
	}
	unready := installedFor(t, nodeA)
	unready.AdmitTransactionRequests()
	negotiate(t, unready, nodeC, session)
	if unready.Check(ident(nodeC), transactionFrame(t, nodeC, nodeA, session, asks[0]), transport.Incoming) == nil {
		t.Fatal("an ask before READY")
	}
	// A session of before the switch stays without the kinds.
	late := installedFor(t, nodeA)
	ready(t, late, nodeC, session)
	late.AdmitTransactionRequests()
	if late.Check(ident(nodeC), transactionFrame(t, nodeC, nodeA, session, asks[0]), transport.Incoming) == nil {
		t.Fatal("an ask on a session negotiated without the feature")
	}
}

// Off, the descriptor is the one of the software before; a peer with another
// one gets no session, either way.
func TestTransactionCapabilityIsExact(t *testing.T) {
	const head = "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00"
	off, on := installedFor(t, nodeA), installedFor(t, nodeA)
	on.AdmitTransactionRequests()
	for _, c := range []struct {
		a           *Authorizer
		mine, other string
	}{{off, head + "\x03", head + "\x07"}, {on, head + "\x07", head + "\x03"}} {
		got, err := c.a.Advertise()
		if err != nil || !bytes.Equal(got, []byte(c.mine)) {
			t.Fatalf("advertised %x: %v", got, err)
		}
		if err := c.a.Negotiate(ident(nodeC), id(0xda), []byte(c.other)); err == nil {
			t.Fatalf("a side of %x took %x", c.mine[23:], c.other[23:])
		}
		if err := c.a.Negotiate(ident(nodeC), id(0xda), []byte(c.mine)); err != nil {
			t.Fatal(err)
		}
	}
}

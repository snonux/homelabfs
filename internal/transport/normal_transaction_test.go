package transport

import (
	"bytes"
	"context"
	"encoding/hex"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

var transactionCapability = NormalCapability{3, 3, 3, 3, 7}

func transactionPayloads() []any {
	id := record.RequestID{Session: fsapi.SessionID{Principal: record.Principal{Realm: uid(60), Subject: "u"}, Anchor: uid(61), Nonce: uid(62)}, Number: 1}
	end := record.Endpoint{Volume: uid(61), View: uid(63), Components: []string{"a"}}
	return []any{
		record.TransactionExecute{Ask: uid(64), Operation: uid(65), Original: record.OriginalRequest{Version: 1, ID: id, Operation: 1, Source: end, Destination: end, Replacement: 1}},
		record.TransactionCancel{Ask: uid(64), ID: id},
		record.TransactionStatus{Ask: uid(64), ID: id},
		record.TransactionSession{Ask: uid(64), Op: record.TransactionRegister, Operations: []record.UUID{uid(65), uid(66)}, Session: id.Session},
		record.TransactionAnswer{Ask: uid(64), ID: id, State: uint8(fsapi.RetiredID)},
		record.TransactionSessionAnswer{Ask: uid(64), Session: id.Session, State: uint8(fsapi.SessionReady)},
		record.TransactionRefusal{Ask: uid(64), Kind: record.ControlTransactionStatusKind, Reason: record.TransactionNoService},
	}
}

// A transaction kind passes the envelope codec only with the capability that
// names it; every other kind passes with both.
func TestTransactionKindsNeedTheirFeature(t *testing.T) {
	for _, payload := range transactionPayloads() {
		f, _ := controlFrame(t, NormalControl, Live, payload)
		wire, err := EncodeNormalFrame(f, MaxMessage, transactionCapability)
		if err != nil {
			t.Fatalf("%T: %v", payload, err)
		}
		if got, err := DecodeNormalFrame(wire, MaxMessage, transactionCapability); err != nil || !bytes.Equal(got.Body, f.Body) {
			t.Fatalf("%T: %v", payload, err)
		}
		if _, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability); err == nil {
			t.Fatalf("%T encoded without the feature", payload)
		}
		if _, err := DecodeNormalFrame(wire, MaxMessage, runtimeCapability); err == nil {
			t.Fatalf("%T decoded without the feature", payload)
		}
		f.Class = Control
		if _, err := EncodeNormalFrame(f, MaxMessage, transactionCapability); err == nil {
			t.Fatalf("%T passed on the control class", payload)
		}
	}
	f, _ := controlFrame(t, NormalControl, Live, record.Cancel{Operation: uid(30)})
	with, err := EncodeNormalFrame(f, MaxMessage, transactionCapability)
	if err != nil {
		t.Fatal(err)
	}
	if without, err := EncodeNormalFrame(f, MaxMessage, runtimeCapability); err != nil || !bytes.Equal(with, without) {
		t.Fatalf("the feature changed another kind's envelope: %v", err)
	}
	for _, features := range []uint64{0, 2, 4, 5, 6, 8, 9, 11, 13, 14, 16, 31, 1 << 63} {
		if _, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, features}); err == nil {
			t.Fatalf("features %d accepted", features)
		}
	}
}

// Both sides must name the feature: neither is lowered to the other, so no
// session exists on which one side would send what the other refuses.
func TestTransactionFeatureIsNeverLowered(t *testing.T) {
	for name, features := range map[string][2]uint64{"7 dials 3": {7, 3}, "3 dials 7": {3, 7}} {
		t.Run(name, func(t *testing.T) {
			a, b := endpoint(t, normalConfig(t, 2, features[0])), endpoint(t, normalConfig(t, 3, features[1]))
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			addr, err := b.Address()
			if err != nil {
				t.Fatal(err)
			}
			if c, err := a.Dial(ctx, uid(3), addr, Control); err == nil {
				_ = c.Close()
				t.Fatal("a session between two capabilities")
			}
		})
	}
}

// On a session of features 3 a transaction kind never leaves the node, and the
// session goes on; on one of features 7 it arrives unchanged.
func TestTransactionKindsOnASession(t *testing.T) {
	for _, features := range []uint64{3, 7} {
		a, b := endpoint(t, normalConfig(t, 2, features)), endpoint(t, normalConfig(t, 3, features))
		connect(t, a, b, Control)
		x, y := connect(t, a, b, Live)
		want, err := EncodeNormalCapability(NormalCapability{3, 3, 3, 3, features})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(x.NormalDescriptor(), want) || !bytes.Equal(y.NormalDescriptor(), want) {
			t.Fatalf("negotiated %x and %x", x.NormalDescriptor(), y.NormalDescriptor())
		}
		for _, payload := range transactionPayloads() {
			wire := transactionEnvelope(t, x, payload)
			err := x.SendNormal(context.Background(), wire)
			if (err == nil) != (features == 7) {
				t.Fatalf("features %d, %T: %v", features, payload, err)
			}
			if err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			f, err := y.Receive(ctx)
			cancel()
			if err != nil {
				t.Fatal(err)
			}
			if got, err := EncodeNormalFrame(f, MaxMessage, transactionCapability); err != nil || !bytes.Equal(got, wire) {
				t.Fatalf("%T changed in carriage: %v", payload, err)
			}
		}
		after := sessionControl(t, x, record.Cancel{Operation: uid(30)})
		if err := x.SendNormal(context.Background(), after); err != nil {
			t.Fatalf("features %d: the session ended: %v", features, err)
		}
		if got := receiveWire(t, y); !bytes.Equal(got, after) {
			t.Fatal("another envelope arrived first")
		}
	}
}

func transactionEnvelope(t *testing.T, c *Conn, payload any) []byte {
	t.Helper()
	info, local := c.Info(), c.endpoint.cfg.Identity
	header := record.ControlHeader{Authority: record.Hash{1}, Closure: uid(20), Sender: record.Launch{Node: local.Node, Incarnation: local.Incarnation}, Receiver: record.Launch{Node: info.Peer, Incarnation: info.Incarnation}, Session: info.Session}
	body, err := record.EncodeControl(record.NormalControl{Header: header, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	wire, err := EncodeNormalFrame(Frame{Kind: NormalControl, Class: info.Class, Session: info.Session, Connection: info.Connection, Source: local.Node, SourceIncarnation: local.Incarnation,
		Destination: info.Peer, DestinationIncarnation: info.Incarnation, Correlation: uid(16), Binding: uid(20), Body: body}, MaxMessage, transactionCapability)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// The greeting of features 3 is, byte for byte, the one of the software before
// the transaction kinds.
func TestRuntimeGreetingBytesUnchanged(t *testing.T) {
	const want = "000300000000000000000001" + "00001000" + "00000004" + "0000000000100000" + "00000002"
	body, err := EncodeNormalGreeting(NormalGreeting{Revision: 1, Limits: Limits{Message: 4096, Queue: 4, Bytes: 1 << 20, Operations: 2}, Cluster: uid(1), Capability: runtimeCapability})
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(body[:32]); got != want {
		t.Errorf("greeting %s", got)
	}
	if got := string(body[48:]); got != "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03\x00\x00\x00\x00\x00\x00\x00\x03" {
		t.Errorf("descriptor %x", got)
	}
}

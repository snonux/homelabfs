package transport

import (
	"bytes"
	"context"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

var orderCapability = NormalCapability{3, 3, 3, 3, 15}

// An order kind passes the envelope codec only with the capability that names it, on the
// live class; the bytes of every other kind do not depend on the feature.
func TestOrderKindsNeedTheirFeature(t *testing.T) {
	f, _ := controlFrame(t, NormalControl, Live, record.OrderKnown{Order: uid(0x70)})
	wire, err := EncodeNormalFrame(f, MaxMessage, orderCapability)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeNormalFrame(wire, MaxMessage, orderCapability); err != nil || !bytes.Equal(got.Body, f.Body) {
		t.Fatal(err)
	}
	for _, older := range []NormalCapability{runtimeCapability, transactionCapability} {
		if _, err := EncodeNormalFrame(f, MaxMessage, older); err == nil {
			t.Fatalf("encoded with features %d", older.Features)
		}
		if _, err := DecodeNormalFrame(wire, MaxMessage, older); err == nil {
			t.Fatalf("decoded with features %d", older.Features)
		}
	}
	f.Class = Control
	if _, err := EncodeNormalFrame(f, MaxMessage, orderCapability); err == nil {
		t.Fatal("passed on the control class")
	}
	for _, payload := range append(transactionPayloads(), record.Cancel{Operation: uid(30)}) {
		f, _ := controlFrame(t, NormalControl, Live, payload)
		with, err := EncodeNormalFrame(f, MaxMessage, orderCapability)
		if err != nil {
			t.Fatal(err)
		}
		if without, err := EncodeNormalFrame(f, MaxMessage, transactionCapability); err != nil || !bytes.Equal(with, without) {
			t.Fatalf("the feature changed %T: %v", payload, err)
		}
	}
}

// The greetings: features 15 differs from 7 in its one byte.
func TestOrderGreetingBytes(t *testing.T) {
	greet := func(c NormalCapability) []byte {
		b, err := EncodeNormalGreeting(NormalGreeting{Revision: 1, Limits: Limits{Message: 4096, Queue: 4, Bytes: 1 << 20, Operations: 2}, Cluster: uid(1), Capability: c})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	seven, fifteen := greet(transactionCapability), greet(orderCapability)
	if n := len(fifteen); fifteen[n-1] != 15 || seven[n-1] != 7 || !bytes.Equal(seven[:n-1], fifteen[:n-1]) {
		t.Fatalf("%x\n%x", seven, fifteen)
	}
}

// A node of before (features 3, or 7) and one that offers 15 have no session, in either
// role of the dial, and the refusal is that of the handshake: neither sends the other
// a kind that it does not know. Two that offer 15 exchange both kinds.
func TestOrderFeatureIsNeverLowered(t *testing.T) {
	for name, features := range map[string][2]uint64{"15 dials 3": {15, 3}, "3 dials 15": {3, 15}, "15 dials 7": {15, 7}, "7 dials 15": {7, 15}} {
		t.Run(name, func(t *testing.T) {
			a, b := endpoint(t, normalConfig(t, 2, features[0])), endpoint(t, normalConfig(t, 3, features[1]))
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			addr, err := b.Address()
			if err != nil {
				t.Fatal(err)
			}
			if c, err := a.Dial(ctx, uid(3), addr, Control); err == nil {
				t.Fatalf("a session: %+v", c.Info())
			}
		})
	}
	a, b := endpoint(t, normalConfig(t, 2, 15)), endpoint(t, normalConfig(t, 3, 15))
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dial(t.Context(), uid(3), addr, Control); err != nil {
		t.Fatal(err)
	}
}

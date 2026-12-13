package authz

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/secevent"
	"git.buetow.org/homelabfs/internal/transport"
)

type captured struct {
	mu     sync.Mutex
	events []secevent.Event
}

func (c *captured) hook(e secevent.Event) { c.mu.Lock(); c.events = append(c.events, e); c.mu.Unlock() }

func (c *captured) take() []secevent.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.events
	c.events = nil
	return out
}

func TestNilEventHookKeepsBehaviour(t *testing.T) {
	a := installedFor(t, nodeA)
	a.SetEventHook(nil)
	if err := a.Check(ident(alien), control(t, "cancel", alien, nodeA, id(0xd0)), transport.Incoming); err == nil {
		t.Fatal("alien allowed")
	}
}

func TestCheckDenialEmitsBoundedEvent(t *testing.T) {
	a := installedFor(t, nodeA)
	var c captured
	a.SetEventHook(c.hook)
	ready(t, a, nodeO, id(0xd1))
	if err := a.Check(ident(nodeO), control(t, "cancel", nodeO, nodeA, id(0xd1)), transport.Incoming); err != nil {
		t.Fatal(err)
	}
	if got := c.take(); len(got) != 0 {
		t.Fatalf("allowed frame emitted %+v", got)
	}
	f := control(t, "cancel", alien, nodeA, id(0xd2))
	if err := a.Check(ident(alien), f, transport.Incoming); err == nil {
		t.Fatal("alien allowed")
	}
	got := c.take()
	want := secevent.Event{Reason: secevent.AuthzFrameDenied, Cluster: id(1), Peer: alien.Node, PeerIncarnation: alien.Incarnation, Volume: id(0x11), Kind: uint16(transport.NormalControl), Direction: uint8(transport.Incoming)}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("events %+v, want %+v", got, want)
	}
}

func TestNegotiationRefusalEmitsEvent(t *testing.T) {
	a := installedFor(t, nodeA)
	var c captured
	a.SetEventHook(c.hook)
	if err := a.Negotiate(ident(alien), id(0xd3), runtimeCap[:]); err == nil {
		t.Fatal("alien negotiated")
	}
	got := c.take()
	if len(got) != 1 || got[0].Reason != secevent.AuthzNegotiationRefused || got[0].Peer != alien.Node || got[0].Cluster != id(1) {
		t.Fatalf("events %+v", got)
	}
	negotiate(t, a, nodeO, id(0xd4))
	if got := c.take(); len(got) != 0 {
		t.Fatalf("accepted negotiation emitted %+v", got)
	}
}

// TestHookMayReenterAuthorizer pins that the hook runs outside the lock.
func TestHookMayReenterAuthorizer(t *testing.T) {
	a := installedFor(t, nodeA)
	a.SetEventHook(func(secevent.Event) { _ = a.Permitted(nodeO) })
	_ = a.Check(ident(alien), control(t, "cancel", alien, nodeA, id(0xd5)), transport.Incoming)
	_ = a.Negotiate(ident(alien), id(0xd6), runtimeCap[:])
}

// FuzzDeniedEventCarriesNoPayload sends frames whose body is a marker payload
// from a launch outside the authority, and from an admitted peer with a
// garbage body, and checks every emitted event renders none of the payload.
func FuzzDeniedEventCarriesNoPayload(f *testing.F) {
	f.Add([]byte("HFS-SECRET-MARKER-file-contents"), uint8(transport.NormalControl))
	f.Add(bytes.Repeat([]byte{0x5a}, 128), uint8(transport.Data))
	f.Add([]byte("password=hunter2-credential"), uint8(transport.Accepted))
	f.Fuzz(func(t *testing.T, payload []byte, kind uint8) {
		// The fixed marker prefix makes any match a real leak, not a
		// collision with zero bytes of an identifier's hex.
		payload = append([]byte("HFS-PAYLOAD-MARKER:"), payload...)
		if len(payload) > 1024 {
			return
		}
		a := installedFor(t, nodeA)
		var c captured
		a.SetEventHook(c.hook)
		ready(t, a, nodeO, id(0xd7))
		for _, sender := range []struct {
			l       record.Launch
			session record.UUID
		}{{alien, id(0xd8)}, {nodeO, id(0xd7)}} {
			fr := frame(sender.l, nodeA, sender.session, transport.Kind(kind), transport.Control, payload)
			_ = a.Check(ident(sender.l), fr, transport.Incoming)
		}
		for _, e := range c.take() {
			for _, text := range []string{e.String(), fmt.Sprintf("%+v", e), fmt.Sprintf("%#v", e)} {
				if strings.Contains(text, string(payload)) || strings.Contains(text, hex.EncodeToString(payload)) || strings.Contains(text, fmt.Sprintf("%d", payload)) {
					t.Fatalf("event rendering contains payload: %s", text)
				}
			}
		}
	})
}

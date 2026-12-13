package transport

import (
	"context"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/secevent"
)

type deny struct{}

func (deny) Check(cluster.Identity, Frame, Direction) error { return fmt.Errorf("denied") }

type events struct {
	mu  sync.Mutex
	got []secevent.Event
}

func (e *events) hook(ev secevent.Event) { e.mu.Lock(); e.got = append(e.got, ev); e.mu.Unlock() }
func (e *events) take() []secevent.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.got
	e.got = nil
	return out
}

func TestStreamDenialEmitsSecurityEvent(t *testing.T) {
	for _, a := range []Authorizer{nil, deny{}} {
		var ev events
		cfg := config(t, 2)
		cfg.Authorizer, cfg.SecurityEvents = a, ev.hook
		e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
		c, _ := connect(t, e, b, Control)
		if err := c.Send(context.Background(), OpenStream, uid(40), uid(41), []byte("HFS-SECRET-MARKER")); err == nil {
			t.Fatalf("%T allowed a stream", a)
		}
		want := secevent.Event{Reason: secevent.TransportStreamDenied, Cluster: uid(1), Peer: uid(3), PeerIncarnation: uid(13), Kind: uint16(OpenStream), Direction: uint8(Outgoing)}
		if got := ev.take(); len(got) != 1 || got[0] != want {
			t.Fatalf("%T events %+v, want %+v", a, got, want)
		}
	}
}

func TestAllowedTrafficEmitsNoEvent(t *testing.T) {
	var ev events
	cfg := config(t, 2)
	cfg.SecurityEvents = ev.hook
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, e, b, Control)
	if err := c.Send(context.Background(), OpenStream, uid(40), uid(41), nil); err != nil {
		t.Fatal(err)
	}
	if got := ev.take(); len(got) != 0 {
		t.Fatalf("events %+v", got)
	}
}

func TestNegotiationRefusalEmitsSecurityEvent(t *testing.T) {
	var ev events
	n := &negotiator{descriptor: []byte("HFSNCAP\x00"), err: fmt.Errorf("refused")}
	cfg := config(t, 2)
	cfg.Authorizer, cfg.SecurityEvents = n, ev.hook
	e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, e, b, Control)
	if err := e.NegotiateNormal(c, []byte("HFS-SECRET-MARKER-descriptor")); err == nil {
		t.Fatal("refusal ignored")
	}
	got := ev.take()
	if len(got) != 1 || got[0].Reason != secevent.TransportNegotiationRefused || got[0].Peer != uid(3) || got[0].PeerIncarnation != uid(13) {
		t.Fatalf("events %+v", got)
	}
}

// FuzzDeniedStreamEventCarriesNoPayload checks that the event for a denied
// outgoing stream frame renders none of its marker body.
func FuzzDeniedStreamEventCarriesNoPayload(f *testing.F) {
	f.Add([]byte("HFS-SECRET-MARKER-file-contents"))
	f.Add([]byte("token=credential-0123456789abcdef"))
	f.Fuzz(func(t *testing.T, payload []byte) {
		// The fixed marker prefix makes any match a real leak, not a
		// collision with zero bytes of an identifier's hex.
		payload = append([]byte("HFS-PAYLOAD-MARKER:"), payload...)
		if len(payload) > 1024 {
			return
		}
		var ev events
		cfg := config(t, 2)
		cfg.Authorizer, cfg.SecurityEvents = deny{}, ev.hook
		e, b := endpoint(t, cfg), endpoint(t, config(t, 3))
		c, _ := connect(t, e, b, Control)
		_ = c.Send(context.Background(), OpenStream, uid(40), uid(41), payload)
		got := ev.take()
		if len(got) != 1 {
			t.Fatalf("events %+v", got)
		}
		for _, text := range []string{got[0].String(), fmt.Sprintf("%+v", got[0]), fmt.Sprintf("%#v", got[0])} {
			if strings.Contains(text, string(payload)) || strings.Contains(text, hex.EncodeToString(payload)) || strings.Contains(text, fmt.Sprintf("%d", payload)) {
				t.Fatalf("event rendering contains payload: %s", text)
			}
		}
	})
}

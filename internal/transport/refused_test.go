package transport

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/secevent"
)

// waitEvents waits for n events and a moment for one too many.
func waitEvents(t *testing.T, ev *events, n int) (got []secevent.Event) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); len(got) < n && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		got = append(got, ev.take()...)
	}
	time.Sleep(20 * time.Millisecond)
	if got = append(got, ev.take()...); len(got) != n {
		t.Fatalf("%d events, want %d: %v", len(got), n, got)
	}
	return got
}

func listenAt3(t *testing.T, network Network) (*Endpoint, *events) {
	t.Helper()
	var ev events
	cfg := secConfig(t, network, 3, n3v6)
	cfg.SecurityEvents = ev.hook
	return endpoint(t, cfg), &ev
}

// SEC01, SEC03, SEC04: who comes from an address without an admitted node is named by it.
func TestRefusedSourceIsAnEvent(t *testing.T) {
	network := newMemNet()
	b, ev := listenAt3(t, network)
	want := secevent.Event{Reason: secevent.TransportSourceRefused, Cluster: uid(1), Source: secevent.SourceOf(stray), Direction: uint8(Incoming)}
	if helloAnswered(t, network, stray, b, 1) {
		t.Fatal("answered a stray")
	}
	if got := waitEvents(t, ev, 1); got[0] != want {
		t.Fatalf("%v", got)
	}
	b.Revoke(uid(2))
	want.Peer, want.Source = uid(2), secevent.SourceOf(n2v6)
	if helloAnswered(t, network, n2v6, b, 1) {
		t.Fatal("answered a revoked node")
	}
	if got := waitEvents(t, ev, 1); got[0] != want {
		t.Fatalf("%v", got)
	}
}

// SEC07: more handshakes at once than an address may have.
func TestBusySourceIsAnEvent(t *testing.T) {
	network := newMemNet()
	b, ev := listenAt3(t, network)
	addr, _ := b.Address()
	for range maxPendingPerSource + 1 {
		c, err := network.raw(context.Background(), n2v6, addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
	}
	if got := waitEvents(t, ev, 1); got[0].Reason != secevent.TransportSourceBusy || got[0].Peer != uid(2) {
		t.Fatalf("%v", got)
	}
}

// SEC02, SEC03, SEC10: what does not fit in a handshake is told once, with the node that has
// the address and not the one that was claimed.
func TestRefusedHandshakeIsAnEvent(t *testing.T) {
	for name, tc := range map[string]struct {
		from netip.Addr
		peer byte
		edit func(*Config)
	}{
		"another node's address": {n4v6, 4, func(*Config) {}},
		"another lifetime":       {n2v6, 2, func(c *Config) { c.Identity.Incarnation = uid(77) }},
		"another revision":       {n2v6, 2, func(c *Config) { c.Registry = secRegistry(t, 2) }},
	} {
		t.Run(name, func(t *testing.T) {
			network := newMemNet()
			b, ev := listenAt3(t, network)
			if err := b.ExpectIncarnation(uid(2), uid(12)); err != nil {
				t.Fatal(err)
			}
			network.source[n2v6] = tc.from
			cfg := secConfig(t, network, 2, n2v6)
			tc.edit(&cfg)
			if c, err := dialTo(endpoint(t, cfg), b); err == nil {
				_ = c.Close()
				t.Fatal("accepted")
			}
			want := secevent.Event{Reason: secevent.TransportHandshakeRefused, Cluster: uid(1), Peer: uid(tc.peer), Source: secevent.SourceOf(tc.from), Direction: uint8(Incoming)}
			if got := waitEvents(t, ev, 1); got[0] != want {
				t.Fatalf("%v, want %v", got[0], want)
			}
		})
	}
	t.Run("no greeting at all", func(t *testing.T) {
		network := newMemNet()
		b, ev := listenAt3(t, network)
		addr, _ := b.Address()
		c, err := network.raw(context.Background(), n2v6, addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte("GET / HTTP/1.1\r\n\r\n"))
		if got := waitEvents(t, ev, 1); got[0].Reason != secevent.TransportHandshakeRefused {
			t.Fatalf("%v", got)
		}
	})
}

// A dialler whose peer answers with another lifetime tells it too: the way there may lead to
// somebody else.
func TestRefusedAnswerIsAnEventOfTheDialler(t *testing.T) {
	network := newMemNet()
	b := endpoint(t, secConfig(t, network, 3, n3v6))
	var ev events
	cfg := secConfig(t, network, 2, n2v6)
	cfg.SecurityEvents = ev.hook
	a := endpoint(t, cfg)
	if err := a.ExpectIncarnation(uid(3), uid(88)); err != nil {
		t.Fatal(err)
	}
	if c, err := dialTo(a, b); err == nil {
		_ = c.Close()
		t.Fatal("accepted")
	}
	want := secevent.Event{Reason: secevent.TransportHandshakeRefused, Cluster: uid(1), Peer: uid(3), Source: secevent.SourceOf(n3v6), Direction: uint8(Outgoing)}
	if got := waitEvents(t, &ev, 1); got[0] != want {
		t.Fatalf("%v, want %v", got[0], want)
	}
}

// What happens between healthy nodes is no event: a session, a second one that crosses it, a
// connection that breaks in its handshake, and the end.
func TestOrdinaryEndsAreNoEvents(t *testing.T) {
	network := newMemNet()
	b, ev := listenAt3(t, network)
	a := endpoint(t, secConfig(t, network, 2, n2v6))
	c, d := connect(t, a, b, Control)
	pingPong(t, c, d, 40)
	if x, err := dialTo(endpoint(t, secConfig(t, network, 2, n2alt)), b); err == nil {
		_ = x.Close()
		t.Fatal("two control sessions")
	}
	addr, _ := b.Address()
	raw, err := network.raw(context.Background(), n4v6, addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	_ = a.Close()
	waitNoSession(t, b, uid(2))
	_ = b.Close()
	waitEvents(t, ev, 0)
}

// ForgetIncarnation lets another launch greet after a connection has ended, and only then,
// and only if that connection's own launch is the expected one.
func TestForgetIncarnation(t *testing.T) {
	a, b, c, d := pair(t)
	expected := func() (fsapi.UUID, bool) {
		b.mu.Lock()
		defer b.mu.Unlock()
		inc, ok := b.incarnations[d.peer]
		return inc, ok
	}
	b.ForgetIncarnation(d)
	if inc, ok := expected(); !ok || inc != a.cfg.Identity.Incarnation {
		t.Fatalf("a living connection lost its launch: %v %v", inc, ok)
	}
	_ = c.Close()
	_ = d.Close()
	b.mu.Lock()
	b.incarnations[d.peer] = uid(77)
	b.mu.Unlock()
	b.ForgetIncarnation(d)
	if inc, _ := expected(); inc != uid(77) {
		t.Fatalf("an old connection changed a newer expectation to %v", inc)
	}
	b.mu.Lock()
	b.incarnations[d.peer] = d.peerInc
	b.mu.Unlock()
	b.ForgetIncarnation(d)
	if inc, ok := expected(); ok {
		t.Fatalf("still %v", inc)
	}
}

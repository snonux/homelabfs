package daemoncli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// fakeConn is an accepted connection for the pairing tests.
type fakeConn struct {
	info   transport.Info
	closed bool
}

func (f *fakeConn) Info() transport.Info { return f.info }
func (f *fakeConn) Close() error         { f.closed = true; return nil }

func accepted(peer, session byte, class transport.Class) *fakeConn {
	return &fakeConn{info: transport.Info{Peer: uuidN(peer), Session: uuidN(session), Class: class}}
}

// A control and live connection of one session pair in either order; a
// connection of another session replaces (and closes) the held half; a bulk
// connection is closed and changes nothing.
func TestPendingSessionsPair(t *testing.T) {
	for _, order := range [][2]transport.Class{{transport.Control, transport.Live}, {transport.Live, transport.Control}} {
		m := pendingSessions{}
		if _, ok := m.add(accepted(1, 10, order[0])); ok || len(m) != 1 {
			t.Fatal("half a session opened or was not held")
		}
		if p, ok := m.add(accepted(1, 10, order[1])); !ok || p.control == nil || p.live == nil || len(m) != 0 {
			t.Fatal("a complete session did not pair")
		}
	}
	m := pendingSessions{}
	old := accepted(1, 10, transport.Control)
	m.add(old)
	if _, ok := m.add(accepted(1, 11, transport.Live)); ok || !old.closed {
		t.Fatal("connections of two sessions paired, or the stale half stayed open")
	}
	bulk := accepted(1, 11, transport.Bulk)
	if _, ok := m.add(bulk); ok || !bulk.closed || m[uuidN(1)].live == nil {
		t.Fatal("a bulk connection was carried or dropped the held half")
	}
}

// At most maxPendingPeers half-sessions are held; one more is closed.
func TestPendingSessionsBound(t *testing.T) {
	m := pendingSessions{}
	for i := range maxPendingPeers {
		m.add(accepted(byte(i+1), 1, transport.Control))
	}
	extra := accepted(200, 1, transport.Control)
	if _, ok := m.add(extra); ok || !extra.closed || len(m) != maxPendingPeers {
		t.Fatalf("held %d half-sessions; extra closed %v", len(m), extra.closed)
	}
}

// A failed dial waits tick*2^(n-1), capped; a successful one resets it.
func TestDialBackoff(t *testing.T) {
	tick, maxDelay := time.Second, 30*time.Second
	for n, want := range map[int]time.Duration{1: time.Second, 2: 2 * time.Second, 5: 16 * time.Second, 6: 30 * time.Second, 60: 30 * time.Second} {
		if got := backoffDelay(n, tick, maxDelay); got != want {
			t.Fatalf("backoff after %d failures: %v, want %v", n, got, want)
		}
	}
	var b dialBackoff
	peer, now := fsapi.UUID{1}, time.Unix(1000, 0)
	if !b.due(peer, now) {
		t.Fatal("a fresh peer is not due")
	}
	for range 3 {
		b.record(peer, errors.New("down"), now, tick, maxDelay)
	}
	if b.due(peer, now.Add(3*time.Second)) || !b.due(peer, now.Add(4*time.Second)) {
		t.Fatal("third failure does not wait 4 s")
	}
	b.record(peer, nil, now, tick, maxDelay)
	if !b.due(peer, now) || b.failures[peer] != 0 {
		t.Fatal("a successful dial did not reset the backoff")
	}
}

// The disposable daemon's refusal names the normal node start.
func TestAllOriginServeRefusalNamesReplicationServe(t *testing.T) {
	if !strings.Contains(errAllOriginServe.Error(), "replication-serve") {
		t.Fatal(errAllOriginServe)
	}
}

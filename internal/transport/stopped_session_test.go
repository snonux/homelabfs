package transport

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// lateNet is TCP on which the writer of a connection, while hold is set, comes back from a
// Write only when release is closed. A Conn that stops meanwhile stays attached to its
// Endpoint, as it does for a moment on a loaded machine.
type lateNet struct {
	TCP
	mu      sync.Mutex
	hold    bool
	entered chan struct{}
	release chan struct{}
	dialled func() // runs in each Dial, before it
}

type lateConn struct {
	net.Conn
	n *lateNet
}

type lateListener struct {
	net.Listener
	n *lateNet
}

func (l lateListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return lateConn{c, l.n}, nil
}

func (n *lateNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := n.TCP.Listen(ctx, a)
	return lateListener{l, n}, err
}

func (n *lateNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	n.mu.Lock()
	f := n.dialled
	n.mu.Unlock()
	if f != nil {
		f()
	}
	c, err := n.TCP.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return lateConn{c, n}, nil
}

func (c lateConn) Write(b []byte) (int, error) {
	w, err := c.Conn.Write(b)
	c.n.mu.Lock()
	hold := c.n.hold
	c.n.hold = false
	c.n.mu.Unlock()
	if hold {
		close(c.n.entered)
		<-c.n.release
	}
	return w, err
}

// stopLate stops c, an established connection of n's Endpoint, and leaves it attached until
// n.release is closed. other is its far end.
func stopLate(t *testing.T, n *lateNet, c, other *Conn) {
	t.Helper()
	go func() { _, _ = other.Receive(context.Background()) }() // the ping, or its reader waits
	n.mu.Lock()
	n.hold = true
	n.mu.Unlock()
	go func() { _ = c.sendFrame(context.Background(), ping(c, 9)) }()
	<-n.entered
	c.stop()
}

// lateEndpoint is a node over a lateNet, which is released before the Endpoint drains.
func lateEndpoint(t *testing.T, node byte) (*Endpoint, *lateNet, func()) {
	cfg := config(t, node)
	cfg.Timeout = 5 * time.Second
	n := &lateNet{entered: make(chan struct{}), release: make(chan struct{})}
	cfg.Network = n
	e := endpoint(t, cfg)
	release := sync.OnceFunc(func() { close(n.release) })
	t.Cleanup(release)
	return e, n, release
}

func attached(e *Endpoint, c *Conn) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.conns[c]
}

// A control connection that has stopped and is not detached yet is no session: the next
// control session is not a duplicate of it, whichever side it is that still has it. When the old
// one is detached at last, that takes nothing from the new one.
func TestStoppedSessionIsNoDuplicate(t *testing.T) {
	for _, side := range []string{"dialer", "acceptor"} {
		t.Run(side, func(t *testing.T) {
			a, an, freeA := lateEndpoint(t, 2)
			b, bn, freeB := lateEndpoint(t, 3)
			c, d := connect(t, a, b, Control)
			x, y := connect(t, a, b, Live)
			slow, other, n, e, far, free := c, d, an, a, b, freeA
			if side == "acceptor" {
				slow, other, n, e, far, free = d, c, bn, b, a, freeB
			}
			stopLate(t, n, slow, other)
			awaitNoSession(t, far) // the other side sees the end and has cleared it
			if !attached(e, slow) || !e.currentSession(slow.peer) {
				t.Fatal("the old connection is detached: the test shows nothing")
			}
			c2, d2 := connect(t, a, b, Control)
			if c2.Info().Session == c.Info().Session || !x.stopped() || !y.stopped() {
				t.Fatal("the live connections of the old session go on")
			}
			free()
			for deadline := time.Now().Add(3 * time.Second); attached(e, slow); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("never detached")
				}
			}
			x2, y2 := connect(t, a, b, Live)
			for _, c := range []*Conn{c2, d2, x2, y2} {
				if !c.endpoint.current(c) {
					t.Error("the new session ended with the old one")
				}
			}
		})
	}
}

func awaitNoSession(t *testing.T, e *Endpoint) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		e.mu.Lock()
		n := len(e.sessions)
		e.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the session is still there")
		}
	}
}

// The old session ends while the next control dial is under way: that dial goes on. One for
// a live connection of the old session does not.
func TestSessionEndSparesTheNextControlDial(t *testing.T) {
	a, an, _ := lateEndpoint(t, 2)
	b := endpoint(t, config(t, 3))
	c, _ := connect(t, a, b, Control)
	an.mu.Lock()
	an.dialled = func() {
		_ = c.Close() // and so detached, within the dial
		awaitNoSession(t, b)
	}
	an.mu.Unlock()
	c2, _ := connect(t, a, b, Control)
	an.mu.Lock()
	an.dialled = func() { _ = c2.Close() }
	an.mu.Unlock()
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dial(t.Context(), uid(3), addr, Live); err == nil {
		t.Fatal("a live connection of a session that is over")
	}
}

// Revoke, and with it ExpectIncarnation, ends also a control dial that is under way.
func TestRevokeEndsAControlDial(t *testing.T) {
	a, an, _ := lateEndpoint(t, 2)
	b := endpoint(t, config(t, 3))
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	an.dialled = func() { a.Revoke(uid(3)) }
	if _, err := a.Dial(t.Context(), uid(3), addr, Control); err == nil {
		t.Fatal("dialled a revoked peer")
	}
}

// A session whose control connection lives is a duplicate for the next one, on both sides.
func TestLivingSessionStaysADuplicate(t *testing.T) {
	a, b, c, d := pair(t)
	addr, err := b.Address()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dial(t.Context(), uid(3), addr, Control); err == nil {
		t.Fatal("a second control session")
	}
	a.mu.Lock()
	delete(a.sessions, uid(3)) // only b still knows the first
	a.mu.Unlock()
	if _, err := a.Dial(t.Context(), uid(3), addr, Control); err == nil {
		t.Fatal("the acceptor took a second control session")
	}
	if !b.current(d) || c.stopped() {
		t.Fatal("the first session ended")
	}
}

// The same at the install, for a session that came and stopped during the handshake.
func TestInstallOverAStoppedSession(t *testing.T) {
	a, an, _ := lateEndpoint(t, 2)
	b := endpoint(t, config(t, 3))
	c, d := connect(t, a, b, Control)
	next := newConn(a, c.raw, a.cfg.Limits, time.Second)
	next.peer, next.peerInc, next.class = c.peer, c.peerInc, Control
	hello := Frame{Source: c.peer, SourceIncarnation: c.peerInc}
	if err := a.install(next, hello, uid(77), a.cfg.Limits); err == nil {
		t.Fatal("installed over a living session")
	}
	stopLate(t, an, c, d)
	if err := a.install(next, hello, uid(77), a.cfg.Limits); err != nil || next.stopped() || !a.currentSession(c.peer) {
		t.Fatal(err)
	}
}

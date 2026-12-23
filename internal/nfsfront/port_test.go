package nfsfront

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

// wantEnd waits until the server ended the connection, without a byte before that.
func wantEnd(t *testing.T, what string, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(20 * time.Second))
	n, err := c.Read(make([]byte, 1))
	var timeout net.Error
	if err == nil || errors.As(err, &timeout) && timeout.Timeout() {
		t.Errorf("%s: %d bytes, %v", what, n, err)
	}
}

func portServer(t *testing.T) (*Authority, net.Listener) {
	t.Helper()
	r, auth := newRig(t, nil), NewAuthority()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveOn(t, r, auth, ln)
	return auth, ln
}

// registered waits until Serve took the listener.
func registered(t *testing.T, s *Server) *port {
	t.Helper()
	for range 2000 {
		s.mu.Lock()
		n := len(s.ports)
		s.mu.Unlock()
		if n == 1 {
			return s.ports[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("Serve does not run")
	return nil
}

func dial(t *testing.T, address string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// TestRevokeAllEndsUnusedConnections: Revoke leaves a connection without an admitted
// call alone, as before; RevokeAll ends it, and the address accepts new ones.
func TestRevokeAllEndsUnusedConnections(t *testing.T) {
	auth, ln := portServer(t)
	unused := dial(t, ln.Addr().String())
	time.Sleep(50 * time.Millisecond) // accepted or not: both must end
	if err := auth.Revoke(t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = unused.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var timeout net.Error
	if _, err := unused.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatal("Revoke ended an unbound connection:", err)
	}
	for range 3 {
		if err := auth.RevokeAll(t.Context()); err != nil {
			t.Fatal(err)
		}
		wantEnd(t, "unused", unused)
		unused = dial(t, ln.Addr().String())
	}
}

// TestRevokeAllWithoutItsAddress: while the address cannot be opened again RevokeAll
// fails and nothing is accepted; a later call repairs it.
func TestRevokeAllWithoutItsAddress(t *testing.T) {
	auth, ln := portServer(t)
	s := auth.servers[0]
	p := registered(t, s)
	good := p.addr
	blocker, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	p.addr = blocker.Addr()
	s.mu.Unlock()
	for range 2 {
		if err := auth.RevokeAll(t.Context()); err == nil {
			t.Fatal("reopened a taken address")
		}
		if !auth.ListenerLost() {
			t.Fatal("the lost listener is not reported")
		}
		if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
			_ = c.Close()
			t.Fatal("the old listener is open")
		}
	}
	s.mu.Lock()
	p.addr = good
	s.mu.Unlock()
	if err := errors.Join(auth.RevokeAll(t.Context()), blocker.Close()); err != nil || auth.ListenerLost() {
		t.Fatal(err)
	}
	dial(t, ln.Addr().String())
}

// TestServeAfterRevokeAll: a listener that is served only after a RevokeAll can have
// collected connections before it, so it is replaced too.
func TestServeAfterRevokeAll(t *testing.T) {
	r, auth := newRig(t, nil), NewAuthority()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	early := dial(t, ln.Addr().String())
	s, err := New(Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: auth})
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.RevokeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(ln) }()
	wantEnd(t, "early", early)
	registered(t, s)
	dial(t, ln.Addr().String())
	if err := errors.Join(s.Close(), <-done); err != nil {
		t.Fatal(err)
	}
}

// TestRevokeAllUnderLoad: clients connect without a pause while the listener is
// replaced again and again. No reopen fails, no slot leaks, and the address answers.
func TestRevokeAllUnderLoad(t *testing.T) {
	auth, ln := portServer(t)
	s := auth.servers[0]
	registered(t, s)
	address := ln.Addr().String()
	stop := make(chan struct{})
	var clients sync.WaitGroup
	for range 6 {
		clients.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, err := net.DialTimeout("tcp", address, time.Second)
				if err != nil {
					continue
				}
				_, _ = c.Write([]byte{0x80, 0, 0, 40, 1})
				time.Sleep(time.Millisecond)
				_ = c.Close()
			}
		})
	}
	for i := range 300 {
		if err := auth.RevokeAll(t.Context()); err != nil {
			t.Error(i, err)
		}
	}
	close(stop)
	clients.Wait()
	if err := auth.RevokeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	c := dial(t, address)
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var timeout net.Error
	if _, err := c.Read(make([]byte, 1)); !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Error("the new connection ended:", err)
	}
	s.mu.Lock()
	open := len(s.conns)
	s.mu.Unlock()
	if len(s.slots) != open || open > 1 {
		t.Error("slots", len(s.slots), "connections", open)
	}
}

// TestRevokeAllBesideClose: a server that closes meanwhile opens nothing again, and
// Serve returns.
func TestRevokeAllBesideClose(t *testing.T) {
	r := newRig(t, nil)
	for range 20 {
		auth := NewAuthority()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: auth})
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- s.Serve(ln) }()
		registered(t, s)
		var both sync.WaitGroup
		both.Go(func() { _ = auth.RevokeAll(context.Background()) })
		both.Go(func() { _ = s.Close() })
		both.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if c, err := net.Dial("tcp", ln.Addr().String()); err == nil {
			_ = c.Close()
			t.Fatal("still listens after Close")
		}
	}
}

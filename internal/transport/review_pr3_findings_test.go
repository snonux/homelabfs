package transport

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

// FINDING: Changed runs under the lock that Close needs, and the endpoint closes under its own. The daemon's
// Changed writes a log line: a log that takes nothing stops the whole endpoint.
func TestReviewPR3AStuckLogStopsNoEndpoint(t *testing.T) {
	network := newMemNet()
	w := &ways{}
	stuck, free := make(chan struct{}), make(chan struct{})
	p := &Pinned{Network: network, Interface: "wgtest", Every: time.Hour, way: w.way, Changed: func(netip.Addr, error) { close(stuck); <-free }}
	a, b := endpoint(t, secConfig(t, p, 2, n2v6)), endpoint(t, secConfig(t, network, 3, n3v6))
	defer close(free)
	connect(t, a, b, Control)
	w.move(errors.New("away"))
	go func() { _, _ = p.Dial(t.Context(), netip.AddrPortFrom(n2v6, 0), netip.AddrPortFrom(n4v6, 7)) }()
	<-stuck
	go a.Revoke(uid(3))
	time.Sleep(50 * time.Millisecond)
	done := make(chan struct{})
	go func() { _ = a.RegistryRevision(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the endpoint stands still")
	}
}

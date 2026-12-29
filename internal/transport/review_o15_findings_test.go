package transport

import (
	"context"
	"sync"
	"testing"
	"time"
)

// FINDING: with the version gate the end of this daemon is told as a refusal of a peer
// (checkGreetingPeer in version.go says "revoked peer" for e.closed, in a frameError).
func TestReviewO15GateEndIsNoRefusal(t *testing.T) {
	hello := o15Hello(t, func(*Frame) {})
	network := &o15EndNet{memNet: newMemNet(), at: len(hello)}
	var ev events
	cfg := secConfig(t, network, 3, n3v6)
	cfg.SecurityEvents, cfg.VersionGate = ev.hook, true
	b := endpoint(t, cfg)
	var once sync.Once
	network.end = func() {
		once.Do(func() {
			go func() { _ = b.Close() }()
			for closed := false; !closed; time.Sleep(time.Millisecond) {
				b.mu.Lock()
				closed = b.closed
				b.mu.Unlock()
			}
		})
	}
	addr, _ := b.Address()
	c, err := network.raw(context.Background(), n2v6, addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = writeAll(c, hello)
	time.Sleep(100 * time.Millisecond)
	_ = c.Close()
	if got := ev.take(); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

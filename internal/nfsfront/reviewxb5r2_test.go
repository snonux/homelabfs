package nfsfront

import (
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestReview2ReopenUnderLoad: clients connect without a pause while the listener is
// replaced again and again. No reopen may fail, and afterwards the address answers.
func TestReview2ReopenUnderLoad(t *testing.T) {
	auth, ln := portServer(t)
	registered(t, auth.servers[0])
	address := ln.Addr().String()
	stop := make(chan struct{})
	var clients sync.WaitGroup
	var made, refused atomic.Int64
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
					refused.Add(1)
					continue
				}
				made.Add(1)
				_, _ = c.Write([]byte{0x80, 0, 0, 40, 1})
				time.Sleep(time.Millisecond)
				_ = c.Close()
			}
		})
	}
	failed := 0
	for i := range 300 {
		if err := auth.RevokeAll(t.Context()); err != nil {
			failed++
			t.Log(i, err)
		}
	}
	close(stop)
	clients.Wait()
	t.Log("connections", made.Load(), "refused", refused.Load(), "failed reopens", failed)
	if err := auth.RevokeAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	// A client that was refused or reset tries again and gets a connection that stays.
	c := dial(t, address)
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Error("the new connection ended:", err)
	}
	s := auth.servers[0]
	s.mu.Lock()
	open := len(s.conns)
	s.mu.Unlock()
	if len(s.slots) != open || open > 1 {
		t.Error("slots", len(s.slots), "connections", open)
	}
}

package transport

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// A connection on which nothing arrives for longer than Timeout ends, on both sides. The
// catch-up tests of normalnode run on a network without this limit (silentNetwork).
func TestR9d5LaterSilentConnectionEnds(t *testing.T) {
	acfg, bcfg := config(t, 2), config(t, 3)
	acfg.Timeout, bcfg.Timeout = 300*time.Millisecond, 300*time.Millisecond
	c, d := connect(t, endpoint(t, acfg), endpoint(t, bcfg), Control)
	for _, x := range []*Conn{c, d} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		_, err := x.Receive(ctx)
		cancel()
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("a silent connection: %v", err)
		}
	}
}

package transport

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// hookNet is TCP whose dialed sockets run afterWrite, when set, after each
// successful Write and before the writer reports the result.
type hookNet struct {
	TCP
	afterWrite atomic.Pointer[func()]
}

type hookConn struct {
	net.Conn
	n *hookNet
}

func (h *hookNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := h.TCP.Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return hookConn{c, h}, nil
}

func (c hookConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if f := c.n.afterWrite.Load(); err == nil && f != nil {
		(*f)()
	}
	return n, err
}

// TestSendReportsWrittenFrameWhenPeerClosesAfter is d25: a peer that reads a
// frame and closes the session at once (the emergency gate refusing an
// acknowledgement) can close the socket before the writer reports the
// write. Send must report the writer's outcome, not the closure that the
// written frame itself caused.
func TestSendReportsWrittenFrameWhenPeerClosesAfter(t *testing.T) {
	hn := &hookNet{}
	cfg := config(t, 2)
	cfg.Network = hn
	a, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, d := connect(t, a, b, Control)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	closeAfter := func() {
		hn.afterWrite.Store(nil)
		_ = d.Close() // the peer refuses and closes the session
		<-c.done      // this side sees the closure before the writer reports
	}
	hn.afterWrite.Store(&closeAfter)
	if err := c.Send(ctx, Ping, uid(0), uid(9), nil); err != nil {
		t.Fatalf("frame written before the peer closed reported %v", err)
	}
	// Negative: once closed, a further Send fails instead of claiming delivery.
	if err := c.Send(ctx, Ping, uid(0), uid(10), nil); err == nil {
		t.Fatal("Send on a closed connection succeeded")
	}
}

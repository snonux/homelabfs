package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"runtime"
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
	if err := c.Send(ctx, Ping, uid(0), uid(10), nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Send on a closed connection: got %v, want net.ErrClosed", err)
	}
}

// ping is the frame Send would build for a Ping on c.
func ping(c *Conn, correlation byte) Frame {
	id := c.endpoint.cfg.Identity
	return Frame{Kind: Ping, Class: c.class, Session: c.session, Connection: c.connection, Source: id.Node,
		SourceIncarnation: id.Incarnation, Destination: c.peer, DestinationIncarnation: c.peerInc, Correlation: uid(correlation)}
}

// sendBounded runs sendFrame with no deadline of its own and fails the test
// unless it returns within 2 s: a queued request nobody answers hangs.
func sendBounded(t *testing.T, c *Conn, f Frame) error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- c.sendFrame(context.Background(), f) }()
	select {
	case err := <-result:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("sendFrame did not return: its queued request was never answered")
		return nil
	}
}

// TestSendFrameAfterWriterExitReturns pins sendFrame's stopped() check under
// budgetMu: once the Conn is stopped and its writer has exited, nothing
// would answer a newly queued request. sendFrame is called directly because
// Send's authorize already refuses a stopped Conn.
func TestSendFrameAfterWriterExitReturns(t *testing.T) {
	_, _, c, _ := pair(t)
	if err := c.Close(); err != nil { // stops c and waits for its writer
		t.Fatal(err)
	}
	if err := sendBounded(t, c, ping(c, 9)); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("got %v, want net.ErrClosed", err)
	}
}

// TestWriterAnswersRequestTakenAfterStop pins the writer's stopped() branch:
// with a request queued behind a write in progress, stop the Conn and let
// the write finish. The writer's select then sees c.done and the queued
// request together and picks one at random; if it takes the request it must
// answer it, because drainQueue no longer can. 32 rounds miss that branch
// with probability 2^-32.
func TestWriterAnswersRequestTakenAfterStop(t *testing.T) {
	for i := 0; i < 32; i++ {
		writerTakesAfterStop(t)
	}
}

func writerTakesAfterStop(t *testing.T) {
	hn := &hookNet{}
	cfg := config(t, 2)
	cfg.Network = hn
	a, b := endpoint(t, cfg), endpoint(t, config(t, 3))
	c, _ := connect(t, a, b, Control)
	entered, release := make(chan struct{}), make(chan struct{})
	hold := func() { hn.afterWrite.Store(nil); close(entered); <-release }
	hn.afterWrite.Store(&hold)
	first := make(chan error, 1)
	go func() { first <- c.sendFrame(context.Background(), ping(c, 9)) }()
	<-entered // the writer is inside the first Write
	second := make(chan error, 1)
	go func() { second <- c.sendFrame(context.Background(), ping(c, 10)) }()
	for len(c.queue) == 0 { // the second request is queued behind it
		runtime.Gosched()
	}
	c.stop()
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first frame was written but reported %v", err)
	}
	select {
	case err := <-second:
		if !errors.Is(err, net.ErrClosed) {
			t.Fatalf("queued frame after stop: got %v, want net.ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued frame after stop was never answered")
	}
}

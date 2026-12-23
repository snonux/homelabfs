package normalnode

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/sim"
	"git.buetow.org/homelabfs/internal/transport"
)

// stallNet is TCP with small socket buffers. While it is stalled, no
// connection its node accepted reads anything.
type stallNet struct {
	transport.TCP
	mu   sync.Mutex
	open chan struct{} // closed: reads pass
}

func newStallNet() *stallNet {
	s := &stallNet{open: make(chan struct{})}
	close(s.open)
	return s
}

func (s *stallNet) stall() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.open = make(chan struct{})
}

func (s *stallNet) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.open)
}

func (s *stallNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := s.TCP.Listen(ctx, a)
	return stallListener{l, s}, err
}

func (s *stallNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	c, err := s.TCP.Dial(ctx, local, remote)
	if err == nil {
		err = c.(*net.TCPConn).SetWriteBuffer(4096)
	}
	return c, err
}

type stallListener struct {
	net.Listener
	s *stallNet
}

func (l stallListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return stallConn{c, l.s}, c.(*net.TCPConn).SetReadBuffer(4096)
}

type stallConn struct {
	net.Conn
	s *stallNet
}

func (c stallConn) Read(b []byte) (int, error) {
	c.s.mu.Lock()
	open := c.s.open
	c.s.mu.Unlock()
	<-open
	return c.Conn.Read(b)
}

// socketExchange is the socket world with the daemon's 30 s transport timeout,
// counters and an exchange on the given roles, and one fake clock.
type socketExchange struct {
	*socketNet
	clock *placementClock
	stall *stallNet // A's
	x     [roles]*placementExchange
}

func newSocketExchange(t *testing.T, seed uint64, on ...int) *socketExchange {
	e := &socketExchange{clock: &placementClock{}, stall: newStallNet()}
	e.socketNet = newSocketNetWith(t, seed, true, func(m int, c *transport.Config) {
		c.Timeout, c.Network = 30*time.Second, newStallNet()
		if m == roleA {
			c.Network = e.stall
		}
	})
	e.clock.set(100, 0)
	for _, i := range on {
		p, err := newPlacementCounters(e.w.nodes[i].r, &PlacementOptions{Clock: e.clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		e.x[i] = newPlacementExchange(p, e.carriers[i])
		e.x[i].tick(t.Context())
	}
	return e
}

// tickC runs C's exchange as often as a session needs to be seen READY.
func (e *socketExchange) tickC() {
	for range 6 {
		e.x[roleC].tick(e.w.t.Context())
	}
}

func (e *socketExchange) readyBoth(id record.UUID) bool {
	return e.w.nodes[roleA].r.SessionReady(id) && e.w.nodes[roleC].r.SessionReady(id)
}

func (e *socketExchange) lost(id record.UUID) bool {
	return !e.w.nodes[roleA].r.SessionReady(id) && !e.w.nodes[roleC].r.SessionReady(id)
}

// readRequests sends live traffic from C to A on session id until stop, one
// message after the other, and returns how many were sent.
func (e *socketExchange) readRequests(id record.UUID, stop <-chan struct{}) (n int, err error) {
	header, err := e.w.nodes[roleC].r.sessionHeader(id)
	if err != nil {
		return 0, err
	}
	v, name := e.w.authority.Volumes[0].Volume, strings.Repeat("x", 200)
	for {
		select {
		case <-stop:
			return n, nil
		default:
		}
		read := record.ReadRequest{Kind: 1, Read: sim.UUID(e.w.seed, fmt.Sprintf("read/%d", n)), Volume: v, View: e.w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name,
			Credentials: record.Credentials{UID: roleOwner.UID, GID: roleOwner.GID}}
		if err := e.carriers[roleC].Control(e.w.t.Context(), e.w.nodes[roleA].launch, record.NormalControl{Header: header, Payload: read}); err != nil {
			return n, err
		}
		n++
		time.Sleep(time.Millisecond)
	}
}

// Review B1: A stops reading for 8 s while C has live traffic queued. The
// session survives that without a summary, so it survives it with one, and
// nothing that was queued is lost.
func TestPlacementSummaryKeepsAStalledSession(t *testing.T) {
	e := newSocketExchange(t, 41, roleA, roleC)
	id, _ := e.open(roleC, roleA)
	stop, done := make(chan struct{}), make(chan error, 1)
	e.stall.stall()
	go func() {
		n, err := e.readRequests(id, stop)
		t.Logf("%d live messages sent", n)
		done <- err
	}()
	time.Sleep(time.Second) // the socket buffers are full
	ticked := make(chan struct{})
	go func() { e.tickC(); close(ticked) }()
	time.Sleep(7 * time.Second)
	e.stall.release()
	close(stop)
	if err := <-done; err != nil {
		t.Errorf("a live message failed: %v", err)
	}
	<-ticked
	if !e.readyBoth(id) {
		t.Fatalf("the summary ended the session: %v", e.carriers[roleC].LastError())
	}
	e.await("the summary at A", func() bool {
		v := e.x[roleA].view()
		return len(v.Open) == 1 && len(v.Open[0].Received) == 2
	})
	e.await("A's acknowledgement at C", func() bool { return e.x[roleC].view().Accepted })
}

// Review B2: A runs software that refuses summaries, and the first one waits
// 6 s in A's socket. The reporter still stops after two lost sessions, and its
// view says so.
func TestPlacementStalledRefusalStillCounts(t *testing.T) {
	e := newSocketExchange(t, 42, roleC)
	e.auths[roleA].older = true
	id, _ := e.open(roleC, roleA)
	e.stall.stall()
	e.tickC()
	e.clock.set(100, 6)
	e.tickC()
	e.stall.release()
	e.await("the first refusal", func() bool { return e.lost(id) })
	losses := 1
	id, _ = e.open(roleC, roleA)
	for b := uint64(101); b <= 112; b++ {
		e.clock.set(b, 0)
		e.tickC()
		if e.x[roleC].view().SentWindow == b-1 {
			e.await("a refusal", func() bool { return e.lost(id) })
			losses++
			id, _ = e.open(roleC, roleA)
		}
	}
	v := e.x[roleC].view()
	if losses != placementRefusals || !v.Refused || v.Refusals != placementRefusals || !e.readyBoth(id) {
		t.Fatalf("%d sessions lost, view %+v", losses, v)
	}
}

// Review N1: with the key off A drops a summary and keeps the session; the
// reporter hears nothing and stops. A's default lifetime sends none itself.
func TestPlacementSummaryWithoutTheKeyIsDropped(t *testing.T) {
	e := newSocketExchange(t, 43, roleC)
	id, _ := e.open(roleC, roleA)
	for b := uint64(100); b <= 105; b++ {
		e.clock.set(b, 0)
		e.tickC()
	}
	if v := e.x[roleC].view(); v.Accepted || !v.Refused || v.SentWindow != 100 {
		t.Fatalf("view %+v", v)
	}
	// A read after the summaries is dispatched, so they were too.
	header, err := e.w.nodes[roleC].r.sessionHeader(id)
	if err != nil {
		t.Fatal(err)
	}
	name, v := "x", e.w.authority.Volumes[0].Volume
	read := record.ReadRequest{Kind: 1, Read: sim.UUID(43, "read"), Volume: v, View: e.w.view, Object: record.ObjectID{Home: v, Allocation: sim.UUID(1, "root")}, Name: &name}
	if err := e.carriers[roleC].Control(t.Context(), e.w.nodes[roleA].launch, record.NormalControl{Header: header, Payload: read}); err != nil {
		t.Fatal(err)
	}
	e.await("A's read refusal", func() bool {
		err := e.carriers[roleA].LastError()
		return err != nil && strings.Contains(err.Error(), "read refused")
	})
	if !e.readyBoth(id) {
		t.Fatal("a dropped summary ended the session")
	}
}

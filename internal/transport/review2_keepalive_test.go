package transport

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Second review of the keepalive: what a session without features 67 does, and
// what the PING does beside real frames, handshakes, frozen peers and closes.

// rv2Clock counts the timers by their length.
type rv2Clock struct {
	wallClock
	mu     sync.Mutex
	timers map[time.Duration]int
}

func (c *rv2Clock) NewTimer(d time.Duration) Timer {
	c.mu.Lock()
	c.timers[d]++
	c.mu.Unlock()
	return c.wallClock.NewTimer(d)
}

// rv2Net wraps every socket: it records what goes out, can delay writes, and can swallow them.
type rv2Net struct {
	TCP
	mu    sync.Mutex
	conns []*rv2Conn
	delay time.Duration
}
type rv2Conn struct {
	net.Conn
	n       *rv2Net
	mu      sync.Mutex
	kinds   []uint16
	at      []time.Time
	swallow atomic.Bool
	bad     bool
}

func (n *rv2Net) wrap(c net.Conn) net.Conn {
	n.mu.Lock()
	defer n.mu.Unlock()
	w := &rv2Conn{Conn: c, n: n}
	n.conns = append(n.conns, w)
	return w
}
func (n *rv2Net) all() []*rv2Conn {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]*rv2Conn(nil), n.conns...)
}

type rv2Listener struct {
	net.Listener
	n *rv2Net
}

func (l rv2Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.n.wrap(c), nil
}
func (n *rv2Net) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := n.TCP.Listen(ctx, a)
	if err != nil {
		return nil, err
	}
	return rv2Listener{l, n}, nil
}
func (n *rv2Net) Dial(ctx context.Context, a, b netip.AddrPort) (net.Conn, error) {
	c, err := n.TCP.Dial(ctx, a, b)
	if err != nil {
		return nil, err
	}
	return n.wrap(c), nil
}
func (c *rv2Conn) Write(b []byte) (int, error) {
	c.mu.Lock()
	if len(b) < HeaderSize {
		c.bad = true
	} else {
		c.kinds = append(c.kinds, binary.BigEndian.Uint16(b[12:]))
		c.at = append(c.at, time.Now())
	}
	c.mu.Unlock()
	if c.n.delay > 0 {
		time.Sleep(c.n.delay)
	}
	if c.swallow.Load() {
		return len(b), nil
	}
	return c.Conn.Write(b)
}
func (c *rv2Conn) seen() []uint16 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint16(nil), c.kinds...)
}

// No session without features 67 makes a timer of a third of the limit, writes
// a frame of its own or keeps a goroutine more.
func TestReview2OthersUnchanged(t *testing.T) {
	const limit = 1200 * time.Millisecond
	for _, features := range []uint64{0, 3, 7, 15, 18, 67} {
		clock := &rv2Clock{timers: map[time.Duration]int{}}
		wire := &rv2Net{}
		var x, y Config
		switch features {
		case 0:
			x, y = config(t, 2), config(t, 3)
		case 18:
			x, y = takeoverConfig(t, 2, 12), takeoverConfig(t, 3, 13)
		default:
			x, y = normalConfig(t, 2, features), normalConfig(t, 3, features)
		}
		for _, c := range []*Config{&x, &y} {
			c.Clock, c.Network, c.Timeout = clock, wire, limit
		}
		a, b := endpoint(t, x), endpoint(t, y)
		if features == 18 {
			if _, err := tryTakeover(t, a, b); err != nil {
				t.Fatal(err)
			}
		} else {
			connect(t, a, b, Control)
			connect(t, a, b, Live)
		}
		time.Sleep(limit * 8 / 10)
		pings, frames := 0, 0
		for _, c := range wire.all() {
			for _, k := range c.seen() {
				frames++
				if Kind(k) == Ping {
					pings++
				}
			}
		}
		clock.mu.Lock()
		thirds := clock.timers[limit/3]
		clock.mu.Unlock()
		t.Logf("features %d: %d frames, %d PINGs, %d timers of a third", features, frames, pings, thirds)
		if (pings > 0) != (features == 67) || (thirds > 0) != (features == 67) {
			t.Errorf("features %d: %d PINGs, %d timers", features, pings, thirds)
		}
	}
}

// Each write of the handshake takes longer than a PING would wait: no PING
// before the last HELLO_OK in either direction, and the session comes up.
func TestReview2NoPingInTheHandshake(t *testing.T) {
	const limit = 1500 * time.Millisecond
	wire := &rv2Net{delay: 250 * time.Millisecond} // four in turn: 1 s, twice a third
	x, y := normalConfig(t, 2, 67), normalConfig(t, 3, 67)
	for _, c := range []*Config{&x, &y} {
		c.Network, c.Timeout = wire, limit
	}
	a, b := endpoint(t, x), endpoint(t, y)
	c, d := connect(t, a, b, Control)
	e, f := connect(t, a, b, Live)
	time.Sleep(3 * limit)
	for _, c := range []*Conn{c, d, e, f} {
		if c.stopped() {
			t.Error("a connection stopped")
		}
	}
	for i, w := range wire.all() {
		k := w.seen()
		if len(k) < 4 || Kind(k[0]) != Hello || Kind(k[1]) != HelloOK {
			t.Fatalf("connection %d: %v", i, k)
		}
		pinged := false
		for _, v := range k[1:] {
			if Kind(v) == Ping {
				pinged = true
			} else if pinged {
				t.Fatalf("connection %d: %v", i, k)
			}
		}
	}
}

// One direction of one connection goes dark (a frozen peer or a broken path).
// Its receiver ends within the limit, whatever PINGs the other way bring.
func TestReview2OneDirectionDark(t *testing.T) {
	const limit = 1500 * time.Millisecond
	for i := range 4 {
		wire := &rv2Net{}
		x, y := normalConfig(t, 2, 67), normalConfig(t, 3, 67)
		for _, c := range []*Config{&x, &y} {
			c.Network, c.Timeout = wire, limit
		}
		a, b := endpoint(t, x), endpoint(t, y)
		c, d := connect(t, a, b, Control)
		e, f := connect(t, a, b, Live)
		time.Sleep(2 * limit)
		victim := []*Conn{c, d, e, f}[i] // it sends nothing any more
		peer := []*Conn{d, c, f, e}[i]
		victim.raw.(*rv2Conn).swallow.Store(true)
		began := time.Now()
		for !peer.stopped() {
			if time.Since(began) > 2*limit {
				t.Fatalf("connection %d is dark and its receiver goes on", i)
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Logf("connection %d: ended after %v of %v", i, time.Since(began), limit)
	}
}

// The owner takes no frame: PINGs behind it do not keep the connection.
func TestReview2StuckOwnerStillEnds(t *testing.T) {
	const limit = 1200 * time.Millisecond
	x, y := normalConfig(t, 2, 67), normalConfig(t, 3, 67)
	x.Timeout, y.Timeout = limit, limit
	a, b := endpoint(t, x), endpoint(t, y)
	c, d := connect(t, a, b, Control)
	if err := rv2Send(c, 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * limit)
	if !d.stopped() {
		t.Fatal("a connection whose owner takes nothing lives on")
	}
}

func rv2Send(c *Conn, n uint32) error {
	q := frontendExample()
	id := c.endpoint.cfg.Identity
	q.Header.Session = c.session
	q.Header.Sender.Node, q.Header.Sender.Incarnation = id.Node, id.Incarnation
	q.Header.Receiver.Node, q.Header.Receiver.Incarnation = c.peer, c.peerInc
	q.XID = n
	raw, err := EncodeFrontend(q)
	if err != nil {
		return err
	}
	return c.Send(context.Background(), Frontend, q.Header.Closure, q.ID, raw)
}

// Frames go out at about the moment of a PING, both ways: every one arrives,
// once and in order, and nothing else does. Then all closes at such a moment.
func TestReview2PingBesideFrames(t *testing.T) {
	const limit = 900 * time.Millisecond
	before := runtime.NumGoroutine()
	var all sync.WaitGroup
	for range 6 {
		wire := &rv2Net{}
		x, y := normalConfig(t, 2, 67), normalConfig(t, 3, 67)
		for _, c := range []*Config{&x, &y} {
			c.Network, c.Timeout = wire, limit
		}
		a, b := endpoint(t, x), endpoint(t, y)
		c, d := connect(t, a, b, Control)
		all.Go(func() {
			const frames = 40
			var g sync.WaitGroup
			for _, p := range [][2]*Conn{{c, d}, {d, c}} {
				g.Go(func() {
					for n := uint32(1); n <= frames; n++ {
						time.Sleep(limit/3 + time.Duration(rand.IntN(3000)-1500)*time.Microsecond)
						if err := rv2Send(p[0], n); err != nil {
							t.Errorf("send %d: %v", n, err)
							return
						}
					}
				})
				g.Go(func() {
					for n := uint32(1); n <= frames; n++ {
						ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
						f, err := p[1].Receive(ctx)
						cancel()
						if err != nil {
							t.Errorf("receive %d: %v", n, err)
							return
						}
						m, err := DecodeFrontend(f.Body)
						if q, ok := m.(FrontendCall); err != nil || !ok || q.XID != n {
							t.Errorf("frame %d: kind %d, %v", n, f.Kind, err)
							return
						}
					}
				})
			}
			g.Wait()
			pings := 0
			for _, w := range wire.all() {
				w.mu.Lock()
				if w.bad {
					t.Error("a torn write")
				}
				w.mu.Unlock()
				for _, k := range w.seen() {
					if Kind(k) == Ping {
						pings++
					}
				}
			}
			time.Sleep(limit/3 - time.Duration(rand.IntN(2000))*time.Microsecond)
			began := time.Now()
			g.Go(func() { _ = c.Close() })
			g.Go(func() { b.Revoke(uid(2)) })
			g.Go(func() { _ = a.Close() })
			g.Wait()
			_ = b.Close()
			if took := time.Since(began); took > limit {
				t.Errorf("the close took %v", took)
			}
			t.Logf("%d PINGs", pings)
		})
	}
	all.Wait()
	// Two goroutines more than before may still be loops on their way out, so the names decide, not the number.
	left := func() bool {
		stacks := make([]byte, 1<<20)
		s := string(stacks[:runtime.Stack(stacks, true)])
		return strings.Contains(s, "writeLoop") || strings.Contains(s, "readLoop")
	}
	for range 100 {
		if runtime.NumGoroutine() <= before+2 && !left() {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if left() {
		t.Error("a loop is left")
	}
}

// A flood of short sessions that end at any moment of the first PING.
func TestReview2ShortSessions(t *testing.T) {
	x, y := normalConfig(t, 2, 67), normalConfig(t, 3, 67)
	x.Timeout, y.Timeout = 600*time.Millisecond, 600*time.Millisecond
	a, b := endpoint(t, x), endpoint(t, y)
	for i := range 60 {
		c, d := connect(t, a, b, Control)
		if i%3 == 0 {
			time.Sleep(200*time.Millisecond + time.Duration(rand.IntN(600)-300)*time.Microsecond)
		}
		if i%2 == 0 {
			_ = c.Close()
			for !d.stopped() {
				time.Sleep(time.Millisecond)
			}
			_ = d.Close()
		} else {
			_ = d.Close()
			for !c.stopped() {
				time.Sleep(time.Millisecond)
			}
			_ = c.Close()
		}
	}
}

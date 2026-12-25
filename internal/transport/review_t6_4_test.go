package transport

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the independent review of 94e5e859 (part 1) and 1745852b (part 2).

// wholeTable checks, under the lock, that every connection that is installed and lives belongs
// to the one session of its peer, or to its own takeover place; so there are never two.
func wholeTable(e *Endpoint) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	controls := map[fsapi.UUID]int{}
	for c := range e.conns {
		if !c.session.Valid() || c.stopped() {
			continue
		}
		if c.place == placeTakeover {
			if e.takeovers[c.takeoverKey()] != c && !c.stopped() {
				return fmt.Errorf("a takeover session lives beside its place")
			}
			continue
		}
		s := e.sessions[c.peer]
		if (s == nil || s.id != c.session || s.peerInc != c.peerInc) && !c.stopped() {
			return fmt.Errorf("a class %d connection lives without its session", c.class)
		}
		if c.class == Control && !c.stopped() {
			if controls[c.peer]++; controls[c.peer] > 1 || s.control != c {
				return fmt.Errorf("two living control sessions with %v", c.peer)
			}
		}
	}
	return nil
}

// Part 1. Both sides dial, end and dial again without pause, with slow writers, and with
// takeover sessions and pins in between. At no moment do two control sessions live, or a
// connection without its session; and when it is quiet a session comes up and stays.
func TestReviewT64NeverTwoControlSessions(t *testing.T) {
	x, y := takeoverConfig(t, 2, 12), takeoverConfig(t, 3, 13)
	x.MaxConnections, y.MaxConnections = 32, 32
	x.Timeout, y.Timeout = time.Second, time.Second
	x.Network, y.Network = jitterNet{}, jitterNet{}
	x.Authorizer, y.Authorizer = quietNegotiator{}, quietNegotiator{}
	a, b := endpoint(t, x), endpoint(t, y)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var all sync.WaitGroup
	var opened, took atomic.Int32
	bad := make(chan error, 64)
	churn := func(from, to *Endpoint) {
		addr, err := to.Address()
		if err != nil {
			bad <- err
			return
		}
		for ctx.Err() == nil {
			c, err := from.Dial(ctx, to.cfg.Identity.Node, addr, Control)
			if err != nil {
				time.Sleep(time.Duration(rand.IntN(2000)) * time.Microsecond)
				continue
			}
			opened.Add(1)
			l, err := from.Dial(ctx, to.cfg.Identity.Node, addr, Live)
			if err == nil && l.Info().Session != c.Info().Session && !l.stopped() && !c.stopped() {
				bad <- fmt.Errorf("live of another session")
			}
			if rand.IntN(2) == 0 {
				c.stop() // and detached some time later
			} else {
				_ = c.Close()
			}
		}
	}
	for range 2 {
		all.Go(func() { churn(a, b) })
		all.Go(func() { churn(b, a) })
	}
	for _, e := range []*Endpoint{a, b} {
		other := map[*Endpoint]*Endpoint{a: b, b: a}[e]
		addr, err := other.Address()
		if err != nil {
			t.Fatal(err)
		}
		all.Go(func() { // the accepted ones, which are read and thrown away
			for ctx.Err() == nil {
				if c, err := e.Accept(ctx); err == nil && rand.IntN(3) == 0 {
					c.stop()
				}
			}
		})
		all.Go(func() {
			for ctx.Err() == nil {
				if _, err := e.DialTakeover(ctx, other.cfg.Identity.Node, addr); err == nil {
					took.Add(1)
				}
				time.Sleep(time.Millisecond)
			}
		})
		all.Go(func() {
			for ctx.Err() == nil {
				if err := wholeTable(e); err != nil {
					bad <- err
					return
				}
				time.Sleep(50 * time.Microsecond)
			}
		})
		all.Go(func() {
			for ctx.Err() == nil {
				time.Sleep(70 * time.Millisecond)
				if err := e.ExpectIncarnation(other.cfg.Identity.Node, other.cfg.Identity.Incarnation); err != nil {
					bad <- err
				}
			}
		})
	}
	all.Wait()
	select {
	case err := <-bad:
		t.Fatal(err)
	default:
	}
	t.Logf("%d control and %d takeover sessions", opened.Load(), took.Load())
	if opened.Load() < 20 || took.Load() < 20 {
		t.Fatal("too few sessions: the test shows nothing")
	}
	for _, e := range []*Endpoint{a, b} {
		e.mu.Lock()
		e.closePeerLocked(uid(2), true)
		e.closePeerLocked(uid(3), true)
		e.mu.Unlock()
	}
	awaitNoTakeover(t, a)
	awaitNoTakeover(t, b)
	c, err := a.Dial(short(t), uid(3), mustAddress(t, b), Control)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if !a.current(c) || !b.currentSession(uid(2)) {
		t.Fatal("something late ended the last session")
	}
}

// quietNegotiator offers 3 and records nothing.
type quietNegotiator struct{ allow }

func (quietNegotiator) Advertise() ([]byte, error)                           { return EncodeNormalCapability(runtimeCapability) }
func (quietNegotiator) Negotiate(cluster.Identity, fsapi.UUID, []byte) error { return nil }

// jitterNet is TCP whose writes come back a little late, so that a connection is often stopped
// for a while before it is detached.
type jitterNet struct{ TCP }
type jitterConn struct{ net.Conn }
type jitterListener struct{ net.Listener }

func (c jitterConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	time.Sleep(time.Duration(rand.IntN(500)) * time.Microsecond)
	return n, err
}
func (l jitterListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return jitterConn{c}, nil
}
func (n jitterNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := n.TCP.Listen(ctx, a)
	if err != nil {
		return nil, err
	}
	return jitterListener{l}, nil
}
func (n jitterNet) Dial(ctx context.Context, l, r netip.AddrPort) (net.Conn, error) {
	c, err := n.TCP.Dial(ctx, l, r)
	if err != nil {
		return nil, err
	}
	return jitterConn{c}, nil
}

// Part 1. A frame of the old session waits, read from the socket, when that session stops and
// the next one is installed over it. Nobody ever gets it, from the old connection or the new;
// also when the peer gives both sessions the same ID.
func TestReviewT64NoFrameOfTheOldSession(t *testing.T) {
	for name, same := range map[string]bool{"another ID": false, "the same ID": true} {
		t.Run(name, func(t *testing.T) {
			a, an, free := lateEndpoint(t, 2)
			cfg := config(t, 3)
			if same {
				cfg.Random = sameRandom{}
			}
			b := endpoint(t, cfg)
			c, d := connect(t, a, b, Control)
			if err := d.Send(t.Context(), Ping, uid(0), uid(99), nil); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Millisecond) // a's reader holds it now
			stopLate(t, an, c, d)
			awaitNoSession(t, b)
			c2, d2 := connect(t, a, b, Control)
			if got := c2.Info().Session == c.Info().Session; got != same {
				t.Fatal("the test does not do what it says")
			}
			for range 50 {
				if f, err := c.Receive(t.Context()); err == nil {
					t.Fatalf("the old connection gave %+v", f)
				}
				if err := c.Send(t.Context(), Ping, uid(0), uid(98), nil); err == nil {
					t.Fatal("the old connection sent")
				}
			}
			free()
			for deadline := time.Now().Add(3 * time.Second); attached(a, c) && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
			}
			if err := d2.Send(t.Context(), Ping, uid(0), uid(97), nil); err != nil {
				t.Fatal(err)
			}
			if f, err := c2.Receive(short(t)); err != nil || f.Correlation != uid(97) {
				t.Fatalf("%+v, %v", f, err)
			}
		})
	}
}

// fourNodes has the nodes 2 to 5, each at its own address.
func fourNodes(t *testing.T, revision uint64, leftOut byte) *cluster.Registry {
	t.Helper()
	var nodes []cluster.Node
	for n := byte(2); n < 6; n++ {
		if n != leftOut {
			nodes = append(nodes, cluster.Node{ID: uid(n), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, n})}})
		}
	}
	r, err := cluster.New(cluster.Config{Cluster: uid(1), Revision: revision, Nodes: nodes})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Part 2. An address that is nobody's, and an admitted node that opens silent connections and
// takeover sessions without end, take no place of the others: node 2 gets its normal session,
// up to the last place, and its takeover session, in both directions, all the while.
func TestReviewT64NobodyTakesAnothersPlace(t *testing.T) {
	const limit = 3
	b4 := takeoverConfig(t, 4, 14)
	b4.Registry = fourNodes(t, 1, 0)
	b2 := takeoverConfig(t, 2, 12)
	b2.Registry = b4.Registry
	y := takeoverConfig(t, 3, 13)
	y.Registry, y.MaxConnections = b4.Registry, limit
	e, good, flood := endpoint(t, y), endpoint(t, b2), endpoint(t, b4)
	ctx, cancel := context.WithCancel(t.Context())
	var all sync.WaitGroup
	defer all.Wait()
	defer cancel()
	var sessions atomic.Int32
	for _, last := range []byte{4, 4, 4, 9, 9} { // 9 is no node
		all.Go(func() {
			for ctx.Err() == nil {
				for range 4 {
					if c, err := bareFrom(t, e, last); err == nil {
						all.Go(func() { <-ctx.Done(); _ = c.Close() })
					}
				}
				select {
				case <-ctx.Done():
				case <-time.After(20 * time.Millisecond):
				}
			}
		})
	}
	all.Go(func() {
		for ctx.Err() == nil {
			if _, err := flood.DialTakeover(ctx, uid(3), mustAddress(t, e)); err == nil {
				sessions.Add(1)
			} else {
				time.Sleep(time.Millisecond)
			}
		}
	})
	time.Sleep(50 * time.Millisecond)
	for _, class := range []Class{Control, Live, Bulk} {
		if _, err := good.Dial(short(t), uid(3), mustAddress(t, e), class); err != nil {
			t.Fatalf("class %d: %v", class, err)
		}
	}
	for range 5 {
		if _, err := good.DialTakeover(short(t), uid(3), mustAddress(t, e)); err != nil {
			t.Fatal(err)
		}
		if _, err := e.DialTakeover(short(t), uid(2), mustAddress(t, good)); err != nil {
			t.Fatal(err)
		}
	}
	unknown := map[netip.Addr]int{}
	e.mu.Lock()
	if n := e.normalConnsLocked(); n != limit {
		t.Errorf("%d normal connections", n)
	}
	for c := range e.conns {
		if c.place == placeUnknown && !c.stopped() {
			if a, err := observed(c.raw.RemoteAddr()); err == nil {
				unknown[a.Addr()]++
			}
		}
	}
	e.mu.Unlock()
	for a, n := range unknown {
		if n > 4 || a == netip.MustParseAddr("127.0.0.9") {
			t.Errorf("%d unidentified from %v", n, a)
		}
	}
	t.Logf("%d sessions of the flooding node, unidentified %v", sessions.Load(), unknown)
}

// Part 2. Nobody takes the accepted sessions, as in the daemon of this step. A peer opens many;
// what is left is one, and a reader that comes later gets that one and no dead one.
func TestReviewT64UnreadSessionsStayBounded(t *testing.T) {
	y := takeoverConfig(t, 3, 13)
	y.MaxConnections = 2 // so the queue of the accepted ones is full soon
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, y)
	var last *TakeoverSession
	for i := range 60 {
		s, err := tryTakeover(t, a, b)
		if err != nil {
			t.Fatalf("%d: %v", i, err)
		}
		ask, _, _ := stepsFor(s)
		if err := s.Send(short(t), record.Hash{1}, uid(20), ask); err != nil {
			t.Fatal(err)
		}
		last = s
	}
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		b.mu.Lock()
		n := len(b.conns)
		b.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d connections are left", n)
		}
	}
	got, err := b.AcceptTakeover(short(t))
	if err != nil || got.Info().Session != last.Info().Session {
		t.Fatalf("%v", err)
	}
	if _, err := got.Receive(short(t)); err != nil {
		t.Fatal(err)
	}
	connect(t, a, b, Control) // the normal places are free
}

// halfOpen does the handshake of a takeover session by hand, up to the confirmation, which the
// returned function sends. It reports whether e then took the session.
func halfOpen(t *testing.T, e *Endpoint, launch byte) (finish func() bool) {
	t.Helper()
	body, err := EncodeNormalGreeting(NormalGreeting{Revision: 1, Limits: takeoverLimits, Cluster: uid(1), Capability: takeoverSession})
	if err != nil {
		t.Fatal(err)
	}
	conn := rawDial(t, e)
	send := func(f Frame) error {
		b, err := EncodeNormalFrame(f, MaxMessage, takeoverSession)
		if err == nil {
			_, err = conn.Write(b)
		}
		return err
	}
	read := func() (Frame, error) {
		b, err := readRaw(conn, MaxMessage)
		if err != nil {
			return Frame{}, err
		}
		return DecodeNormalFrame(b, MaxMessage, takeoverSession)
	}
	if err := send(Frame{Kind: Hello, Class: Control, Connection: uid(60), Source: uid(2), SourceIncarnation: uid(launch), Destination: uid(3), Correlation: uid(61), Body: body}); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err != nil {
		t.Fatal(err)
	}
	ok, err := read()
	if err != nil || ok.Kind != HelloOK {
		t.Fatal(ok, err)
	}
	return func() bool {
		ok.Source, ok.SourceIncarnation, ok.Destination, ok.DestinationIncarnation = ok.Destination, ok.DestinationIncarnation, ok.Source, ok.SourceIncarnation
		if err := send(ok); err != nil {
			return false
		}
		final, err := read()
		return err == nil && final.Kind == HelloOK
	}
}

// Part 2. A peer that loses its right between its greeting and its confirmation gets no session:
// revoked, left out of a newer registry, or both one after the other.
func TestReviewT64NoSessionPastAnExclusion(t *testing.T) {
	for name, end := range map[string]func(e *Endpoint) error{
		"revoked":  func(e *Endpoint) error { e.Revoke(uid(2)); return nil },
		"left out": func(e *Endpoint) error { return e.InstallRegistry(fourNodes(t, 2, 2)) },
		"revoked, then a registry that has it": func(e *Endpoint) error {
			e.Revoke(uid(2))
			return e.InstallRegistry(fourNodes(t, 2, 0))
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := endpoint(t, takeoverConfig(t, 3, 13))
			finish := halfOpen(t, b, 12)
			if err := end(b); err != nil {
				t.Fatal(err)
			}
			if finish() {
				t.Fatal("it got a session")
			}
			awaitNoTakeover(t, b)
		})
	}
	b := endpoint(t, takeoverConfig(t, 3, 13))
	if !halfOpen(t, b, 12)() {
		t.Fatal("the hand-made handshake is wrong: the test shows nothing")
	}
}

// Finding 31. The emergency gate shuts a peer out by a pin that no launch has
// (gate.BarredIncarnation, set by ExpectIncarnation), and not by Revoke. The takeover session
// looks at no pin: the barred peer gets in, and one that it had goes on.
func TestReviewT64ShowsABarredPeerGetsIn(t *testing.T) {
	barred := fsapi.UUID{'h', 'f', 's', '-', 'g', 'a', 't', 'e', '-', 'b', 'a', 'r', 'r', 'e', 'd', '!'}
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	mine, theirs := openTakeover(t, a, b)
	if err := b.ExpectIncarnation(uid(2), barred); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dial(short(t), uid(3), mustAddress(t, b), Control); err == nil {
		t.Fatal("a barred peer has a normal session")
	}
	exchange(t, mine, theirs)
	next, there := openTakeover(t, a, b)
	exchange(t, next, there)
}

// Finding 32. A greeting of before, whose confirmation is read late, takes the place of the
// session that was opened after it, also from another launch of the node. The session that is
// ended is a good one.
func TestReviewT64ShowsAnOlderGreetingReplacesTheNewer(t *testing.T) {
	a, b := endpoint(t, takeoverConfig(t, 2, 12)), endpoint(t, takeoverConfig(t, 3, 13))
	finish := halfOpen(t, b, 11) // an old launch, or a dial that was given up
	mine, theirs := openTakeover(t, a, b)
	exchange(t, mine, theirs)
	if !finish() {
		t.Fatal("cured: the older greeting is refused")
	}
	ended(t, "replaced by an older one", mine, theirs)
	next, there := openTakeover(t, a, b) // and a new one opens
	exchange(t, next, there)
}

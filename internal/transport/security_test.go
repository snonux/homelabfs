package transport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/fsapi"
)

// EM23 transport hardening (Security.md SEC01, SEC03, SEC04, SEC07, SEC10).
// memNet is a simulated Network: it can rewrite the source a listener
// observes (a forwarded or NATed path) and redirect a dial to another
// listener (a changed route). No authentication is replaced.

type memNet struct {
	mu        sync.Mutex
	listeners map[netip.AddrPort]*memListener
	source    map[netip.Addr]netip.Addr
	redirect  map[netip.AddrPort]netip.AddrPort
	port      uint16
}

type memListener struct {
	net  *memNet
	addr netip.AddrPort
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

type memConn struct {
	net.Conn
	local, remote netip.AddrPort
}

func newMemNet() *memNet {
	return &memNet{listeners: map[netip.AddrPort]*memListener{}, source: map[netip.Addr]netip.Addr{}, redirect: map[netip.AddrPort]netip.AddrPort{}, port: 30000}
}

func (n *memNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if a.Port() == 0 {
		n.port++
		a = netip.AddrPortFrom(a.Addr(), n.port)
	}
	if n.listeners[a] != nil {
		return nil, fmt.Errorf("address in use")
	}
	l := &memListener{net: n, addr: a, ch: make(chan net.Conn, 64), done: make(chan struct{})}
	n.listeners[a] = l
	return l, nil
}

// Dial keeps TCP's rule that source and destination share one family.
func (n *memNet) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	if local.Addr().Is4() != remote.Addr().Is4() {
		return nil, fmt.Errorf("cross-family route")
	}
	return n.raw(ctx, local.Addr(), remote)
}

// raw opens a socket from any source, as an unauthenticated client would.
func (n *memNet) raw(ctx context.Context, src netip.Addr, remote netip.AddrPort) (net.Conn, error) {
	n.mu.Lock()
	target := remote
	if r, ok := n.redirect[remote]; ok {
		target = r
	}
	l := n.listeners[target]
	n.port++
	local := netip.AddrPortFrom(src, n.port)
	seen := local
	if s, ok := n.source[src]; ok {
		seen = netip.AddrPortFrom(s, n.port)
	}
	n.mu.Unlock()
	if l == nil {
		return nil, fmt.Errorf("connection refused")
	}
	client, server := net.Pipe()
	select {
	case l.ch <- &memConn{server, target, seen}:
		return &memConn{client, local, target}, nil
	case <-l.done:
	case <-ctx.Done():
	}
	_ = client.Close()
	_ = server.Close()
	return nil, fmt.Errorf("connection refused")
}

func (l *memListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *memListener) Close() error {
	l.once.Do(func() {
		l.net.mu.Lock()
		delete(l.net.listeners, l.addr)
		l.net.mu.Unlock()
		close(l.done)
	})
	return nil
}
func (l *memListener) Addr() net.Addr   { return net.TCPAddrFromAddrPort(l.addr) }
func (c *memConn) LocalAddr() net.Addr  { return net.TCPAddrFromAddrPort(c.local) }
func (c *memConn) RemoteAddr() net.Addr { return net.TCPAddrFromAddrPort(c.remote) }

var (
	n2v4  = netip.MustParseAddr("192.0.2.2")
	n2v6  = netip.MustParseAddr("2001:db8::2")
	n2alt = netip.MustParseAddr("2001:db8:1::2") // alternate IPv6 path
	n3v4  = netip.MustParseAddr("192.0.2.3")
	n3v6  = netip.MustParseAddr("2001:db8::3")
	n4v6  = netip.MustParseAddr("2001:db8::4")
	stray = netip.MustParseAddr("2001:db8::99") // no registry owner
)

func secRegistry(t *testing.T, revision uint64, drop ...netip.Addr) *cluster.Registry {
	t.Helper()
	keep := func(as ...netip.Addr) (out []netip.Addr) {
		for _, a := range as {
			dropped := false
			for _, d := range drop {
				dropped = dropped || a == d
			}
			if !dropped {
				out = append(out, a)
			}
		}
		return out
	}
	r, err := cluster.New(cluster.Config{Cluster: uid(1), Revision: revision, Nodes: []cluster.Node{
		{ID: uid(2), Admission: cluster.Admitted, Addresses: keep(n2v4, n2v6, n2alt)},
		{ID: uid(3), Admission: cluster.Admitted, Addresses: keep(n3v4, n3v6)},
		{ID: uid(4), Admission: cluster.Admitted, Addresses: keep(n4v6)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func secConfig(t *testing.T, network Network, node byte, local netip.Addr) Config {
	cfg := config(t, node)
	cfg.Registry, cfg.Network, cfg.Local = secRegistry(t, 1), network, netip.AddrPortFrom(local, 0)
	return cfg
}

func dialTo(a, b *Endpoint) (*Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addr, err := b.Address()
	if err != nil {
		return nil, err
	}
	return a.Dial(ctx, b.cfg.Identity.Node, addr, Control)
}

func pingPong(t *testing.T, c, d *Conn, correlation byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.Send(ctx, Ping, fsapi.UUID{}, uid(correlation), []byte("probe")); err != nil {
		t.Fatalf("send: %v", err)
	}
	f, err := d.Receive(ctx)
	if err != nil || f.Correlation != uid(correlation) {
		t.Fatalf("receive: %+v %v", f, err)
	}
}

// TestSECDualFamilyAddressMapping (SEC01): a node registered with IPv4 and
// IPv6 addresses connects on either family; the observed source must belong
// to the claimed node, and a changed destination is refused.
func TestSECDualFamilyAddressMapping(t *testing.T) {
	network := newMemNet()
	a4 := endpoint(t, secConfig(t, network, 2, n2v4))
	a6 := endpoint(t, secConfig(t, network, 2, n2v6))
	b4 := endpoint(t, secConfig(t, network, 3, n3v4))
	b6 := endpoint(t, secConfig(t, network, 3, n3v6))
	c6 := endpoint(t, secConfig(t, network, 4, n4v6))
	c, d := connect(t, a4, b4, Control)
	pingPong(t, c, d, 40)
	c, d = connect(t, a6, b6, Control)
	pingPong(t, d, c, 41)
	// No cross-family route: an IPv6 endpoint cannot reach an IPv4 address.
	b4addr, _ := b4.Address()
	if _, err := a6.Dial(context.Background(), uid(3), b4addr, Control); err == nil {
		t.Fatal("cross-family dial succeeded")
	}
	// A destination address owned by another node is refused before dialing.
	c6addr, _ := c6.Address()
	if _, err := a6.Dial(context.Background(), uid(3), c6addr, Control); err == nil {
		t.Fatal("dialed node 3 at node 4's address")
	}
	// A route that redirects the dial to node 4's listener is detected.
	b6addr, _ := b6.Address()
	network.mu.Lock()
	network.redirect[b6addr] = c6addr
	network.mu.Unlock()
	a6b := endpoint(t, secConfig(t, network, 2, n2alt))
	if _, err := a6b.Dial(context.Background(), uid(3), b6addr, Control); err == nil {
		t.Fatal("redirected destination accepted")
	}
}

// TestSECForwardedSourceRefused (SEC01, SEC03): a node whose packets arrive
// from another node's address, or from an address with no owner, is refused
// even though the HELLO claims a valid identity.
func TestSECForwardedSourceRefused(t *testing.T) {
	for name, seen := range map[string]netip.Addr{"another node's address": n4v6, "unowned address": stray} {
		t.Run(name, func(t *testing.T) {
			network := newMemNet()
			network.source[n2v6] = seen
			a := endpoint(t, secConfig(t, network, 2, n2v6))
			b := endpoint(t, secConfig(t, network, 3, n3v6))
			if c, err := dialTo(a, b); err == nil {
				_ = c.Close()
				t.Fatal("forwarded source accepted")
			}
		})
	}
}

// TestSECAlternateIPv6Path (SEC10): either registered IPv6 path of a node is
// admitted, but both share one control session, one incarnation pin and one
// revocation, and a registry that drops a path refuses it.
func TestSECAlternateIPv6Path(t *testing.T) {
	network := newMemNet()
	primary := endpoint(t, secConfig(t, network, 2, n2v6))
	alt := endpoint(t, secConfig(t, network, 2, n2alt))
	b := endpoint(t, secConfig(t, network, 3, n3v6))
	c, d := connect(t, alt, b, Control)
	pingPong(t, c, d, 42)
	if x, err := dialTo(primary, b); err == nil {
		_ = x.Close()
		t.Fatal("second control session over the other path")
	}
	// The same UUID with another incarnation over the other path is refused.
	other := secConfig(t, network, 2, n2v6)
	other.Identity.Incarnation = uid(77)
	_ = c.Close()
	waitNoSession(t, b, uid(2))
	impostor := endpoint(t, other)
	if x, err := dialTo(impostor, b); err == nil {
		_ = x.Close()
		t.Fatal("duplicate UUID with another incarnation accepted")
	}
	c, d = connect(t, primary, b, Control)
	pingPong(t, c, d, 43)
	b.Revoke(uid(2))
	for _, e := range []*Endpoint{primary, alt} {
		if x, err := dialTo(e, b); err == nil {
			_ = x.Close()
			t.Fatal("revocation bypassed over an alternate path")
		}
	}
	for _, e := range []*Endpoint{b, primary, alt} {
		if err := e.InstallRegistry(secRegistry(t, 2, n2alt)); err != nil && e != alt {
			t.Fatal(err)
		}
	}
	// A current-revision HELLO over the dropped path gets no answer; the same
	// HELLO over the kept path does.
	if helloAnswered(t, network, n2alt, b, 2) {
		t.Fatal("dropped path admitted")
	}
	if !helloAnswered(t, network, n2v6, b, 2) {
		t.Fatal("kept path refused")
	}
	c, d = connect(t, primary, b, Control)
	pingPong(t, c, d, 44)
}

// helloAnswered sends one valid node-2 HELLO for revision from src and reports
// whether b answered it.
func helloAnswered(t *testing.T, network *memNet, src netip.Addr, b *Endpoint, revision uint64) bool {
	t.Helper()
	addr, _ := b.Address()
	c, err := network.raw(context.Background(), src, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	hello, err := Encode(Frame{Kind: Hello, Class: Control, Connection: uid(50), Source: uid(2), SourceIncarnation: uid(12), Destination: uid(3), Correlation: uid(51), Body: encodeGreeting(greeting{revision, config(t, 2).Limits, uid(1)})}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = writeAll(c, hello) }()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	f, err := ReadFrame(c, 4096)
	return err == nil && f.Kind == Hello
}

func waitNoSession(t *testing.T, e *Endpoint, peer fsapi.UUID) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for e.currentSession(peer) {
		if time.Now().After(deadline) {
			t.Fatal("session not closed")
		}
		time.Sleep(time.Millisecond)
	}
}

// TestSECRegistryRollbackReplay (SEC10): after a rotation to revision 3 no
// older or equal snapshot installs, a refused install changes nothing, and a
// peer that replays the old revision cannot handshake.
func TestSECRegistryRollbackReplay(t *testing.T) {
	network := newMemNet()
	a := endpoint(t, secConfig(t, network, 2, n2v6))
	b := endpoint(t, secConfig(t, network, 3, n3v6))
	for _, e := range []*Endpoint{a, b} {
		if err := e.InstallRegistry(secRegistry(t, 3)); err != nil {
			t.Fatal(err)
		}
	}
	stale := endpoint(t, secConfig(t, network, 4, n4v6)) // still on revision 1
	if x, err := dialTo(stale, b); err == nil {
		_ = x.Close()
		t.Fatal("peer on a rolled-back registry handshook")
	}
	c, d := connect(t, a, b, Control)
	b.Revoke(uid(4))
	foreign, err := cluster.New(cluster.Config{Cluster: uid(9), Revision: 9, Nodes: []cluster.Node{{ID: uid(3), Admission: cluster.Admitted, Addresses: []netip.Addr{n3v6}}}})
	if err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]*cluster.Registry{"older": secRegistry(t, 2), "replayed original": secRegistry(t, 1), "equal": secRegistry(t, 3), "foreign": foreign, "nil": nil} {
		if err := b.InstallRegistry(r); err == nil {
			t.Fatalf("%s registry installed", name)
		}
	}
	// Refusals neither closed the session nor cleared the revocation.
	pingPong(t, c, d, 45)
	b.mu.Lock()
	revoked, revision := b.revoked[uid(4)], b.cfg.Registry.Revision()
	b.mu.Unlock()
	if !revoked || revision != 3 {
		t.Fatalf("refused install changed state: revoked=%v revision=%d", revoked, revision)
	}
}

// TestSECRotationInFlightThenResume (SEC04): a frame held in the writer when
// the registry rotates fails and is never delivered; the successor session
// is fresh and the resent frame arrives exactly once.
func TestSECRotationInFlightThenResume(t *testing.T) {
	network := &gatedNetwork{}
	acfg := config(t, 2)
	acfg.Network = network
	a, b := endpoint(t, acfg), endpoint(t, config(t, 3))
	c, d := connect(t, a, b, Control)
	old := c.Info().Session
	network.mu.Lock()
	socket := network.conn
	network.mu.Unlock()
	socket.hold()
	result := make(chan error, 1)
	go func() { result <- c.Send(context.Background(), Ping, fsapi.UUID{}, uid(46), []byte("in flight")) }()
	select {
	case <-socket.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("writer not entered")
	}
	for _, e := range []*Endpoint{a, b} {
		if err := e.InstallRegistry(registry(t, 2)); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-result; err == nil {
		t.Fatal("in-flight write survived rotation")
	}
	if _, err := d.Receive(context.Background()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("old session delivered after rotation: %v", err)
	}
	c, d = connect(t, a, b, Control)
	if c.Info().Session == old {
		t.Fatal("successor reused the rotated session")
	}
	pingPong(t, c, d, 46)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if f, err := d.Receive(ctx); err == nil {
		t.Fatalf("duplicate delivery %+v", f)
	}
}

// TestSECUnauthenticatedFloodFairness (SEC07): sockets from addresses no
// admitted node owns are refused without taking a connection slot, and one
// admitted address cannot hold more than a class's worth of handshakes, so
// another node still connects while both floods are open.
func TestSECUnauthenticatedFloodFairness(t *testing.T) {
	network := newMemNet()
	bcfg := secConfig(t, network, 3, n3v6)
	bcfg.MaxConnections = 6
	bcfg.Timeout = 30 * time.Second // flood sockets must not expire during the test
	b := endpoint(t, bcfg)
	a := endpoint(t, secConfig(t, network, 2, n2v6))
	addr, _ := b.Address()
	var flood []net.Conn
	defer func() {
		for _, c := range flood {
			_ = c.Close()
		}
	}()
	for i := 0; i < 2*bcfg.MaxConnections; i++ {
		for _, src := range []netip.Addr{stray, n4v6} {
			c, err := network.raw(context.Background(), src, addr)
			if err != nil {
				t.Fatal(err)
			}
			flood = append(flood, c)
		}
	}
	// Let the accept loop see every flood socket before measuring.
	time.Sleep(200 * time.Millisecond)
	b.mu.Lock()
	held := len(b.conns)
	b.mu.Unlock()
	if held > maxPendingPerSource {
		t.Fatalf("flood holds %d of %d slots", held, bcfg.MaxConnections)
	}
	c, d := connect(t, a, b, Control)
	pingPong(t, c, d, 47)
	x, _ := connect(t, a, b, Live)
	if x.Info().Session != c.Info().Session {
		t.Fatal("data connection not bound")
	}
}

// TestSECMalformedAndOversizedHandshake (SEC07): an admitted address sending
// an oversized length prefix, garbage or a truncated frame is closed within
// the handshake budget, never installs a session, and frees its slot.
func TestSECMalformedAndOversizedHandshake(t *testing.T) {
	valid, err := Encode(Frame{Kind: Hello, Class: Control, Connection: uid(40), Source: uid(4), SourceIncarnation: uid(14), Destination: uid(3), Correlation: uid(41), Body: encodeGreeting(greeting{1, config(t, 4).Limits, uid(1)})}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	huge := make([]byte, 4)
	binary.BigEndian.PutUint32(huge, MaxMessage)
	inputs := map[string][]byte{
		"oversized prefix":  huge,
		"max prefix":        {255, 255, 255, 255},
		"short prefix":      {0, 0, 0, 10},
		"garbage":           bytes.Repeat([]byte{0xa5}, 200),
		"truncated hello":   valid[:HeaderSize+10],
		"bad magic":         append(append([]byte{}, valid[:4]...), append([]byte("XXXX"), valid[8:]...)...),
		"wrong destination": mutateHello(t, valid, func(f *Frame) { f.Destination = uid(2) }),
		"stale greeting":    mutateHello(t, valid, func(f *Frame) { f.Body = encodeGreeting(greeting{9, config(t, 4).Limits, uid(1)}) }),
	}
	for name, input := range inputs {
		t.Run(name, func(t *testing.T) {
			network := newMemNet()
			bcfg := secConfig(t, network, 3, n3v6)
			bcfg.Timeout = 200 * time.Millisecond
			b := endpoint(t, bcfg)
			assertRejectsInput(t, network, b, input)
		})
	}
}

func mutateHello(t *testing.T, valid []byte, edit func(*Frame)) []byte {
	t.Helper()
	f, err := Decode(valid, 4096)
	if err != nil {
		t.Fatal(err)
	}
	edit(&f)
	b, err := Encode(f, 4096)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func assertRejectsInput(t testing.TB, network *memNet, b *Endpoint, input []byte) {
	t.Helper()
	addr, _ := b.Address()
	c, err := network.raw(context.Background(), n4v6, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	go func() { _ = writeAll(c, input) }()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		f, err := ReadFrame(c, 4096)
		if err != nil {
			break
		}
		if f.Kind != Hello {
			t.Fatalf("malformed input reached %v", f.Kind)
		}
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		b.mu.Lock()
		n, s := len(b.conns), len(b.sessions)
		b.mu.Unlock()
		if s != 0 {
			t.Fatal("malformed input installed a session")
		}
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("malformed input kept its slot")
		}
		time.Sleep(time.Millisecond)
	}
}

// FuzzHandshakeInput (SEC07): arbitrary bytes from an admitted address never
// install a session or retain a slot.
func FuzzHandshakeInput(f *testing.F) {
	valid, err := Encode(Frame{Kind: Hello, Class: Control, Connection: uid(40), Source: uid(4), SourceIncarnation: uid(14), Destination: uid(3), Correlation: uid(41), Body: encodeGreeting(greeting{1, Limits{4096, 32, 65536, 32}, uid(1)})}, 4096)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid[:HeaderSize+20])
	f.Add([]byte{0, 0, 0, 144})
	f.Add([]byte{255, 255, 255, 255})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 8192 {
			return
		}
		network := newMemNet()
		bcfg := secConfig(t, network, 3, n3v6)
		bcfg.Timeout = 100 * time.Millisecond
		assertRejectsInput(t, network, endpoint(t, bcfg), data)
	})
}

// TestSECStalledBulkDoesNotStarveControl (SEC07): a bulk socket whose writer
// is blocked and whose reader never drains gives backpressure and is closed on
// its own; control on the same session keeps working.
func TestSECStalledBulkDoesNotStarveControl(t *testing.T) {
	network := &gatedNetwork{}
	acfg, bcfg := config(t, 2), config(t, 3)
	acfg.Network = network
	acfg.Limits.Queue, acfg.Limits.Operations = 2, 2
	acfg.Timeout, bcfg.Timeout = 2*time.Second, 2*time.Second
	a, b := endpoint(t, acfg), endpoint(t, bcfg)
	control, remote := connect(t, a, b, Control)
	bulk, remoteBulk := connect(t, a, b, Bulk)
	stallBulk(t, network, bulk)
	for i := byte(0); i < 4; i++ {
		pingPong(t, control, remote, 70+i)
		pingPong(t, remote, control, 80+i)
	}
	// The peer's bulk reader is never drained either: a closes that bulk socket
	// alone after the handoff timeout. Control traffic keeps flowing (it also
	// keeps the idle-read timeout from closing control) throughout: until both
	// bulk sockets have ended, and for two idle timeouts at least. The timeout
	// is long against one round of pings, or a pause of the test ends control.
	_ = remoteBulk
	other, _ := connect(t, b, a, Bulk)
	if err := other.Send(context.Background(), Ping, fsapi.UUID{}, uid(63), []byte("undrained")); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	for i := 0; time.Since(began) < 2*acfg.Timeout || !bulk.stopped() || !other.stopped(); i++ {
		if time.Since(began) > 30*time.Second {
			t.Fatalf("a stalled bulk socket is still open: writer %v, reader %v", !bulk.stopped(), !other.stopped())
		}
		pingPong(t, control, remote, byte(100+i%50))
		pingPong(t, remote, control, byte(150+i%50))
		time.Sleep(20 * time.Millisecond)
	}
	if !a.currentSession(uid(3)) || !b.currentSession(uid(2)) {
		t.Fatal("stalled bulk closed the control session")
	}
	for name, c := range map[string]*Conn{"stalled writer": bulk, "undrained reader": other} {
		if err := c.Send(context.Background(), Ping, fsapi.UUID{}, uid(64), nil); err == nil {
			t.Fatalf("%s bulk socket still open", name)
		}
	}
	pingPong(t, control, remote, 90)
}

// stallBulk blocks bulk's socket writer and fills its two-entry queue, then
// checks that a further send is refused immediately (backpressure).
func stallBulk(t *testing.T, network *gatedNetwork, bulk *Conn) {
	t.Helper()
	network.mu.Lock()
	socket := network.conn
	network.mu.Unlock()
	socket.hold()
	go func() { _ = bulk.Send(context.Background(), Ping, fsapi.UUID{}, uid(60), []byte("stalled")) }()
	<-socket.entered
	go func() { _ = bulk.Send(context.Background(), Ping, fsapi.UUID{}, uid(61), []byte("queued")) }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		bulk.budgetMu.Lock()
		n := bulk.queuedOps
		bulk.budgetMu.Unlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("bulk queue not filled")
		}
		time.Sleep(time.Millisecond)
	}
	if err := bulk.Send(context.Background(), Ping, fsapi.UUID{}, uid(62), nil); err == nil {
		t.Fatal("stalled bulk queue unbounded")
	}
}

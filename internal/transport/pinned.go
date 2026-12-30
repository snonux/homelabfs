package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"syscall"
	"time"
)

// Pinned is a Network that keeps to one interface, for a deployment whose encryption is that
// interface's (WireGuard; docs/Security.md, "The interface of the replication"). A bound address
// alone does not: when the interface goes away or a route changes, the kernel sends the same
// connection out in clear somewhere else.
//
// It asks the kernel for the way to the other node before it connects and before the first byte
// it writes, and after that every Every while a connection to that node is open. If the way is
// not by Interface, or the kernel does not say, it resets the connections, so that what they
// still had to send is not sent. Up to Every can pass before it notices: the filter of the host
// is what lets nothing out at all.
type Pinned struct {
	Network          // underneath; TCP if nil
	Interface string // its name
	Every     time.Duration
	// Changed, which may be nil, hears that a node is out of reach by the interface, and with nil
	// that it is back: at once, and then at most once in ten times Every, whatever it is by then.
	// It may wait.
	Changed func(node netip.Addr, err error)

	way func(local, remote netip.Addr) error // of tests; nil asks the kernel

	mu      sync.Mutex
	nodes   map[netip.Addr]*pinnedNode
	telling bool // tell runs
}

// PinnedEvery is how often Pinned looks if Every is zero.
const PinnedEvery = 100 * time.Millisecond

type pinnedNode struct {
	open map[*pinnedConn]struct{}
	kept bool  // keep runs
	bad  error // of the last look
	told bool  // that it is bad
}

// drainTime is how long the kernel may take to deliver what a closed connection still had to send.
const drainTime = 10 * time.Second

func (p *Pinned) every() time.Duration {
	if p.Every > 0 {
		return p.Every
	}
	return PinnedEvery
}

func (p *Pinned) under() Network {
	if p.Network == nil {
		return TCP{}
	}
	return p.Network
}

// Ready says why Listen would refuse: the interface is not there, is down or does not have the address. A daemon
// asks it before it opens any of its state.
func (p *Pinned) Ready(local netip.Addr) error {
	if p.way != nil {
		return nil
	}
	_, err := interfaceWith(p.Interface, local)
	return err
}

// Listen needs the interface with the address on it. Who connects is looked at when this node
// first writes to them: before that the endpoint may refuse them as a stranger, and says so.
func (p *Pinned) Listen(ctx context.Context, local netip.AddrPort) (net.Listener, error) {
	if err := p.Ready(local.Addr()); err != nil {
		return nil, err
	}
	l, err := p.under().Listen(ctx, local)
	if err != nil {
		return nil, err
	}
	return &pinnedListener{l, p}, nil
}

// Dial sends nothing if the way is not by the interface.
func (p *Pinned) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	if err := p.look(local.Addr(), remote.Addr()); err != nil {
		return nil, err
	}
	c, err := p.under().Dial(ctx, local, remote)
	if err != nil {
		return nil, err
	}
	return p.adopt(c), nil
}

type pinnedListener struct {
	net.Listener
	p *Pinned
}

func (l *pinnedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return l.p.adopt(c), nil
}

// pinnedConn is watched from its first write until the kernel has sent all that was written,
// which can be after its Close.
type pinnedConn struct {
	net.Conn
	p     *Pinned
	first sync.Once
	err   error // of the first look; the watch ends what goes bad later

	mu     sync.Mutex // after Pinned.mu
	closed bool
	until  time.Time // of a closed one: when it is reset
}

// adopt makes the kernel drop what is unsent if the connection ends in any other way than by
// Close, the end of the process included.
func (p *Pinned) adopt(c net.Conn) net.Conn {
	x := &pinnedConn{Conn: c, p: p}
	x.linger(0)
	return x
}

func (c *pinnedConn) linger(seconds int) {
	if t, ok := c.Conn.(interface{ SetLinger(int) error }); ok {
		_ = t.SetLinger(seconds)
	}
}

func (c *pinnedConn) isClosed() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.closed }

func (c *pinnedConn) Write(b []byte) (int, error) {
	if c.first.Do(func() { c.err = c.p.watch(c) }); c.err != nil {
		return 0, c.err
	}
	n, err := c.Conn.Write(b)
	if err != nil && c.isClosed() {
		err = net.ErrClosed
	}
	return n, err
}

func (c *pinnedConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil && c.isClosed() {
		err = net.ErrClosed
	}
	return n, err
}

// The deadlines of a closed connection stay in the past, for whoever still reads or writes.
func (c *pinnedConn) deadline(set func(time.Time) error, t time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return net.ErrClosed
	}
	return set(t)
}
func (c *pinnedConn) SetDeadline(t time.Time) error     { return c.deadline(c.Conn.SetDeadline, t) }
func (c *pinnedConn) SetReadDeadline(t time.Time) error { return c.deadline(c.Conn.SetReadDeadline, t) }
func (c *pinnedConn) SetWriteDeadline(t time.Time) error {
	return c.deadline(c.Conn.SetWriteDeadline, t)
}

// Close waits for nothing. What is written goes on to the other node as long as the way is by
// the interface, and drainTime at most.
func (c *pinnedConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return net.ErrClosed
	}
	c.closed, c.until = true, time.Now().Add(drainTime)
	_ = c.Conn.SetDeadline(time.Unix(1, 0))
	c.mu.Unlock()
	c.p.mu.Lock()
	defer c.p.mu.Unlock()
	n := c.p.nodeOf(c)
	if n == nil { // nothing was ever written, or it is reset
		return c.finish()
	}
	half, ok := c.Conn.(interface{ CloseWrite() error })
	if ok && half.CloseWrite() == nil && unsent(c.Conn) > 0 { // nobody can write more now
		return nil // keep does the rest
	}
	delete(n.open, c)
	return c.finish()
}

// finish closes the socket in order; reset drops what the kernel has not sent yet.
func (c *pinnedConn) finish() error { c.linger(-1); return c.Conn.Close() }
func (c *pinnedConn) reset()        { c.linger(0); _ = c.Conn.Close() }

// drop is reset when the way is bad: the reset itself may carry data on FreeBSD.
func (c *pinnedConn) drop() {
	if s, ok := c.Conn.(syscall.Conn); ok {
		if raw, err := s.SyscallConn(); err == nil {
			_ = raw.Control(func(fd uintptr) { _ = silence(int(fd)) }) //nolint:gosec // a descriptor
		}
	}
	c.reset()
}

// nodeOf is the node of a watched connection. The caller holds p.mu.
func (p *Pinned) nodeOf(c *pinnedConn) *pinnedNode {
	if a, err := observed(c.RemoteAddr()); err == nil {
		if n := p.nodes[a.Addr()]; n != nil {
			if _, ok := n.open[c]; ok {
				return n
			}
		}
	}
	return nil
}

// watch looks once and then as long as a connection to the node is open.
func (p *Pinned) watch(c *pinnedConn) error {
	local, err := observed(c.LocalAddr())
	if err != nil {
		return err
	}
	remote, err := observed(c.RemoteAddr())
	if err != nil {
		return err
	}
	if err := p.look(local.Addr(), remote.Addr()); err != nil {
		c.reset()
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c.isClosed() {
		return net.ErrClosed
	}
	n := p.node(remote.Addr())
	n.open[c] = struct{}{}
	if !n.kept {
		n.kept = true
		go p.keep(n, local.Addr(), remote.Addr())
	}
	return nil
}

func (p *Pinned) keep(n *pinnedNode, local, remote netip.Addr) {
	t := time.NewTicker(p.every())
	defer t.Stop()
	for range t.C {
		err := p.look(local, remote)
		p.mu.Lock()
		for c := range n.open {
			switch {
			case err != nil:
				c.drop()
			case c.isClosed() && time.Now().After(c.until):
				c.reset()
			case c.isClosed() && unsent(c.Conn) == 0:
				_ = c.finish()
			default:
				continue
			}
			delete(n.open, c)
		}
		n.kept = len(n.open) > 0
		kept := n.kept
		p.mu.Unlock()
		if !kept {
			return
		}
	}
}

func (p *Pinned) node(a netip.Addr) *pinnedNode {
	n := p.nodes[a]
	if n == nil {
		if p.nodes == nil {
			p.nodes = map[netip.Addr]*pinnedNode{}
		}
		n = &pinnedNode{open: map[*pinnedConn]struct{}{}}
		p.nodes[a] = n
	}
	return n
}

// look asks for the way now, a second time if the first answer is bad: a question can fail for
// a reason of this machine alone.
func (p *Pinned) look(local, remote netip.Addr) error {
	way := p.way
	if way == nil {
		way = p.byInterface
	}
	err := way(local, remote)
	if err != nil {
		err = way(local, remote)
	}
	if err != nil {
		err = fmt.Errorf("replication from %s to %s has to go by %s: %w", local, remote, p.Interface, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.node(remote)
	n.bad = err
	if n.told != (err != nil) && !p.telling && p.Changed != nil {
		p.telling = true
		go p.tell()
	}
	return err
}

// tell calls Changed without a lock until it has said all.
func (p *Pinned) tell() {
	for {
		news := map[netip.Addr]error{}
		p.mu.Lock()
		for a, n := range p.nodes {
			if bad := n.bad != nil; bad != n.told {
				n.told, news[a] = bad, n.bad
			}
		}
		p.telling = len(news) > 0
		p.mu.Unlock()
		if len(news) == 0 {
			return
		}
		for a, err := range news {
			p.Changed(a, err)
		}
		time.Sleep(10 * p.every())
	}
}

func (p *Pinned) byInterface(local, remote netip.Addr) error {
	i, err := interfaceWith(p.Interface, local)
	if err != nil {
		return err
	}
	by, err := routeTo(local, remote)
	if err != nil {
		return fmt.Errorf("no way: %w", err)
	}
	if by != i {
		name := fmt.Sprintf("number %d", by)
		if other, err := net.InterfaceByIndex(by); err == nil {
			name = other.Name
		}
		return fmt.Errorf("the way is by interface %s", name)
	}
	return nil
}

// unsent is how many bytes of c the other node has not confirmed: 1 if the kernel does not say,
// and none for what is no socket.
func unsent(c net.Conn) int {
	s, ok := c.(syscall.Conn)
	if !ok {
		return 0
	}
	raw, err := s.SyscallConn()
	if err != nil {
		return 1
	}
	n := 1
	if err := raw.Control(func(fd uintptr) {
		if got, err := queued(int(fd)); err == nil { //nolint:gosec // a descriptor
			n = got
		}
	}); err != nil {
		return 1
	}
	return n
}

// interfaceWith names the interface by number if it is up and has the address.
func interfaceWith(name string, local netip.Addr) (int, error) {
	i, err := net.InterfaceByName(name)
	if err != nil {
		return 0, fmt.Errorf("interface %s: %w", name, err)
	}
	if i.Flags&net.FlagUp == 0 {
		return 0, fmt.Errorf("interface %s is down", name)
	}
	all, err := i.Addrs()
	if err != nil {
		return 0, err
	}
	for _, a := range all {
		if n, ok := a.(*net.IPNet); ok {
			ip, ok := netip.AddrFromSlice(n.IP)
			if ok && ip.Unmap() == local || i.Flags&net.FlagLoopback != 0 && n.Contains(local.AsSlice()) { // Linux has all of 127/8 there
				return i.Index, nil
			}
		}
	}
	return 0, fmt.Errorf("interface %s does not have the address %s", name, local)
}

var errNoRouteAnswer = errors.New("the kernel gave no route")

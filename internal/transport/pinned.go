package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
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
	// Changed, which may be nil, hears once that a node is out of reach by the interface, and
	// with nil once it is back. It is called under a lock and must not wait.
	Changed func(node netip.Addr, err error)

	way func(local, remote netip.Addr) error // of tests; nil asks the kernel

	mu    sync.Mutex
	nodes map[netip.Addr]*pinnedNode
}

// PinnedEvery is how often Pinned looks if Every is zero.
const PinnedEvery = 100 * time.Millisecond

type pinnedNode struct {
	open map[*pinnedConn]struct{}
	kept bool // keep runs
	bad  bool
}

func (p *Pinned) under() Network {
	if p.Network == nil {
		return TCP{}
	}
	return p.Network
}

// Listen needs the interface with the address on it. Who connects is looked at when this node
// first writes to them: before that the endpoint may refuse them as a stranger, and says so.
func (p *Pinned) Listen(ctx context.Context, local netip.AddrPort) (net.Listener, error) {
	if p.way == nil {
		if _, err := interfaceWith(p.Interface, local.Addr()); err != nil {
			return nil, err
		}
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
	return &pinnedConn{Conn: c, p: p}, nil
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
	return &pinnedConn{Conn: c, p: l.p}, nil
}

type pinnedConn struct {
	net.Conn
	p     *Pinned
	first sync.Once
	err   error // of the first look; the watch closes what goes bad later
}

func (c *pinnedConn) Write(b []byte) (int, error) {
	if c.first.Do(func() { c.err = c.p.watch(c) }); c.err != nil {
		return 0, c.err
	}
	return c.Conn.Write(b)
}

func (c *pinnedConn) Close() error {
	c.first.Do(func() { c.err = net.ErrClosed })
	c.p.mu.Lock()
	if a, err := observed(c.RemoteAddr()); err == nil {
		if n := c.p.nodes[a.Addr()]; n != nil {
			delete(n.open, c)
		}
	}
	c.p.mu.Unlock()
	return c.Conn.Close()
}

// reset ends the connection and drops what the kernel has not sent yet.
func (c *pinnedConn) reset() {
	if t, ok := c.Conn.(interface{ SetLinger(int) error }); ok {
		_ = t.SetLinger(0)
	}
	_ = c.Conn.Close()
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
	n := p.node(remote.Addr())
	n.open[c] = struct{}{}
	if !n.kept {
		n.kept = true
		go p.keep(n, local.Addr(), remote.Addr())
	}
	return nil
}

func (p *Pinned) keep(n *pinnedNode, local, remote netip.Addr) {
	every := p.Every
	if every <= 0 {
		every = PinnedEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for range t.C {
		err := p.look(local, remote)
		p.mu.Lock()
		if err != nil {
			for c := range n.open {
				c.reset()
			}
			clear(n.open)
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

// look asks for the way now, and tells of a change.
func (p *Pinned) look(local, remote netip.Addr) error {
	way := p.way
	if way == nil {
		way = p.byInterface
	}
	err := way(local, remote)
	if err != nil {
		err = fmt.Errorf("replication from %s to %s has to go by %s: %w", local, remote, p.Interface, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.node(remote)
	if bad := err != nil; bad != n.bad {
		n.bad = bad
		if p.Changed != nil {
			p.Changed(remote, err)
		}
	}
	return err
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

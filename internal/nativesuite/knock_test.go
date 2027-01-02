package nativesuite

import (
	"context"
	"net"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/cluster"
	"git.buetow.org/homelabfs/internal/transport"
)

// counted counts the connections that the listener gave and that are not closed yet.
type counted struct {
	transport.Network
	open *atomic.Int64
}

type countedListener struct {
	net.Listener
	open *atomic.Int64
}

type countedConn struct {
	net.Conn
	closed func()
}

func (n counted) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	return countedListener{l, n.open}, err
}

func (l countedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.open.Add(1)
	return countedConn{c, sync.OnceFunc(func() { l.open.Add(-1) })}, nil
}

func (c countedConn) Close() error {
	defer c.closed()
	return c.Conn.Close()
}

// loopGuest has the three nodes on addresses of the loopback and the real transport of
// node 0 listening. The function waits until node 0 has closed every connection that it took.
func loopGuest(t *testing.T) (Guest, func()) {
	t.Helper()
	open := new(atomic.Int64)
	g := Guest{Root: t.TempDir(), Topology: Topology{Run: "security-suite-20270101-r1", Cluster: derived("c").String()}}
	c := cluster.Config{Cluster: g.uuid(g.Cluster), Revision: 1}
	for n := range g.Nodes {
		g.Nodes[n] = Node{ID: derived("node", n).String(), Replication: []string{"127.0.0.1", "127.0.0.2", "127.0.0.3"}[n]}
		c.Nodes = append(c.Nodes, cluster.Node{ID: g.uuid(g.Nodes[n].ID), Admission: cluster.Admitted, Addresses: []netip.Addr{netip.MustParseAddr(g.Nodes[n].Replication)}})
	}
	registry, err := cluster.New(c)
	if err != nil {
		t.Fatal(err)
	}
	offer, err := transport.EncodeNormalCapability(transport.NormalCapability{Journal: 3, Protocol: 3, Control: 3, Recovery: 3, Features: 15})
	if err != nil {
		t.Fatal(err)
	}
	e, err := transport.New(transport.Config{Registry: registry, Identity: cluster.Identity{Cluster: g.uuid(g.Cluster), Node: g.uuid(g.Nodes[0].ID), Incarnation: derived("i")},
		Local: netip.MustParseAddrPort("127.0.0.1:0"), Network: counted{transport.TCP{}, open}, Limits: transport.Limits{Message: 1 << 20, Queue: 64, Bytes: 4 << 20, Operations: 64},
		MaxConnections: 8, Timeout: 5 * time.Second, Authorizer: anybody{offer}, Normal: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Listen(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	at, err := e.Address()
	if err != nil {
		t.Fatal(err)
	}
	g.Port = int(at.Port())
	return g, func() {
		t.Helper()
		for end := time.Now().Add(time.Minute); open.Load() != 0; time.Sleep(time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("node 0 still has %d connections", open.Load())
			}
		}
	}
}

// TestKnock: the knock gets a session where the address is the claimed node's, so what it is
// refused elsewhere is the address rule and not a greeting that nobody would take.
func TestKnock(t *testing.T) {
	g, ended := loopGuest(t)
	for _, v := range []struct {
		label, from, to string
		claim           int
		tcp             string
		session         bool
	}{
		{"mesh-peer", "127.0.0.9", "127.0.0.1", 2, TCPOpen, false},
		{"twin", "127.0.0.3", "127.0.0.1", 1, TCPOpen, false},
		{"control", "127.0.0.3", "127.0.0.1", 2, TCPOpen, true},
		{"control again", "127.0.0.3", "127.0.0.1", 2, TCPOpen, true},
		{"lan", "127.0.0.3", "127.0.0.7", 2, TCPRefused, false},
		{"no such source", "192.0.2.1", "127.0.0.1", 2, TCPUnsent, false},
	} {
		e, err := g.Knock(t.Context(), "outsiders", v.label, netip.MustParseAddr(v.from), netip.MustParseAddr(v.to), v.claim, "")
		if err != nil || e.TCP != v.tcp || e.OK != v.session {
			t.Errorf("%s: %+v, %v", v.label, e, err)
		}
		ended() // until node 0 has read the end of a session, the same node's next one is a second one beside it, which it refuses
	}
	events, err := readLines[Event](filepath.Join(g.partDir("outsiders"), "events.jsonl"))
	if err != nil || len(events) != 6 || events[2].What != "knock" || !events[2].OK || events[2].TCP != TCPOpen {
		t.Errorf("on record: %+v, %v", events, err)
	}
	if _, err := g.Knock(context.Background(), "outsiders", "itself", netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("127.0.0.1"), 0, ""); err == nil {
		t.Error("a knock claimed to be the node that it asks")
	}
	e, err := g.Knock(t.Context(), "outsiders", "a copy", netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1"), 1, derived("running").String())
	if err != nil || !e.OK || !strings.Contains(e.Text, "in its lifetime "+derived("running").String()[:8]) {
		t.Errorf("a copy: %+v, %v", e, err)
	}
	if _, err := g.Knock(t.Context(), "outsiders", "no lifetime", netip.MustParseAddr("127.0.0.2"), netip.MustParseAddr("127.0.0.1"), 1, "x"); err == nil {
		t.Error("a knock claimed no incarnation")
	}
}

package daemoncli

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/transport"
)

// Attacks on part 18, item 8 (6347a31c4): A passes on to B what C's journal has there.

// cutLink is the network of a node that does not reach the node at other while the file mark is there. All else goes on.
type cutLink struct {
	transport.Network
	mark  string
	other netip.Addr
}

type cutLinkListener struct {
	net.Listener
	n cutLink
}

func (n cutLink) Dial(ctx context.Context, local, remote netip.AddrPort) (net.Conn, error) {
	if remote.Addr() != n.other {
		return n.Network.Dial(ctx, local, remote)
	}
	return cutNet{n.Network, n.mark}.Dial(ctx, local, remote)
}

func (n cutLink) Listen(ctx context.Context, at netip.AddrPort) (net.Listener, error) {
	l, err := n.Network.Listen(ctx, at)
	if err != nil {
		return nil, err
	}
	return cutLinkListener{l, n}, nil
}

func (l cutLinkListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if a, err := netip.ParseAddrPort(c.RemoteAddr().String()); err == nil && a.Addr() == l.n.other {
		return cutNetConn{c, l.n.mark}, nil
	}
	return c, nil
}

// C does not reach B, and all else is well: A has a session with both. C has written, so each start of A and B needs its frames on B's disk.
func TestReview9lOnlyTheLinkOfBAndCIsCut(t *testing.T) {
	s := newTxnCluster(t)
	mark := filepath.Join(t.TempDir(), "cut")
	o := txnServeOptions()
	o.network = func(c Config, below transport.Network) transport.Network {
		if c.NodeID == s.configs[2].NodeID {
			return cutLink{below, mark, netip.MustParseAddr(serveAddress(1))}
		}
		return below
	}
	s.run(o)
	s.register()
	file := s.must(2, createCommand(s.root(2), "one")).Attr.Object
	write := func(m int, data string) error {
		_, err := s.call(m, clientRoot, fsapi.Command{Operation: fsapi.Write, Object: file, Data: []byte(data)})
		return err
	}
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for n := range 20 {
		s.await("a write of C", func() bool { return write(2, "C"+strconv.Itoa(n)) == nil })
	}
	n, last := 0, time.Now()
	var why error
	for ; n < 3*int(serveViewLimits.Claims) && time.Since(last) < 20*time.Second; time.Sleep(5 * time.Millisecond) {
		if err := write(1, strconv.Itoa(n)); err == nil {
			n, last = n+1, time.Now()
		} else {
			why = err
		}
	}
	t.Logf("%d writes of B while C does not reach B; the last refusal %v", n, why)
	if n < 3*int(serveViewLimits.Claims) {
		t.Errorf("the writing ended behind %d writes: %v", n, why)
	}
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	s.await("a write with the link back", func() bool { return write(1, "back") == nil })
	s.stop()
}

// C is cut off right behind a write of its own, A passes its last frames on, and A and B go on over many starts, which rest on those frames. Then A is
// lost, and C is back. The command at C brings the volume back from B's disk and C's, with C's last write, and C writes on.
func TestReview9lATakeoverRightBehindThePassing(t *testing.T) {
	mark := filepath.Join(t.TempDir(), "cut")
	l := newTxnLab(t, func(o *serveOptions) {
		next := 0 // they start in order
		o.network = func(_ Config, below transport.Network) transport.Network {
			if next++; next == 3 {
				return cutNet{below, mark}
			}
			return below
		}
	})
	x := l.x
	x.file(1, "one", "of B")
	x.shows(2, "one", "of B")
	first := l.moves("one", "three")
	x.file(2, "last", "of C")
	if err := os.WriteFile(mark, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	name := l.changesAt(1, "three", 150)
	last := l.moves(name, "of B alone")
	number := x.number
	l.stopOne(0)
	if err := os.Remove(mark); err != nil {
		t.Fatal(err)
	}
	attempt := l.begins(2)
	l.approves(l.waitsForAPerson(), attempt)
	l.takenOver(attempt)
	x.register()
	l.repeats(1, "one", "three", first)
	l.repeats(number, name, "of B alone", last)
	x.shows(2, "last", "of C")
	x.shows(2, "of B alone", "149B")
	l.changes("of B alone", 60)
	x.shows(2, "last", "of C")
}

package transport

import (
	"errors"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/secevent"
)

// Attacks of the independent review of pr3 on Pinned.

func pr3Goroutines() (n int) {
	b := make([]byte, 4<<20)
	return strings.Count(string(b[:runtime.Stack(b, true)]), "(*Pinned).keep(")
}

// Writes, ends and a way that flaps, at once, from both ends: no race, no hang, and at the end nothing is kept,
// nothing is watched and nobody is in the map but the one node.
func TestReviewPR3PinnedUnderFire(t *testing.T) {
	before := pr3Goroutines() // another test has one that asks once in an hour
	w := &ways{}
	p, dial, _ := pinnedPair(t, w)
	p.Every = time.Millisecond
	l, err := p.Listen(t.Context(), netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	to := netip.MustParseAddrPort(l.Addr().String())
	dial = func() (net.Conn, error) { return p.Dial(t.Context(), netip.MustParseAddrPort("127.0.0.1:0"), to) }
	var wg sync.WaitGroup
	use := func(c net.Conn) {
		var ends sync.WaitGroup
		for range 2 {
			ends.Go(func() {
				for range 20 {
					if _, err := c.Write([]byte("x")); err != nil {
						return
					}
				}
			})
			ends.Go(func() { time.Sleep(time.Duration(time.Now().UnixNano() % 2e6)); _ = c.Close() })
		}
		ends.Wait()
		if _, err := c.Write([]byte("x")); err == nil {
			t.Error("a write after the end")
		}
	}
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { use(c) })
		}
	})
	end := time.Now().Add(1500 * time.Millisecond)
	var some atomic.Int64
	var clients sync.WaitGroup
	for range 8 {
		clients.Go(func() {
			for time.Now().Before(end) {
				if c, err := dial(); err == nil {
					some.Add(1)
					use(c)
				}
			}
		})
	}
	clients.Go(func() {
		for time.Now().Before(end) {
			w.move(errors.New("away"))
			time.Sleep(3 * time.Millisecond)
			w.move(nil)
			time.Sleep(3 * time.Millisecond)
		}
	})
	clients.Wait()
	_ = l.Close()
	wg.Wait()
	within(t, "a watch stays", func() bool { return pr3Goroutines() <= before })
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.nodes) != 1 || some.Load() == 0 {
		t.Fatalf("%d nodes, %d connections", len(p.nodes), some.Load())
	}
	for _, n := range p.nodes {
		if len(n.open) != 0 || n.kept {
			t.Fatalf("%+v", n)
		}
	}
}

// Strangers who knock at an endpoint on Pinned are told as before, and leave nothing in the map.
func TestReviewPR3StrangersGrowNothing(t *testing.T) {
	network := newMemNet()
	w := &ways{}
	p := &Pinned{Network: network, Interface: "wgtest", way: w.way, Changed: w.changed}
	cfg := secConfig(t, p, 3, n3v6)
	var ev events
	cfg.SecurityEvents = ev.hook
	b := endpoint(t, cfg)
	addr, _ := b.Address()
	w.move(errors.New("away")) // whoever is asked for now would be "out of reach"
	const many = 200
	from := n2v6.As16()
	for i := range many {
		from[4], from[5] = byte(i), 0x77
		c, err := network.raw(t.Context(), netip.AddrFrom16(from), addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	got := waitEvents(t, &ev, many)
	p.mu.Lock()
	nodes := len(p.nodes)
	p.mu.Unlock()
	if got[0].Reason != secevent.TransportSourceRefused || nodes != 0 || w.told() != "" || w.count() != 0 {
		t.Fatalf("%v, %d nodes, told %q, asked %d", got[0], nodes, w.told(), w.count())
	}
}

// Sessions of an endpoint over Pinned, in both families: they end when the way goes, none comes while it is
// away, and one comes when it is back. The other end hears nothing it could take for a refusal.
func TestReviewPR3EndpointOverPinned(t *testing.T) {
	for _, at := range [][2]netip.Addr{{n2v4, n3v4}, {n2v6, n3v6}} {
		network := newMemNet()
		w := &ways{}
		mine, theirs := secConfig(t, &Pinned{Network: network, Interface: "wgtest", Every: 2 * time.Millisecond, way: w.way, Changed: w.changed}, 2, at[0]), secConfig(t, network, 3, at[1])
		var ev events
		mine.SecurityEvents, theirs.SecurityEvents = ev.hook, ev.hook
		a, b := endpoint(t, mine), endpoint(t, theirs)
		for range 2 {
			c, d := connect(t, a, b, Control)
			pingPong(t, c, d, 60)
			x, _ := connect(t, a, b, Bulk)
			w.move(errors.New("away"))
			for _, end := range []*Conn{c, x, d} {
				select {
				case <-end.done:
				case <-time.After(5 * time.Second):
					t.Fatal("a session goes on by another way")
				}
			}
			waitNoSession(t, a, uid(3))
			waitNoSession(t, b, uid(2))
			if y, err := dialTo(a, b); err == nil {
				_ = y.Close()
				t.Fatal("a session while the way is away")
			}
			w.move(nil)
		}
		_ = a.Close()
		_ = b.Close()
		if got := ev.take(); len(got) != 0 {
			t.Fatalf("%v", got)
		}
	}
}

// The kernel answers many who ask at once, each their own question, in both families.
func TestReviewPR3KernelAnswersManyAtOnce(t *testing.T) {
	name, others := "lo", true
	if runtime.GOOS == "freebsd" { // which has only the addresses there that it was given
		name, others = "lo0", false
	}
	lo, err := interfaceWith(name, netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Skip(err)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for n := range 200 {
				to := netip.MustParseAddr("127.0.0.1")
				if others {
					to = netip.AddrFrom4([4]byte{127, 0, byte(i), byte(n + 1)})
				}
				if by, err := routeTo(netip.MustParseAddr("127.0.0.1"), to); err != nil || by != lo {
					t.Errorf("%d %v", by, err)
				}
			}
			if _, err := interfaceWith(name, netip.MustParseAddr("::1")); err != nil {
				return // a machine without IPv6
			}
			if by, err := routeTo(netip.MustParseAddr("::1"), netip.MustParseAddr("::1")); err != nil || by != lo {
				t.Errorf("IPv6: %d %v", by, err)
			}
		})
	}
	wg.Wait()
	if by, err := routeTo(netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("192.0.2.77")); err == nil && by == lo {
		t.Error("the loopback interface has the way out")
	}
}

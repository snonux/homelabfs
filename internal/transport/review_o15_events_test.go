package transport

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/secevent"
)

// Attacks of the independent review of o15 on the events of refused sources and handshakes.

func o15Hello(t *testing.T, edit func(*Frame)) []byte {
	t.Helper()
	f := Frame{Kind: Hello, Class: Control, Connection: uid(50), Source: uid(2), SourceIncarnation: uid(12), Destination: uid(3), Correlation: uid(51), Body: encodeGreeting(greeting{1, config(t, 2).Limits, uid(1)})}
	edit(&f)
	b, err := Encode(f, 4096)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What the attacker writes in the greeting is in no event: the event has the owner of the
// address, zero for the lifetime, and only fixed fields.
func TestReviewO15ClaimsAreNotRepeated(t *testing.T) {
	for name, edit := range map[string]func(*Frame){
		"claims node 4":       func(f *Frame) { f.Source = uid(4) },
		"claims nobody known": func(f *Frame) { f.Source = uid(0xee) },
		"another destination": func(f *Frame) { f.Destination = uid(0xee) },
		"old destination":     func(f *Frame) { f.DestinationIncarnation = uid(0xee) },
		"another cluster":     func(f *Frame) { f.Body = encodeGreeting(greeting{1, config(t, 2).Limits, uid(0xee)}) },
		"a body of rubbish":   func(f *Frame) { f.Body = []byte(strings.Repeat("\xee", 40)) },
		"an answer first":     func(f *Frame) { f.Kind, f.Session, f.DestinationIncarnation = HelloOK, uid(0xee), uid(13) },
	} {
		t.Run(name, func(t *testing.T) {
			network := newMemNet()
			b, ev := listenAt3(t, network)
			addr, _ := b.Address()
			c, err := network.raw(context.Background(), n2v6, addr)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			go func() { _ = writeAll(c, o15Hello(t, edit)) }()
			got := waitEvents(t, ev, 1)[0]
			want := secevent.Event{Reason: secevent.TransportHandshakeRefused, Cluster: uid(1), Peer: uid(2), Source: secevent.SourceOf(n2v6), Direction: uint8(Incoming)}
			if got != want || strings.Contains(got.String(), "ee ") {
				t.Fatalf("%v", got)
			}
		})
	}
}

// Sizes and splits: one event for a length that cannot be, none for a greeting that only
// ends too soon, and none for one that comes byte by byte and is right.
func TestReviewO15SplitAndCutGreetings(t *testing.T) {
	network := newMemNet()
	b, ev := listenAt3(t, network)
	addr, _ := b.Address()
	send := func(bytewise bool, chunks ...[]byte) {
		for open := 1; open > 0; time.Sleep(time.Millisecond) { // the last one has given its place back
			b.mu.Lock()
			open = b.pendingFrom[n2v6]
			b.mu.Unlock()
		}
		c, err := network.raw(context.Background(), n2v6, addr)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range chunks {
			if !bytewise {
				_ = writeAll(c, x)
				continue
			}
			for i := range x {
				if _, err := c.Write(x[i : i+1]); err != nil {
					t.Errorf("byte %d: %v", i, err)
				}
			}
		}
		if bytewise {
			_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
			if f, err := ReadFrame(c, 4096); err != nil || f.Kind != Hello {
				t.Errorf("no answer to a slow greeting: %v", err)
			}
		}
		_ = c.Close()
	}
	hello := o15Hello(t, func(*Frame) {})
	send(false, hello[:len(hello)-1])
	send(false, hello[:3])
	send(false)
	send(true, hello)
	waitEvents(t, ev, 0)
	for _, n := range []uint32{0, 1, 1 << 31, ^uint32(0), 4097} {
		send(false, binary.BigEndian.AppendUint32(nil, n))
		waitEvents(t, ev, 1)
	}
}

// The hook asks the Endpoint for things that take its lock, while strangers knock, the registry
// is replaced, a node is revoked and pinned, and sessions come and go. Run it with -race.
func TestReviewO15HookIsOutsideTheLock(t *testing.T) {
	network := newMemNet()
	cfg := secConfig(t, network, 3, n3v6)
	var b *Endpoint
	var ready atomic.Bool
	var calls [4]atomic.Int64
	cfg.SecurityEvents = func(e secevent.Event) {
		if ready.Load() {
			_ = b.RegistryRevision()
			_, _ = b.Address()
			b.Revoke(uid(4))
		}
		switch e.Reason {
		case secevent.TransportSourceRefused:
			calls[0].Add(1)
		case secevent.TransportSourceBusy:
			calls[1].Add(1)
		case secevent.TransportHandshakeRefused:
			calls[2].Add(1)
		default:
			calls[3].Add(1)
		}
	}
	b = endpoint(t, cfg)
	ready.Store(true)
	addr, _ := b.Address()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, src := range []netip.Addr{stray, n2v6, n2v6, n2v6, n2v6, n4v6, n2alt} {
		wg.Go(func() {
			for n := 0; ctx.Err() == nil; n++ {
				c, err := network.raw(ctx, src, addr)
				if err != nil {
					continue
				}
				_ = c.SetDeadline(time.Now().Add(100 * time.Millisecond))
				_ = writeAll(c, o15Hello(t, func(f *Frame) {
					if (n+i)%2 == 0 {
						f.Source = uid(4)
					}
				}))
				_, _ = ReadFrame(c, 4096)
				_ = c.Close()
			}
		})
	}
	wg.Go(func() {
		for r := uint64(2); ctx.Err() == nil; r++ {
			if err := b.InstallRegistry(secRegistry(t, r)); err != nil {
				t.Error(err)
			}
			_ = b.ExpectIncarnation(uid(2), uid(12))
			time.Sleep(5 * time.Millisecond)
		}
	})
	wg.Wait()
	done := make(chan struct{})
	go func() { _ = b.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the end hangs")
	}
	t.Logf("source refused %d, busy %d, handshake %d, other %d", calls[0].Load(), calls[1].Load(), calls[2].Load(), calls[3].Load())
	if calls[0].Load() == 0 || calls[2].Load() == 0 || calls[3].Load() != 0 {
		t.Fatal("the attack met no refusal, or another one")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.pendingFrom) != 0 {
		t.Fatalf("places are left taken: %v", b.pendingFrom)
	}
}

// o15EndNet ends an Endpoint between the last byte of a greeting and its check.
type o15EndNet struct {
	*memNet
	end func()
	at  int
}
type o15EndConn struct {
	net.Conn
	n    *o15EndNet
	read int
}

func (n *o15EndNet) Listen(ctx context.Context, a netip.AddrPort) (net.Listener, error) {
	l, err := n.memNet.Listen(ctx, a)
	return o15EndListener{l, n}, err
}

type o15EndListener struct {
	net.Listener
	n *o15EndNet
}

func (l o15EndListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	return &o15EndConn{Conn: c, n: l.n}, err
}
func (c *o15EndConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if c.read += n; c.read >= c.n.at {
		c.n.end()
	}
	return n, err
}

// The end of this daemon in the middle of a handshake is no refusal of a peer.
func TestReviewO15TheEndIsNoRefusal(t *testing.T) {
	for _, gate := range []bool{false} {
		hello := o15Hello(t, func(*Frame) {})
		network := &o15EndNet{memNet: newMemNet(), at: len(hello)}
		var ev events
		cfg := secConfig(t, network, 3, n3v6)
		cfg.SecurityEvents, cfg.VersionGate = ev.hook, gate
		b := endpoint(t, cfg)
		var once sync.Once
		network.end = func() {
			once.Do(func() {
				go func() { _ = b.Close() }()
				for {
					b.mu.Lock()
					closed := b.closed
					b.mu.Unlock()
					if closed {
						return
					}
					time.Sleep(time.Millisecond)
				}
			})
		}
		addr, _ := b.Address()
		c, err := network.raw(context.Background(), n2v6, addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = writeAll(c, hello)
		time.Sleep(100 * time.Millisecond)
		_ = c.Close()
		if got := ev.take(); len(got) != 0 {
			t.Errorf("version gate %v: %v", gate, got)
		}
	}
}

package transport

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// ways is a kernel whose routes a test moves.
type ways struct {
	mu     sync.Mutex
	err    error
	asked  int
	change []string
}

func (w *ways) way(_, _ netip.Addr) error { w.mu.Lock(); defer w.mu.Unlock(); w.asked++; return w.err }
func (w *ways) move(err error)            { w.mu.Lock(); defer w.mu.Unlock(); w.err = err }
func (w *ways) count() int                { w.mu.Lock(); defer w.mu.Unlock(); return w.asked }
func (w *ways) changed(n netip.Addr, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err != nil {
		w.change = append(w.change, n.String()+" lost")
	} else {
		w.change = append(w.change, n.String()+" back")
	}
}
func (w *ways) told() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.change, ", ")
}

func pinnedPair(t *testing.T, w *ways) (p *Pinned, dial func() (net.Conn, error), accept func() net.Conn) {
	t.Helper()
	p = &Pinned{Interface: "wgtest", Every: 5 * time.Millisecond, way: w.way, Changed: w.changed}
	l, err := p.Listen(t.Context(), netip.MustParseAddrPort("127.0.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	to := netip.MustParseAddrPort(l.Addr().String())
	dial = func() (net.Conn, error) { return p.Dial(t.Context(), netip.MustParseAddrPort("127.0.0.1:0"), to) }
	accept = func() net.Conn {
		c, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	return p, dial, accept
}

func within(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// SEC03: when the way moves, an open connection ends at both users of the interface, the next
// is not even tried, and all is well once the way is back.
func TestPinnedEndsWhatLeavesTheInterface(t *testing.T) {
	w := &ways{}
	_, dial, accept := pinnedPair(t, w)
	for range 2 {
		c, err := dial()
		if err != nil {
			t.Fatal(err)
		}
		d := accept()
		for _, x := range []net.Conn{c, d} {
			if _, err := x.Write([]byte("a")); err != nil {
				t.Fatal(err)
			}
		}
		buf := make([]byte, 1)
		if _, err := io.ReadFull(c, buf); err != nil {
			t.Fatal(err)
		}
		w.move(errors.New("by another card"))
		within(t, "both ends stay open", func() bool {
			_, one := c.Write([]byte("b"))
			_, two := d.Write([]byte("b"))
			return one != nil && two != nil
		})
		if _, err := dial(); err == nil || !strings.Contains(err.Error(), "wgtest") || !strings.Contains(err.Error(), "another card") {
			t.Fatalf("a new connection: %v", err)
		}
		within(t, "nobody heard of the loss", func() bool { return strings.HasSuffix(w.told(), "lost") })
		w.move(nil)
		again, err := dial()
		if err != nil {
			t.Fatal(err)
		}
		_ = again.Close()
		_ = accept().Close()
		within(t, "nobody heard of the return", func() bool { return strings.HasSuffix(w.told(), "back") })
	}
	if got, want := w.told(), "127.0.0.1 lost, 127.0.0.1 back, 127.0.0.1 lost, 127.0.0.1 back"; got != want {
		t.Errorf("told %q, want %q", got, want)
	}
}

// A closed connection still delivers what was written, however slowly the other reads, and its
// user gets no byte and no deadline any more.
func TestPinnedCloseDelivers(t *testing.T) {
	p, dial, accept := pinnedPair(t, &ways{})
	c, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	d := accept()
	sent := make(chan int, 1)
	reading := make(chan error, 1)
	go func() { _, err := c.Read(make([]byte, 1)); reading <- err }()
	go func() {
		n := 0
		for n < 1<<20 { // more than the kernel takes at once
			_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
			k, err := c.Write(make([]byte, 64<<10))
			n += k
			if err != nil {
				break
			}
		}
		_ = c.Close()
		sent <- n
	}()
	n := <-sent
	if err := <-reading; !errors.Is(err, net.ErrClosed) {
		t.Errorf("who read when it closed: %v", err)
	}
	for _, err := range []error{c.SetDeadline(time.Now().Add(time.Hour)), c.SetReadDeadline(time.Time{}), c.SetWriteDeadline(time.Time{}), c.Close()} {
		if !errors.Is(err, net.ErrClosed) {
			t.Errorf("a closed connection: %v", err)
		}
	}
	got, err := io.Copy(io.Discard, d)
	if err != nil || int(got) != n || n == 0 {
		t.Errorf("%d bytes of %d arrived, %v", got, n, err)
	}
	_ = d.Close()
	within(t, "still kept", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, n := range p.nodes {
			if n.kept {
				return false
			}
		}
		return true
	})
}

// Who connects is read, since the endpoint says whom it refuses, but nothing is written to them.
func TestPinnedAnswersNobodyElsewhere(t *testing.T) {
	w := &ways{err: errors.New("by another card")}
	_, dial, accept := pinnedPair(t, &ways{})
	c, err := dial()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	d := accept().(*pinnedConn)
	d.p = &Pinned{Interface: "wgtest", way: w.way}
	if _, err := c.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(d, make([]byte, 1)); err != nil {
		t.Fatalf("reading: %v", err)
	}
	if n, err := d.Write([]byte("secret")); err == nil || n != 0 {
		t.Fatalf("wrote %d bytes, %v", n, err)
	}
	if n, err := c.Read(make([]byte, 6)); err == nil || n != 0 {
		t.Fatalf("the other got %d bytes, %v", n, err)
	}
}

// Nobody asks the kernel once nothing is open, and many connections to a node cost one question.
func TestPinnedAsksOnlyWhileOpen(t *testing.T) {
	w := &ways{}
	p, dial, _ := pinnedPair(t, w)
	var all []net.Conn
	for range 8 {
		c, err := dial()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write([]byte("a")); err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
	}
	for _, c := range all {
		_ = c.Close()
	}
	within(t, "still kept", func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, n := range p.nodes {
			if n.kept || len(n.open) > 0 {
				return false
			}
		}
		return true
	})
	before := w.count()
	time.Sleep(50 * time.Millisecond)
	if after := w.count(); after != before {
		t.Errorf("asked %d times more", after-before)
	}
	if _, err := all[0].Write([]byte("a")); err == nil {
		t.Error("a closed connection writes")
	}
}

// Against the real kernel: the loopback interface has the way to its own addresses, no other
// has it, and an address of nobody here is none to listen on.
func TestPinnedAsksTheKernel(t *testing.T) {
	loop := ""
	all, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	other := "nosuch0"
	for _, i := range all {
		switch {
		case i.Flags&net.FlagLoopback != 0 && i.Flags&net.FlagUp != 0:
			loop = i.Name
		case i.Flags&net.FlagUp != 0:
			other = i.Name
		}
	}
	if loop == "" {
		t.Skip("no loopback interface")
	}
	local := netip.MustParseAddrPort("127.0.0.1:0")
	p := &Pinned{Interface: loop}
	l, err := p.Listen(t.Context(), local)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	to := netip.MustParseAddrPort(l.Addr().String())
	c, err := p.Dial(t.Context(), local, to)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * PinnedEvery)
	if _, err := c.Write([]byte("a")); err != nil {
		t.Fatalf("a healthy connection ended: %v", err)
	}
	_ = c.Close()
	for _, name := range []string{other, "nosuch0"} {
		q := &Pinned{Interface: name}
		if _, err := q.Dial(t.Context(), local, to); err == nil {
			t.Errorf("%s has the way to the loopback address", name)
		}
		if l, err := q.Listen(context.Background(), local); err == nil {
			_ = l.Close()
			t.Errorf("%s has the loopback address", name)
		}
	}
	// The way out of the machine, if it has one, is not by the loopback interface.
	for _, i := range all {
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || i.Flags&net.FlagLoopback != 0 || i.Flags&net.FlagUp == 0 || n.IP.To4() == nil {
				continue
			}
			mine, _ := netip.AddrFromSlice(n.IP.To4())
			next := mine.Next()
			if !n.Contains(next.AsSlice()) {
				next = mine.Prev()
			}
			by, err := routeTo(mine, next)
			if err != nil || by != i.Index {
				t.Errorf("the way to the neighbour of %s: %d, %v, want %d", i.Name, by, err, i.Index)
			}
		}
	}
}

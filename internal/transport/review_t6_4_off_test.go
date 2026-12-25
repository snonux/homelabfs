package transport

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// This file uses nothing that 94e5e859 does not have, so that it runs there too.

// Part 2, the key off. What an Endpoint answers to first frames of every kind, how many silent
// connections it keeps, and at which one its limit refuses, as one digest. It was taken on
// 94e5e859 with this same function; both trees have to give it.
func TestReviewT64KeyOffIsAsBefore(t *testing.T) {
	const before = "cf796a1ac413d8b5e67d5d4e894b399b91aceced8810b3f1bee636d1b6fdd9e1"
	digest, answers := sha256.New(), 0
	say := func(format string, args ...any) { _, _ = fmt.Fprintf(digest, format+"\n", args...) }
	for _, normal := range []bool{false, true} {
		for features := uint64(0); features < 34; features++ {
			for _, class := range []Class{Control, Live, Bulk} {
				for _, message := range []uint32{4096, 1 << 20} {
					cfg := config(t, 3)
					if normal {
						cfg = normalConfig(t, 3, 3)
					}
					cfg.Limits, cfg.Random, cfg.Timeout = Limits{1 << 20, 64, 4 << 20, 64}, sameRandom{}, 5*time.Second
					e, err := New(cfg)
					if err != nil {
						t.Fatal(err)
					}
					if err := e.Listen(t.Context()); err != nil {
						t.Fatal(err)
					}
					conn, err := bareFrom(t, e, 2)
					if err != nil {
						t.Fatal(err)
					}
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					if _, err := conn.Write(anyHello(features, class, message)); err != nil {
						t.Fatal(err)
					}
					for range 2 {
						b, _ := readRaw(conn, MaxMessage)
						say("%v %d %d %d: %x", normal, features, class, message, b)
						answers += min(len(b), 1)
						if b == nil {
							break
						}
					}
					_ = conn.Close()
					_ = e.Close()
				}
			}
		}
	}
	for limit := 1; limit < 5; limit++ {
		cfg := normalConfig(t, 3, 3)
		cfg.MaxConnections, cfg.Timeout = limit, 20*time.Second
		e := endpoint(t, cfg)
		for i := range 6 {
			c, err := bareFrom(t, e, 2)
			if err != nil {
				t.Fatal(err)
			}
			say("limit %d, silent %d: waits %v", limit, i, waits(t, e, c))
		}
		_, err := e.Dial(t.Context(), uid(2), netip.MustParseAddrPort("127.0.0.2:1"), Control)
		say("a dial: %v", err)
	}
	if answers < 4 {
		t.Fatalf("%d answers: the test shows nothing", answers)
	}
	if got := hex.EncodeToString(digest.Sum(nil)); got != before {
		t.Fatalf("not as before: %s", got)
	}
}

// waits tells whether e keeps the silent connection c, which then has its place at e, or refuses it,
// which ends it. That c hears nothing for a while is no proof of the first: a refusal can be late.
func waits(t *testing.T, e *Endpoint, c net.Conn) bool {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); {
		e.mu.Lock()
		for kept := range e.conns {
			if kept.raw.RemoteAddr().String() == c.LocalAddr().String() {
				e.mu.Unlock()
				return true
			}
		}
		e.mu.Unlock()
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
		_, err := c.Read(make([]byte, 1))
		if timeout, ok := err.(net.Error); !ok || !timeout.Timeout() {
			return false
		}
	}
	t.Fatal("the connection is neither kept nor refused")
	return false
}

// anyHello is a HELLO by hand, in 3.0 for features above 0 and else in 1.0.
func anyHello(features uint64, class Class, message uint32) []byte {
	g := greeting{1, Limits{message, 8, 4 << 20, 8}, uid(1)}
	f := Frame{Kind: Hello, Class: class, Connection: uid(60), Source: uid(2), SourceIncarnation: uid(12), Destination: uid(3), Correlation: uid(61), Body: encodeGreeting(g)}
	if class != Control {
		f.Session, f.DestinationIncarnation = uid(62), uid(13)
	}
	if features > 0 {
		f.Body = append(f.Body, "HFSNCAP\x00\x00\x03\x00\x03\x00\x03\x00\x03"...)
		f.Body = append(f.Body, 0, 0, 0, 0, 0, 0, 0, byte(features))
		f.Body[1] = 3
	}
	b := make([]byte, HeaderSize, HeaderSize+len(f.Body))
	copy(b[4:], "HFST")
	b[9], b[13], b[14] = 1, byte(Hello), byte(class)
	if features > 0 {
		b[9] = 3
	}
	for i, id := range []fsapi.UUID{f.Session, f.Connection, f.Source, f.SourceIncarnation, f.Destination, f.DestinationIncarnation, f.Correlation, f.Binding} {
		copy(b[16+i*16:], id[:])
	}
	b = append(b, f.Body...)
	b[3] = byte(len(b))
	return b
}

func mustAddress(t *testing.T, e *Endpoint) netip.AddrPort {
	t.Helper()
	addr, err := e.Address()
	if err != nil {
		t.Fatal(err)
	}
	return addr
}

type sameRandom struct{}

func (sameRandom) Read(b []byte) (int, error) {
	for i := range b {
		b[i] = 7
	}
	return len(b), nil
}

func bareFrom(t *testing.T, e *Endpoint, last byte) (net.Conn, error) {
	d := net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, last)}, Timeout: 3 * time.Second}
	conn, err := d.DialContext(t.Context(), "tcp", mustAddress(t, e).String())
	if err == nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, err
}

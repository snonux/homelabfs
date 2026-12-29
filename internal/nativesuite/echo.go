package nativesuite

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"time"
)

// Echo answers every byte on this node's replication address, on a port of its
// own. It shows whether the network between two daemons is cut, also when no
// daemon runs.
func (g Guest) Echo(ctx context.Context) error {
	l, err := net.Listen("tcp4", g.echoAddress(g.Self))
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	defer stop()
	for {
		c, err := l.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer func() { _ = c.Close() }()
			_, _ = io.Copy(c, c)
		}()
	}
}

func (g Guest) echoAddress(n int) string {
	return net.JoinHostPort(g.Nodes[n].Replication, strconv.Itoa(g.Topology.Echo))
}

// dialEcho comes from the replication address, as a daemon's connection does.
func (g Guest) dialEcho(ctx context.Context, peer int) (net.Conn, error) {
	return g.dialFrom(ctx, g.Nodes[peer].Replication, g.Topology.Echo)
}

func (g Guest) dialFrom(ctx context.Context, address string, port int) (net.Conn, error) {
	from, err := netip.ParseAddr(g.Nodes[g.Self].Replication)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(from, 0)), KeepAlive: -1}
	return d.DialContext(ctx, "tcp4", net.JoinHostPort(address, strconv.Itoa(port)))
}

// Reach tries for a few seconds to get one echo from peer on a new connection
// and records whether it came. want is only what the caller expects: an answer
// ends the tries at once if it is wanted, silence has to last all of them.
func (g Guest) Reach(ctx context.Context, part string, peer int, want bool) error {
	tries, ok := 3, false
	if want {
		tries = 15
	}
	var err error
	for range tries {
		if err = g.oneEcho(ctx, peer); err == nil {
			ok = true
			break
		}
		pause(ctx, time.Second)
	}
	e := Event{What: "reach", Name: strconv.Itoa(peer), OK: ok}
	if err != nil {
		e.Text = err.Error()
	}
	if err := g.event(part, e); err != nil {
		return err
	}
	if ok != want {
		return fmt.Errorf("node %d answers: %v, want %v (%s)", peer, ok, want, e.Text)
	}
	return nil
}

func (g Guest) oneEcho(ctx context.Context, peer int) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	c, err := g.dialEcho(ctx, peer)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	if _, err := c.Write([]byte{1}); err != nil {
		return err
	}
	_, err = io.ReadFull(c, make([]byte, 1))
	return err
}

// StreamLook is one line of stream.jsonl: how many numbers were sent over one
// open connection and how many came back so far.
type StreamLook struct {
	T      time.Time `json:"t"`
	Sent   uint64    `json:"sent"`
	Echoed uint64    `json:"echoed"`
	Err    string    `json:"err,omitempty"`
}

// StreamTo keeps one connection to peer busy, five numbers a second, and writes
// down each second what came back. It never opens a second connection: whether a
// blackhole route also cuts an open one is the question.
func (g Guest) StreamTo(ctx context.Context, part string, peer int) error {
	dial, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := g.dialEcho(dial, peer)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	var echoed atomic.Uint64
	broken := make(chan error, 1)
	go func() {
		var b [8]byte
		for {
			if _, err := io.ReadFull(c, b[:]); err != nil {
				broken <- err
				return
			}
			echoed.Store(binary.BigEndian.Uint64(b[:]))
		}
	}()
	name := filepath.Join(g.partDir(part), "stream.jsonl")
	for sent := uint64(0); ctx.Err() == nil; {
		l := StreamLook{T: time.Now().UTC(), Sent: sent, Echoed: echoed.Load()}
		select {
		case err := <-broken:
			l.Err = err.Error()
			if err := appendLine(name, l); err != nil {
				return err
			}
			<-ctx.Done() // the connection has ended, which is an answer too
			return nil
		default:
		}
		if err := appendLine(name, l); err != nil {
			return err
		}
		for range 5 {
			sent++
			_ = c.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = c.Write(binary.BigEndian.AppendUint64(nil, sent)) // the reader sees a broken one
			pause(ctx, 200*time.Millisecond)
		}
	}
	return nil
}

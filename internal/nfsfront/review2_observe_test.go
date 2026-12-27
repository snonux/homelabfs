package nfsfront

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

// Second review: how the observer hears of a client that only says nothing.
type rv2Observer struct{ observed, lost atomic.Int32 }

func (o *rv2Observer) Observed(context.Context, uint32) error { o.observed.Add(1); return nil }
func (o *rv2Observer) Lost()                                  { o.lost.Add(1) }

func rv2Hello(c net.Conn) error {
	var b []byte
	for _, w := range []uint32{1<<31 | 48, 1<<31 | 1, 0, 2, 0x40004d31, 1, 0, 0, 0, 0, 0} {
		b = binary.BigEndian.AppendUint32(b, w)
	}
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Write(append(b, "HFSNFS01"...)); err != nil {
		return err
	}
	_, err := io.ReadFull(c, make([]byte, 28))
	return err
}

// The one connection of the export ends when the client says nothing for
// IdleTimeout (6 minutes by default; the lab export sets none). No other can
// follow it, and nobody is told: neither Lost nor an error of Serve.
func TestReview2IdleClientLosesTheOnlyConnection(t *testing.T) {
	o := &rv2Observer{}
	cfg := objectConfig(t, &objectScript{t: t})
	cfg.ObjectObserver, cfg.AllowUnreservedPorts, cfg.IdleTimeout = o, true, time.Second
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- s.Serve(l) }()
	c, err := net.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	if err := rv2Hello(c); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, err = c.Read(make([]byte, 1))
	t.Logf("after %v: %v; lost %d", time.Since(began), err, o.lost.Load())
	if !errors.Is(err, io.EOF) && err == nil {
		t.Fatal("still open")
	}
	d, err := net.Dial("tcp4", l.Addr().String())
	if err == nil {
		err = rv2Hello(d)
	}
	t.Logf("the second connection: %v", err)
	if err == nil {
		t.Fatal("a second connection is served")
	}
	select {
	case err := <-served:
		t.Fatal(err)
	default:
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

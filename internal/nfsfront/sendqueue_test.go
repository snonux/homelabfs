//go:build linux || freebsd

package nfsfront

import (
	"bytes"
	"io"
	"net"
	"testing"
	"time"
)

// TestSendQueueCountsUnacknowledgedBytes (task 7z4, NFS4 review round 4
// item 2): the clean close's safety rests on unsent (sendQueue: Linux
// SIOCOUTQ, FreeBSD FIONWRITE). A wrong error fails safe (reset), but a
// wrong value, for example always 0, would silently allow a normal close
// with bytes still queued. Portable: it uses only the loopback socket and
// unsent, so it runs on Linux and in a FreeBSD guest. It must run once on
// FreeBSD before NFS5 relies on the clean close (NFS4-result.md, Gaps).
//
// The peer has a 4 KiB receive buffer and does not read, so most of 1 MiB
// stays unacknowledged in the sender's queue: unsent must be above 0 and
// no more than was written. Once the peer reads everything, every byte is
// acknowledged and unsent must reach 0; after the sender's FIN (which Linux
// counts until it is acknowledged) too.
func TestSendQueueCountsUnacknowledgedBytes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	peer := smallRecvDial(t, ln.Addr().String())
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if n, ok := unsent(conn); !ok || n != 0 {
		t.Fatalf("idle connection: unsent %d, ok %v; want 0, true", n, ok)
	}
	const size = 1 << 20
	payload := bytes.Repeat([]byte("q"), size)
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write(payload)
		if err == nil {
			err = conn.(*net.TCPConn).CloseWrite()
		}
		written <- err
	}()
	n := waitUnsent(t, conn, func(n int) bool { return n > 0 }, "above 0 while the peer does not read")
	if n > size+1 { // +1: Linux counts a FIN
		t.Fatalf("unsent %d exceeds the %d bytes written", n, size)
	}
	got, err := io.Copy(io.Discard, peer)
	if err != nil || got != size {
		t.Fatalf("peer read %d bytes, %v; want %d", got, err, size)
	}
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	waitUnsent(t, conn, func(n int) bool { return n == 0 }, "0 once the peer read everything")
}

// waitUnsent polls unsent until want holds, for at most 5 s.
func waitUnsent(t *testing.T, conn net.Conn, want func(int) bool, what string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, ok := unsent(conn)
		if !ok {
			t.Fatal("unsent cannot read the send queue")
		}
		if want(n) {
			return n
		}
		if time.Now().After(deadline) {
			t.Fatalf("unsent stayed %d; want %s", n, what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

package nfsfront

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// Every way a served NFS connection can end (NFS4 review round 2, observer):
// for each, no byte of a reply of the old epoch may reach the client after
// Revoke reports closed. The list with these test names is in
// docs/NFS4-result.md section 6.
//
// Each test uses one stalled client: a 4 KiB receive buffer, a READ sent and
// never read, so part of the reply waits in the client's receive queue and
// the rest in the server's send buffer (or a blocked write). The connection
// then ends by one path, Revoke runs, and the client reads what it still
// gets: never more than its receive queue held before the path ran.

// endEnv is one stalled connection under one authority.
type endEnv struct {
	r    *rig
	g    *opHold
	auth *Authority
	conn net.Conn
	cred fsapi.Cred
	root []byte
	fh   []byte
	base int // connections attached before the stalled one
}

// stalledEnv builds a served volume with a file of size bytes, sends a READ
// of all of it on a client with a 4 KiB receive buffer (96 pipelined READs
// for a 64 KiB file, so a reply write blocks), and waits until the server
// has written what fits.
func stalledEnv(t *testing.T, size int, writeTimeout time.Duration) *endEnv {
	t.Helper()
	return stalledEnvWith(t, size, func(r *rig) { r.recordTimeout = writeTimeout })
}

// stalledEnvWith is stalledEnv with the rig adjusted by set before start.
func stalledEnvWith(t *testing.T, size int, set func(*rig)) *endEnv {
	t.Helper()
	e := &endEnv{g: &opHold{}, auth: NewAuthority(), cred: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}}
	// Room for a slow owner, yet less than closeLinger: a Revoke that waits
	// for a clean close to run out does not report closed in time.
	e.auth.drain = closeLinger * 3 / 4
	if err := e.auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	e.r = &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), auth: e.auth,
		wrap: func(fs fsapi.Filesystem) fsapi.Filesystem { e.g.inner = fs; return e.g }}
	set(e.r)
	if err := nfsdev.Init(context.Background(), e.r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.r.start()
	t.Cleanup(e.r.stop)
	c := e.r.dial()
	e.root = c.mnt("/")
	_, e.fh = c.create(e.root, "f", createGuarded, 0o644)
	if st, _, _, _ := c.write(e.fh, 0, bytes.Repeat([]byte("o"), size), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	e.base = e.auth.attached()
	e.conn = smallRecvDial(t, e.r.addr)
	reads := 1
	if size >= 64<<10 {
		reads = 96 // 6 MiB pipelined: above the 4 MiB tcp_wmem maximum, a write blocks
	}
	for i := range reads {
		args := fhArgs(e.fh)
		args.uint64(0)
		args.uint32(uint32(size))
		if err := nfs4Send(e.conn, uint32(1+i), progNFS, procRead, e.cred, args.b); err != nil {
			t.Fatal(err)
		}
	}
	e.waitStalled(t)
	return e
}

// served returns the server's side of the stalled connection, or nil while it
// is not bound to the authority.
func (e *endEnv) served() *served {
	e.auth.mu.Lock()
	defer e.auth.mu.Unlock()
	for c := range e.auth.bound {
		if c.conn.RemoteAddr().String() == e.conn.LocalAddr().String() {
			return c
		}
	}
	return nil
}

// stalled is served for a connection that must still be there.
func (e *endEnv) stalled(t *testing.T) *served {
	t.Helper()
	c := e.served()
	if c == nil {
		t.Fatal("the stalled connection has ended already")
	}
	return c
}

// waitStalled waits until the reply is written as far as it fits: the client's
// receive queue holds a part of it and has not grown for 300 ms, while the rest
// waits on the server's side. A fixed wait alone took a server that had not
// answered yet for a full queue, and what it then sent for leaked bytes. A
// connection that has ended by its own deadline meanwhile sends no more either.
func (e *endEnv) waitStalled(t *testing.T) {
	t.Helper()
	bound, queued, since := false, 0, time.Now()
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		n, c := receiveQueue(t, e.conn), e.served()
		bound = bound || c != nil
		full := bound && n > 0
		if c != nil {
			rest, ok := unsent(c.conn)
			full = full && ok && rest > 0
		}
		if !full || n != queued {
			queued, since = n, time.Now()
		} else if time.Since(since) >= 300*time.Millisecond {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the reply does not stall: bound %v, %d bytes in the client's queue", bound, n)
		}
	}
}

// smallRecvDial connects with a 4 KiB receive buffer set before the
// handshake, so the advertised window stays small.
func smallRecvDial(t *testing.T, addr string) net.Conn {
	t.Helper()
	d := net.Dialer{Control: func(_, _ string, c syscall.RawConn) error {
		return c.Control(func(fd uintptr) { _ = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4096) })
	}}
	conn, err := d.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// revokeAndCheck revokes, then reads what the client still gets; it fails
// when that exceeds what was queued before the path ran.
func (e *endEnv) revokeAndCheck(t *testing.T, queued int) {
	t.Helper()
	if err := e.auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := drainClient(t, e.conn)
	if got > queued {
		t.Fatalf("old reply bytes reached the client after closed: %d received, %d queued before", got, queued)
	}
}

// attached counts the connections attached to the authority.
func (a *Authority) attached() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.bound)
}

// waitDetached waits until the server has ended the stalled connection.
func (e *endEnv) waitDetached(t *testing.T, why string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); e.auth.attached() > e.base; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the server did not end the connection:", why)
		}
	}
}

// Path: no own end; Revoke resets an idle connection whose last reply write
// returned into the send buffer (12 KiB reply, fits in the buffers).
func TestConnEndRevokeResetsIdleConnection(t *testing.T) {
	e := stalledEnv(t, 12<<10, 0)
	e.revokeAndCheck(t, receiveQueue(t, e.conn))
}

// Path: the client half-closes (FIN) and stops reading; the server reads
// EOF and ends the connection. Review round 2 variant A.
func TestConnEndHalfClose(t *testing.T) {
	e := stalledEnv(t, 12<<10, 0)
	queued := receiveQueue(t, e.conn)
	if err := e.conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	e.waitDetached(t, "half close")
	e.revokeAndCheck(t, queued)
}

// Path: the server's read fails on a malformed record (a fragment over the
// record limit) and ends the connection.
func TestConnEndReadError(t *testing.T) {
	e := stalledEnv(t, 12<<10, 0)
	queued := receiveQueue(t, e.conn)
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], 0x80000000|uint32(maxRecord+1))
	if _, err := e.conn.Write(h[:]); err != nil {
		t.Fatal(err)
	}
	e.waitDetached(t, "read error")
	e.revokeAndCheck(t, queued)
}

// Path: the reply write passes its write deadline (here 2 s: the limit also
// holds for the client that sets the volume up) on a client that stopped
// reading; the write fails and the server ends the connection before any
// Revoke (R7: without the deadline it stays attached).
func TestConnEndWriteDeadline(t *testing.T) {
	e := stalledEnv(t, 64<<10, 2*time.Second)
	queued := receiveQueue(t, e.conn)
	e.waitDetached(t, "write deadline")
	e.revokeAndCheck(t, queued)
}

// Path: a pipelined call is still in the service when Revoke starts; its
// reply is dropped and the server ends the connection by itself while an
// earlier READ reply waits in the send buffer. Review round 2 variant B,
// which leaked the whole READ reply on 3c39743.
func TestConnEndPipelinedDrop(t *testing.T) {
	e := stalledEnv(t, 12<<10, 0)
	release := e.g.holdNext(t, fsapi.Lookup)
	look := fhArgs(e.root)
	look.opaque([]byte("f"))
	if err := nfs4Send(e.conn, 2, progNFS, procLookup, e.cred, look.b); err != nil {
		t.Fatal(err)
	}
	e.g.waitHeld(t)
	queued := receiveQueue(t, e.conn)
	revoked := make(chan error, 1)
	go func() { revoked <- e.auth.Revoke(context.Background()) }()
	waitAdmissionStopped(e.auth) // else the reply may rightly be sent
	release()
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	if got := drainClient(t, e.conn); got > queued {
		t.Fatalf("old reply bytes reached the client after closed: %d received, %d queued before", got, queued)
	}
}

// Path: Revoke cuts a reply write that is blocked on a stalled reader
// (64 KiB reply, does not fit). Also TestRevokeCutsStalledReader.
func TestConnEndRevokeCutsBlockedWrite(t *testing.T) {
	e := stalledEnv(t, 64<<10, 0)
	e.revokeAndCheck(t, receiveQueue(t, e.conn))
}

// Path: server shutdown (Server.Close) ends every connection, then Revoke.
func TestConnEndServerClose(t *testing.T) {
	e := stalledEnv(t, 12<<10, 0)
	queued := receiveQueue(t, e.conn)
	e.r.stop()
	e.revokeAndCheck(t, queued)
}

// Path: the peer resets (or fully closes) its socket. No byte can reach a
// socket that is gone; the test checks that the server ends and detaches
// the connection and that Revoke then closes and quiesces.
func TestConnEndPeerReset(t *testing.T) {
	e := stalledEnv(t, 64<<10, 0)
	if err := e.conn.(*net.TCPConn).SetLinger(0); err != nil {
		t.Fatal(err)
	}
	_ = e.conn.Close()
	e.waitDetached(t, "peer reset")
	if err := e.auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !e.auth.Quiesced() {
		t.Fatal("not quiesced after the peer reset and Revoke")
	}
}

// Path: Server.Close while the authority holds starts a clean close (FIN,
// drain), and the stalled client then sends its own FIN with reply bytes
// still unacknowledged. A normal close at that point would leave the kernel
// sending them after Close returned, so after a later Revoke reported
// closed. The owner closes normally only once its send queue is empty, and
// otherwise resets.
// It runs once, or HFS_NFS_STRESS times.
func TestConnEndServerCloseThenClientFIN(t *testing.T) {
	for i := range repeats(t, 1) {
		t.Run(fmt.Sprint(i), serverCloseThenClientFIN)
	}
}

func serverCloseThenClientFIN(t *testing.T) {
	e := stalledEnv(t, 64<<10, 0)
	queued := receiveQueue(t, e.conn)
	stopped := make(chan struct{})
	go func() { defer close(stopped); e.r.stop() }()
	time.Sleep(50 * time.Millisecond)
	if err := e.conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	e.revokeAndCheck(t, queued)
	<-stopped
}

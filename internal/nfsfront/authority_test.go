package nfsfront

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// newAuthRig is newRig with an explicit authority.
func newAuthRig(t *testing.T, auth *Authority, wrap func(fsapi.Filesystem) fsapi.Filesystem) *rig {
	t.Helper()
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), wrap: wrap, auth: auth}
	if err := nfsdev.Init(context.Background(), r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	return r
}

// nfs4Send writes one AUTH_SYS call without waiting for the reply.
func nfs4Send(conn net.Conn, xid, prog, proc uint32, cred fsapi.Cred, args []byte) error {
	e := &encoder{}
	for _, v := range []uint32{xid, msgCall, rpcVersion, prog, 3, proc, authSys} {
		e.uint32(v)
	}
	b := &encoder{}
	b.uint32(0)
	b.opaque([]byte("test"))
	b.uint32(cred.UID)
	b.uint32(cred.GID)
	b.uint32(0)
	e.opaque(b.b)
	e.uint32(authNone)
	e.opaque(nil)
	e.b = append(e.b, args...)
	return writeRecord(conn, e.b)
}

// nfs4Status decodes an accepted NFS reply up to its nfsstat3; ok is false
// for anything else.
func nfs4Status(msg []byte) (status uint32, d *decoder, ok bool) {
	d = &decoder{b: msg}
	d.uint32()
	if d.uint32() != msgReply || d.uint32() != replyAccepted {
		return 0, d, false
	}
	d.uint32()
	d.opaque(400)
	if d.uint32() != acceptSuccess {
		return 0, d, false
	}
	status = d.uint32()
	return status, d, d.err == nil
}

// TestNotServingAnswersJukebox: before any grant, every procedure that
// reads or changes the volume answers NFS3ERR_JUKEBOX in its own error
// shape, and nothing reaches the service. NULL and MNT still answer, so a
// guest mount waits on the volume instead of falling back to the directory
// below its mount point.
func TestNotServingAnswersJukebox(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	c.call(progNFS, procNull, nil, acceptSuccess)
	root := c.mnt("/")
	for proc := uint32(procGetattr); proc <= procCommit; proc++ {
		st, d := c.nfs(proc, fhArgs(root).b)
		if st != nfs3ErrJukebox {
			t.Fatal("not serving: procedure answered", proc, st)
		}
		for range failShape[proc] {
			if d.bool() {
				t.Fatal("not serving: attributes in the reply", proc)
			}
		}
		if d.err != nil || len(d.b) != 0 {
			t.Fatal("not serving: reply shape", proc)
		}
	}
	// A refused flavor is told so, not to wait.
	if d := c.raw(progNFS, versNFS, procGetattr, authNone, fhArgs(root).b); d.uint32() != replyDenied || d.uint32() != rejectAuthError || d.uint32() != authTooWeak {
		t.Fatal("not serving: AUTH_NONE got another answer than the authentication error")
	}
	if n := len(g.commands()); n != 0 {
		t.Fatal("not serving: commands reached the service", n)
	}
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3OK {
		t.Fatal("GETATTR after grant", st)
	}
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Revoke resets every connection; a new one is answered JUKEBOX.
	if st, _ := r.dial().nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
		t.Fatal("GETATTR after revoke", st)
	}
}

func TestAuthorityGrantRules(t *testing.T) {
	a := NewAuthority()
	if _, ok := a.Serving(); ok {
		t.Fatal("a new authority serves")
	}
	if a.Grant(0) == nil {
		t.Fatal("epoch 0 granted")
	}
	if err := a.Grant(3); err != nil {
		t.Fatal(err)
	}
	if a.Quiesced() {
		t.Fatal("quiesced while serving")
	}
	if a.Grant(4) == nil {
		t.Fatal("grant while serving")
	}
	if err := a.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if a.Grant(3) == nil || a.Grant(2) == nil {
		t.Fatal("an old epoch granted again")
	}
	if err := a.Grant(4); err != nil {
		t.Fatal(err)
	}
	if e, ok := a.Serving(); e != 4 || !ok {
		t.Fatal("serving", e, ok)
	}
}

// TestRevokeDropsReplyOfCallInFlight: a call admitted before Revoke and
// still in the service when Revoke starts finishes there, but no reply of
// it leaves: its connection closes instead. Revoke returns only after that
// call ended; new calls meanwhile answer JUKEBOX without reaching the
// service. Red first: without the epoch check before the reply, each
// procedure here answered NFS3_OK after the revocation.
func TestRevokeDropsReplyOfCallInFlight(t *testing.T) {
	for _, tc := range []struct {
		name string
		proc uint32
		hold fsapi.Operation
	}{
		{"WRITE in its commit", procWrite, fsapi.Sync},
		{"READ in its read", procRead, fsapi.Read},
		{"GETATTR", procGetattr, fsapi.Getattr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := &opHold{}
			auth := NewAuthority()
			if err := auth.Grant(1); err != nil {
				t.Fatal(err)
			}
			r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
			c := r.dial()
			root := c.mnt("/")
			_, fh := c.create(root, "f", createGuarded, 0o644)
			c.write(fh, 0, []byte("old"), stableFileSync)
			args := fhArgs(fh)
			switch tc.proc {
			case procWrite:
				args.uint64(0)
				args.uint32(3)
				args.uint32(stableFileSync)
				args.opaque([]byte("new"))
			case procRead:
				args.uint64(0)
				args.uint32(16)
			}
			assertDroppedAfterRevoke(t, r, g, auth, tc.hold, tc.proc, args.b, fh)
		})
	}
}

func assertDroppedAfterRevoke(t *testing.T, r *rig, g *opHold, auth *Authority, hold fsapi.Operation, proc uint32, args, fh []byte) {
	t.Helper()
	release := g.holdNext(t, hold)
	conn := sendHeld(t, r, g, proc, args)
	revoked := make(chan error, 1)
	go func() { revoked <- auth.Revoke(context.Background()) }()
	assertAdmissionStopped(t, r, g, auth, fh)
	select {
	case err := <-revoked:
		t.Fatal("Revoke returned while a call was in flight", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	assertNoReply(t, conn)
	if err := auth.Grant(2); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.dial().nfs(procGetattr, fhArgs(fh).b); st != nfs3OK {
		t.Fatal("GETATTR under the new epoch", st)
	}
}

// sendHeld sends one call on a new connection and waits until the held
// operation has reached the service.
func sendHeld(t *testing.T, r *rig, g *opHold, proc uint32, args []byte) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	cred := fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	if err := nfs4Send(conn, 77, progNFS, proc, cred, args); err != nil {
		t.Fatal(err)
	}
	g.waitHeld(t)
	return conn
}

// assertAdmissionStopped waits until Revoke has stopped admission, then
// checks that a new call answers JUKEBOX without reaching the service.
func assertAdmissionStopped(t *testing.T, r *rig, g *opHold, auth *Authority, fh []byte) {
	t.Helper()
	for _, ok := auth.Serving(); ok; _, ok = auth.Serving() {
		time.Sleep(time.Millisecond)
	}
	before := len(g.commands())
	if st, _ := r.dial().nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrJukebox {
		t.Fatal("new call during revocation", st)
	}
	if len(g.commands()) != before {
		t.Fatal("a call admitted during revocation reached the service")
	}
}

// assertNoReply checks that conn ends without a reply, and not by timeout.
func assertNoReply(t *testing.T, conn net.Conn) {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	msg, err := readRecord(conn)
	if err == nil {
		st, _, _ := nfs4Status(msg)
		t.Fatal("a reply left under revoked authority, status", st)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("connection not closed after the dropped reply")
	}
}

// TestRevokeBoundedWhileServiceCallRuns replaces the NFS4 round-0
// TestRevokeTimeoutKeepsDomainOpen. Review round 4 (one meaning of
// "closed") changed the outcome again: Revoke is bounded by the drain
// limit, but while a call is still in the service the domain is not closed,
// so Revoke returns ErrNotClosed (fail closed), Quiesced is false and Grant
// refuses. Once the call has returned, its reply is dropped and a second
// Revoke reports closed.
func TestRevokeBoundedWhileServiceCallRuns(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	auth.drain = 100 * time.Millisecond
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	root := r.dial().mnt("/")
	release := g.holdNext(t, fsapi.Getattr)
	conn := sendHeld(t, r, g, procGetattr, fhArgs(root).b)
	start := time.Now()
	if err := auth.Revoke(context.Background()); !errors.Is(err, ErrNotClosed) {
		t.Fatal("Revoke with a call held in the service must not report closed:", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatal("Revoke not bounded by the drain limit:", d)
	}
	if err := auth.Grant(2); !errors.Is(err, ErrNotClosed) {
		t.Fatal("Grant while an old call is in the service", err)
	}
	if auth.Quiesced() {
		t.Fatal("quiesced while an old call is in the service")
	}
	release()
	assertNoReply(t, conn)
	auth.drain = 3 * time.Second // the first Revoke had to run out, this one must not
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal("Revoke after the call returned", err)
	}
	if !auth.Quiesced() {
		t.Fatal("Revoke returned nil but not quiesced")
	}
	grantSoon(t, auth, 2)
}

// grantSoon grants epoch once the last old call has left the service.
func grantSoon(t *testing.T, auth *Authority, epoch uint64) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for err := auth.Grant(epoch); err != nil; err = auth.Grant(epoch) {
		if !errors.Is(err, ErrNotClosed) || time.Now().After(deadline) {
			t.Fatal("Grant", err)
		}
		time.Sleep(time.Millisecond)
	}
}

// wireLog accepts connections with a small send buffer and records, per
// 1 KiB chunk, when the kernel accepted it from the server.
type wireLog struct {
	net.Listener
	mu     sync.Mutex
	chunks []time.Time
	bytes  int
}

func (l *wireLog) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetWriteBuffer(4096)
	}
	return &chunkConn{Conn: conn, l: l}, nil
}

func (l *wireLog) state() (n int, last time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.chunks) > 0 {
		last = l.chunks[len(l.chunks)-1]
	}
	return l.bytes, last
}

type chunkConn struct {
	net.Conn
	l *wireLog
}

func (c *chunkConn) Write(b []byte) (int, error) {
	var total int
	for len(b) > 0 {
		n, err := c.Conn.Write(b[:min(len(b), 1024)])
		if n > 0 {
			c.l.mu.Lock()
			c.l.chunks = append(c.l.chunks, time.Now())
			c.l.bytes += n
			c.l.mu.Unlock()
		}
		total += n
		if err != nil {
			return total, err
		}
		b = b[n:]
	}
	return total, nil
}

func (c *chunkConn) SetLinger(sec int) error {
	if tc, ok := c.Conn.(*net.TCPConn); ok {
		return tc.SetLinger(sec)
	}
	return nil
}

// serveOn starts a second server for r's volume under auth on l.
func serveOn(t *testing.T, r *rig, auth *Authority, l net.Listener) {
	t.Helper()
	srv, err := New(Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: auth})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	})
}

// TestRevokeCutsStalledReader: a client that stops reading holds a large
// READ reply in the server's socket write. Revoke must still report closed
// within the drain limit, and no byte of the old reply may be handed to the
// kernel after that, nor reach the client: the reply never completes.
// Round 0 failed this: Revoke waited for the write with no limit.
func TestRevokeCutsStalledReader(t *testing.T) {
	r := newRig(t, nil) // its own server only creates the file
	c := r.dial()
	root := c.mnt("/")
	size := r.vol.Info.IOBytes
	_, fh := c.create(root, "big", createGuarded, 0o644)
	if st, _, _, _ := c.write(fh, 0, bytes.Repeat([]byte("o"), size), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	auth := NewAuthority()
	auth.drain = closeLinger * 3 / 4 // room for a slow owner of the connection
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	wire := &wireLog{Listener: ln}
	serveOn(t, r, auth, wire)
	conn := stalledRead(t, ln.Addr().String(), c.cred, fh, size, wire)
	// The client's window is closed, so nothing moves during the drain: what
	// sits in its receive queue now arrived before the close.
	queued := receiveQueue(t, conn)
	start := time.Now()
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal("Revoke with a stalled reader", err)
	}
	closedAt := time.Now()
	if d := closedAt.Sub(start); d > auth.drain+5*time.Second {
		t.Fatal("Revoke not bounded:", d)
	}
	sent, last := wire.state()
	if last.After(closedAt) {
		t.Fatal("reply bytes handed to the socket after closed")
	}
	got := drainClient(t, conn)
	if got > queued || got >= size {
		t.Fatalf("old reply bytes reached the client after closed: %d received, %d queued before, %d written, reply over %d", got, queued, sent, size)
	}
	if n, _ := wire.state(); n != sent {
		t.Fatal("server wrote after closed:", n-sent)
	}
	grantSoon(t, auth, 2)
}

// stalledRead sends a READ of size bytes on a connection with a small
// receive buffer, never reads, and waits until the server's write stalls.
func stalledRead(t *testing.T, addr string, cred fsapi.Cred, fh []byte, size int, wire *wireLog) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.(*net.TCPConn).SetReadBuffer(4096)
	args := fhArgs(fh)
	args.uint64(0)
	args.uint32(uint32(size))
	if err := nfs4Send(conn, 9, progNFS, procRead, cred, args.b); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		n, last := wire.state()
		if n > 0 && time.Since(last) > 200*time.Millisecond {
			if n >= size {
				t.Fatal("the reply did not stall:", n)
			}
			return conn
		}
		if time.Now().After(deadline) {
			t.Fatal("the reply never started")
		}
	}
}

// drainClient reads what the client still gets; the connection must end
// by reset or EOF, not by the read deadline.
func drainClient(t *testing.T, conn net.Conn) int {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 4096)
	got := 0
	for {
		n, err := conn.Read(buf)
		got += n
		if err == nil {
			continue
		}
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			t.Fatal("the stalled connection was not cut")
		}
		return got
	}
}

// replyLog wraps server connections and counts successful NFS replies
// whose write is still running once Revoke has returned.
type replyLog struct {
	net.Listener
	closed     *atomic.Bool
	violations *atomic.Int64
	successes  *atomic.Int64
}

func (l replyLog) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return loggedConn{conn, l}, nil
}

type loggedConn struct {
	net.Conn
	l replyLog
}

func (c loggedConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if len(b) > 4 {
		if st, _, ok := nfs4Status(b[4:]); ok && st == nfs3OK {
			c.l.successes.Add(1)
			if c.l.closed.Load() {
				c.l.violations.Add(1)
			}
		}
	}
	return n, err
}

func (c loggedConn) SetLinger(sec int) error {
	if tc, ok := c.Conn.(*net.TCPConn); ok {
		return tc.SetLinger(sec)
	}
	return nil
}

// TestNoSuccessfulReplyAfterRevoke runs clients that write and read
// without pause while authority is revoked. No successful reply may still
// be written once Revoke has returned, and every client sees its calls
// either answered JUKEBOX or its connection closed.
func TestNoSuccessfulReplyAfterRevoke(t *testing.T) {
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, nil) // its own server only creates the files
	c := r.dial()
	root := c.mnt("/")
	var closed atomic.Bool
	var violations, successes, afterOK atomic.Int64
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	serveOn(t, r, auth, replyLog{ln, &closed, &violations, &successes})
	const clients = 4
	var wg sync.WaitGroup
	for i := range clients {
		_, fh := c.create(root, string(rune('a'+i)), createGuarded, 0o644)
		wg.Add(1)
		go func() {
			defer wg.Done()
			nfs4Hammer(t, ln.Addr().String(), c.cred, fh, &closed, &afterOK)
		}()
	}
	waitAnswered(t, &successes, 4*clients)
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	closed.Store(true)
	wg.Wait()
	if v := violations.Load(); v != 0 {
		t.Fatal("successful replies written after Revoke returned:", v)
	}
	if n := afterOK.Load(); n != 0 {
		t.Fatal("calls sent after Revoke returned answered NFS3_OK:", n)
	}
}

// waitAnswered waits until n successful replies were written, so calls are
// in flight when the revocation starts.
func waitAnswered(t *testing.T, successes *atomic.Int64, n int) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); successes.Load() < int64(n); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("clients did not start") // still revoke, so they end
			return
		}
	}
}

// nfs4Hammer alternates WRITE and READ on fh until the domain is closed and
// one more call has been answered JUKEBOX or refused by a closed connection.
func nfs4Hammer(t *testing.T, addr string, cred fsapi.Cred, fh []byte, closed *atomic.Bool, afterOK *atomic.Int64) {
	var conn net.Conn
	defer func() {
		if conn != nil {
			_ = conn.Close()
		}
	}()
	for xid := uint32(1); ; xid++ {
		if conn == nil {
			var err error
			if conn, err = net.Dial("tcp", addr); err != nil {
				t.Error(err)
				return
			}
		}
		after := closed.Load()
		st, err := nfs4HammerCall(conn, xid, cred, fh)
		switch {
		case errors.Is(err, errConnEnded):
			_ = conn.Close()
			conn = nil
			if after {
				return
			}
		case err != nil:
			t.Error(err)
			return
		case after:
			if st == nfs3OK {
				afterOK.Add(1)
			} else if st != nfs3ErrJukebox {
				t.Error("after revocation: status", st)
			}
			return
		case st != nfs3OK && st != nfs3ErrJukebox:
			t.Error("status", st)
			return
		}
	}
}

var errConnEnded = errors.New("connection ended")

// nfs4HammerCall sends one READ (odd xid) or WRITE (even xid) and returns
// its status. errConnEnded means the connection was closed or reset.
func nfs4HammerCall(conn net.Conn, xid uint32, cred fsapi.Cred, fh []byte) (uint32, error) {
	args := fhArgs(fh)
	args.uint64(0)
	proc := uint32(procRead)
	if xid%2 == 0 {
		proc = procWrite
		args.uint32(4)
		args.uint32(stableFileSync)
		args.opaque([]byte("data"))
	} else {
		args.uint32(4)
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := nfs4Send(conn, xid, progNFS, proc, cred, args.b); err != nil {
		return 0, errConnEnded
	}
	msg, err := readRecord(conn)
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return 0, errors.New("no reply and no close")
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || nfs4IsReset(err) {
			return 0, errConnEnded
		}
		return 0, err
	}
	st, _, ok := nfs4Status(msg)
	if !ok {
		return 0, errors.New("malformed reply")
	}
	return st, nil
}

func nfs4IsReset(err error) bool {
	var op *net.OpError
	return errors.As(err, &op)
}

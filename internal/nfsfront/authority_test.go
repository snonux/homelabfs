package nfsfront

import (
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
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3ErrJukebox {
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
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	cred := fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	if err := nfs4Send(conn, 77, progNFS, proc, cred, args); err != nil {
		t.Fatal(err)
	}
	g.waitHeld(t)
	revoked := make(chan error, 1)
	go func() { revoked <- auth.Revoke(context.Background()) }()
	for _, ok := auth.Serving(); ok; _, ok = auth.Serving() {
		time.Sleep(time.Millisecond)
	}
	other := r.dial()
	before := len(g.commands())
	if st, _ := other.nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrJukebox {
		t.Fatal("new call during revocation", st)
	}
	if len(g.commands()) != before {
		t.Fatal("a call admitted during revocation reached the service")
	}
	select {
	case err := <-revoked:
		t.Fatal("Revoke returned while a call was in flight", err)
	case <-time.After(200 * time.Millisecond):
	}
	release()
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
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
	if err := auth.Grant(2); err != nil {
		t.Fatal(err)
	}
	if st, _ := r.dial().nfs(procGetattr, fhArgs(fh).b); st != nfs3OK {
		t.Fatal("GETATTR under the new epoch", st)
	}
}

// TestRevokeTimeoutKeepsDomainOpen: when a call outlives Revoke's context,
// Revoke reports ErrNotClosed and no new epoch may start until it ends.
func TestRevokeTimeoutKeepsDomainOpen(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	release := g.holdNext(t, fsapi.Getattr)
	done := make(chan struct{})
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := nfs4Send(conn, 1, progNFS, procGetattr, c.cred, fhArgs(root).b); err != nil {
		t.Fatal(err)
	}
	go func() { defer close(done); _, _ = readRecord(conn) }()
	g.waitHeld(t)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := auth.Revoke(ctx); !errors.Is(err, ErrNotClosed) {
		t.Fatal("Revoke with a call in flight", err)
	}
	if err := auth.Grant(2); !errors.Is(err, ErrNotClosed) {
		t.Fatal("Grant before the domain closed", err)
	}
	release()
	<-done
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := auth.Grant(2); err != nil {
		t.Fatal(err)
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
	var violations, successes atomic.Int64
	srv, err := New(Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: auth})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(replyLog{ln, &closed, &violations, &successes}) }()
	defer func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
		if err := <-served; err != nil {
			t.Error(err)
		}
	}()
	const clients = 4
	fhs := make([][]byte, clients)
	for i := range fhs {
		_, fhs[i] = c.create(root, string(rune('a'+i)), createGuarded, 0o644)
	}
	var wg sync.WaitGroup
	var afterOK atomic.Int64
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nfs4Hammer(t, ln.Addr().String(), c.cred, fhs[i], &closed, &afterOK)
		}()
	}
	// Revoke only once every client is running: calls are then in flight.
	for deadline := time.Now().Add(30 * time.Second); successes.Load() < 4*clients; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error("clients did not start") // still revoke, so they end
			break
		}
	}
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal(err)
	}
	closed.Store(true)
	wg.Wait()
	if v := violations.Load(); v != 0 {
		t.Fatal("successful replies written after Revoke returned:", v)
	}
	if successes.Load() == 0 {
		t.Fatal("no call was answered before the revocation")
	}
	if n := afterOK.Load(); n != 0 {
		t.Fatal("calls sent after Revoke returned answered NFS3_OK:", n)
	}
}

// nfs4Hammer alternates WRITE and READ on fh until the domain is closed and one
// more call has been answered JUKEBOX or refused by a closed connection.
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
			_ = conn.Close()
			conn = nil
			continue
		}
		msg, err := readRecord(conn)
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				t.Error("no reply and no close")
				return
			}
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) && !nfs4IsReset(err) {
				t.Error(err)
				return
			}
			_ = conn.Close()
			conn = nil
			if after {
				return
			}
			continue
		}
		st, _, ok := nfs4Status(msg)
		if !ok {
			t.Error("malformed reply")
			return
		}
		if after {
			if st == nfs3OK {
				afterOK.Add(1)
			}
			if st != nfs3ErrJukebox {
				t.Error("after revocation: status", st)
			}
			return
		}
		if st != nfs3OK && st != nfs3ErrJukebox {
			t.Error("status", st)
			return
		}
	}
}

func nfs4IsReset(err error) bool {
	var op *net.OpError
	return errors.As(err, &op)
}

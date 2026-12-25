package nfsfront

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review round 3 probes and the observer's round-4 matrix: every way a
// served connection ends, at the same moment as a Revoke, repeated. Revoke
// must return nil (closed), and no byte of an old reply may reach the
// client after that.

// stressEnv raises the repeats of the end-path tests with Revoke for a
// review round or a nightly run (task 7z4; NFS4-result.md section 6):
// HFS_NFS_STRESS=40 runs every end path 40 times. Unset, the defaults stay.
const stressEnv = "HFS_NFS_STRESS"

// repeats is the number of runs of a race test: def, or the stress count
// when that is larger. A malformed count fails the test rather than
// silently running the default.
func repeats(t *testing.T, def int) int {
	t.Helper()
	n, err := parseStress(os.Getenv(stressEnv))
	if err != nil {
		t.Fatal(err)
	}
	return max(def, n)
}

// parseStress parses the stress count; empty means none (0).
func parseStress(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 1000 {
		return 0, fmt.Errorf("%s=%q: want a count from 1 to 1000", stressEnv, v)
	}
	return n, nil
}

// closeRec records the Close calls of one accepted connection. It embeds
// *net.TCPConn, so CloseWrite, SetLinger and SyscallConn still work.
type closeRec struct {
	*net.TCPConn
	mu    sync.Mutex
	calls int
	done  bool // the first Close has returned
}

func (c *closeRec) Close() error {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
	err := c.TCPConn.Close()
	c.mu.Lock()
	c.done = true
	c.mu.Unlock()
	return err
}

// recListener wraps every accepted connection in a closeRec.
type recListener struct {
	net.Listener
	mu    sync.Mutex
	conns []*closeRec
}

func (l *recListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	rec := &closeRec{TCPConn: c.(*net.TCPConn)}
	l.mu.Lock()
	l.conns = append(l.conns, rec)
	l.mu.Unlock()
	return rec, nil
}

// closedOnce fails unless every recorded connection was closed exactly
// once and that Close had returned.
func (l *recListener) closedOnce(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for i, c := range l.conns {
		c.mu.Lock()
		calls, done := c.calls, c.done
		c.mu.Unlock()
		if calls != 1 || !done {
			t.Fatalf("connection %d: %d Close calls, returned %v, when Revoke reported closed", i, calls, done)
		}
	}
}

// TestRevokeReturnsOnlyAfterOwnerClose (review round 3 P1 and the M5
// ordering): Revoke racing Server.Close over bound connections returns nil
// only after each connection's single Close has returned. On 38126e4 a
// socket was closed from up to three places, and a second Close returned
// before the first had closed it.
func TestRevokeReturnsOnlyAfterOwnerClose(t *testing.T) {
	for i := range repeats(t, 20) {
		t.Run(fmt.Sprint(i), func(t *testing.T) { revokeRacesClose(t, i) })
	}
}

func revokeRacesClose(t *testing.T, i int) {
	r := newRig(t, nil)
	auth := NewAuthority()
	auth.drain = 3 * time.Second
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rl := &recListener{Listener: ln}
	srv, err := New(Config{Enabled: true, Service: r.fs, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: r.srv.c.Clients, AllowUnreservedPorts: true, Authority: auth})
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(rl) }()
	root := r.dial().mnt("/")
	for range 3 { // three bound connections
		c := dialAddr(t, ln.Addr().String())
		if st, _ := c.lookup(root, "none"); st == nfs3ErrJukebox {
			t.Fatal("not admitted")
		}
	}
	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	time.Sleep(time.Duration(i%4) * 50 * time.Microsecond)
	if err := auth.Revoke(context.Background()); err != nil {
		t.Fatal("Revoke racing Server.Close", err)
	}
	rl.closedOnce(t)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

// TestRevokeRacesServerClose (review round 3 P2): Revoke racing
// Server.Close while a READ reply write is blocked on a stalled reader. No
// byte may arrive after Revoke reported closed (1 in 40 runs leaked on
// 38126e4).
func TestRevokeRacesServerClose(t *testing.T) {
	for i := range repeats(t, 10) {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := stalledEnv(t, 64<<10, 0)
			e.endWithRevoke(t, i, func() { e.r.stop() })
		})
	}
}

// endWithRevoke runs end at the same moment as a Revoke, then checks that
// Revoke reported closed, the domain is quiesced and the client got no more
// than its receive queue held before.
func (e *endEnv) endWithRevoke(t *testing.T, i int, end func()) {
	t.Helper()
	queued := receiveQueue(t, e.conn)
	ended := make(chan struct{})
	go func() { defer close(ended); end() }()
	time.Sleep(time.Duration(i%4) * 50 * time.Microsecond)
	if err := e.auth.Revoke(context.Background()); err != nil {
		t.Fatal("Revoke at the same moment as the end", err)
	}
	if !e.auth.Quiesced() {
		t.Fatal("Revoke returned nil but not quiesced")
	}
	<-ended
	if got := drainClient(t, e.conn); got > queued {
		t.Fatalf("old reply bytes reached the client after closed: %d received, %d queued before", got, queued)
	}
}

// endPath is one way a served connection ends (NFS4-result.md section 6).
type endPath struct {
	name string
	env  func(t *testing.T) *endEnv
	end  func(t *testing.T, e *endEnv) func()
}

func endPaths() []endPath {
	small := func(t *testing.T) *endEnv { return stalledEnv(t, 12<<10, 0) }
	large := func(t *testing.T) *endEnv { return stalledEnv(t, 64<<10, 0) }
	nothing := func(*testing.T, *endEnv) func() { return func() {} }
	return []endPath{
		{"revoke idle", small, nothing},
		{"revoke blocked write", large, nothing},
		{"half close", small, func(_ *testing.T, e *endEnv) func() {
			return func() { _ = e.conn.(*net.TCPConn).CloseWrite() }
		}},
		{"read error", small, func(_ *testing.T, e *endEnv) func() {
			return func() { _, _ = e.conn.Write([]byte{0x80 | byte((maxRecord+1)>>24), 0xff, 0xff, 0xff}) }
		}},
		// The deadlines of the two paths below run out at the moment of the
		// Revoke, on the stalled connection only. A short limit in the
		// configuration also cut the client that sets the volume up.
		{"idle deadline", small, func(t *testing.T, e *endEnv) func() {
			c := e.stalled(t)
			return func() { _ = c.conn.SetReadDeadline(time.Now()) }
		}},
		{"write deadline", large, func(t *testing.T, e *endEnv) func() {
			c := e.stalled(t)
			return func() { _ = c.conn.SetWriteDeadline(time.Now()) }
		}},
		{"pipelined drop", small, pipelinedEnd},
		{"server close", small, func(_ *testing.T, e *endEnv) func() { return e.r.stop }},
		{"server close blocked write", large, func(_ *testing.T, e *endEnv) func() { return e.r.stop }},
	}
}

// pipelinedEnd holds a pipelined LOOKUP in the service and returns its
// release: the call returns as Revoke runs and its reply is dropped.
func pipelinedEnd(t *testing.T, e *endEnv) func() {
	release := e.g.holdNext(t, fsapi.Lookup)
	look := fhArgs(e.root)
	look.opaque([]byte("f"))
	if err := nfs4Send(e.conn, 2, progNFS, procLookup, e.cred, look.b); err != nil {
		t.Fatal(err)
	}
	e.g.waitHeld(t)
	return release
}

// TestConnEndEveryPathWithRevoke: every way a connection ends, combined
// with a Revoke at the same moment, four times each (more under -count, or
// HFS_NFS_STRESS times).
// The peer-reset path has no bytes to count; TestConnEndPeerResetWithRevoke
// covers it.
func TestConnEndEveryPathWithRevoke(t *testing.T) {
	n := repeats(t, 4)
	for _, p := range endPaths() {
		for i := range n {
			t.Run(fmt.Sprintf("%s/%d", p.name, i), func(t *testing.T) {
				e := p.env(t)
				end := p.end(t, e)
				e.endWithRevoke(t, i, end)
			})
		}
	}
}

// TestConnEndPeerResetWithRevoke: the client resets its socket at the same
// moment as a Revoke; Revoke reports closed and the domain is quiesced.
func TestConnEndPeerResetWithRevoke(t *testing.T) {
	for i := range repeats(t, 4) {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			e := stalledEnv(t, 64<<10, 0)
			if err := e.conn.(*net.TCPConn).SetLinger(0); err != nil {
				t.Fatal(err)
			}
			go func() { _ = e.conn.Close() }()
			time.Sleep(time.Duration(i%4) * 50 * time.Microsecond)
			if err := e.auth.Revoke(context.Background()); err != nil {
				t.Fatal(err)
			}
			if !e.auth.Quiesced() {
				t.Fatal("not quiesced")
			}
		})
	}
}

// TestCachedReplyAfterRevokeIsNotSent (655 review round 2, item 1): a
// retransmission waiting in the duplicate request cache for a CREATE that is
// still in the service gets the cached reply when that CREATE returns. If
// the authority was revoked meanwhile, neither the original nor the cached
// reply is sent; after Grant, the retransmission runs again under the new
// epoch instead of being answered from the old epoch's entry.
func TestCachedReplyAfterRevokeIsNotSent(t *testing.T) {
	g := &opHold{}
	auth := NewAuthority()
	auth.drain = 3 * time.Second
	if err := auth.Grant(1); err != nil {
		t.Fatal(err)
	}
	r := newAuthRig(t, auth, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	release := g.holdNext(t, fsapi.Create)
	args := createArgs(root, "f")
	first, again := dialAddr(t, r.addr).conn, dialAddr(t, r.addr).conn
	if err := nfs4Send(first, 77, progNFS, procCreate, c.cred, args); err != nil {
		t.Fatal(err)
	}
	g.waitHeld(t)
	if err := nfs4Send(again, 77, progNFS, procCreate, c.cred, args); err != nil {
		t.Fatal(err)
	}
	waitDuplicate(t, r.srv)
	revoked := make(chan error, 1)
	go func() { revoked <- auth.Revoke(context.Background()) }()
	waitAdmissionStopped(auth) // until then the reply may rightly leave
	release()
	if err := <-revoked; err != nil {
		t.Fatal(err)
	}
	assertNoReply(t, first)
	assertNoReply(t, again)
	if err := auth.Grant(2); err != nil {
		t.Fatal(err)
	}
	retry := dialAddr(t, r.addr).conn
	if err := nfs4Send(retry, 77, progNFS, procCreate, c.cred, args); err != nil {
		t.Fatal(err)
	}
	msg, err := readRecord(retry)
	if err != nil {
		t.Fatal(err)
	}
	if st, _, ok := nfs4Status(msg); !ok || st != nfs3ErrExist {
		t.Fatal("the retransmission under epoch 2 must run again (the file exists now), got", st)
	}
}

// createArgs encodes a GUARDED CREATE of name in dir with mode 0644.
func createArgs(dir []byte, name string) []byte {
	e := fhArgs(dir)
	e.opaque([]byte(name))
	e.uint32(createGuarded)
	e.uint32(1) // set mode
	e.uint32(0o644)
	for range 5 { // uid, gid, size, atime, mtime: not set
		e.uint32(0)
	}
	return e.b
}

// waitDuplicate waits until the retransmission waits on the running entry of
// the server's duplicate cache. The cache does not count its waiters, so this
// looks for the goroutine that waits there: a retransmission that the server
// reads only after the Revoke is answered JUKEBOX, which is right.
func waitDuplicate(t *testing.T, s *Server) {
	t.Helper()
	stacks := make([]byte, 4<<20)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if bytes.Contains(stacks[:runtime.Stack(stacks, true)], []byte("nfsfront.(*drcEntry).wait(")) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the retransmission does not wait in the duplicate cache")
		}
	}
	if s.drc.len() == 0 {
		t.Fatal("the CREATE is not in the duplicate cache")
	}
}

// waitAdmissionStopped waits until a Revoke running beside the test has
// stopped admission. Revoke then waits for the calls admitted before.
func waitAdmissionStopped(auth *Authority) {
	for _, serving := auth.Serving(); serving; _, serving = auth.Serving() {
		time.Sleep(time.Millisecond)
	}
}

// TestStressCountParses: the stress gate accepts a count and refuses
// anything else, so a typo cannot silently run the defaults.
func TestStressCountParses(t *testing.T) {
	for v, want := range map[string]int{"": 0, "1": 1, "40": 40, "1000": 1000} {
		if n, err := parseStress(v); err != nil || n != want {
			t.Errorf("%q: %d, %v; want %d", v, n, err, want)
		}
	}
	for _, v := range []string{"0", "-1", "x", "40x", "1001", " 40"} {
		if _, err := parseStress(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
}

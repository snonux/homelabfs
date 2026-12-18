package nfsfront

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The NFS1 round trip, split by area (455 review): mount and root,
// create and lookup, data, file system info, and refusals.

func TestMountAndRootAttributes(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	c.call(progNFS, procNull, nil, acceptSuccess)
	c.call(progMount, mountNull, nil, acceptSuccess)
	root := c.mnt("/")
	if !bytes.Equal(root, encodeHandle(r.vol.Info.Root)) {
		t.Fatal("MNT root handle")
	}
	e := &encoder{}
	e.opaque([]byte("/other"))
	if d := c.call(progMount, mountMnt, e.b, acceptSuccess); d.uint32() != mnt3NoEnt {
		t.Fatal("MNT of an unknown export")
	}
	st, d := c.nfs(procFsinfo, fhArgs(root).b)
	if st != nfs3OK {
		t.Fatal("FSINFO", st)
	}
	postOp(d)
	if rtmax := d.uint32(); rtmax != uint32(r.vol.Info.IOBytes) {
		t.Fatal("rtmax", rtmax)
	}
	st, d = c.nfs(procGetattr, fhArgs(root).b)
	if a := readFattr(d); st != nfs3OK || a.kind != nf3Dir || a.mode != 0o755 || d.err != nil || len(d.b) != 0 {
		t.Fatal("GETATTR root", st, a)
	}
}

func TestCreateLookupAndAccess(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	if st, _ := c.lookup(root, "missing"); st != nfs3ErrNoEnt {
		t.Fatal("LOOKUP missing", st)
	}
	st, fh := c.create(root, "f", createGuarded, 0o644)
	if st != nfs3OK {
		t.Fatal("CREATE", st)
	}
	if st, _ := c.create(root, "f", createGuarded, 0o644); st != nfs3ErrExist {
		t.Fatal("GUARDED CREATE of an existing name", st)
	}
	if st, again := c.create(root, "f", createUnchecked, 0o644); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("UNCHECKED CREATE of an existing name", st)
	}
	if st, got := c.lookup(root, "f"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("LOOKUP f", st)
	}
	a := &encoder{}
	a.opaque(fh)
	a.uint32(0x3f)
	st, d := c.nfs(procAccess, a.b)
	postOp(d)
	if got := d.uint32(); st != nfs3OK || got != access3Read|access3Modify|access3Extend {
		t.Fatalf("ACCESS %d %#x", st, got)
	}
}

func TestWriteReadAndCommit(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	st, n, committed, verf := c.write(fh, 0, []byte("hello, nfs"), 0)
	if st != nfs3OK || n != 10 || committed != stableFileSync {
		t.Fatal("UNSTABLE WRITE must be answered FILE_SYNC", st, n, committed)
	}
	if st, data, eof := c.read(fh, 0, 4096); st != nfs3OK || string(data) != "hello, nfs" || !eof {
		t.Fatal("READ", st, data, eof)
	}
	if st, data, eof := c.read(fh, 7, 2); st != nfs3OK || string(data) != "nf" || eof {
		t.Fatal("partial READ", st, data, eof)
	}
	if st, cv := c.commit(fh); st != nfs3OK || cv != verf {
		t.Fatal("COMMIT", st)
	}
	if st, _ := c.commit(root); st != nfs3OK {
		t.Fatal("COMMIT directory", st)
	}
}

func TestFsstatAndPathconf(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	st, d := c.nfs(procFsstat, fhArgs(root).b)
	postOp(d)
	if total := d.uint64(); st != nfs3OK || total == 0 {
		t.Fatal("FSSTAT", st)
	}
	st, d = c.nfs(procPathconf, fhArgs(root).b)
	postOp(d)
	d.uint32()
	if st != nfs3OK || d.uint32() != nameLimit {
		t.Fatal("PATHCONF", st)
	}
}

func TestProtocolRefusals(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	c.call(progNFS, procCommit+1, nil, acceptProcUnavail)
	if d := c.raw(progNFS, 4, procNull, authSys, nil); d.uint32() != replyAccepted || d.uint32() != authNone || len(d.opaque(400)) != 0 || d.uint32() != acceptProgMismatch {
		t.Fatal("NFSv4 must be refused")
	}
	if d := c.raw(progNFS, versNFS, procGetattr, authNone, fhArgs(root).b); d.uint32() != replyDenied || d.uint32() != rejectAuthError || d.uint32() != authTooWeak {
		t.Fatal("AUTH_NONE GETATTR must be denied")
	}
	// Undecodable arguments answer GARBAGE_ARGS.
	c.call(progNFS, procGetattr, []byte{0, 0}, acceptGarbageArgs)
}

func TestHandleAndPermissionErrors(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	if st, _ := c.nfs(procGetattr, fhArgs([]byte("short")).b); st != nfs3ErrBadHandle {
		t.Fatal("malformed handle", st)
	}
	foreign := r.vol.Info.Root
	foreign.Home[0] ^= 0xff
	if st, _ := c.nfs(procGetattr, fhArgs(encodeHandle(foreign)).b); st != nfs3ErrStale {
		t.Fatal("foreign volume handle", st)
	}
	gone := r.vol.Info.Root
	gone.Allocation[0] ^= 0xff
	if st, _ := c.nfs(procGetattr, fhArgs(encodeHandle(gone)).b); st != nfs3ErrStale {
		t.Fatal("unknown object handle", st)
	}
	if st, _, _, _ := c.write(encodeHandle(gone), 0, []byte("x"), stableFileSync); st != nfs3ErrStale {
		t.Fatal("WRITE to unknown object", st)
	}
	if st, _, _, _ := c.write(root, 0, []byte("x"), stableFileSync); st == nfs3OK {
		t.Fatal("WRITE to a directory succeeded")
	}
	// The root is 0755 and owned by the test's euid; another user cannot
	// create in it, and the denial maps to NFS3ERR_ACCES.
	other := r.dial()
	other.cred = fsapi.Cred{UID: c.cred.UID + 1000, GID: c.cred.GID + 1000}
	if st, _ := other.create(root, "denied", createGuarded, 0o644); st != nfs3ErrAcces {
		t.Fatal("CREATE by another user", st)
	}
	if st, fh := c.create(root, "private", createGuarded, 0o600); st != nfs3OK {
		t.Fatal(st)
	} else if st, _, _ := other.read(fh, 0, 10); st != nfs3ErrAcces {
		t.Fatal("READ of a 0600 file by another user", st)
	}
	if st, _ := c.create(root, string(bytes.Repeat([]byte("n"), 256)), createGuarded, 0o644); st != nfs3ErrNameLong {
		t.Fatal("over-long name accepted")
	}
}

func TestStatusMappingCoversEveryErrno(t *testing.T) {
	keys := make([]fsapi.Errno, 0, len(statusTable))
	for k, v := range statusTable {
		keys = append(keys, k)
		if (k == fsapi.OK) != (v == nfs3OK) {
			t.Fatal("only OK may map to NFS3_OK", k)
		}
	}
	if err := fsapi.ValidateErrnoCoverage(keys); err != nil {
		t.Fatal(err)
	}
	for err, want := range map[error]uint32{
		nil:                        nfs3OK,
		fsapi.Unavailable:          nfs3ErrJukebox,
		fsapi.Stale:                nfs3ErrStale,
		fsapi.Permission:           nfs3ErrAcces,
		fsapi.Errno(200):           nfs3ErrServerFault,
		errors.New("not an errno"): nfs3ErrServerFault,
		context.Canceled:           nfs3ErrServerFault,
	} {
		if got := statusOf(err); got != want {
			t.Errorf("statusOf(%v) = %d, want %d", err, got, want)
		}
	}
	if objectStatus(fsapi.NotFound) != nfs3ErrStale || objectStatus(fsapi.IO) != nfs3ErrIO {
		t.Fatal("objectStatus")
	}
}

// gate wraps the real filesystem and records completed operations. It can
// hold Sync dispatches and make Sync fail.
type gate struct {
	inner    fsapi.Filesystem
	mu       sync.Mutex
	ops      []fsapi.Operation
	hold     chan struct{}
	held     chan struct{}
	failSync bool
}

func (g *gate) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	g.mu.Lock()
	hold, fail := g.hold, g.failSync
	g.ops = append(g.ops, c.Operation)
	g.mu.Unlock()
	if c.Operation == fsapi.Sync {
		if hold != nil {
			g.held <- struct{}{}
			<-hold
		}
		if fail {
			return fsapi.IO
		}
	}
	return g.inner.Dispatch(ctx, r, c)
}

func (g *gate) seen() []fsapi.Operation {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.ops)
}

func TestWriteAnsweredFileSyncOnlyAfterCommit(t *testing.T) {
	g := &gate{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)

	g.mu.Lock()
	g.hold, g.held, g.ops = make(chan struct{}), make(chan struct{}, 1), nil
	g.mu.Unlock()
	got := make(chan writeReply, 1)
	go func() {
		st, n, committed, _ := c.write(fh, 0, []byte("durable"), 0)
		got <- writeReply{st, n, committed}
	}()
	expectHeldAtCommit(t, g, got)
	g.mu.Lock()
	close(g.hold)
	g.hold = nil
	g.mu.Unlock()
	if rep := <-got; rep.st != nfs3OK || rep.n != 7 || rep.committed != stableFileSync {
		t.Fatal("WRITE after commit", rep)
	}
	// The handle is not released but cached for the next call (task h55).
	if ops := g.seen(); !slices.Equal(ops[:3], []fsapi.Operation{fsapi.Open, fsapi.Write, fsapi.Sync}) || r.srv.CachedHandles() != 1 {
		t.Fatal("handle neither released nor cached", ops)
	}
}

type writeReply struct{ st, n, committed uint32 }

// expectHeldAtCommit waits until the WRITE reaches its held Sync and checks
// that no reply was sent before or while the Sync is held.
func expectHeldAtCommit(t *testing.T, g *gate, got <-chan writeReply) {
	t.Helper()
	select {
	case <-g.held:
	case rep := <-got:
		t.Fatal("WRITE answered without a commit", rep)
	case <-time.After(10 * time.Second):
		t.Fatal("WRITE never reached its commit")
	}
	if ops := g.seen(); !slices.Equal(ops, []fsapi.Operation{fsapi.Open, fsapi.Write, fsapi.Sync}) {
		t.Fatal("operations before the reply", ops)
	}
	select {
	case rep := <-got:
		t.Fatal("WRITE answered before its commit", rep)
	case <-time.After(200 * time.Millisecond):
	}
}

// A failed commit is never acknowledged as a stable write.
func TestFailedCommitIsNeverAcknowledged(t *testing.T) {
	g := &gate{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	g.mu.Lock()
	g.failSync = true
	g.mu.Unlock()
	if st, _, _, _ := c.write(fh, 0, []byte("lost"), stableFileSync); st != nfs3ErrIO {
		t.Fatal("WRITE with a failed commit", st)
	}
	if st, _ := c.commit(fh); st != nfs3ErrIO {
		t.Fatal("COMMIT with a failed sync", st)
	}
}

func TestReadBackAfterRestart(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "survivor", createGuarded, 0o644)
	payload := bytes.Repeat([]byte("homelabfs-nfs1 "), 8000) // 120000 bytes, several WRITEs
	var before [8]byte
	for off := 0; off < len(payload); off += r.vol.Info.IOBytes {
		end := min(off+r.vol.Info.IOBytes, len(payload))
		st, n, committed, verf := c.write(fh, uint64(off), payload[off:end], 0)
		if st != nfs3OK || int(n) != end-off || committed != stableFileSync {
			t.Fatal("WRITE", off, st, n, committed)
		}
		before = verf
	}
	r.restart()
	c = r.dial()
	if !bytes.Equal(c.mnt("/"), root) {
		t.Fatal("root handle changed across restart")
	}
	if st, got := c.lookup(root, "survivor"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("handle changed across restart", st)
	}
	var back []byte
	for off := 0; ; {
		st, data, eof := c.read(fh, uint64(off), uint32(r.vol.Info.IOBytes))
		if st != nfs3OK {
			t.Fatal("READ after restart", st)
		}
		back = append(back, data...)
		off += len(data)
		if eof {
			break
		}
	}
	if !bytes.Equal(back, payload) {
		t.Fatal("data after restart differs")
	}
	if _, after := c.commit(fh); after == before {
		t.Fatal("write verifier must change with the server instance")
	}
}

func admissionBase(r *rig) Config {
	return Config{Enabled: true, Service: r.vol.Service, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
}

func TestConfigValidation(t *testing.T) {
	r := newRig(t, nil)
	if _, err := New(Config{}); err == nil {
		t.Fatal("zero configuration accepted")
	}
	base := admissionBase(r)
	for name, mutate := range map[string]func(*Config){
		"disabled":   func(c *Config) { c.Enabled = false },
		"no clients": func(c *Config) { c.Clients = nil },
		"no service": func(c *Config) { c.Service = nil },
		"tiny io":    func(c *Config) { c.IOBytes = 512 },
		"foreign":    func(c *Config) { c.Root.Home[0] ^= 1 },
	} {
		c := base
		mutate(&c)
		if _, err := New(c); err == nil {
			t.Error(name, "accepted")
		}
	}
}

func TestAdmission(t *testing.T) {
	base := admissionBase(newRig(t, nil))
	t.Run("unreserved source port is refused", func(t *testing.T) {
		if probeNull(t, base, nil) {
			t.Fatal("unreserved source port admitted")
		}
	})
	t.Run("unlisted client is refused", func(t *testing.T) {
		c := base
		c.AllowUnreservedPorts = true
		c.Clients = []netip.Addr{netip.MustParseAddr("127.0.0.2")}
		if probeNull(t, c, nil) {
			t.Fatal("unlisted client admitted")
		}
	})
	t.Run("listed client is answered", func(t *testing.T) {
		c := base
		c.AllowUnreservedPorts = true
		if !probeNull(t, c, nil) {
			t.Fatal("admitted client not answered")
		}
	})
	t.Run("reserved source port is answered", func(t *testing.T) {
		if os.Geteuid() != 0 {
			t.Skip("binding a source port below 1024 needs root")
		}
		for port := 1023; port > 900; port-- {
			if answered, ok := probeNullFrom(t, base, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port}); ok {
				if !answered {
					t.Fatal("reserved source port refused")
				}
				return
			}
		}
		t.Skip("no free reserved source port")
	})
}

// nullCall is a complete NFSv3 NULL call with AUTH_NONE.
func nullCall() []byte {
	e := &encoder{}
	for _, v := range []uint32{7, msgCall, rpcVersion, progNFS, versNFS, procNull, authNone, 0, authNone, 0} {
		e.uint32(v)
	}
	return e.b
}

// probeNull serves c on a fresh listener and sends one complete NULL call.
// It reports whether the call was answered. A refused connection must be
// closed by the server well before the deadline; a timeout fails the test,
// so a probe nobody would answer cannot pass as a refusal.
func probeNull(t *testing.T, c Config, local *net.TCPAddr) bool {
	t.Helper()
	answered, ok := probeNullFrom(t, c, local)
	if !ok {
		t.Fatal("dial failed")
	}
	return answered
}

func probeNullFrom(t *testing.T, c Config, local *net.TCPAddr) (answered, dialed bool) {
	t.Helper()
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	defer func() {
		if err := errors.Join(s.Close(), <-done); err != nil {
			t.Error(err)
		}
	}()
	d := net.Dialer{Timeout: 5 * time.Second}
	if local != nil {
		d.LocalAddr = local
	}
	conn, err := d.Dial("tcp", l.Addr().String())
	if err != nil {
		if local != nil {
			return false, false
		}
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	_ = conn.SetDeadline(start.Add(5 * time.Second))
	werr := writeRecord(conn, nullCall())
	msg, rerr := readRecord(conn)
	if rerr == nil {
		d := &decoder{b: msg}
		if werr != nil || d.uint32() != 7 || d.uint32() != msgReply || d.uint32() != replyAccepted || d.uint32() != authNone || len(d.opaque(400)) != 0 || d.uint32() != acceptSuccess || d.err != nil || len(d.b) != 0 {
			t.Fatal("malformed NULL reply")
		}
		return true, true
	}
	var ne net.Error
	if errors.As(rerr, &ne) && ne.Timeout() {
		t.Fatal("connection neither answered nor closed:", rerr)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("refused connection closed too late")
	}
	return false, true
}

func TestAuthSysGroupLimit(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	c.cred.Groups = make([]uint32, 16) // RFC 5531 AUTH_SYS limit, not the constant under test
	if st, _ := c.nfs(procGetattr, fhArgs(root).b); st != nfs3OK {
		t.Fatal("16 groups refused", st)
	}
	c.cred.Groups = make([]uint32, 17)
	d := c.raw(progNFS, versNFS, procGetattr, authSys, fhArgs(root).b)
	if d.uint32() != replyDenied || d.uint32() != rejectAuthError || d.uint32() != authBadCred {
		t.Fatal("17 groups must be denied with AUTH_BADCRED")
	}
}

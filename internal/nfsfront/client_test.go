package nfsfront

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// rig is one real disposable volume served by a real Server on loopback.
type rig struct {
	t      testing.TB
	dir    string
	limits fsservice.Limits
	vol    *nfsdev.Volume
	fs     fsapi.Filesystem // what the server calls; defaults to vol.Service
	wrap   func(fsapi.Filesystem) fsapi.Filesystem
	auth   *Authority                               // nil: the server's own fixed authority
	open   func(dir string) (*nfsdev.Volume, error) // nil: OpenWithLimits(limits)
	// recordTimeout, if set, is Config.RecordTimeout (the reply write deadline).
	recordTimeout time.Duration
	idleTimeout   time.Duration            // if set, Config.IdleTimeout
	hook          func(hookPoint, *served) // if set, Server.hook
	references    int                      // if set, Config.References
	unpinnedReads bool                     // Config.UnpinnedReads
	generation    fsapi.UUID               // Config.Generation
	srv           *Server
	addr          string
	done          chan error
}

func newRig(t testing.TB, wrap func(fsapi.Filesystem) fsapi.Filesystem) *rig {
	t.Helper()
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), limits: nfsdev.DefaultLimits(), wrap: wrap}
	if err := nfsdev.Init(context.Background(), r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	return r
}

func (r *rig) start() {
	r.t.Helper()
	var v *nfsdev.Volume
	var err error
	if r.open != nil {
		v, err = r.open(r.dir)
	} else {
		v, err = nfsdev.OpenWithLimits(context.Background(), r.dir, r.limits)
	}
	if err != nil {
		r.t.Fatal(err)
	}
	r.vol = v
	r.fs = v.Service
	if r.wrap != nil {
		r.fs = r.wrap(v.Service)
	}
	// The real service reports final refusals unless the wrapper reports
	// its own (task 765: an explicit field, not found on Service).
	var final FinalRefuser = v.Service
	if fr, ok := r.fs.(FinalRefuser); ok {
		final = fr
	}
	s, err := New(Config{Enabled: true, Service: r.fs, FinalRefusal: final, Volume: v.Info.Volume, Root: v.Info.Root, Generation: r.generation, IOBytes: v.Info.IOBytes, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: r.auth, RecordTimeout: r.recordTimeout, IdleTimeout: r.idleTimeout, References: r.references, UnpinnedReads: r.unpinnedReads})
	if err != nil {
		r.t.Fatal(err)
	}
	if v.Reclamation != nil {
		v.Reclamation.SetReferences(s.Holds)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.t.Fatal(err)
	}
	s.hook = r.hook
	r.srv, r.addr, r.done = s, l.Addr().String(), make(chan error, 1)
	go func() { r.done <- s.Serve(l) }()
}

func (r *rig) stop() {
	if r.srv == nil {
		return
	}
	if err := r.srv.Close(); err != nil {
		r.t.Error(err)
	}
	if err := <-r.done; err != nil {
		r.t.Error(err)
	}
	if err := r.vol.Close(); err != nil {
		r.t.Error(err)
	}
	r.srv, r.vol = nil, nil
}

func (r *rig) restart() { r.t.Helper(); r.stop(); r.start() }

// client is a minimal synchronous ONC RPC client for tests.
type client struct {
	t    testing.TB
	conn net.Conn
	xid  uint32
	cred fsapi.Cred
}

func (r *rig) dial() *client {
	r.t.Helper()
	conn, err := net.Dial("tcp", r.addr)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = conn.Close() })
	return &client{t: r.t, conn: conn, cred: fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}}
}

// raw sends one call and returns the decoder positioned after the reply's
// message type (at reply_stat).
func (c *client) raw(prog, vers, proc, flavor uint32, args []byte) *decoder {
	c.t.Helper()
	c.xid++
	e := &encoder{}
	e.uint32(c.xid)
	e.uint32(msgCall)
	e.uint32(rpcVersion)
	e.uint32(prog)
	e.uint32(vers)
	e.uint32(proc)
	e.uint32(flavor)
	if flavor == authSys {
		b := &encoder{}
		b.uint32(0)
		b.opaque([]byte("test"))
		b.uint32(c.cred.UID)
		b.uint32(c.cred.GID)
		b.uint32(uint32(len(c.cred.Groups)))
		for _, g := range c.cred.Groups {
			b.uint32(g)
		}
		e.opaque(b.b)
	} else {
		e.opaque(nil)
	}
	e.uint32(authNone)
	e.opaque(nil)
	e.b = append(e.b, args...)
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	if err := writeRecord(c.conn, e.b); err != nil {
		c.t.Fatal(err)
	}
	msg, err := readRecord(c.conn)
	if err != nil {
		c.t.Fatal(err)
	}
	d := &decoder{b: msg}
	if d.uint32() != c.xid || d.uint32() != msgReply {
		c.t.Fatal("reply header")
	}
	return d
}

// call expects an accepted reply with the given accept_stat.
func (c *client) call(prog, proc uint32, args []byte, want uint32) *decoder {
	c.t.Helper()
	vers := uint32(versNFS)
	if prog == progMount {
		vers = versMount
	}
	d := c.raw(prog, vers, proc, authSys, args)
	if s := d.uint32(); s != replyAccepted {
		c.t.Fatalf("reply_stat %d", s)
	}
	d.uint32()
	d.opaque(400)
	if s := d.uint32(); s != want {
		c.t.Fatalf("accept_stat %d, want %d", s, want)
	}
	return d
}

// nfs calls an NFS procedure and returns its nfsstat3 and the rest.
func (c *client) nfs(proc uint32, args []byte) (uint32, *decoder) {
	c.t.Helper()
	d := c.call(progNFS, proc, args, acceptSuccess)
	return d.uint32(), d
}

func (c *client) mnt(path string) []byte {
	c.t.Helper()
	e := &encoder{}
	e.opaque([]byte(path))
	d := c.call(progMount, mountMnt, e.b, acceptSuccess)
	if s := d.uint32(); s != mnt3OK {
		c.t.Fatalf("MNT %q: %d", path, s)
	}
	fh := d.opaque(fhLimit)
	if n := d.uint32(); n != 1 || d.uint32() != authSys || d.err != nil {
		c.t.Fatal("MNT auth flavors")
	}
	return append([]byte(nil), fh...)
}

type fattr struct {
	kind, mode, nlink, uid, gid uint32
	size, fileid                uint64
	atime, mtime, ctime         [2]uint32
}

func readFattr(d *decoder) fattr {
	var a fattr
	a.kind, a.mode, a.nlink, a.uid, a.gid = d.uint32(), d.uint32(), d.uint32(), d.uint32(), d.uint32()
	a.size = d.uint64()
	d.uint64()
	d.uint32()
	d.uint32()
	d.uint64()
	a.fileid = d.uint64()
	for _, t := range []*[2]uint32{&a.atime, &a.mtime, &a.ctime} {
		t[0], t[1] = d.uint32(), d.uint32()
	}
	return a
}

func postOp(d *decoder) (fattr, bool) {
	if !d.bool() {
		return fattr{}, false
	}
	return readFattr(d), true
}

func skipWcc(d *decoder) (fattr, bool) {
	if d.bool() {
		d.uint64()
		for range 4 {
			d.uint32()
		}
	}
	return postOp(d)
}

func fhArgs(fh []byte) *encoder { e := &encoder{}; e.opaque(fh); return e }

func (c *client) create(dir []byte, name string, how uint32, mode uint32) (uint32, []byte) {
	c.t.Helper()
	e := fhArgs(dir)
	e.opaque([]byte(name))
	e.uint32(how)
	e.bool(true)
	e.uint32(mode)
	e.bool(false)
	e.bool(false)
	e.bool(false)
	e.uint32(0)
	e.uint32(0)
	st, d := c.nfs(procCreate, e.b)
	if st != nfs3OK {
		skipWcc(d)
		if d.err != nil || len(d.b) != 0 {
			c.t.Fatal("CREATE error body")
		}
		return st, nil
	}
	if !d.bool() {
		c.t.Fatal("CREATE without handle")
	}
	fh := append([]byte(nil), d.opaque(fhLimit)...)
	postOp(d)
	skipWcc(d)
	if d.err != nil || len(d.b) != 0 {
		c.t.Fatal("CREATE body")
	}
	return st, fh
}

func (c *client) write(fh []byte, off uint64, data []byte, stable uint32) (uint32, uint32, uint32, [8]byte) {
	c.t.Helper()
	e := fhArgs(fh)
	e.uint64(off)
	e.uint32(uint32(len(data)))
	e.uint32(stable)
	e.opaque(data)
	st, d := c.nfs(procWrite, e.b)
	skipWcc(d)
	var verf [8]byte
	if st != nfs3OK {
		return st, 0, 0, verf
	}
	n, committed := d.uint32(), d.uint32()
	copy(verf[:], d.fixed(8))
	if d.err != nil || len(d.b) != 0 {
		c.t.Fatal("WRITE body")
	}
	return st, n, committed, verf
}

func (c *client) read(fh []byte, off uint64, count uint32) (uint32, []byte, bool) {
	c.t.Helper()
	e := fhArgs(fh)
	e.uint64(off)
	e.uint32(count)
	st, d := c.nfs(procRead, e.b)
	postOp(d)
	if st != nfs3OK {
		return st, nil, false
	}
	n := d.uint32()
	eof := d.bool()
	data := append([]byte(nil), d.opaque(1<<20)...)
	if d.err != nil || len(d.b) != 0 || int(n) != len(data) {
		c.t.Fatal("READ body")
	}
	return st, data, eof
}

func (c *client) lookup(dir []byte, name string) (uint32, []byte) {
	c.t.Helper()
	e := fhArgs(dir)
	e.opaque([]byte(name))
	st, d := c.nfs(procLookup, e.b)
	if st != nfs3OK {
		postOp(d)
		return st, nil
	}
	fh := append([]byte(nil), d.opaque(fhLimit)...)
	postOp(d)
	postOp(d)
	if d.err != nil || len(d.b) != 0 {
		c.t.Fatal("LOOKUP body")
	}
	return st, fh
}

func (c *client) commit(fh []byte) (uint32, [8]byte) {
	c.t.Helper()
	e := fhArgs(fh)
	e.uint64(0)
	e.uint32(0)
	st, d := c.nfs(procCommit, e.b)
	skipWcc(d)
	var verf [8]byte
	if st == nfs3OK {
		copy(verf[:], d.fixed(8))
	}
	if d.err != nil || len(d.b) != 0 {
		c.t.Fatal("COMMIT body")
	}
	return st, verf
}

func initVolume(dir string) error { return nfsdev.Init(context.Background(), dir, 0o755) }

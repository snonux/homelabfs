package nfsfront

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Views (task oa5): one listener and one authority per view over one
// volume, with read-only and subtree enforcement in the front end.

// viewConfig is a configuration of r's volume for one view.
func (r *rig) viewConfig(fs fsapi.Filesystem, view View, auth *Authority) Config {
	if fs == nil {
		fs = r.vol.Service
	}
	return Config{Enabled: true, Service: fs, FinalRefusal: r.vol.Service, Volume: r.vol.Info.Volume, Root: r.vol.Info.Root, IOBytes: r.vol.Info.IOBytes,
		Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, Authority: auth, View: view}
}

// listen serves s on its own loopback listener; the returned rig only dials.
func (r *rig) listen(s *Server) *rig {
	r.t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		r.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Serve(l) }()
	r.t.Cleanup(func() {
		// A test may have closed the server itself.
		if err := s.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			r.t.Error(err)
		}
		if err := <-done; err != nil {
			r.t.Error(err)
		}
	})
	return &rig{t: r.t, srv: s, addr: l.Addr().String()}
}

// view serves one more view of r's volume. Every command it dispatches is
// recorded in the returned opHold.
func (r *rig) view(view View) (*rig, *opHold) {
	r.t.Helper()
	g := &opHold{inner: r.vol.Service}
	s, err := New(r.viewConfig(g, view, nil))
	if err != nil {
		r.t.Fatal(err)
	}
	return r.listen(s), g
}

func objectOf(t testing.TB, fh []byte) fsapi.ObjectID {
	t.Helper()
	id, ok := (&Server{}).decodeHandle(fh)
	if !ok {
		t.Fatal("not a handle")
	}
	return id
}

// must returns the handle of a call that has to succeed.
func must(t testing.TB) func(st uint32, fh []byte) []byte {
	return func(st uint32, fh []byte) []byte {
		t.Helper()
		if st != nfs3OK {
			t.Fatal("setup call failed", st)
		}
		return fh
	}
}

// argsFor are seedArgs with every handle replaced by fh; second, if not
// nil, replaces the second handle of RENAME and LINK.
func argsFor(proc uint32, fh, second []byte) []byte {
	stub := encodeHandle(stubRoot)
	args := bytes.Replace(seedArgs()[proc], stub, fh, 1)
	if second == nil {
		second = fh
	}
	return bytes.Replace(args, stub, second, 1)
}

// bare fails unless d is proc's error reply without any attributes.
func bare(t testing.TB, proc uint32, d *decoder) {
	t.Helper()
	for range failShape[proc] {
		if d.bool() {
			t.Fatal("attributes in the refusal of procedure", proc)
		}
	}
	if d.err != nil || len(d.b) != 0 {
		t.Fatal("refusal shape of procedure", proc)
	}
}

// mutations lists every NFSv3 procedure that changes a volume, and COMMIT,
// which makes the service write.
var mutations = []uint32{procSetattr, procWrite, procCreate, procMkdir, procSymlink, procMknod, procRemove, procRmdir, procRename, procLink, procCommit}

// viewTree is a small volume built through the read-write default export:
// /in/f, /in/sub/g, /in/sub/deep/h, /out/f and /out/dir.
type viewTree struct{ root, in, f, sub, g, deep, h, out, of, od []byte }

func plant(t testing.TB, c *client) viewTree {
	t.Helper()
	ok := must(t)
	var v viewTree
	v.root = c.mnt("/")
	v.in = ok(c.mkdir(v.root, "in", 0o755))
	v.f = ok(c.create(v.in, "f", createGuarded, 0o644))
	v.sub = ok(c.mkdir(v.in, "sub", 0o755))
	v.g = ok(c.create(v.sub, "g", createGuarded, 0o644))
	v.deep = ok(c.mkdir(v.sub, "deep", 0o755))
	v.h = ok(c.create(v.deep, "h", createGuarded, 0o644))
	v.out = ok(c.mkdir(v.root, "out", 0o755))
	v.of = ok(c.create(v.out, "f", createGuarded, 0o644))
	v.od = ok(c.mkdir(v.out, "dir", 0o755))
	for _, fh := range [][]byte{v.f, v.g, v.h, v.of} {
		if st, _, _, _ := c.write(fh, 0, []byte("data"), stableFileSync); st != nfs3OK {
			t.Fatal("WRITE", st)
		}
	}
	return v
}

func TestReadOnlyViewRefusesEveryMutation(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	ro, g := r.view(View{ReadOnly: true})
	c := ro.dial()
	if !bytes.Equal(c.mnt("/"), v.root) {
		t.Fatal("RO root handle")
	}
	for _, proc := range mutations {
		t.Run(fmt.Sprint("proc", proc), func(t *testing.T) {
			before := len(g.commands())
			for what, fh := range map[string][]byte{"directory": v.in, "file": v.f} {
				st, d := c.nfs(proc, argsFor(proc, fh, nil))
				if st != nfs3ErrROFS {
					t.Fatalf("%s: status %d, want ROFS", what, st)
				}
				bare(t, proc, d)
			}
			if n := len(g.commands()); n != before {
				t.Fatal("a refused mutation reached the service", g.commands()[before:])
			}
		})
	}
	// Mutations that would succeed on the read-write view.
	if st, _ := c.create(v.in, "new", createUnchecked, 0o644); st != nfs3ErrROFS {
		t.Fatal("CREATE UNCHECKED", st)
	}
	if st, _, _ := c.createExclusive(v.in, "new", [8]byte{1}); st != nfs3ErrROFS {
		t.Fatal("CREATE EXCLUSIVE", st)
	}
	if st := c.rename(v.in, "f", v.in, "g"); st != nfs3ErrROFS {
		t.Fatal("RENAME", st)
	}
	if st, _ := c.setattr(v.f, sattr{size: u64(0)}, nil); st != nfs3ErrROFS {
		t.Fatal("SETATTR size", st)
	}
	// Root gets no exception.
	c.cred = fsapi.Cred{}
	if st := c.dirop(procRemove, v.in, "f"); st != nfs3ErrROFS {
		t.Fatal("REMOVE as uid 0", st)
	}
	var names []string
	for _, e := range rw.list(false, v.in, 4096) {
		names = append(names, e.name)
	}
	if !slices.Equal(names, []string{"f", "sub"}) {
		t.Fatal("namespace changed", names)
	}
	if st, data, _ := rw.read(v.f, 0, 100); st != nfs3OK || string(data) != "data" {
		t.Fatal("content changed", st, data)
	}
}

// TestReadOnlyViewStillReads: every other procedure works, sees the
// read-write view's changes, and ACCESS offers no write.
func TestReadOnlyViewStillReads(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	ro, g := r.view(View{ReadOnly: true})
	c := ro.dial()
	for proc := uint32(procGetattr); proc <= procCommit; proc++ {
		if slices.Contains(mutations, proc) {
			continue
		}
		fh := v.in
		want := uint32(nfs3OK)
		switch proc {
		case procRead:
			fh = v.f
		case procReadlink:
			fh = must(t)(rwSymlink(rw, v.in, "ln"))
		case procLookup:
			want = nfs3ErrNoEnt
		}
		if st, _ := c.nfs(proc, argsFor(proc, fh, nil)); st != want {
			t.Errorf("procedure %d: %d, want %d", proc, st, want)
		}
	}
	if st, _, _, _ := rw.write(v.f, 0, []byte("DATA"), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	if st, data, _ := c.read(v.f, 0, 100); st != nfs3OK || string(data) != "DATA" {
		t.Fatal("RO read after an RW write", st, data)
	}
	for _, fh := range [][]byte{v.f, v.in} {
		e := fhArgs(fh)
		e.uint32(0x3f)
		_, d := c.nfs(procAccess, e.b)
		postOp(d)
		if got := d.uint32(); got == 0 || got&(access3Modify|access3Extend|access3Delete) != 0 {
			t.Fatalf("ACCESS %#x", got)
		}
	}
	for _, cmd := range g.commands() {
		if !observes(cmd) {
			t.Fatal("RO view dispatched", cmd.Operation)
		}
	}
}

func rwSymlink(c *client, dir []byte, name string) (uint32, []byte) {
	st, fh, _ := c.symlink(dir, name, "f")
	return st, fh
}

// TestReadOnlyCommandGuard pins the second line: whatever a procedure
// does, a read-only server dispatches no command that is not known to only
// observe. An operation added to fsapi later is refused by default.
func TestReadOnlyCommandGuard(t *testing.T) {
	s := fuzzServer(t, stubFS{t})
	s.c.View.ReadOnly = true
	allowed := map[fsapi.Operation]bool{fsapi.Lookup: true, fsapi.Getattr: true, fsapi.Open: true, fsapi.Read: true, fsapi.Readdir: true, fsapi.Readlink: true, fsapi.Statfs: true, fsapi.Release: true, fsapi.Forget: true, fsapi.Reap: true}
	for op := range fsapi.Operation(255) {
		if observes(fsapi.Command{Operation: op, Flags: fsapi.OpenFlags{Access: fsapi.ReadOnly}}) != allowed[op] {
			t.Error("operation", op)
		}
		if allowed[op] {
			continue
		}
		if _, err := s.do(context.Background(), fsapi.Cred{}, fsapi.Command{Operation: op, Object: stubRoot}); err != fsapi.ReadOnlyFS {
			t.Error("operation", op, err)
		}
	}
	for _, f := range []fsapi.OpenFlags{{Access: fsapi.WriteOnly}, {Access: fsapi.ReadWrite}, {Access: fsapi.ReadOnly, Create: true}, {Access: fsapi.ReadOnly, Truncate: true}} {
		if _, err := s.do(context.Background(), fsapi.Cred{}, fsapi.Command{Operation: fsapi.Open, Object: stubRoot, Flags: f}); err != fsapi.ReadOnlyFS {
			t.Error("Open", f, err)
		}
	}
}

func TestSubtreeViewConfinesLookups(t *testing.T) {
	r := newRig(t, nil)
	v := plant(t, r.dial())
	sub, _ := r.view(View{Subtree: objectOf(t, v.in)})
	c := sub.dial()
	root := c.mnt("/")
	if !bytes.Equal(root, v.in) {
		t.Fatal("MNT must return the subtree's root")
	}
	for _, s := range []struct {
		dir  []byte
		name string
		want []byte
	}{{root, "..", root}, {root, ".", root}, {v.sub, "..", root}, {v.deep, "..", v.sub}, {root, "sub", v.sub}, {v.deep, "h", v.h}} {
		if st, fh := c.lookup(s.dir, s.name); st != nfs3OK || !bytes.Equal(fh, s.want) {
			t.Errorf("LOOKUP %q: %d, wrong object %v", s.name, st, !bytes.Equal(fh, s.want))
		}
	}
	// Climbing never leaves the view.
	at := v.deep
	for range 6 {
		at = must(t)(c.lookup(at, ".."))
	}
	if !bytes.Equal(at, root) {
		t.Fatal("'..' left the view")
	}
	if st, _ := c.lookup(root, "out"); st != nfs3ErrNoEnt {
		t.Fatal("a sibling of the subtree is visible", st)
	}
}

// TestSubtreeViewRefusesOutsideHandles: a well-formed handle of an object
// outside the view answers STALE in every procedure, in either argument.
func TestSubtreeViewRefusesOutsideHandles(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	for _, readOnly := range []bool{false, true} {
		sub, g := r.view(View{ReadOnly: readOnly, Subtree: objectOf(t, v.in)})
		c := sub.dial()
		c.cred = fsapi.Cred{} // uid 0 is confined too
		for proc := uint32(procGetattr); proc <= procCommit; proc++ {
			want := uint32(nfs3ErrStale)
			if readOnly && slices.Contains(mutations, proc) {
				want = nfs3ErrROFS
			}
			for what, fh := range map[string][]byte{"file": v.of, "directory": v.od, "volume root": v.root, "parent": v.out} {
				st, d := c.nfs(proc, argsFor(proc, fh, nil))
				if st != want {
					t.Fatalf("read-only %v, procedure %d, %s: %d, want %d", readOnly, proc, what, st, want)
				}
				bare(t, proc, d)
			}
		}
		if !readOnly {
			if st := c.rename(v.in, "f", v.out, "stolen"); st != nfs3ErrStale {
				t.Fatal("RENAME out of the view", st)
			}
			if st := c.rename(v.out, "f", v.in, "stolen"); st != nfs3ErrStale {
				t.Fatal("RENAME into the view", st)
			}
			if st, _ := c.link(v.of, v.in, "stolen"); st != nfs3ErrStale {
				t.Fatal("LINK of an outside file", st)
			}
			if st, _ := c.link(v.f, v.out, "leak"); st != nfs3ErrStale {
				t.Fatal("LINK to an outside directory", st)
			}
		}
		for _, cmd := range g.commands() {
			if !observes(cmd) {
				t.Fatal("an outside handle reached the service as", cmd.Operation)
			}
		}
		foreign := objectOf(t, v.f)
		foreign.Home[0] ^= 0xff
		if st, _ := c.getattr(encodeHandle(foreign)); st != nfs3ErrStale {
			t.Fatal("handle of another volume", st)
		}
		if st, _ := c.getattr([]byte("short")); st != nfs3ErrBadHandle {
			t.Fatal("malformed handle", st)
		}
	}
	if got := len(rw.list(false, v.out, 4096)); got != 2 {
		t.Fatal("outside directory changed", got)
	}
}

// TestSubtreeViewServesInside: every kind of object works inside, also
// directly after a restart, when the client only has its old handles.
func TestSubtreeViewServesInside(t *testing.T) {
	r := newRig(t, nil)
	v := plant(t, r.dial())
	view := View{Subtree: objectOf(t, v.in)}
	sub, _ := r.view(view)
	c := sub.dial()
	ok := must(t)
	n := ok(c.create(v.deep, "n", createGuarded, 0o644))
	if st, _, _, _ := c.write(n, 0, []byte("new"), stableFileSync); st != nfs3OK {
		t.Fatal("WRITE", st)
	}
	d := ok(c.mkdir(v.sub, "d", 0o755))
	ln := ok(rwSymlink(c, d, "ln"))
	if st := c.rename(v.deep, "n", d, "n"); st != nfs3OK {
		t.Fatal("RENAME", st)
	}
	if st, _ := c.link(n, v.in, "n2"); st != nfs3OK {
		t.Fatal("LINK", st)
	}
	if got := len(c.list(true, v.in, 4096)); got != 3 {
		t.Fatal("READDIRPLUS entries", got)
	}
	cold, _ := r.view(view)
	for name, c := range map[string]*client{"warm": c, "cold": cold.dial()} {
		if st, data, _ := c.read(n, 0, 10); st != nfs3OK || string(data) != "new" {
			t.Fatal(name, "READ of a renamed file by its old handle", st, data)
		}
		if st, text := c.readlink(ln); st != nfs3OK || text != "f" {
			t.Fatal(name, "READLINK", st, text)
		}
		if st, _ := c.commit(d); st != nfs3OK {
			t.Fatal(name, "COMMIT directory", st)
		}
		if st, _, _, _ := c.write(v.h, 0, []byte("more"), stableFileSync); st != nfs3OK {
			t.Fatal(name, "WRITE", st)
		}
	}
	// One of two names goes; the file stays reachable by its handle.
	if st := c.dirop(procRemove, d, "n"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if st, _ := c.getattr(n); st != nfs3OK {
		t.Fatal("GETATTR through the other name", st)
	}
}

// TestSubtreeViewFollowsMoves: another view moves objects across the
// boundary; the next call sees it, whatever was cached.
func TestSubtreeViewFollowsMoves(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	sub, _ := r.view(View{Subtree: objectOf(t, v.in)})
	c := sub.dial()
	check := func(what string, want uint32, fhs ...[]byte) {
		t.Helper()
		for i, fh := range fhs {
			if st, _ := c.getattr(fh); st != want {
				t.Fatalf("%s: handle %d: %d, want %d", what, i, st, want)
			}
		}
	}
	move := func(from []byte, a string, to []byte, b string) {
		t.Helper()
		if st := rw.rename(from, a, to, b); st != nfs3OK {
			t.Fatal("RENAME", st)
		}
	}
	check("start", nfs3OK, v.f, v.sub, v.g, v.deep, v.h)
	move(v.in, "sub", v.out, "sub")
	check("directory moved out", nfs3ErrStale, v.sub, v.g, v.deep, v.h)
	if st, _, _ := c.read(v.h, 0, 10); st != nfs3ErrStale {
		t.Fatal("READ below a directory moved out", st)
	}
	check("directory moved out", nfs3OK, v.f)
	move(v.out, "sub", v.in, "back")
	check("directory moved back", nfs3OK, v.sub, v.g, v.deep, v.h)
	// A second name outside does not keep the file in the view.
	if st, _ := rw.link(v.f, v.out, "alias"); st != nfs3OK {
		t.Fatal(st)
	}
	check("linked outside", nfs3OK, v.f)
	if st := rw.dirop(procRemove, v.in, "f"); st != nfs3OK {
		t.Fatal(st)
	}
	check("only the outside name left", nfs3ErrStale, v.f)
	move(v.out, "f", v.deep, "of")
	check("file moved in", nfs3OK, v.of)
}

// TestSubtreeCheckTakesNoReference: the check itself journals no pin and
// holds nothing in the service: it uses GETATTR and READDIR only.
func TestSubtreeCheckTakesNoReference(t *testing.T) {
	r := newRig(t, nil)
	v := plant(t, r.dial())
	sub, g := r.view(View{Subtree: objectOf(t, v.in)})
	c := sub.dial()
	for _, fh := range [][]byte{v.h, v.of} {
		c.getattr(fh)
	}
	for _, cmd := range g.commands() {
		if cmd.Operation != fsapi.Getattr && cmd.Operation != fsapi.Readdir {
			t.Fatal("the subtree check dispatched", cmd.Operation)
		}
	}
	// Known ancestors are only compared by revision: no directory is read.
	before := len(g.commands())
	if st, _ := c.getattr(v.h); st != nfs3OK {
		t.Fatal(st)
	}
	for _, cmd := range g.commands()[before:] {
		if cmd.Operation != fsapi.Getattr {
			t.Fatal("a warm check dispatched", cmd.Operation)
		}
	}
}

// TestSubtreeCheckPagesAndRescans: directories larger than one page, and a
// directory that changes while it is read.
func TestSubtreeCheckPagesAndRescans(t *testing.T) {
	old := maxPageEntries
	maxPageEntries = 2
	t.Cleanup(func() { maxPageEntries = old })
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	var last []byte
	for i := range 7 {
		last = must(t)(rw.create(v.deep, fmt.Sprint("z", i), createGuarded, 0o644))
	}
	g := &changing{inner: r.vol.Service, dir: objectOf(t, v.deep)}
	g.change = func(n int) {
		if n == 2 {
			must(t)(rw.create(v.deep, "during", createGuarded, 0o644))
		}
	}
	s, err := New(r.viewConfig(g, View{Subtree: objectOf(t, v.in)}, nil))
	if err != nil {
		t.Fatal(err)
	}
	c := r.listen(s).dial()
	if st, _ := c.getattr(last); st != nfs3OK {
		t.Fatal("last entry of a directory changed while read", st)
	}
	// The object is moved between the directories the search reads: from one
	// not read yet to one already read. It never left the view.
	moved := false
	g.dir, g.change = objectOf(t, v.sub), func(int) {
		if !moved {
			moved = true
			if st := rw.rename(v.deep, "h", v.in, "h"); st != nfs3OK {
				t.Error("RENAME", st)
			}
		}
	}
	s.edges = edgeTable{}
	if st, _ := c.getattr(v.h); st != nfs3OK {
		t.Fatal("an object moved within the view while it was searched", st)
	}
}

// changing calls change(n) before the n-th READDIR of dir.
type changing struct {
	inner  fsapi.Filesystem
	dir    fsapi.ObjectID
	n      int
	change func(n int)
}

func (g *changing) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	if c.Operation == fsapi.Readdir && c.Object == g.dir {
		g.n++
		g.change(g.n)
	}
	return g.inner.Dispatch(ctx, r, c)
}

// TestSubtreeViewOfDeletedDirectory: without its directory the view answers
// STALE, not JUKEBOX, which a hard mount would retry without end.
func TestSubtreeViewOfDeletedDirectory(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	sub, _ := r.view(View{Subtree: objectOf(t, v.od)})
	c := sub.dial()
	if st, _ := c.getattr(v.od); st != nfs3OK {
		t.Fatal(st)
	}
	if st := rw.dirop(procRmdir, v.out, "dir"); st != nfs3OK {
		t.Fatal(st)
	}
	for _, fh := range [][]byte{v.od, v.f, v.root} {
		if st, _ := c.getattr(fh); st != nfs3ErrStale {
			t.Fatal("GETATTR", st)
		}
	}
	// A subtree that is no directory exports nothing.
	file, _ := r.view(View{Subtree: objectOf(t, v.f)})
	c = file.dial()
	for _, fh := range [][]byte{v.f, v.in} {
		if st, _ := c.getattr(fh); st == nfs3OK {
			t.Fatal("GETATTR in a view of a file succeeded")
		}
	}
}

// TestSubtreeViewWhileObjectsMove: calls on a file that moves about inside
// the view, or that stays outside, get no wrong answer from the check.
func TestSubtreeViewWhileObjectsMove(t *testing.T) {
	r := newRig(t, nil)
	rw := r.dial()
	v := plant(t, rw)
	sub, _ := r.view(View{Subtree: objectOf(t, v.in)})
	mover, reader := sub.dial(), sub.dial()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		from, to := v.deep, v.in
		for {
			select {
			case <-stop:
				return
			default:
			}
			if st := mover.rename(from, "h", to, "h"); st != nfs3OK && st != nfs3ErrJukebox {
				t.Error("RENAME", st)
				return
			} else if st == nfs3OK {
				from, to = to, from
			}
		}
	}()
	for range 60 {
		if st, _ := reader.getattr(v.h); st != nfs3OK && st != nfs3ErrJukebox {
			t.Error("a file inside the view answered", st)
		}
		if st, _ := reader.getattr(v.of); st != nfs3ErrStale && st != nfs3ErrJukebox {
			t.Error("a file outside the view answered", st)
		}
	}
	close(stop)
	<-done
}

// TestSubtreeCheckFailsClosed: when the service cannot answer the check,
// the client waits or gets an error; never STALE, never a pass.
func TestSubtreeCheckFailsClosed(t *testing.T) {
	for err, want := range map[fsapi.Errno]uint32{fsapi.OK: nfs3ErrJukebox, fsapi.Unavailable: nfs3ErrJukebox, fsapi.IO: nfs3ErrIO} {
		s := fuzzServer(t, fuzzFS{err: err})
		s.c.View.Subtree = stubChild
		for proc := uint32(procGetattr); proc <= procCommit; proc++ {
			reply := s.handle(rpcCall(7, progNFS, versNFS, proc, argsFor(proc, encodeHandle(stubChild), nil)))
			if st, _, ok := nfs4Status(reply); !ok || st != want {
				t.Fatalf("service error %v, procedure %d: %d, want %d", err, proc, st, want)
			}
		}
	}
}

func TestViewConfiguration(t *testing.T) {
	base := Config{Enabled: true, Service: stubFS{t}, Volume: stubVolume, Root: stubRoot, IOBytes: 65536, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
	for name, bad := range map[string]fsapi.ObjectID{
		"another volume": {Home: fsapi.UUID{9}, Allocation: fsapi.UUID{1}},
		"no allocation":  {Home: stubVolume},
		"no volume":      {Allocation: fsapi.UUID{1}},
	} {
		c := base
		c.View.Subtree = bad
		if _, err := New(c); err == nil {
			t.Error("accepted a subtree with", name)
		}
	}
	c := base
	c.View.Subtree = stubRoot
	s, err := New(c)
	if err != nil || s.c.View != (View{}) {
		t.Fatal("the volume root as a subtree is the whole volume", err)
	}
}

// TestDefaultViewUnchanged: with the zero View no check runs, so the
// service sees exactly the commands it saw before views existed.
func TestDefaultViewUnchanged(t *testing.T) {
	r := newRig(t, nil)
	v := plant(t, r.dial())
	def, g := r.view(View{})
	c := def.dial()
	if !bytes.Equal(c.mnt("/"), v.root) {
		t.Fatal("MNT")
	}
	ops := func(f func()) (out []fsapi.Operation) {
		before := len(g.commands())
		f()
		for _, cmd := range g.commands()[before:] {
			out = append(out, cmd.Operation)
		}
		return out
	}
	for name, s := range map[string]struct {
		call func()
		want []fsapi.Operation
	}{
		"GETATTR": {func() { c.getattr(v.h) }, []fsapi.Operation{fsapi.Getattr}},
		"LOOKUP":  {func() { c.lookup(v.deep, "..") }, []fsapi.Operation{fsapi.Getattr, fsapi.Lookup, fsapi.Getattr}},
		"WRITE":   {func() { c.write(v.h, 0, []byte("x"), 0) }, []fsapi.Operation{fsapi.Open, fsapi.Write, fsapi.Sync, fsapi.Getattr}},
	} {
		if got := ops(s.call); !slices.Equal(got, s.want) {
			t.Errorf("%s dispatched %v, want %v", name, got, s.want)
		}
	}
	if def.srv.edges.m != nil {
		t.Fatal("the default view filled the subtree table")
	}
}

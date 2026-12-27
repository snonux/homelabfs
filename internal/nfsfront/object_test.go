package nfsfront

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"reflect"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Each RPC has an exact script. An unexpected Open, Release, Forget,
// preflight, retry or second barrier fails at the service boundary.
type objectStep struct {
	cmd fsapi.Command
	res fsapi.Result
}

type objectScript struct {
	t     *testing.T
	steps []objectStep
}

func (s *objectScript) Dispatch(_ context.Context, r *fsapi.Request, cmd fsapi.Command) error {
	s.t.Helper()
	if len(s.steps) == 0 {
		s.t.Fatalf("unexpected command %+v", cmd)
	}
	x := s.steps[0]
	s.steps = s.steps[1:]
	x.cmd.Mount = testID(1).Home
	if !reflect.DeepEqual(cmd, x.cmd) {
		s.t.Fatalf("got %+v, want %+v", cmd, x.cmd)
	}
	want := fsapi.Cred{UID: 1000, GID: 1000, Groups: []uint32{10, 20}}
	if !reflect.DeepEqual(r.Credentials(), want) {
		s.t.Fatalf("credentials %+v", r.Credentials())
	}
	return r.Completion().Complete(x.res)
}

func objectConfig(t *testing.T, script *objectScript) Config {
	t.Helper()
	a := NewAuthority()
	if err := a.Grant(1); err != nil {
		t.Fatal(err)
	}
	return Config{Enabled: true, ObjectMode: true, Service: script, Authority: a, FinalRefusal: fixedRefusal{},
		Root: testID(1), Volume: testID(1).Home, IOBytes: 4096, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}}
}

type objectRPC struct {
	*Server
	*objectScript
	xid uint32
}

func newObjectRPC(t *testing.T) *objectRPC {
	t.Helper()
	script := &objectScript{t: t}
	s, err := New(objectConfig(t, script))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return &objectRPC{Server: s, objectScript: script}
}

func (o *objectRPC) run(proc uint32, args []byte, want uint32, steps ...objectStep) *decoder {
	o.t.Helper()
	o.steps = steps
	o.xid++
	reply := o.handle(rpcCall(o.xid, progNFS, versNFS, proc, args))
	accept, status, ok := replyStatus(reply)
	if !ok || accept != acceptSuccess || status == nil || *status != want || len(o.steps) != 0 {
		o.t.Fatalf("proc %d reply %x, want status %d, missing %d commands", proc, reply, want, len(o.steps))
	}
	return &decoder{b: reply[28:]}
}

func objectFile(size int64) fsapi.Result {
	return fsapi.Result{Attr: &fsapi.Attr{Object: testID(2), Kind: fsapi.Regular, Mode: 0o644, Size: size, Nlink: 1, Revision: 1}}
}

func objectCreateStep() objectStep {
	return objectStep{fsapi.Command{Operation: fsapi.Create, Parent: testID(1), Name: "file", Mode: 0o644,
		Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}}, objectFile(0)}
}

func TestObjectModeFirstPublication(t *testing.T) {
	o := newObjectRPC(t)
	mnt := &encoder{}
	mnt.opaque([]byte("/"))
	reply := o.handle(rpcCall(90, progMount, versMount, mountMnt, mnt.b))
	if accept, status, ok := replyStatus(reply); !ok || accept != acceptSuccess || status == nil || *status != mnt3OK {
		t.Fatalf("MNT %x", reply)
	}
	root := (&decoder{b: reply[28:]}).opaque(fhLimit)
	if !bytes.Equal(root, encodeHandle(testID(1))) {
		t.Fatalf("root handle %x", root)
	}
	o.run(procGetattr, fhArgs(root).b, nfs3ErrJukebox,
		objectStep{fsapi.Command{Operation: fsapi.Getattr, Object: testID(1)}, fsapi.Result{Code: fsapi.Unavailable}})
	sync := fsapi.Command{Operation: fsapi.Sync, Object: testID(1), Durability: fsapi.DirectoryDurability}
	d := o.run(procCreate, createArgs(root, "file"), nfs3OK, objectCreateStep(), objectStep{sync, fsapi.Result{}})
	if !d.bool() || !bytes.Equal(d.opaque(fhLimit), encodeHandle(testID(2))) {
		t.Fatal("CREATE lost the service identity")
	}
	a, ok := postOp(d)
	skipWcc(d)
	if !ok || a.kind != nf3Reg || a.mode != 0o644 || d.err != nil || len(d.b) != 0 {
		t.Fatal("CREATE attributes or WCC")
	}
	name := fhArgs(root)
	name.opaque([]byte("file"))
	lookup := fsapi.Command{Operation: fsapi.Lookup, Parent: testID(1), Name: "file", Unreferenced: true}
	d = o.run(procLookup, name.b, nfs3OK, objectStep{lookup, objectFile(0)})
	fh := d.opaque(fhLimit)
	child, present := postOp(d)
	postOp(d)
	if !bytes.Equal(fh, encodeHandle(testID(2))) || !present || child != a || d.err != nil || len(d.b) != 0 {
		t.Fatal("LOOKUP differs from CREATE")
	}
	get := fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}
	d = o.run(procGetattr, fhArgs(fh).b, nfs3OK, objectStep{get, objectFile(0)})
	if got := readFattr(d); got != a || d.err != nil || len(d.b) != 0 {
		t.Fatal("GETATTR differs from CREATE")
	}
}

func TestObjectModeFileIO(t *testing.T) {
	o := newObjectRPC(t)
	fh, data := encodeHandle(testID(2)), []byte("abc")
	get := fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}
	write := fsapi.Command{Operation: fsapi.Write, Object: testID(2), Offset: 5, Data: data}
	sync := fsapi.Command{Operation: fsapi.Sync, Object: testID(2), Durability: fsapi.FileDurability}
	written := objectFile(8)
	written.Count = 3
	d := o.run(procWrite, writeArgs(fh, 5, data), nfs3OK,
		objectStep{get, objectFile(0)}, objectStep{write, written}, objectStep{sync, fsapi.Result{}})
	skipWcc(d)
	if d.uint32() != 3 || d.uint32() != stableFileSync || !bytes.Equal(d.fixed(8), o.verifier[:]) || d.err != nil || len(d.b) != 0 {
		t.Fatal("WRITE count, stability or verifier")
	}
	args := fhArgs(fh)
	args.uint64(5)
	args.uint32(5000)
	read := fsapi.Command{Operation: fsapi.Read, Object: testID(2), Offset: 5, Size: 4096}
	d = o.run(procRead, args.b, nfs3OK,
		objectStep{get, objectFile(8)}, objectStep{read, fsapi.Result{Data: data, Count: 3}})
	a, ok := postOp(d)
	if !ok || a.size != 8 || d.uint32() != 3 || !d.bool() || !bytes.Equal(d.opaque(3), data) || d.err != nil || len(d.b) != 0 {
		t.Fatal("READ size, bytes or EOF")
	}
	d = o.run(procCommit, args.b, nfs3OK, objectStep{get, objectFile(8)}, objectStep{sync, fsapi.Result{}})
	skipWcc(d)
	if !bytes.Equal(d.fixed(8), o.verifier[:]) || d.err != nil || len(d.b) != 0 {
		t.Fatal("COMMIT verifier")
	}
}

func TestObjectModeMutationUncertain(t *testing.T) {
	o := newObjectRPC(t)
	create := createArgs(encodeHandle(testID(1)), "file")
	down := fsapi.Result{Code: fsapi.Unavailable}
	o.run(procCreate, create, nfs3ErrIO, objectStep{objectCreateStep().cmd, down})
	dir := fsapi.Command{Operation: fsapi.Sync, Object: testID(1), Durability: fsapi.DirectoryDurability}
	o.run(procCreate, create, nfs3ErrIO, objectCreateStep(), objectStep{dir, down})
	withHandle := objectCreateStep()
	withHandle.res.Handle, withHandle.res.Generation = 1, fsapi.UUID{9}
	o.run(procCreate, create, nfs3ErrIO, withHandle)
	data := []byte("abc")
	args := writeArgs(encodeHandle(testID(2)), 0, data)
	get := objectStep{fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}, objectFile(0)}
	write := fsapi.Command{Operation: fsapi.Write, Object: testID(2), Data: data}
	sync := fsapi.Command{Operation: fsapi.Sync, Object: testID(2), Durability: fsapi.FileDurability}
	o.run(procWrite, args, nfs3ErrIO, get, objectStep{write, fsapi.Result{Count: 2}})
	o.run(procWrite, args, nfs3ErrIO, get, objectStep{write, down})
	o.run(procWrite, args, nfs3ErrIO, get, objectStep{write, fsapi.Result{Count: 3}}, objectStep{sync, down})
	o.run(procWrite, args, nfs3ErrAcces, get, objectStep{write, fsapi.Result{Code: fsapi.Permission}})
}

func TestObjectModeOnlyObservedBytes(t *testing.T) {
	o := newObjectRPC(t)
	fh := encodeHandle(testID(2))
	get := fsapi.Command{Operation: fsapi.Getattr, Object: testID(2)}
	other := objectFile(4)
	other.Attr.Object = testID(3)
	o.run(procGetattr, fhArgs(fh).b, nfs3ErrIO, objectStep{get, other})
	removed := objectFile(4)
	removed.Attr.Nlink = 0
	o.run(procWrite, writeArgs(fh, 0, []byte("a")), nfs3ErrStale, objectStep{get, removed})
	args := fhArgs(fh)
	args.uint64(0)
	args.uint32(3)
	read := fsapi.Command{Operation: fsapi.Read, Object: testID(2), Size: 3}
	for _, result := range []fsapi.Result{
		{Count: 1, Data: []byte("ab")},
		{Count: 4, Data: []byte("abcd")},
	} {
		o.run(procRead, args.b, nfs3ErrIO, objectStep{get, objectFile(4)}, objectStep{read, result})
	}
}

func TestObjectModeMountSubset(t *testing.T) {
	o := newObjectRPC(t)
	for _, p := range []uint32{progMount, progNFS} {
		reply := o.handle(rpcCall(1, p, 3, 0, nil))
		if accept, status, ok := replyStatus(reply); !ok || accept != acceptSuccess || status != nil {
			t.Fatalf("NULL %x", reply)
		}
	}
	for proc := uint32(mountDump); proc <= mountExport; proc++ {
		reply := o.handle(rpcCall(proc, progMount, versMount, proc, nil))
		if accept, _, ok := replyStatus(reply); !ok || accept != acceptProcUnavail {
			t.Fatalf("MOUNT %d: %x", proc, reply)
		}
	}
}

func TestObjectModeClosedSubset(t *testing.T) {
	o := newObjectRPC(t)
	root, fh := encodeHandle(testID(1)), encodeHandle(testID(2))
	for proc := uint32(1); proc <= procCommit; proc++ {
		switch proc {
		case procGetattr, procCreate, procLookup, procRead, procWrite, procCommit:
			continue
		}
		o.run(proc, fhArgs(root).b, nfs3ErrNotSupp)
	}
	for _, how := range []uint32{createUnchecked, createExclusive} {
		args := createArgs(root, "file")
		binary.BigEndian.PutUint32(args[len(fhArgs(root).b)+8:], how)
		o.run(procCreate, args, nfs3ErrNotSupp)
	}
	o.run(procCreate, createArgs(root, ".."), nfs3ErrInval)
	o.run(procWrite, writeArgs(fh, 0, nil), nfs3ErrInval)
	o.run(procWrite, writeArgs(fh, ^uint64(0), []byte("a")), nfs3ErrInval)
	short := writeArgs(fh, 0, []byte("ab"))
	binary.BigEndian.PutUint32(short[len(fhArgs(fh).b)+8:], 1)
	o.run(procWrite, short, nfs3ErrInval)
	foreign := testID(3)
	foreign.Home[0]++
	o.run(procWrite, writeArgs(encodeHandle(foreign), 0, []byte("a")), nfs3ErrStale)
	for proc, args := range map[uint32][]byte{procCreate: createArgs(root, "file"), procWrite: writeArgs(fh, 0, []byte("a"))} {
		reply := o.handle(rpcCall(55+proc, progNFS, versNFS, proc, append(args, 0)))
		if accept, _, ok := replyStatus(reply); !ok || accept != acceptGarbageArgs {
			t.Fatalf("proc %d accepted trailing bytes", proc)
		}
	}
}

type objectListener struct {
	net.Listener
	closed bool
}

func (l *objectListener) Close() error {
	l.closed = true
	return nil
}

func TestObjectModeNoListener(t *testing.T) {
	for _, change := range []func(*Config){
		func(c *Config) { c.Authority = nil },
		func(c *Config) { c.FinalRefusal = nil },
		func(c *Config) { c.View.ReadOnly = true },
		func(c *Config) { c.View.Subtree = testID(2) },
		func(c *Config) { c.UnpinnedReads = true },
		func(c *Config) { c.OpenHandles = 1 },
	} {
		c := objectConfig(t, &objectScript{t: t})
		change(&c)
		if _, err := New(c); !errors.Is(err, fsapi.Invalid) {
			t.Fatalf("incompatible config: %v", err)
		}
	}
	o := newObjectRPC(t)
	l := &objectListener{}
	if err := o.Serve(l); !errors.Is(err, fsapi.Unsupported) || !l.closed {
		t.Fatalf("object mode served without observation barrier: %v", err)
	}
}

package nfsfront

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Fuzz targets for the XDR decoding (task 555). Run each briefly with, for
// example: go test ./internal/nfsfront -run '^$' -fuzz '^FuzzNFSArgs$' -fuzztime 30s
// Without -fuzz, the seed corpus runs as ordinary tests.

// fuzzFS answers every command at once, without storage: with ok set it
// returns a small valid success result, otherwise the error. It lets the
// fuzzer reach every decoding and reply path quickly.
type fuzzFS struct {
	ok  bool
	err fsapi.Errno
}

var (
	stubVolume = fsapi.UUID{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	stubRoot   = fsapi.ObjectID{Home: stubVolume, Allocation: fsapi.UUID{0xaa, 1}}
	stubChild  = fsapi.ObjectID{Home: stubVolume, Allocation: fsapi.UUID{0xbb, 2}}
)

func (f fuzzFS) Dispatch(_ context.Context, r *fsapi.Request, c fsapi.Command) error {
	if !f.ok {
		if f.err == fsapi.OK {
			return fsapi.Unavailable // not admitted
		}
		return r.Completion().Complete(fsapi.Result{Code: f.err})
	}
	res := fsapi.Result{Generation: stubVolume}
	kind, obj := fsapi.Regular, stubChild
	switch c.Operation {
	case fsapi.Mkdir, fsapi.Readdir:
		kind = fsapi.Directory
	case fsapi.SymlinkOp:
		kind = fsapi.Symlink
	case fsapi.Create, fsapi.Open:
		res.Handle = 1
	case fsapi.Read:
		res.Data = make([]byte, min(max(c.Size, 0), 100))
	case fsapi.Write:
		res.Count = int64(len(c.Data))
	case fsapi.Readlink:
		res.Data = []byte("target")
	case fsapi.Statfs:
		res.Capacity = &fsapi.Capacity{Objects: 10, ObjectsFree: 5, Bytes: 100, BytesFree: 50}
	}
	if c.Object == stubRoot {
		kind, obj = fsapi.Directory, stubRoot
	}
	if c.Operation == fsapi.Readdir {
		res.DirectoryRevision = 1
		res.Entries = []fsapi.DirEntry{{Name: "a", Object: stubChild, Revision: 1, Kind: fsapi.Regular}, {Name: "b", Object: stubRoot, Revision: 1, Kind: fsapi.Directory}}
	}
	res.Attr = &fsapi.Attr{Object: obj, Kind: kind, Mode: 0o755, Nlink: 1, Revision: 1}
	return r.Completion().Complete(res)
}

func fuzzServer(t testing.TB, fs fsapi.Filesystem) *Server {
	s, err := New(Config{Enabled: true, Service: fs, Volume: stubVolume, Root: stubRoot, IOBytes: 64 << 10, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// seedArgs returns well-formed arguments for every NFSv3 procedure.
func seedArgs() map[uint32][]byte {
	fh := encodeHandle(stubRoot)
	dirop := func() *encoder { e := fhArgs(fh); e.opaque([]byte("name")); return e }
	out := map[uint32][]byte{procNull: nil}
	for _, p := range []uint32{procGetattr, procReadlink, procFsstat, procFsinfo, procPathconf} {
		out[p] = fhArgs(fh).b
	}
	e := fhArgs(fh)
	sattr{mode: u32(0o644), uid: u32(1), gid: u32(2), size: u64(3), atime: &[2]uint32{4, 5}, mtimeNow: true}.encode(e)
	e.bool(true)
	e.uint64(7)
	out[procSetattr] = e.b
	out[procLookup], out[procRemove], out[procRmdir] = dirop().b, dirop().b, dirop().b
	e = fhArgs(fh)
	e.uint32(0x3f)
	out[procAccess] = e.b
	e = fhArgs(fh)
	e.uint64(0)
	e.uint32(4096)
	out[procRead], out[procCommit] = e.b, e.b
	e = fhArgs(fh)
	e.uint64(0)
	e.uint32(3)
	e.uint32(0)
	e.opaque([]byte("abc"))
	out[procWrite] = e.b
	e = dirop()
	e.uint32(createGuarded)
	sattr{mode: u32(0o600)}.encode(e)
	out[procCreate] = e.b
	e = dirop()
	sattr{mode: u32(0o755)}.encode(e)
	out[procMkdir] = e.b
	e = dirop()
	sattr{}.encode(e)
	e.opaque([]byte("target"))
	out[procSymlink] = e.b
	e = dirop()
	e.uint32(1)
	sattr{}.encode(e)
	out[procMknod] = e.b
	e = dirop()
	e.b = append(e.b, dirop().b...)
	out[procRename] = e.b
	e = fhArgs(fh)
	e.b = append(e.b, dirop().b...)
	out[procLink] = e.b
	e = fhArgs(fh)
	e.uint64(0)
	e.fixed(make([]byte, 8))
	e.uint32(4096)
	out[procReaddir] = e.b
	e = fhArgs(fh)
	e.uint64(0)
	e.fixed(make([]byte, 8))
	e.uint32(1024)
	e.uint32(4096)
	out[procReaddirplus] = e.b
	return out
}

// checkReply asserts the invariants of every reply: one exists, it is an
// RPC reply to xid, and it fits in one I/O payload plus headers.
func checkReply(t *testing.T, reply []byte, xid uint32) {
	if reply == nil {
		t.Fatal("no reply")
	}
	if len(reply) > 64<<10+4096 {
		t.Fatal("reply exceeds its bound", len(reply))
	}
	d := &decoder{b: reply}
	if d.uint32() != xid || d.uint32() != msgReply || d.err != nil {
		t.Fatal("malformed reply header")
	}
}

func FuzzNFSArgs(f *testing.F) {
	for proc, args := range seedArgs() {
		for mode := range uint8(3) {
			f.Add(proc, mode, args)
		}
	}
	servers := []*Server{fuzzServer(f, fuzzFS{ok: true}), fuzzServer(f, fuzzFS{err: fsapi.NotFound}), fuzzServer(f, fuzzFS{})}
	f.Fuzz(func(t *testing.T, proc uint32, mode uint8, args []byte) {
		s := servers[int(mode)%len(servers)]
		c := &call{xid: 9, prog: progNFS, vers: versNFS, proc: proc % 24, flavor: authSys, args: &decoder{b: bytes.Clone(args)}}
		checkReply(t, s.nfs(context.Background(), c), 9)
	})
}

// rpcCall frames args as a complete AUTH_SYS call.
func rpcCall(xid, prog, vers, proc uint32, args []byte) []byte {
	e := &encoder{}
	for _, v := range []uint32{xid, msgCall, rpcVersion, prog, vers, proc, authSys} {
		e.uint32(v)
	}
	cred := &encoder{}
	cred.uint32(0)
	cred.opaque([]byte("host"))
	cred.uint32(1000)
	cred.uint32(1000)
	cred.uint32(2)
	cred.uint32(10)
	cred.uint32(20)
	e.opaque(cred.b)
	e.uint32(authNone)
	e.opaque(nil)
	return append(e.b, args...)
}

func FuzzHandle(f *testing.F) {
	for proc, args := range seedArgs() {
		f.Add(rpcCall(proc+1, progNFS, versNFS, proc, args))
	}
	mnt := &encoder{}
	mnt.opaque([]byte("/"))
	for proc := range uint32(6) {
		f.Add(rpcCall(100+proc, progMount, versMount, proc, mnt.b))
	}
	f.Add(rpcCall(200, progNFS, 4, 0, nil))
	f.Add(nullCall())
	s := fuzzServer(f, fuzzFS{ok: true})
	f.Fuzz(func(t *testing.T, msg []byte) {
		reply, _, held := s.handle(bytes.Clone(msg))
		if held {
			s.auth.done() // NFS4: release the admission (the reply is not written)
		}
		if len(msg) < 4 {
			if reply != nil {
				t.Fatal("reply to a message without xid")
			}
			return
		}
		if reply != nil {
			checkReply(t, reply, binary.BigEndian.Uint32(msg))
		}
	})
}

func FuzzAuthSys(f *testing.F) {
	for _, n := range []uint32{0, 16, 17} {
		e := &encoder{}
		e.uint32(1)
		e.opaque([]byte("machine"))
		e.uint32(1000)
		e.uint32(100)
		e.uint32(n)
		for i := range n {
			e.uint32(i)
		}
		f.Add(e.b)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		cred, ok := parseAuthSys(body)
		if ok && len(cred.Groups) > maxGroups {
			t.Fatal("more than 16 groups accepted")
		}
		if !ok && (cred.UID != 0 || cred.GID != 0 || cred.Groups != nil) {
			t.Fatal("refused credentials carry values")
		}
	})
}

func FuzzReadRecord(f *testing.F) {
	frag := func(last bool, body []byte) []byte {
		h := uint32(len(body))
		if last {
			h |= 0x80000000
		}
		return append(binary.BigEndian.AppendUint32(nil, h), body...)
	}
	f.Add(frag(true, nullCall()))
	f.Add(append(frag(false, []byte("abcd")), frag(true, []byte("efgh"))...))
	f.Add([]byte{0x80, 0x10, 0, 0})
	f.Add([]byte{0x7f, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, stream []byte) {
		msg, err := readRecord(bytes.NewReader(stream))
		if err == nil && (len(msg) > maxRecord || len(msg) > len(stream)) {
			t.Fatal("record exceeds its bound", len(msg))
		}
	})
}

package normalnode

// Independent review of the lab mount: the real NFS front end over LabMount at
// C, and calls that pass A's relay, without sockets.

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
	"git.buetow.org/homelabfs/internal/nfsfront"
)

const (
	revGetattr = 1
	revSetattr = 2
	revAccess  = 4
	revRead    = 6
	revWrite   = 7
	revCreate  = 8
	revRemove  = 12
	revRmdir   = 13
	revRename  = 14
	revCommit  = 21
)

// reviewHook sees every command of the front end after it ran.
type reviewHook struct {
	*LabMount
	after atomic.Pointer[func(fsapi.Command)]
}

func (h *reviewHook) Dispatch(ctx context.Context, r *fsapi.Request, q fsapi.Command) error {
	err := h.LabMount.Dispatch(ctx, r, q)
	if f := h.after.Load(); f != nil {
		(*f)(q)
	}
	return err
}

// once runs f a single time, after the first command that is op.
func (h *reviewHook) once(op fsapi.Operation, f func()) {
	var done atomic.Bool
	g := func(q fsapi.Command) {
		if q.Operation == op && done.CompareAndSwap(false, true) {
			f()
		}
	}
	h.after.Store(&g)
}

func (h *reviewHook) FinalRefusal() (fsapi.Errno, bool) { return fsapi.IO, h.Failed() }

type reviewNFS struct {
	*labMountWorld
	hook  *reviewHook
	front *nfsfront.Server
	rootH []byte
	xid   atomic.Uint32
}

func newReviewNFS(t *testing.T, seed uint64) *reviewNFS {
	t.Helper()
	x := &reviewNFS{labMountWorld: newLabMount(t, seed)}
	for _, c := range x.clients {
		c.replyTimeout = 5 * time.Second
	}
	x.hook = &reviewHook{LabMount: x.mount}
	var err error
	x.front, err = nfsfront.New(nfsfront.Config{Enabled: true, Service: x.hook, FinalRefusal: x.hook, OpenHandles: -1, Shared: true, // as daemoncli, mountFront
		Volume: x.root.Home, Root: x.root, IOBytes: 16 << 10, Clients: []netip.Addr{netip.MustParseAddr("127.0.0.1")}, AllowUnreservedPorts: true, MaxConnections: 8})
	if err != nil {
		t.Fatal(err)
	}
	x.mount.Serve(x.front.Relayed)
	x.rootH = reviewHandle(x.root)
	return x
}

func reviewHandle(id fsapi.ObjectID) []byte {
	b := append([]byte{'H', 'F', 'S', 1}, id.Home[:]...)
	return append(b, id.Allocation[:]...)
}

type reviewArgs struct{ b []byte }

func (a *reviewArgs) u32(v ...uint32) *reviewArgs {
	for _, x := range v {
		a.b = binary.BigEndian.AppendUint32(a.b, x)
	}
	return a
}
func (a *reviewArgs) u64(v uint64) *reviewArgs {
	a.b = binary.BigEndian.AppendUint64(a.b, v)
	return a
}
func (a *reviewArgs) op(v []byte) *reviewArgs {
	a.u32(uint32(len(v)))
	a.b = append(a.b, v...)
	for len(a.b)%4 != 0 {
		a.b = append(a.b, 0)
	}
	return a
}

// record is one call record under a fresh transaction ID.
func (x *reviewNFS) record(cred fsapi.Cred, proc uint32, args *reviewArgs) []byte {
	c := (&reviewArgs{}).u32(1).op([]byte("review")).u32(cred.UID, cred.GID, uint32(len(cred.Groups))).u32(cred.Groups...)
	h := (&reviewArgs{}).u32(x.xid.Add(1), 0, 2, 100003, 3, proc, 1).op(c.b).u32(0, 0)
	return append(h.b, args.b...)
}

// at sends one record to C itself, or through A, and returns status and body.
// ok is false if the client got no reply.
func (x *reviewNFS) at(viaA bool, rec []byte) (status uint32, body []byte, ok bool) {
	var raw []byte
	if viaA {
		var err error
		if raw, err = x.relay.Relay(context.Background(), rec); err != nil {
			return 5, nil, true // what nfsfront.relay answers
		}
	} else {
		raw = x.front.Relayed(context.Background(), rec)
	}
	if len(raw) < 28 {
		return 0, nil, false
	}
	return binary.BigEndian.Uint32(raw[24:]), raw[28:], true
}

func (x *reviewNFS) call(viaA bool, cred fsapi.Cred, proc uint32, args *reviewArgs) (uint32, []byte) {
	x.t.Helper()
	st, body, ok := x.at(viaA, x.record(cred, proc, args))
	if !ok {
		x.t.Fatalf("procedure %d: no reply", proc)
	}
	return st, body
}

func reviewCreate(dir []byte, name string, how, mode uint32) *reviewArgs {
	return (&reviewArgs{}).op(dir).op([]byte(name)).u32(how).u32(1, mode, 0, 0, 0, 0, 0)
}
func reviewWrite(f []byte, off uint64, data []byte) *reviewArgs {
	return (&reviewArgs{}).op(f).u64(off).u32(uint32(len(data)), 2).op(data)
}
func reviewRead(f []byte, off uint64, n uint32) *reviewArgs {
	return (&reviewArgs{}).op(f).u64(off).u32(n)
}
func reviewCommit(f []byte) *reviewArgs { return (&reviewArgs{}).op(f).u64(0).u32(0) }

func (x *reviewNFS) nfsFile(name string, mode uint32) []byte {
	x.t.Helper()
	st, body := x.call(false, fsapi.Cred{}, revCreate, reviewCreate(x.rootH, name, 1, mode))
	if st != 0 {
		x.t.Fatalf("CREATE %s: %d", name, st)
	}
	return body[8:44]
}

type reviewAttr struct {
	size  uint64
	mtime [2]uint32
}

func attrIn(b []byte) reviewAttr {
	return reviewAttr{binary.BigEndian.Uint64(b[20:]), [2]uint32{binary.BigEndian.Uint32(b[68:]), binary.BigEndian.Uint32(b[72:])}}
}

func readIn(b []byte) (a reviewAttr, data []byte) {
	a = attrIn(b[4:])
	b = b[4+84:]
	return a, b[12 : 12+binary.BigEndian.Uint32(b)]
}

// A READ reply carries post_op_attr. A client's cache takes the data as that of
// the file at those attributes. So the attributes must not be newer than the
// data: a change by the client at the other node between the two would give old
// bytes the new mtime, which no later GETATTR tells apart.
func TestReviewLabMountReadAttributesAreNotNewerThanItsData(t *testing.T) {
	x := newReviewNFS(t, 91001)
	f := x.nfsFile("file", 0o644)
	if st, _ := x.call(false, fsapi.Cred{}, revWrite, reviewWrite(f, 0, []byte("old"))); st != 0 {
		t.Fatal(st)
	}
	x.hook.once(fsapi.Read, func() {
		if st, _ := x.call(false, fsapi.Cred{}, revWrite, reviewWrite(f, 0, []byte("newer"))); st != 0 {
			t.Error("WRITE at the other node", st)
		}
	})
	st, body := x.call(true, fsapi.Cred{}, revRead, reviewRead(f, 0, 100))
	if st != 0 {
		t.Fatal(st)
	}
	a, data := readIn(body)
	_, now := x.call(false, fsapi.Cred{}, revGetattr, (&reviewArgs{}).op(f))
	if latest := attrIn(now); a == latest && string(data) != "newer" {
		t.Fatalf("data %q came with the attributes %+v of %q", data, a, "newer")
	}
}

// A Linux client that gets post-op attributes of its WRITE without pre-op ones
// takes them as made by that WRITE alone (nfs_post_op_update_inode_force_wcc),
// and keeps its other pages. So such a reply hides what the client at the other
// node wrote since: no later open finds another mtime. The reply needs true
// pre-op attributes, or no attributes at all.
func TestReviewLabMountWriteReplyDoesNotHideAnotherWrite(t *testing.T) {
	x := newReviewNFS(t, 91002)
	f := x.nfsFile("file", 0o644)
	if st, _ := x.call(true, fsapi.Cred{}, revWrite, reviewWrite(f, 4096, []byte("old"))); st != 0 {
		t.Fatal(st)
	}
	attr := func() reviewAttr {
		_, b := x.call(true, fsapi.Cred{}, revGetattr, (&reviewArgs{}).op(f))
		return attrIn(b)
	}
	known := attr() // the client at A opens the file and reads "old"
	if st, _ := x.call(false, fsapi.Cred{}, revWrite, reviewWrite(f, 4096, []byte("new"))); st != 0 {
		t.Fatal(st)
	}
	st, b := x.call(true, fsapi.Cred{}, revWrite, reviewWrite(f, 0, []byte("mine")))
	if st != 0 {
		t.Fatal(st)
	}
	before := binary.BigEndian.Uint32(b) == 1
	if before {
		return // the client compares them itself
	}
	if b = b[4:]; binary.BigEndian.Uint32(b) == 1 {
		known = attrIn(b[4:])
	}
	if attr() == known {
		t.Fatal("the client's next open finds the attributes it knows, and serves the old page for good")
	}
}

// Every COMMIT that runs beside another sends a barrier of its own. A barrier is
// never given back, so they must not use up those that later changes need.
func TestReviewLabMountConcurrentSyncsShareABarrier(t *testing.T) {
	x := newReviewNFS(t, 91003)
	f := x.nfsFile("file", 0o644)
	c := x.clients[roleC]
	for round := range 20 {
		if r := x.do(fsapi.Command{Operation: fsapi.Setattr, Object: x.root, Attributes: fsapi.Attributes{Mode: new(uint16)}}); r.Code != fsapi.OK {
			t.Fatalf("round %d: %v", round, r.Code)
		}
		var wg sync.WaitGroup
		for range 4 { // MaxConnections
			wg.Go(func() {
				if st, _, ok := x.at(false, x.record(fsapi.Cred{}, revCommit, reviewCommit(f))); st != 0 || !ok {
					t.Errorf("round %d: COMMIT %d", round, st)
				}
			})
		}
		wg.Wait()
		if x.mount.Failed() {
			t.Fatalf("the run is over after %d changes: %d barriers were sent", x.mount.changes, c.syncs.Load())
		}
	}
	if uint64(c.syncs.Load()) > x.mount.changes {
		t.Fatalf("%d barriers for %d changes", c.syncs.Load(), x.mount.changes)
	}
}

// A REMOVE that took effect must not be answered NOENT because its directory
// went away before the barrier.
func TestReviewLabMountRemoveBesideRmdir(t *testing.T) {
	x := newReviewNFS(t, 91004)
	d := x.ok(fsapi.Command{Operation: fsapi.Mkdir, Parent: x.root, Name: "d", Mode: 0o755}).Attr.Object
	if st, _ := x.call(false, fsapi.Cred{}, revCreate, reviewCreate(reviewHandle(d), "f", 1, 0o644)); st != 0 {
		t.Fatal(st)
	}
	x.hook.once(fsapi.Unlink, func() {
		// An RMDIR at the other node, before its own barrier.
		if r := x.do(fsapi.Command{Operation: fsapi.Rmdir, Parent: x.root, Name: "d"}); r.Code != fsapi.OK {
			t.Error("RMDIR", r.Code)
		}
	})
	if st, _ := x.call(true, fsapi.Cred{}, revRemove, (&reviewArgs{}).op(reviewHandle(d)).op([]byte("f"))); st != 0 {
		t.Fatalf("REMOVE took effect and was answered %d", st)
	}
}

func TestReviewLabMountPermissions(t *testing.T) {
	x := newReviewNFS(t, 91005)
	user, other := fsapi.Cred{UID: 1000, GID: 1000}, fsapi.Cred{UID: 2000, GID: 2000, Groups: []uint32{3000}}
	secret, open := x.nfsFile("secret", 0o600), x.nfsFile("open", 0o666)
	group := x.nfsFile("group", 0o660)
	if st, _ := x.call(false, fsapi.Cred{}, revSetattr, (&reviewArgs{}).op(group).u32(0, 0, 1, 3000, 0, 0, 0, 0)); st != 0 {
		t.Fatal(st)
	}
	trunc := func(f []byte) *reviewArgs { return (&reviewArgs{}).op(f).u32(0, 0, 0, 1).u64(0).u32(0, 1, 0) }
	createOver := func(name string, size bool) *reviewArgs {
		a := (&reviewArgs{}).op(x.rootH).op([]byte(name)).u32(0, 0, 0, 0)
		if size {
			return a.u32(1).u64(0).u32(0, 0)
		}
		return a.u32(0, 0, 0)
	}
	for _, viaA := range []bool{false, true} {
		for name, y := range map[string]struct {
			cred fsapi.Cred
			proc uint32
			args *reviewArgs
			want uint32
		}{
			"read secret":              {user, revRead, reviewRead(secret, 0, 9), 13},
			"write secret":             {user, revWrite, reviewWrite(secret, 0, []byte("x")), 13},
			"truncate secret":          {user, revSetattr, trunc(secret), 13},
			"create over, truncating":  {user, revCreate, createOver("secret", true), 13},
			"read open":                {user, revRead, reviewRead(open, 0, 9), 0},
			"read by group":            {other, revRead, reviewRead(group, 0, 9), 0},
			"write by group":           {other, revWrite, reviewWrite(group, 0, []byte("x")), 0},
			"not in the group":         {user, revRead, reviewRead(group, 0, 9), 13},
			"create in root's":         {user, revCreate, reviewCreate(x.rootH, "mine", 0, 0o644), 13},
			"remove from root's":       {user, revRemove, (&reviewArgs{}).op(x.rootH).op([]byte("open")), 13},
			"UNCHECKED on an existing": {user, revCreate, createOver("open", false), 0},
			"chmod by another":         {user, revSetattr, (&reviewArgs{}).op(open).u32(1, 0o600, 0, 0, 0, 0, 0, 0), 1},
		} {
			if st, _ := x.call(viaA, y.cred, y.proc, y.args); st != y.want {
				t.Errorf("%s (through A %v): %d, want %d", name, viaA, st, y.want)
			}
		}
	}
}

// An O_TRUNC of an empty file sets its mtime too.
func TestReviewLabMountTruncateToTheSameSize(t *testing.T) {
	x := newReviewNFS(t, 91006)
	f := x.nfsFile("file", 0o644)
	_, b := x.call(true, fsapi.Cred{}, revGetattr, (&reviewArgs{}).op(f))
	before := attrIn(b)
	time.Sleep(5 * time.Millisecond)
	if st, _ := x.call(true, fsapi.Cred{}, revSetattr, (&reviewArgs{}).op(f).u32(0, 0, 0, 1).u64(0).u32(0, 1, 0)); st != 0 {
		t.Fatal(st)
	}
	_, b = x.call(true, fsapi.Cred{}, revGetattr, (&reviewArgs{}).op(f))
	if after := attrIn(b); after.mtime == before.mtime {
		t.Fatalf("mtime stays %v", after.mtime)
	}
}

// An EXCLUSIVE CREATE is refused before it has an effect, so that a Linux client
// goes on with a GUARDED one.
func TestReviewLabMountExclusiveCreate(t *testing.T) {
	x := newReviewNFS(t, 91007)
	before := x.published()
	args := (&reviewArgs{}).op(x.rootH).op([]byte("file")).u32(2).u64(77)
	if st, _ := x.call(true, fsapi.Cred{}, revCreate, args); st != 10004 || x.published() != before {
		t.Fatalf("%d, %d changes", st, x.published()-before)
	}
	x.nfsFile("file", 0o644)
}

// The largest answers fit A's message: a listing of long names, whatever the
// client asks for, and a READ of the most bytes. Neither ends the run.
func TestReviewLabMountLargestAnswers(t *testing.T) {
	x := newReviewNFS(t, 91008)
	for i := range 20 { // 64 KiB of view hold no more beside the file
		name := string(rune('A'+i)) + strings.Repeat("n", 250)
		if r := x.do(fsapi.Command{Operation: fsapi.Create, Parent: x.root, Name: name, Flags: clientFlags}); r.Code != fsapi.OK {
			t.Fatalf("%d: %v", i, r.Code)
		}
	}
	f := x.nfsFile("file", 0o644)
	if st, _ := x.call(true, fsapi.Cred{}, revWrite, reviewWrite(f, 0, bytes.Repeat([]byte("x"), 16<<10))); st != 0 {
		t.Fatal("WRITE", st)
	}
	for _, y := range []struct {
		proc uint32
		args *reviewArgs
		data bool
	}{
		{16, (&reviewArgs{}).op(x.rootH).u64(0).u64(0).u32(1 << 30), false},
		{17, (&reviewArgs{}).op(x.rootH).u64(0).u64(0).u32(1<<30, 1<<30), false},
		{revRead, reviewRead(f, 0, 1<<30), true},
	} {
		st, b := x.call(true, fsapi.Cred{}, y.proc, y.args)
		if st != 0 || len(b) < 5<<10 || x.relay.Failed() {
			t.Fatalf("procedure %d: %d, %d bytes, over %v", y.proc, st, len(b), x.relay.Failed())
		}
		if y.data {
			if _, data := readIn(b); len(data) != 16<<10 {
				t.Fatalf("READ gave %d bytes", len(data))
			}
		}
	}
}

// The answer to a change says nothing about the object that it changed: a client
// would take that for its own work, and another node's change can be in it.
func TestLabMountChangesCarryNoAttributes(t *testing.T) {
	x := newReviewNFS(t, 91009)
	file := x.nfsFile("file", 0o644)
	st, body := x.call(true, fsapi.Cred{}, revWrite, reviewWrite(file, 0, []byte("x")))
	if st != 0 || binary.BigEndian.Uint64(body) != 0 {
		t.Fatalf("WRITE: %d, wcc_data %x", st, body[:8])
	}
	st, body = x.call(true, fsapi.Cred{}, revCreate, reviewCreate(x.rootH, "other", 1, 0o644))
	if n := len(body); st != 0 || n < 8 || binary.BigEndian.Uint64(body[n-8:]) != 0 {
		t.Fatalf("CREATE: %d, wcc_data of the directory in %x", st, body)
	}
	st, body = x.call(true, fsapi.Cred{}, revRemove, (&reviewArgs{}).op(x.rootH).op([]byte("file")))
	if st != 0 || len(body) != 8 || binary.BigEndian.Uint64(body) != 0 {
		t.Fatalf("REMOVE: %d, wcc_data of the directory %x", st, body)
	}
}

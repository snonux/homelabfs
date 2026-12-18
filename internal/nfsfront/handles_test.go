package nfsfront

import (
	"bytes"
	"context"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// nfs4Direct runs one command on the real service, bypassing the front end, as
// another client of the same volume would (a FUSE user, or another guest).
func nfs4Direct(t *testing.T, r *rig, cmd fsapi.Command) fsapi.Result {
	t.Helper()
	cmd.Mount = r.vol.Info.Volume
	if cmd.Operation == fsapi.RenameOp || cmd.Operation == fsapi.LinkOp {
		cmd.DestinationMount = r.vol.Info.Volume
	}
	cred := fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	req := fsapi.NewRequest(cred)
	ctx := context.Background()
	if err := r.vol.Service.Dispatch(ctx, req, cmd); err != nil {
		t.Fatal(cmd.Operation, err)
	}
	res, err := req.Completion().Wait(ctx)
	if err != nil || res.Code != fsapi.OK {
		t.Fatal(cmd.Operation, err, res.Code)
	}
	return res
}

func nfs4ObjectOf(t *testing.T, fh []byte) fsapi.ObjectID {
	t.Helper()
	if len(fh) != handleSize {
		t.Fatal("handle size", len(fh))
	}
	var id fsapi.ObjectID
	copy(id.Home[:], fh[4:20])
	copy(id.Allocation[:], fh[20:])
	return id
}

// TestHandleNamesVolumeAndObjectOnly pins the handle layout: magic, the
// volume (the object's home), and the random allocation, which names
// the object incarnation. No node, server instance, session, connection or
// credential is in it: two server instances, two connections and two users
// see the same bytes, and a rename keeps them.
func TestHandleNamesVolumeAndObjectOnly(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "a", createGuarded, 0o644)
	id := nfs4ObjectOf(t, fh)
	want := append(append([]byte("HFS\x01"), r.vol.Info.Volume[:]...), id.Allocation[:]...)
	if !bytes.Equal(fh, want) || id.Home != r.vol.Info.Volume {
		t.Fatalf("handle layout %x", fh)
	}
	other := r.dial()
	other.cred = fsapi.Cred{UID: c.cred.UID, GID: c.cred.GID, Groups: []uint32{7, 8}}
	if st, got := other.lookup(root, "a"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("handle differs per connection or credential", st)
	}
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.RenameOp, Parent: r.vol.Info.Root, Name: "a", Destination: r.vol.Info.Root, NewName: "b"})
	if st, got := c.lookup(root, "b"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("handle changed by rename", st)
	}
	if st, _ := c.nfs(procGetattr, fhArgs(fh).b); st != nfs3OK {
		t.Fatal("GETATTR after rename", st)
	}
	r.restart()
	c = r.dial()
	if got := c.mnt("/"); !bytes.Equal(got, root) {
		t.Fatal("root handle changed by restart")
	}
	if st, got := c.lookup(root, "b"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("handle changed by restart", st)
	}
}

// TestDeletedObjectAnswersStale: an object without names is gone for NFS,
// which holds no opens. The service may still keep it as an orphan until a
// reap, but no procedure answers through its handle, and a new object under
// the old name gets a new handle. Red first: GETATTR and READ answered
// NFS3_OK with the deleted file's data.
func TestDeletedObjectAnswersStale(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "gone", createGuarded, 0o644)
	if st, _, _, _ := c.write(fh, 0, []byte("old data"), stableFileSync); st != nfs3OK {
		t.Fatal(st)
	}
	dfh := deletedDir(t, r, c, root, "d")
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Unlink, Parent: r.vol.Info.Root, Name: "gone"})
	assertFileStale(t, c, fh)
	if st, _ := c.lookup(dfh, "x"); st != nfs3ErrStale {
		t.Fatal("LOOKUP in a deleted directory", st)
	}
	if st, _ := c.create(dfh, "x", createGuarded, 0o644); st != nfs3ErrStale {
		t.Fatal("CREATE in a deleted directory", st)
	}
	st, again := c.create(root, "gone", createGuarded, 0o644)
	if st != nfs3OK || bytes.Equal(again, fh) {
		t.Fatal("recreated name reuses the old handle", st)
	}
	if st, _ := c.nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrStale {
		t.Fatal("old handle after the name was reused", st)
	}
	if st, data, _ := c.read(again, 0, 64); st != nfs3OK || len(data) != 0 {
		t.Fatal("new file shows old data", st, data)
	}
}

// deletedDir creates directory name under root, looks it up over NFS and
// removes it directly in the service; it returns the stale handle.
func deletedDir(t *testing.T, r *rig, c *client, root []byte, name string) []byte {
	t.Helper()
	dir := nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Mkdir, Parent: r.vol.Info.Root, Name: name, Mode: 0o755}).Attr.Object
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Forget, Object: dir, Count: 1})
	st, dfh := c.lookup(root, name)
	if st != nfs3OK {
		t.Fatal("LOOKUP", name, st)
	}
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Rmdir, Parent: r.vol.Info.Root, Name: name})
	return dfh
}

// assertFileStale checks that every file procedure on fh answers STALE.
func assertFileStale(t *testing.T, c *client, fh []byte) {
	t.Helper()
	if st, _ := c.nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrStale {
		t.Fatal("GETATTR of a deleted file", st)
	}
	if st, data, _ := c.read(fh, 0, 64); st != nfs3ErrStale || data != nil {
		t.Fatal("READ of a deleted file", st, data)
	}
	if st, _, _, _ := c.write(fh, 0, []byte("x"), stableFileSync); st != nfs3ErrStale {
		t.Fatal("WRITE to a deleted file", st)
	}
	if st, _ := c.commit(fh); st != nfs3ErrStale {
		t.Fatal("COMMIT of a deleted file", st)
	}
	acc := fhArgs(fh)
	acc.uint32(access3Read)
	for _, p := range []struct {
		proc uint32
		args []byte
	}{{procAccess, acc.b}, {procFsinfo, fhArgs(fh).b}, {procPathconf, fhArgs(fh).b}, {procFsstat, fhArgs(fh).b}} {
		if st, _ := c.nfs(p.proc, p.args); st != nfs3ErrStale {
			t.Fatal("procedure on a deleted file", p.proc, st)
		}
	}
}

// TestSecondHandleOfRenameAndLinkStale: RENAME into a deleted directory and
// LINK into a deleted directory answer STALE, like a deleted first handle,
// and change nothing. Round 0 checked only the first handle.
func TestSecondHandleOfRenameAndLinkStale(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	dfh := deletedDir(t, r, c, root, "d")
	if st := c.rename(root, "f", dfh, "g"); st != nfs3ErrStale {
		t.Fatal("RENAME into a deleted directory", st)
	}
	if st, _ := c.link(fh, dfh, "g"); st != nfs3ErrStale {
		t.Fatal("LINK into a deleted directory", st)
	}
	if st, got := c.lookup(root, "f"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("the source changed", st)
	}
	if st, a := c.getattr(fh); st != nfs3OK || a.nlink != 1 {
		t.Fatal("link count changed", st, a.nlink)
	}
}

// TestForeignHandleAnswersStaleWithoutDispatch: a well-formed handle of
// another volume is stale here (RFC 1813: the handle is valid but not
// ours), and no command addressing a foreign object reaches the service.
// Red first: it answered NFS3ERR_BADHANDLE.
func TestForeignHandleAnswersStaleWithoutDispatch(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	c.mnt("/")
	foreign := r.vol.Info.Root
	foreign.Home[0] ^= 0xff
	fh := encodeHandle(foreign)
	if st, _ := c.nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrStale {
		t.Fatal("GETATTR of a foreign handle", st)
	}
	if st, _, _, _ := c.write(fh, 0, []byte("x"), stableFileSync); st != nfs3ErrStale {
		t.Fatal("WRITE to a foreign handle", st)
	}
	if st, _ := c.lookup(fh, "x"); st != nfs3ErrStale {
		t.Fatal("LOOKUP in a foreign handle", st)
	}
	if st, _ := c.create(fh, "x", createGuarded, 0o644); st != nfs3ErrStale {
		t.Fatal("CREATE in a foreign handle", st)
	}
	for _, cmd := range g.commands() {
		for _, id := range []fsapi.ObjectID{cmd.Object, cmd.Parent, cmd.Destination} {
			if id.Valid() && id.Home != r.vol.Info.Volume {
				t.Fatal("foreign object reached the service", cmd.Operation)
			}
		}
	}
	if st, _ := c.nfs(procGetattr, fhArgs([]byte("short")).b); st != nfs3ErrBadHandle {
		t.Fatal("malformed handle", st)
	}
}

// TestNoServerReferenceOutlivesItsRule: NFS has no opens, so every open
// handle the front end takes is released inside the same call, and every
// lookup reference is either forgotten in its call or kept in the
// reference table (one per object, task 265), which forgets them all when
// the server closes. Otherwise a deleted file would stay pinned.
func TestNoServerReferenceOutlivesItsRule(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	c.create(root, "f", createUnchecked, 0o644)
	c.write(fh, 0, []byte("data"), 0)
	c.read(fh, 0, 4)
	c.lookup(root, "f")
	c.lookup(root, "missing")
	c.commit(fh)
	var lookups, forgets, opens, releases uint64
	count := func() {
		lookups, forgets, opens, releases = 0, 0, 0, 0
		for _, cmd := range g.commands() {
			switch cmd.Operation {
			case fsapi.Lookup, fsapi.Create:
				lookups++
			case fsapi.Forget:
				forgets += cmd.Count
			}
			switch cmd.Operation {
			case fsapi.Open, fsapi.Create:
				opens++
			case fsapi.Release:
				releases++
			}
		}
	}
	count()
	// The failed lookup of "missing" acquired nothing; "f" is kept once,
	// with its read and write handles cached (task h55).
	if held := r.srv.HeldReferences(); lookups-1 != forgets+1 || held != 1 || opens != releases+2 || r.srv.CachedHandles() != 2 {
		t.Fatalf("references kept: lookups %d forgets %d held %d opens %d releases %d", lookups, forgets, held, opens, releases)
	}
	r.stop()
	count()
	if lookups-1 != forgets || opens != releases {
		t.Fatalf("references kept after Close: lookups %d forgets %d opens %d releases %d", lookups, forgets, opens, releases)
	}
}

// TestUnlinkDuringACallFinishesWithoutData: a READ that opened the file
// before another client unlinked it still releases its open, and answers
// STALE rather than data of a deleted object. The next call is STALE too.
func TestUnlinkDuringACallFinishesWithoutData(t *testing.T) {
	g := &opHold{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { g.inner = fs; return g })
	c := r.dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	c.write(fh, 0, []byte("secret"), stableFileSync)
	release := g.holdNext(t, fsapi.Read)
	type reply struct {
		st   uint32
		data []byte
	}
	got := make(chan reply, 1)
	go func() { st, data, _ := c.read(fh, 0, 64); got <- reply{st, data} }()
	g.waitHeld(t)
	nfs4Direct(t, r, fsapi.Command{Operation: fsapi.Unlink, Parent: r.vol.Info.Root, Name: "f"})
	release()
	if rep := <-got; rep.st != nfs3ErrStale || rep.data != nil {
		t.Fatal("READ across an unlink", rep.st, rep.data)
	}
	ops := g.commands()
	if n := slices.IndexFunc(ops, func(c fsapi.Command) bool { return c.Operation == fsapi.Release }); n < 0 {
		t.Fatal("open not released")
	}
	if st, _ := c.nfs(procGetattr, fhArgs(fh).b); st != nfs3ErrStale {
		t.Fatal("GETATTR after the unlink", st)
	}
}

// opHold wraps the real filesystem, records every dispatched command, and
// can hold the next dispatch of one operation until released.
type opHold struct {
	inner fsapi.Filesystem
	mu    sync.Mutex
	cmds  []fsapi.Command
	op    fsapi.Operation
	gate  chan struct{}
	held  chan struct{}
}

func (g *opHold) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	g.mu.Lock()
	g.cmds = append(g.cmds, c)
	var wait chan struct{}
	if g.gate != nil && c.Operation == g.op {
		wait, g.op = g.gate, 0
		g.held <- struct{}{}
	}
	g.mu.Unlock()
	if wait != nil {
		<-wait
	}
	return g.inner.Dispatch(ctx, r, c)
}

// holdNext holds the next dispatch of op; the returned func releases it
// and may run more than once. It is also released at cleanup, before the
// rig stops, so a failed test does not wait forever on a held call.
func (g *opHold) holdNext(t *testing.T, op fsapi.Operation) func() {
	g.mu.Lock()
	defer g.mu.Unlock()
	gate := make(chan struct{})
	g.op, g.gate, g.held, g.cmds = op, gate, make(chan struct{}, 1), nil
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	t.Cleanup(release)
	return release
}

func (g *opHold) waitHeld(t *testing.T) {
	t.Helper()
	g.mu.Lock()
	held := g.held
	g.mu.Unlock()
	select {
	case <-held:
	case <-time.After(10 * time.Second):
		t.Fatal("operation never dispatched")
	}
}

func (g *opHold) commands() []fsapi.Command {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.cmds)
}

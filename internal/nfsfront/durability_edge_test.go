package nfsfront

import (
	"bytes"
	"net/netip"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Review 1 of 655: failure paths the first tests did not reach.

// TestExclusiveRetryCommitsBeforeOK: a retransmitted EXCLUSIVE CREATE that
// finds its own file (its first execution may have answered IO after a
// failed commit) commits the file and the directory before NFS3_OK, and a
// failed commit there is never answered NFS3_OK.
func TestExclusiveRetryCommitsBeforeOK(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	v := [8]byte{9, 8, 7, 6, 5, 4, 3, 2}
	st, fh, _ := c.createExclusive(root, "x", v)
	mustOK(t, st, "EXCLUSIVE CREATE")
	g.reset()
	st, again, _ := c.createExclusive(root, "x", v)
	if st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("retried EXCLUSIVE CREATE", st)
	}
	s := g.syncs()
	if len(s) != 2 || s[0].Durability != fsapi.FileDurability || s[1].Durability != fsapi.DirectoryDurability || s[1].Object != r.vol.Info.Root {
		t.Fatal("retried EXCLUSIVE CREATE commits", s)
	}
	g.mu.Lock()
	g.failSync = true
	g.mu.Unlock()
	if st, _, _ := c.createExclusive(root, "x", v); st != nfs3ErrIO {
		t.Fatal("retried EXCLUSIVE CREATE with a failed commit", st)
	}
}

// TestExclusiveCreateWithoutAttributesIsIO: a Create that returns no
// attributes, or a file without the verifier it was given, is answered
// NFS3ERR_IO: the retransmission would not find that file to be its own.
func TestExclusiveCreateWithoutAttributesIsIO(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	for name, change := range map[string]func(*fsapi.Attr) *fsapi.Attr{
		"none":  func(*fsapi.Attr) *fsapi.Attr { return nil },
		"atime": func(a *fsapi.Attr) *fsapi.Attr { b := *a; b.Atime = a.Ctime; return &b },
		"mtime": func(a *fsapi.Attr) *fsapi.Attr { b := *a; b.Mtime = a.Ctime; return &b },
	} {
		g.mu.Lock()
		g.created = change
		g.mu.Unlock()
		if st, _, _ := c.createExclusive(root, name, [8]byte{1}); st != nfs3ErrIO {
			t.Error("EXCLUSIVE CREATE with other attributes:", name, st)
		}
	}
}

// TestRenameSecondCommitFailure: RENAME across directories answers
// NFS3ERR_IO when only the target directory's commit fails.
func TestRenameSecondCommitFailure(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	st, a := c.mkdir(root, "a", 0o755)
	mustOK(t, st, "MKDIR a")
	st, b := c.mkdir(root, "b", 0o755)
	mustOK(t, st, "MKDIR b")
	st, _ = c.create(a, "f", createGuarded, 0o644)
	mustOK(t, st, "CREATE")
	bid, ok := r.srv.decodeHandle(b)
	if !ok {
		t.Fatal("handle of b")
	}
	g.mu.Lock()
	g.failSyncOn = bid
	g.mu.Unlock()
	if st := c.rename(a, "f", b, "g"); st != nfs3ErrIO {
		t.Fatal("RENAME with a failed commit of the target directory", st)
	}
}

// TestJukeboxRepliesAreNotCached: a call answered NFS3ERR_JUKEBOX (the
// service was unavailable) runs again when the client retransmits it with
// the same xid, instead of getting the cached JUKEBOX.
func TestJukeboxRepliesAreNotCached(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	g.mu.Lock()
	g.failOp, g.failErr, g.failN = fsapi.Create, fsapi.Unavailable, 1
	g.mu.Unlock()
	if st, _ := c.create(root, "f", createGuarded, 0o644); st != nfs3ErrJukebox {
		t.Fatal("CREATE while the service is unavailable", st)
	}
	g.reset()
	again := r.dial()
	again.sameXID(c)
	if st, _ := again.create(root, "f", createGuarded, 0o644); st != nfs3OK {
		t.Fatal("retransmitted CREATE after JUKEBOX", st)
	}
	if ops := g.changes(); len(ops) == 0 || ops[0] != fsapi.Create {
		t.Fatal("the retransmission did not run again", ops)
	}
}

// TestDuplicateKeySeparatesEachField: the client address, the uid, the gid
// and the groups each make a different cache key on their own, so two
// clients (or users) with equal xid, arguments and other credentials never
// share a reply (cross-client poisoning).
func TestDuplicateKeySeparatesEachField(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	args := []byte("remove f")
	base := func() *call {
		return &call{xid: 7, prog: progNFS, vers: versNFS, proc: procRemove, cred: fsapi.Cred{UID: 1000, GID: 1000, Groups: []uint32{10}}}
	}
	k := newDRCKey(a, 0, base(), args)
	if newDRCKey(a, 0, base(), args) != k {
		t.Fatal("equal calls must have equal keys")
	}
	if newDRCKey(netip.MustParseAddr("192.0.2.2"), 0, base(), args) == k {
		t.Fatal("another client address has the same key")
	}
	if newDRCKey(netip.MustParseAddr("::ffff:192.0.2.1"), 0, base(), args) != k {
		t.Fatal("the IPv4-mapped form of the same address must have the same key")
	}
	uid := base()
	uid.cred.UID++
	if newDRCKey(a, 0, uid, args) == k {
		t.Fatal("another uid alone has the same key")
	}
	gid := base()
	gid.cred.GID++
	if newDRCKey(a, 0, gid, args) == k {
		t.Fatal("another gid alone has the same key")
	}
	groups := base()
	groups.cred.Groups = []uint32{11}
	if newDRCKey(a, 0, groups, args) == k {
		t.Fatal("other groups alone have the same key")
	}
}

// TestExclusiveFileSyncFailureAloneIsIO (655 review round 2, M16): only the
// new file's FileDurability Sync fails (failSyncOn, the file's id); the
// directory Sync still succeeds. The id is known only once the file exists,
// so the first EXCLUSIVE CREATE succeeds and the two retries with the same
// verifier, each a new call that commits again, must both answer
// NFS3ERR_IO, never NFS3_OK through the directory Sync alone.
func TestExclusiveFileSyncFailureAloneIsIO(t *testing.T) {
	r, g := newRecorderRig(t)
	c := r.dial()
	root := c.mnt("/")
	v := [8]byte{1, 6, 1, 6}
	st, fh, _ := c.createExclusive(root, "x", v)
	mustOK(t, st, "EXCLUSIVE CREATE")
	id, ok := r.srv.decodeHandle(fh)
	if !ok {
		t.Fatal("handle of x")
	}
	g.mu.Lock()
	g.failSyncOn = id
	g.mu.Unlock()
	for _, which := range []string{"first call", "retry"} {
		if st, _, _ := c.createExclusive(root, "x", v); st != nfs3ErrIO {
			t.Fatal("EXCLUSIVE CREATE whose file Sync alone failed,", which, st)
		}
	}
}

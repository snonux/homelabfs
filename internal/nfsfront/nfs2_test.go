package nfsfront

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// NFS2 (task 555): namespace and attribute procedures against a real
// fsservice volume.

func TestMkdirAndRmdir(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	st, d := c.mkdir(root, "d", 0o750)
	if st != nfs3OK {
		t.Fatal("MKDIR", st)
	}
	if st, a := c.getattr(d); st != nfs3OK || a.kind != nf3Dir || a.mode != 0o750 {
		t.Fatal("GETATTR of the new directory", st, a)
	}
	if st, got := c.lookup(root, "d"); st != nfs3OK || !bytes.Equal(got, d) {
		t.Fatal("LOOKUP of the new directory", st)
	}
	if st, _ := c.mkdir(root, "d", 0o750); st != nfs3ErrExist {
		t.Fatal("MKDIR of an existing name", st)
	}
	if st, _ := c.create(d, "f", createGuarded, 0o644); st != nfs3OK {
		t.Fatal("CREATE in the new directory", st)
	}
	if st := c.dirop(procRmdir, root, "d"); st != nfs3ErrNotEmpty {
		t.Fatal("RMDIR of a non-empty directory", st)
	}
	if st := c.dirop(procRmdir, d, "f"); st != nfs3ErrNotDir {
		t.Fatal("RMDIR of a file", st)
	}
	if st := c.dirop(procRemove, root, "d"); st == nfs3OK {
		t.Fatal("REMOVE of a directory succeeded")
	}
	if st := c.dirop(procRemove, d, "f"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if st := c.dirop(procRmdir, root, "d"); st != nfs3OK {
		t.Fatal("RMDIR", st)
	}
	// The service keeps a removed object until reclamation (handles stay
	// valid, as for an open unlinked file); the name is gone.
	if st, _ := c.lookup(root, "d"); st != nfs3ErrNoEnt {
		t.Fatal("LOOKUP of a removed directory", st)
	}
	if st := c.dirop(procRmdir, root, "d"); st != nfs3ErrNoEnt {
		t.Fatal("RMDIR of a missing name", st)
	}
	for _, name := range []string{".", ".."} {
		if st, _ := c.mkdir(root, name, 0o755); st == nfs3OK {
			t.Fatalf("MKDIR %q succeeded", name)
		}
		if st := c.dirop(procRmdir, root, name); st == nfs3OK {
			t.Fatalf("RMDIR %q succeeded", name)
		}
	}
}

func TestLinkRenameAndRemove(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	_, sub := c.mkdir(root, "sub", 0o755)
	_, fh := c.create(root, "a", createGuarded, 0o644)
	if st, a := c.link(fh, sub, "b"); st != nfs3OK || a.nlink != 2 {
		t.Fatal("LINK", st, a)
	}
	if st, _ := c.link(fh, sub, "b"); st != nfs3ErrExist {
		t.Fatal("LINK onto an existing name", st)
	}
	if st, _ := c.link(sub, root, "dirlink"); st == nfs3OK {
		t.Fatal("LINK of a directory succeeded")
	}
	if st := c.rename(root, "a", sub, "c"); st != nfs3OK {
		t.Fatal("RENAME across directories", st)
	}
	if st, _ := c.lookup(root, "a"); st != nfs3ErrNoEnt {
		t.Fatal("old name after RENAME", st)
	}
	if st, got := c.lookup(sub, "c"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("RENAME must keep the file handle", st)
	}
	// Renaming over an existing name replaces it.
	if st := c.rename(sub, "c", sub, "b"); st != nfs3OK {
		t.Fatal("RENAME onto a link of the same file", st)
	}
	_, other := c.create(root, "other", createGuarded, 0o644)
	if st := c.rename(root, "other", sub, "b"); st != nfs3OK {
		t.Fatal("RENAME replacing a file", st)
	}
	if st, got := c.lookup(sub, "b"); st != nfs3OK || !bytes.Equal(got, other) {
		t.Fatal("replaced name", st)
	}
	if st := c.rename(root, "missing", sub, "x"); st != nfs3ErrNoEnt {
		t.Fatal("RENAME of a missing name", st)
	}
	if st := c.rename(root, "sub", sub, "inside"); st == nfs3OK {
		t.Fatal("RENAME of a directory into itself succeeded")
	}
	if st := c.dirop(procRemove, sub, "b"); st != nfs3OK {
		t.Fatal("REMOVE", st)
	}
	if st := c.dirop(procRemove, sub, "b"); st != nfs3ErrNoEnt {
		t.Fatal("REMOVE of a missing name", st)
	}
}

func TestSymlinkAndReadlink(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	text := "../some where/\x01target"
	st, fh, a := c.symlink(root, "l", text)
	if st != nfs3OK || a.kind != nf3Lnk || a.size != uint64(len(text)) {
		t.Fatal("SYMLINK", st, a)
	}
	if st, got := c.readlink(fh); st != nfs3OK || got != text {
		t.Fatalf("READLINK %d %q", st, got)
	}
	if st, got := c.lookup(root, "l"); st != nfs3OK || !bytes.Equal(got, fh) {
		t.Fatal("LOOKUP of a symlink", st)
	}
	_, file := c.create(root, "f", createGuarded, 0o644)
	if st, _ := c.readlink(file); st != nfs3ErrInval {
		t.Fatal("READLINK of a regular file", st)
	}
	if st, _, _ := c.symlink(root, "l", "x"); st != nfs3ErrExist {
		t.Fatal("SYMLINK onto an existing name", st)
	}
	if st, _, _ := c.symlink(root, "long", strings.Repeat("p", pathLimit+1)); st != nfs3ErrNameLong {
		t.Fatal("over-long symlink text", st)
	}
	if st, _, _ := c.symlink(root, "max", strings.Repeat("p", pathLimit)); st != nfs3OK {
		t.Fatal("symlink text at the limit", st)
	}
	if st := c.dirop(procRemove, root, "l"); st != nfs3OK {
		t.Fatal("REMOVE of a symlink", st)
	}
}

func TestMknodStaysUnsupported(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	e := diropArgs(root, "fifo")
	e.uint32(7) // NF3FIFO
	sattr{}.encode(e)
	st, d := c.nfs(procMknod, e.b)
	if st != nfs3ErrNotSupp || !slices.Equal(d.b, make([]byte, 8)) {
		t.Fatal("MKNOD", st, d.b)
	}
}

// cleanupFault fails Forget and Release dispatches with err once armed.
type cleanupFault struct {
	inner fsapi.Filesystem
	mu    sync.Mutex
	err   error
}

func (f *cleanupFault) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	f.mu.Lock()
	err := f.err
	f.mu.Unlock()
	if (c.Operation == fsapi.Forget || c.Operation == fsapi.Release) && err != nil {
		return err
	}
	return f.inner.Dispatch(ctx, r, c)
}

func (f *cleanupFault) arm(err error) { f.mu.Lock(); f.err = err; f.mu.Unlock() }

// From the 455 review: CREATE used to answer an error when dropping its
// references failed after a successful Create, and a GUARDED retry then
// saw EXIST for the file this call made. Since task 265 a creation keeps
// its lookup reference (refs.go); it drops its open handle, and forgets a
// lookup reference the table already holds.
func TestCreateAnswersCreatedWhenCleanupFails(t *testing.T) {
	f := &cleanupFault{}
	r := newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { f.inner = fs; return f })
	c := r.dial()
	root := c.mnt("/")
	f.arm(fsapi.IO)
	st, fh := c.create(root, "f", createGuarded, 0o644)
	if st != nfs3OK || fh == nil {
		t.Fatal("CREATE with a failed Release", st)
	}
	if st, again := c.create(root, "f", createUnchecked, 0o644); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("UNCHECKED CREATE with a failed Release and Forget", st)
	}
	if st, _ := c.mkdir(root, "d", 0o755); st != nfs3OK {
		t.Fatal("MKDIR while drops fail", st)
	}
	if n := r.srv.LeakedReferences(); n != 2 {
		t.Fatal("leaked references", n)
	}
	// Not serving: no success is sent; the client retries later.
	f.arm(fsapi.Unavailable)
	if st, _ := c.create(root, "g", createUnchecked, 0o644); st != nfs3ErrJukebox {
		t.Fatal("CREATE with a not-serving Release", st)
	}
	f.arm(nil)
	if st, _ := c.create(root, "g", createUnchecked, 0o644); st != nfs3OK {
		t.Fatal("UNCHECKED retry", st)
	}
}

func TestExclusiveCreate(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	verf := [8]byte{0, 0, 0, 1, 0x7f, 0, 0, 2}
	st, fh, a := c.createExclusive(root, "x", verf)
	if st != nfs3OK || a.kind != nf3Reg || a.mode != 0o600 {
		t.Fatal("EXCLUSIVE CREATE", st, a)
	}
	if a.atime != [2]uint32{1, 0} || a.mtime != [2]uint32{0x7f000002, 0} {
		t.Fatal("verifier not stored in atime and mtime", a.atime, a.mtime)
	}
	if st, again, _ := c.createExclusive(root, "x", verf); st != nfs3OK || !bytes.Equal(again, fh) {
		t.Fatal("EXCLUSIVE retry with the same verifier", st)
	}
	if st, _, _ := c.createExclusive(root, "x", [8]byte{9}); st != nfs3ErrExist {
		t.Fatal("EXCLUSIVE CREATE with another verifier", st)
	}
	_, _ = c.mkdir(root, "d", 0o755)
	if st, _, _ := c.createExclusive(root, "d", [8]byte{}); st != nfs3ErrExist {
		t.Fatal("EXCLUSIVE CREATE over a directory", st)
	}
	// The client then sets the real attributes.
	if st, post := c.setattr(fh, sattr{mode: u32(0o644), mtimeNow: true}, nil); st != nfs3OK || post.mode != 0o644 {
		t.Fatal("SETATTR after EXCLUSIVE CREATE", st, post)
	}
}

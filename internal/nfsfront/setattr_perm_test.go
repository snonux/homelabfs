package nfsfront

import (
	"context"
	"sync"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// refusing answers every Setattr with one refusal that is not the permission
// policy's: at admission (err), or in the reply (result).
type refusing struct {
	fsapi.Filesystem
	mu     sync.Mutex
	err    error
	result fsapi.Result
}

func (f *refusing) set(err error, result fsapi.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err, f.result = err, result
}

func (f *refusing) Dispatch(ctx context.Context, r *fsapi.Request, c fsapi.Command) error {
	f.mu.Lock()
	err, result := f.err, f.result
	f.mu.Unlock()
	switch {
	case c.Operation != fsapi.Setattr || err == nil && result.Code == fsapi.OK:
		return f.Filesystem.Dispatch(ctx, r, c)
	case err != nil:
		return err
	}
	return r.Completion().Complete(result)
}

// permRig: closed (0600) and open (0666) are files of uid 5000 whose group is
// the root directory's, of which nobody here is a member.
type permRig struct {
	owner, stranger    *client
	root, closed, open []byte
}

func newPermRig(t *testing.T, r *rig) permRig {
	t.Helper()
	admin := r.dial()
	p := permRig{owner: r.dial(), stranger: r.dial(), root: admin.mnt("/")}
	if st, _ := admin.setattr(p.root, sattr{mode: u32(0o777)}, nil); st != nfs3OK {
		t.Fatal("chmod of the root by its owner", st)
	}
	p.owner.cred = fsapi.Cred{UID: 5000, GID: 5000}
	p.stranger.cred = fsapi.Cred{UID: 7000, GID: 7000}
	for name, fh := range map[string]*[]byte{"closed": &p.closed, "open": &p.open} {
		mode := uint32(0o600)
		if name == "open" {
			mode = 0o666
		}
		st, h := p.owner.create(p.root, name, createGuarded, mode)
		if st != nfs3OK {
			t.Fatal("CREATE", name, st)
		}
		*fh = h
	}
	return p
}

// TestSetattrOwnershipRefusalIsPERM (task 1c5): chmod, chown and utimes that
// only the owner or root may do answer NFS3ERR_PERM, so the guest reports
// EPERM as a local filesystem does. What write access decides stays ACCES.
func TestSetattrOwnershipRefusalIsPERM(t *testing.T) {
	p := newPermRig(t, newRig(t, nil))
	_, attr := p.owner.getattr(p.closed)
	times := &[2]uint32{100, 5}
	for _, c := range []struct {
		name string
		by   *client
		fh   []byte
		set  sattr
		want uint32
	}{
		{"chmod by a stranger", p.stranger, p.closed, sattr{mode: u32(0o666)}, nfs3ErrPerm},
		{"chmod by a stranger with write access", p.stranger, p.open, sattr{mode: u32(0o600)}, nfs3ErrPerm},
		{"chmod of a directory by a stranger", p.stranger, p.root, sattr{mode: u32(0o700)}, nfs3ErrPerm},
		{"chmod with times now by a stranger", p.stranger, p.closed, sattr{mode: u32(0o666), mtimeNow: true}, nfs3ErrPerm},
		{"setgid by the owner outside the group", p.owner, p.closed, sattr{mode: u32(0o2600)}, nfs3ErrPerm},
		{"sticky file by the owner", p.owner, p.closed, sattr{mode: u32(0o1600)}, nfs3ErrPerm},
		{"chown by the owner", p.owner, p.closed, sattr{uid: u32(7000)}, nfs3ErrPerm},
		{"chgrp by the owner to a foreign group", p.owner, p.closed, sattr{gid: u32(7000)}, nfs3ErrPerm},
		{"chown by a stranger", p.stranger, p.open, sattr{uid: u32(7000)}, nfs3ErrPerm},
		{"chgrp by a stranger", p.stranger, p.open, sattr{gid: u32(7000)}, nfs3ErrPerm},
		{"client times by a stranger", p.stranger, p.closed, sattr{atime: times, mtime: times}, nfs3ErrPerm},
		{"client times by a stranger with write access", p.stranger, p.open, sattr{mtime: times}, nfs3ErrPerm},
		{"times now without write access", p.stranger, p.closed, sattr{mtimeNow: true}, nfs3ErrAcces},
		{"size without write access", p.stranger, p.closed, sattr{size: u64(0)}, nfs3ErrAcces},
		{"size and client times without write access", p.stranger, p.closed, sattr{size: u64(0), mtime: times}, nfs3ErrAcces},
		{"times now with write access", p.stranger, p.open, sattr{mtimeNow: true}, nfs3OK},
		{"size with write access", p.stranger, p.open, sattr{size: u64(3)}, nfs3OK},
	} {
		if st, _ := c.by.setattr(c.fh, c.set, nil); st != c.want {
			t.Errorf("%s: %d, want %d", c.name, st, c.want)
		}
	}
	if st, _ := p.stranger.setattr(p.closed, sattr{mode: u32(0o666)}, &attr.ctime); st != nfs3ErrPerm {
		t.Errorf("chmod by a stranger with a matching guard: %d, want PERM", st)
	}
	if st, now := p.owner.getattr(p.closed); st != nfs3OK || now != attr {
		t.Errorf("a refused SETATTR changed the file: %d %+v, was %+v", st, now, attr)
	}
}

// Other refusals of a Setattr, and refusals of other procedures, keep their
// status: Permission from a view or an authority is not the owner rule.
func TestOtherRefusalsKeepTheirStatus(t *testing.T) {
	f := &refusing{}
	p := newPermRig(t, newRig(t, func(fs fsapi.Filesystem) fsapi.Filesystem { f.Filesystem = fs; return f }))
	for code, want := range map[fsapi.Errno]uint32{
		fsapi.Permission: nfs3ErrAcces,
		fsapi.ReadOnlyFS: nfs3ErrROFS,
		fsapi.Stale:      nfs3ErrStale,
		fsapi.NotFound:   nfs3ErrStale,
		fsapi.IO:         nfs3ErrIO,
	} {
		f.set(code, fsapi.Result{})
		if st, _ := p.stranger.setattr(p.closed, sattr{mode: u32(0o666)}, nil); st != want {
			t.Errorf("%v at admission: %d, want %d", code, st, want)
		}
		f.set(nil, fsapi.Result{Code: code})
		if st, _ := p.stranger.setattr(p.closed, sattr{mode: u32(0o666)}, nil); st != want {
			t.Errorf("%v in the reply: %d, want %d", code, st, want)
		}
		f.set(nil, fsapi.Result{})
	}
	_, link, _ := p.owner.symlink(p.root, "link", "closed")
	if st, _ := p.owner.setattr(link, sattr{mode: u32(0o600)}, nil); st != nfs3ErrNotSupp {
		t.Errorf("chmod of a symlink: %d, want NOTSUPP", st)
	}
	if st, _, _, _ := p.stranger.write(p.closed, 0, []byte("x"), stableFileSync); st != nfs3ErrAcces {
		t.Errorf("WRITE without access: %d, want ACCES", st)
	}
	sticky := func(st uint32, what string) {
		t.Helper()
		if st != nfs3ErrAcces {
			t.Errorf("%s in a sticky directory: %d, want ACCES", what, st)
		}
	}
	_, dir := p.owner.mkdir(p.root, "sticky", 0o755)
	if st, _ := p.owner.setattr(dir, sattr{mode: u32(0o1777)}, nil); st != nfs3OK {
		t.Fatal("sticky directory", st)
	}
	p.owner.create(dir, "x", createGuarded, 0o644)
	sticky(p.stranger.dirop(procRemove, dir, "x"), "REMOVE")
	sticky(p.stranger.rename(dir, "x", dir, "y"), "RENAME")
}

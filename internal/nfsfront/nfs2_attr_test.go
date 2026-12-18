package nfsfront

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

func TestSetattrModeTimesAndSize(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	c.write(fh, 0, []byte("0123456789"), stableFileSync)
	if st, a := c.setattr(fh, sattr{mode: u32(0o4751)}, nil); st != nfs3OK || a.mode != 0o4751 {
		t.Fatal("SETATTR mode", st, a)
	}
	if st, a := c.setattr(fh, sattr{atime: &[2]uint32{100, 5}, mtime: &[2]uint32{200, 6}}, nil); st != nfs3OK || a.atime != [2]uint32{100, 5} || a.mtime != [2]uint32{200, 6} {
		t.Fatal("SETATTR client times", st, a)
	}
	if st, a := c.setattr(fh, sattr{mtimeNow: true}, nil); st != nfs3OK || a.mtime[0] <= 200 {
		t.Fatal("SETATTR server mtime", st, a)
	}
	if st, a := c.setattr(fh, sattr{size: u64(4)}, nil); st != nfs3OK || a.size != 4 {
		t.Fatal("SETATTR truncate", st, a)
	}
	if st, data, _ := c.read(fh, 0, 100); st != nfs3OK || string(data) != "0123" {
		t.Fatalf("READ after truncate %d %q", st, data)
	}
	if st, a := c.setattr(fh, sattr{size: u64(8), mtimeNow: true}, nil); st != nfs3OK || a.size != 8 {
		t.Fatal("SETATTR extend", st, a)
	}
	if st, data, _ := c.read(fh, 0, 100); st != nfs3OK || !bytes.Equal(data, []byte("0123\x00\x00\x00\x00")) {
		t.Fatalf("READ after extend %d %q", st, data)
	}
	if st, a := c.setattr(fh, sattr{}, nil); st != nfs3OK || a.size != 8 {
		t.Fatal("empty SETATTR", st, a)
	}
	// Refused before any effect. Compare with the attributes read here, not
	// with 0o4751: as a non-root user the backend clears set-uid on truncate
	// (a kernel rule), so the mode at this point depends on who runs the test.
	_, before := c.getattr(fh)
	if st, _ := c.setattr(fh, sattr{size: u64(0), mode: u32(0o600)}, nil); st != nfs3ErrNotSupp {
		t.Fatal("size with mode", st)
	}
	if st, _ := c.setattr(fh, sattr{size: u64(1 << 63)}, nil); st != nfs3ErrFBig {
		t.Fatal("size beyond int64", st)
	}
	if st, _ := c.setattr(fh, sattr{mtime: &[2]uint32{1, 1_000_000_000}}, nil); st != nfs3ErrInval {
		t.Fatal("nanoseconds out of range", st)
	}
	if st, a := c.getattr(fh); st != nfs3OK || a.size != 8 || a.mode != before.mode {
		t.Fatal("a refused SETATTR changed the file", st, a)
	}
	if st, _ := c.setattr(root, sattr{size: u64(0)}, nil); st == nfs3OK {
		t.Fatal("truncating a directory succeeded")
	}
}

func TestSetattrGuard(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	_, fh := c.create(root, "f", createGuarded, 0o644)
	_, a := c.getattr(fh)
	stale := a.ctime
	stale[1]++
	if st, post := c.setattr(fh, sattr{mode: u32(0o600)}, &stale); st != nfs3ErrNotSync || post.mode != 0o644 {
		t.Fatal("SETATTR with a mismatched guard", st, post)
	}
	if st, post := c.setattr(fh, sattr{mode: u32(0o600)}, &a.ctime); st != nfs3OK || post.mode != 0o600 {
		t.Fatal("SETATTR with a matching guard", st, post)
	}
}

// TestPermissionsAreEnforcedByTheService checks owner, group (through the
// AUTH_SYS supplementary groups) and other access for the new procedures.
func TestPermissionsAreEnforcedByTheService(t *testing.T) {
	r := newRig(t, nil)
	admin := r.dial() // the euid owns the root; open it for the users below
	root := admin.mnt("/")
	if st, _ := admin.setattr(root, sattr{mode: u32(0o777)}, nil); st != nfs3OK {
		t.Fatal("chmod of the root by its owner", st)
	}
	const group = 4242
	owner := r.dial() // synthetic non-root users, whatever the test's euid
	owner.cred = fsapi.Cred{UID: 5000, GID: 5000, Groups: []uint32{group}}
	_, shared := owner.mkdir(root, "shared", 0o770)
	if st, a := owner.setattr(shared, sattr{gid: u32(group)}, nil); st != nfs3OK || a.gid != group {
		t.Fatal("chgrp to a supplementary group", st, a)
	}
	_, fh := owner.create(shared, "f", createGuarded, 0o640)
	member := r.dial()
	member.cred = fsapi.Cred{UID: 6000, GID: 6000, Groups: []uint32{7, group}}
	stranger := r.dial()
	stranger.cred = fsapi.Cred{UID: 7000, GID: 7000}

	if st, _ := member.mkdir(shared, "m", 0o755); st != nfs3OK {
		t.Fatal("MKDIR by a group member", st)
	}
	if st := member.rename(shared, "m", shared, "m2"); st != nfs3OK {
		t.Fatal("RENAME by a group member", st)
	}
	if p := member.readdir(false, shared, 0, [8]byte{}, 4096); p.status != nfs3OK {
		t.Fatal("READDIR by a group member", p.status)
	}
	if st, _ := member.setattr(fh, sattr{mode: u32(0o777)}, nil); st == nfs3OK {
		t.Fatal("chmod by a non-owner succeeded")
	}
	if st, _ := owner.setattr(fh, sattr{uid: u32(member.cred.UID)}, nil); st == nfs3OK {
		t.Fatal("chown by a non-root owner succeeded")
	}
	strangerIsRefused(t, stranger, shared, fh)
	if st := member.dirop(procRmdir, shared, "m2"); st != nfs3OK {
		t.Fatal("RMDIR by a group member", st)
	}
}

// strangerIsRefused checks every new procedure as a user outside the
// 0770 directory's owner and group.
func strangerIsRefused(t *testing.T, stranger *client, shared, fh []byte) {
	t.Helper()
	root := stranger.mnt("/")
	for name, st := range map[string]uint32{
		"MKDIR":   first(stranger.mkdir(shared, "s", 0o755)),
		"SYMLINK": first3(stranger.symlink(shared, "s", "t")),
		"LINK":    first(stranger.link(fh, shared, "s")),
		"REMOVE":  stranger.dirop(procRemove, shared, "f"),
		"RMDIR":   stranger.dirop(procRmdir, shared, "m2"),
		"RENAME":  stranger.rename(shared, "f", root, "stolen"),
		"READDIR": stranger.readdir(false, shared, 0, [8]byte{}, 4096).status,
		"PLUS":    stranger.readdir(true, shared, 0, [8]byte{}, 4096).status,
		"SETATTR": first(stranger.setattr(fh, sattr{size: u64(0)}, nil)),
	} {
		if st != nfs3ErrAcces && st != nfs3ErrPerm {
			t.Errorf("%s by another user: %d, want ACCES or PERM", name, st)
		}
	}
}

const nfs3ErrPerm = 1

func first[T any](v uint32, _ T) uint32          { return v }
func first3[T, U any](v uint32, _ T, _ U) uint32 { return v }

func TestReaddirListsLargeDirectoryInPages(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	_, dir := c.mkdir(root, "big", 0o755)
	// 60 entries span several pages. More would mostly measure the core's
	// create cost, which grows with journal history (f55): 290 creates took
	// 142 s here and the 290th hit the 4 MiB budget (NOSPC, e55).
	var want []string
	for i := range 60 {
		name := fmt.Sprintf("file-%04d-%s", i, bytes.Repeat([]byte{'n'}, i%40))
		if st, _ := c.create(dir, name, createGuarded, 0o644); st != nfs3OK {
			t.Fatal("CREATE", i, st)
		}
		want = append(want, name)
	}
	for _, plus := range []bool{false, true} {
		got := c.list(plus, dir, 512+512*count(plus))
		names := make([]string, 0, len(got))
		for _, e := range got {
			names = append(names, e.name)
			if plus && (e.attr == nil || e.fh == nil || e.attr.fileid != e.fileid || e.attr.kind != nf3Reg) {
				t.Fatal("READDIRPLUS entry without matching attributes or handle", e.name)
			}
		}
		slices.Sort(names)
		if !slices.Equal(names, want) {
			t.Fatalf("plus=%v: listed %d names, want %d", plus, len(names), len(want))
		}
	}
	// Every page respects the client's count.
	p := c.readdir(false, dir, 0, [8]byte{}, 512)
	if p.size > 512 || p.eof || len(p.entries) == 0 {
		t.Fatal("page over count or empty", p.size, p.eof, len(p.entries))
	}
	pp := c.readdir(true, dir, 0, [8]byte{}, 2048)
	if pp.size > 2048 || len(pp.entries) == 0 {
		t.Fatal("READDIRPLUS page over maxcount or empty", pp.size)
	}
	_, fh := c.lookup(dir, pp.entries[0].name)
	if !bytes.Equal(fh, pp.entries[0].fh) {
		t.Fatal("READDIRPLUS handle differs from LOOKUP")
	}
}

func TestReaddirCookies(t *testing.T) {
	c := newRig(t, nil).dial()
	root := c.mnt("/")
	for _, n := range []string{"a", "b", "c", "d"} {
		c.create(root, n, createGuarded, 0o644)
	}
	p := c.readdir(false, root, 0, [8]byte{}, uint32(4+4+fattrSize+8+8+2*entrySize("a", false)))
	if p.status != nfs3OK || len(p.entries) != 2 || p.eof {
		t.Fatal("first page", p.status, len(p.entries), p.eof)
	}
	last := p.entries[1].cookie
	// The directory changes between pages: the listing resumes after "b".
	c.dirop(procRemove, root, "c")
	c.create(root, "0", createGuarded, 0o644)
	next := c.readdir(false, root, last, p.verf, 4096)
	if names := direntNames(next.entries); next.status != nfs3OK || !slices.Equal(names, []string{"d"}) || !next.eof {
		t.Fatal("resume after a change", next.status, names, next.eof)
	}
	if st := c.readdir(false, root, last, [8]byte{1}, 4096).status; st != nfs3ErrBadCookie {
		t.Fatal("wrong cookie verifier", st)
	}
	if st := c.readdir(false, root, 1<<40, p.verf, 4096).status; st != nfs3ErrBadCookie {
		t.Fatal("unknown cookie", st)
	}
	_, sub := c.mkdir(root, "sub", 0o755)
	if st := c.readdir(false, sub, last, p.verf, 4096).status; st != nfs3ErrBadCookie {
		t.Fatal("cookie of another directory", st)
	}
	if st := c.readdir(false, root, 0, [8]byte{}, 40).status; st != nfs3ErrTooSmall {
		t.Fatal("count too small for one entry", st)
	}
	_, file := c.lookup(root, "a")
	if st := c.readdir(false, file, 0, [8]byte{}, 4096).status; st != nfs3ErrNotDir {
		t.Fatal("READDIR of a file", st)
	}
	if empty := c.list(true, sub, 4096); len(empty) != 0 {
		t.Fatal("empty directory listed entries")
	}
}

func count(b bool) uint32 {
	if b {
		return 1
	}
	return 0
}

func direntNames(es []dirent) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.name)
	}
	return out
}

func TestCookieTableIsBounded(t *testing.T) {
	var tab cookieTable
	firstCookie := tab.add(cookieEntry{name: "first"})
	for range maxCookies {
		tab.add(cookieEntry{name: "x"})
	}
	if _, ok := tab.get(firstCookie); ok {
		t.Fatal("oldest cookie not evicted")
	}
	if len(tab.m) != maxCookies || len(tab.order) != maxCookies {
		t.Fatal("table grew beyond its bound", len(tab.m))
	}
	if ent, ok := tab.get(firstCookie + uint64(maxCookies)); !ok || ent.name != "x" {
		t.Fatal("newest cookie missing")
	}
}

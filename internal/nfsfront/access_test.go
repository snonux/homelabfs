package nfsfront

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// accessRig is a 0770 directory "shared" owned by a synthetic non-root
// owner, group-owned by a supplementary group of member; f is the owner's
// file in it, mode 0660.
type accessRig struct {
	owner, member *client
	shared, fh    []byte
}

func newAccessRig(t *testing.T) accessRig {
	t.Helper()
	r := newRig(t, nil)
	admin := r.dial()
	root := admin.mnt("/")
	if st, _ := admin.setattr(root, sattr{mode: u32(0o777)}, nil); st != nfs3OK {
		t.Fatal("chmod of the root by its owner", st)
	}
	const group = 4242
	a := accessRig{owner: r.dial(), member: r.dial()}
	a.owner.cred = fsapi.Cred{UID: 5000, GID: 5000, Groups: []uint32{group}}
	a.member.cred = fsapi.Cred{UID: 6000, GID: 6000, Groups: []uint32{7, group}}
	_, a.shared = a.owner.mkdir(root, "shared", 0o770)
	if st, _ := a.owner.setattr(a.shared, sattr{gid: u32(group)}, nil); st != nfs3OK {
		t.Fatal("chgrp of shared", st)
	}
	_, a.fh = a.owner.create(a.shared, "f", createGuarded, 0o660)
	if st, attr := a.owner.setattr(a.fh, sattr{gid: u32(group)}, nil); st != nfs3OK || attr.gid != group {
		t.Fatal("chgrp of f", st, attr)
	}
	return a
}

// Success per procedure for the owner and for a group member (task q55,
// N4; review 555): the service decides, the front end passes the caller's
// credential. Refusals of a stranger are in strangerIsRefused.
func TestOwnerAndGroupMemberSucceedPerProcedure(t *testing.T) {
	for _, who := range []string{"owner", "member"} {
		t.Run(who, func(t *testing.T) {
			a := newAccessRig(t)
			c := a.owner
			if who == "member" {
				c = a.member
			}
			ok := func(what string, st uint32) {
				t.Helper()
				if st != nfs3OK {
					t.Fatalf("%s by the %s: %d", what, who, st)
				}
			}
			ok("MKDIR", first(c.mkdir(a.shared, "d", 0o755)))
			ok("SYMLINK", first3(c.symlink(a.shared, "s", "f")))
			if st, text := c.readlink(lookupFH(t, c, a.shared, "s")); st != nfs3OK || text != "f" {
				t.Fatalf("READLINK by the %s: %d %q", who, st, text)
			}
			ok("LINK", first(c.link(a.fh, a.shared, "l")))
			ok("RENAME", c.rename(a.shared, "l", a.shared, "l2"))
			for _, plus := range []bool{false, true} {
				p := c.readdir(plus, a.shared, 0, [8]byte{}, 65536)
				ok("READDIR", p.status)
				if names := direntNames(p.entries); !slices.Equal(names, []string{"d", "f", "l2", "s"}) || !p.eof {
					t.Fatalf("READDIR plus=%v by the %s: %v eof=%v", plus, who, names, p.eof)
				}
				if plus {
					for _, e := range p.entries {
						if e.attr == nil || e.fh == nil {
							t.Fatalf("READDIRPLUS by the %s: %s without attributes or handle", who, e.name)
						}
					}
				}
			}
			// Times set to the server's clock need only write access (POSIX
			// utimes(NULL)); size likewise. Client times need ownership.
			st, attr := c.setattr(a.fh, sattr{mtimeNow: true}, nil)
			ok("SETATTR times now", st)
			if attr.mtime[0] == 0 {
				t.Fatalf("SETATTR times now by the %s: mtime %v", who, attr.mtime)
			}
			ok("SETATTR size", first(c.setattr(a.fh, sattr{size: u64(3)}, nil)))
			st, attr = c.setattr(a.fh, sattr{atime: &[2]uint32{100, 1}, mtime: &[2]uint32{200, 2}}, nil)
			if who == "owner" {
				if st != nfs3OK || attr.mtime != [2]uint32{200, 2} {
					t.Fatal("SETATTR client times by the owner", st, attr.mtime)
				}
				ok("SETATTR mode", first(c.setattr(a.fh, sattr{mode: u32(0o640)}, nil)))
			} else if st != nfs3ErrPerm && st != nfs3ErrAcces {
				t.Fatal("SETATTR client times by a group member: want PERM or ACCES, got", st)
			}
			ok("REMOVE", c.dirop(procRemove, a.shared, "l2"))
			ok("REMOVE symlink", c.dirop(procRemove, a.shared, "s"))
			ok("RMDIR", c.dirop(procRmdir, a.shared, "d"))
			if names := direntNames(c.list(true, a.shared, 65536)); len(names) != 1 || names[0] != "f" {
				t.Fatalf("after the %s's removals: %v", who, names)
			}
		})
	}
}

func lookupFH(t *testing.T, c *client, dir []byte, name string) []byte {
	t.Helper()
	st, fh := c.lookup(dir, name)
	if st != nfs3OK {
		t.Fatal("LOOKUP", name, st)
	}
	return fh
}

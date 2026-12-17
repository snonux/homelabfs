package nfsfront

import (
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// commitCase is one namespace or metadata procedure. prep makes what the
// call needs, under names ending in n, and returns the call and the objects
// whose Sync must come before the reply.
type commitCase struct {
	name       string
	durability fsapi.DurabilityRequest
	prep       func(t *testing.T, c *client, root []byte, n string) (op func() uint32, want [][]byte)
}

func mustOK(t *testing.T, st uint32, what string) {
	t.Helper()
	if st != nfs3OK {
		t.Fatal(what, st)
	}
}

var commitCases = []commitCase{
	{"MKDIR", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		return func() uint32 { st, _ := c.mkdir(root, "d"+n, 0o755); return st }, [][]byte{root}
	}},
	{"SYMLINK", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		return func() uint32 { st, _, _ := c.symlink(root, "l"+n, "target"); return st }, [][]byte{root}
	}},
	{"REMOVE", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, _ := c.create(root, "f"+n, createGuarded, 0o644)
		mustOK(t, st, "CREATE")
		return func() uint32 { return c.dirop(procRemove, root, "f"+n) }, [][]byte{root}
	}},
	{"RMDIR", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, _ := c.mkdir(root, "d"+n, 0o755)
		mustOK(t, st, "MKDIR")
		return func() uint32 { return c.dirop(procRmdir, root, "d"+n) }, [][]byte{root}
	}},
	{"RENAME", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, a := c.mkdir(root, "a"+n, 0o755)
		mustOK(t, st, "MKDIR a")
		st, b := c.mkdir(root, "b"+n, 0o755)
		mustOK(t, st, "MKDIR b")
		st, _ = c.create(a, "f", createGuarded, 0o644)
		mustOK(t, st, "CREATE")
		return func() uint32 { return c.rename(a, "f", b, "g") }, [][]byte{a, b}
	}},
	{"LINK", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, fh := c.create(root, "f"+n, createGuarded, 0o644)
		mustOK(t, st, "CREATE")
		st, d := c.mkdir(root, "d"+n, 0o755)
		mustOK(t, st, "MKDIR")
		return func() uint32 { st, _ := c.link(fh, d, "h"); return st }, [][]byte{d}
	}},
	{"SETATTR", fsapi.FileDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, fh := c.create(root, "f"+n, createGuarded, 0o644)
		mustOK(t, st, "CREATE")
		return func() uint32 { st, _ := c.setattr(fh, sattr{mode: u32(0o600)}, nil); return st }, [][]byte{fh}
	}},
	{"SETATTR-dir", fsapi.DirectoryDurability, func(t *testing.T, c *client, root []byte, n string) (func() uint32, [][]byte) {
		st, d := c.mkdir(root, "d"+n, 0o755)
		mustOK(t, st, "MKDIR")
		return func() uint32 { st, _ := c.setattr(d, sattr{mode: u32(0o700)}, nil); return st }, [][]byte{d}
	}},
}

// TestNamespaceRepliesOnlyAfterCommit: every NFS2 namespace or metadata
// procedure answers NFS3_OK only after a Sync of each changed directory
// (or, for SETATTR, the object), and never NFS3_OK when that Sync fails.
func TestNamespaceRepliesOnlyAfterCommit(t *testing.T) {
	for _, tc := range commitCases {
		t.Run(tc.name, func(t *testing.T) {
			r, g := newRecorderRig(t)
			c := r.dial()
			root := c.mnt("/")
			op, want := tc.prep(t, c, root, "1")
			g.mu.Lock()
			g.holdOn, g.hold, g.held = tc.durability, make(chan struct{}), make(chan struct{}, 1)
			g.mu.Unlock()
			g.reset()
			got := make(chan uint32, 1)
			go func() { got <- op() }()
			select {
			case <-g.held:
			case st := <-got:
				t.Fatal("answered without a commit", st)
			case <-time.After(10 * time.Second):
				t.Fatal("never reached its commit")
			}
			select {
			case st := <-got:
				t.Fatal("answered before its commit", st)
			case <-time.After(200 * time.Millisecond):
			}
			g.release()
			if st := <-got; st != nfs3OK {
				t.Fatal("after the commit", st)
			}
			var synced []fsapi.ObjectID
			for _, s := range g.syncs() {
				if s.Durability == tc.durability {
					synced = append(synced, s.Object)
				}
			}
			for _, fh := range want {
				id, ok := r.srv.decodeHandle(fh)
				if !ok || !slices.Contains(synced, id) {
					t.Fatal("no Sync of a changed object", synced)
				}
			}
			// Negative: a failed commit is never answered NFS3_OK.
			op2, _ := tc.prep(t, c, root, "2")
			g.mu.Lock()
			g.failSync = true
			g.mu.Unlock()
			if st := op2(); st != nfs3ErrIO {
				t.Fatal("with a failed commit", st)
			}
		})
	}
}

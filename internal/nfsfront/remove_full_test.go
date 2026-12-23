package nfsfront

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

// guaranteedRemoves is how many removes pass on a volume whose history of
// that many operations is full, whatever was read before, with Trim off: the
// last 1/32, at an unlink and a reclaim each. For
// nfsbudget.StorageOperations it is 256, the number docs/NFS-guest-path.md
// states.
func guaranteedRemoves(operations int) int { return operations / 32 / 2 }

// accessCall sends one ACCESS, as a Linux client does after a create.
func (c *client) accessCall(fh []byte) uint32 {
	c.t.Helper()
	e := fhArgs(fh)
	e.uint32(0x3f)
	st, _ := c.nfs(procAccess, e.b)
	return st
}

// touchLinux creates the empty file name as a Linux client does for
// open(O_CREAT|O_EXCL): LOOKUP, CREATE EXCLUSIVE, SETATTR, ACCESS. It
// returns the first status that is not OK.
func (c *client) touchLinux(dir []byte, name string) uint32 {
	c.t.Helper()
	if st, _ := c.lookup(dir, name); st != nfs3ErrNoEnt {
		c.t.Fatalf("LOOKUP of new %s: %d", name, st)
	}
	st, fh, _ := c.createExclusive(dir, name, [8]byte([]byte("2c5" + name)[:8]))
	if st != nfs3OK {
		return st
	}
	mode := uint32(0o644)
	if st, _ := c.setattr(fh, sattr{mode: &mode}, nil); st != nfs3OK {
		return st
	}
	return c.accessCall(fh)
}

// fullVolumeRig is a volume with the limits of daemoncli's nfsServiceConfig,
// as nfs7-serve.sh serves it. By default the history limit and the reference
// table are an eighth of the daemon's, so their ratio and with it every step
// below is the same; HFS_NFS_FULL_VOLUME=1 runs the daemon's own sizes
// (about two minutes, and many more with -race).
func fullVolumeRig(t *testing.T) (*rig, int) {
	t.Helper()
	if os.Getenv("HFS_NFS_FULL_VOLUME") == "1" {
		return newRigBudget(t, nfsbudget.Default()), nfsbudget.StorageOperations
	}
	const operations = nfsbudget.StorageOperations / 8
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), references: DefaultReferences / 8, open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenWithOperations(context.Background(), dir, nfsbudget.Default(), operations)
	}}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	return r, operations
}

// TestRemoveOnVolumeFullOfEmptyFiles (task 2c5): an NFS volume is filled
// with empty files until NO_SPACE. While it serves, a few files go; after a
// clean stop and start every file is listed and can be read, also after a
// second start (task xc5), and still at least guaranteedRemoves files can be
// looked up and removed. Whatever is left survives another start.
func TestRemoveOnVolumeFullOfEmptyFiles(t *testing.T) {
	r, operations := fullVolumeRig(t)
	c := r.dial()
	root := c.mnt("/")
	n, st := 0, uint32(nfs3OK)
	for ; n < 20000; n++ {
		if st = c.touchLinux(root, fmt.Sprintf("o%05d", n)); st != nfs3OK {
			break
		}
	}
	t.Logf("create %d answered %d", n+1, st)
	if st != nfs3ErrNoSpc {
		t.Fatalf("create %d: %d, want NOSPC", n+1, st)
	}
	for i := range 3 {
		name := fmt.Sprintf("o%05d", i)
		if st, _ := c.lookup(root, name); st != nfs3OK {
			t.Fatalf("LOOKUP %s on the full volume: %d", name, st)
		}
		if st := c.dirop(procRemove, root, name); st != nfs3OK {
			t.Fatalf("REMOVE %s on the full volume: %d", name, st)
		}
	}
	var listed []dirent
	for start := range 2 {
		r.restart()
		c = r.dial()
		root = c.mnt("/")
		listed = c.list(true, root, 32<<10)
		t.Logf("%d files listed after start %d", len(listed), start+1)
		for i, f := range listed {
			if st, fh := c.lookup(root, f.name); st != nfs3OK || !bytes.Equal(fh, f.fh) {
				t.Fatalf("LOOKUP %d after start %d: %d", i, start+1, st)
			}
			if st, _, _ := c.read(f.fh, 0, 1); st != nfs3OK {
				t.Fatalf("READ %d of %d after start %d: %d", i, len(listed), start+1, st)
			}
		}
	}
	removed := 0
	for i := len(listed) - 1; i >= 0; i-- {
		name := listed[i].name
		if st, _ := c.lookup(root, name); st != nfs3OK {
			t.Fatalf("LOOKUP %s after the restart: %d", name, st)
		}
		if st = c.dirop(procRemove, root, name); st != nfs3OK {
			break
		}
		removed++
	}
	t.Logf("%d files read twice, then %d removed; the next REMOVE answered %d", len(listed), removed, st)
	if st != nfs3ErrNoSpc && removed != len(listed) {
		t.Fatalf("REMOVE answered %d", st)
	}
	if want := guaranteedRemoves(operations); removed < want {
		t.Fatalf("%d removes after the restart, want at least %d", removed, want)
	}
	// The lookups above got no reference, so the front end must not have
	// kept one: dropping it would fail and count as leaked.
	srv := r.srv
	r.restart()
	if n := srv.LeakedReferences(); n != 0 {
		t.Fatalf("%d references dropped that were never taken", n)
	}
	c = r.dial()
	if left := c.list(false, c.mnt("/"), 32<<10); len(left) != len(listed)-removed {
		t.Fatalf("%d files left after the last start, want %d", len(left), len(listed)-removed)
	}
}

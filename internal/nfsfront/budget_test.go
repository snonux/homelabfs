package nfsfront

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/nfsbudget"
	"git.buetow.org/homelabfs/internal/nfsfront/nfsdev"
)

func newRigBudget(t *testing.T, b nfsbudget.Budget) *rig {
	t.Helper()
	r := &rig{t: t, dir: filepath.Join(t.TempDir(), "vol"), open: func(dir string) (*nfsdev.Volume, error) {
		return nfsdev.OpenWithBudget(context.Background(), dir, b)
	}}
	if err := initVolume(r.dir); err != nil {
		t.Fatal(err)
	}
	r.start()
	t.Cleanup(r.stop)
	return r
}

// writeEnd extends a new file to size bytes with one byte written at its end;
// the logical budget counts the whole size (D45-1: an ftruncate to 4 MiB).
func writeEnd(t *testing.T, c *client, root []byte, name string, size uint64) (uint32, []byte) {
	t.Helper()
	st, fh := c.create(root, name, 0, 0o644)
	if st != nfs3OK {
		t.Fatalf("CREATE %s: %d", name, st)
	}
	st, _, _, _ = c.write(fh, size-1, []byte{0xa5}, 2)
	return st, fh
}

// D45-1 over NFS: once any byte is stored, a 4 MiB file no longer fits the
// 4 MiB dev budget. The dev default stays exactly as it was.
func TestDevBudgetStillRefusesFourMiBAfterOneByte(t *testing.T) {
	r := newRig(t, nil)
	c := r.dial()
	root := c.mnt("/")
	if st, _ := writeEnd(t, c, root, "first", 1); st != nfs3OK {
		t.Fatal("first byte", st)
	}
	if st, _ := writeEnd(t, c, root, "mmap", 4<<20); st != nfs3ErrNoSpc {
		t.Fatalf("4 MiB file after one byte on the 4 MiB dev budget: %d, want NOSPC", st)
	}
}

// The default NFS budget holds the G5 4 MiB file beside other data, refuses
// growth past 64 MiB, and replays after a restart.
func TestDefaultNFSBudgetServesAboveFourMiBAndRestarts(t *testing.T) {
	r := newRigBudget(t, nfsbudget.Default())
	c := r.dial()
	root := c.mnt("/")
	if st, _ := writeEnd(t, c, root, "first", 1); st != nfs3OK {
		t.Fatal("first byte", st)
	}
	st, mmap := writeEnd(t, c, root, "mmap", 4<<20)
	if st != nfs3OK {
		t.Fatalf("4 MiB file after one byte on the 64 MiB budget: %d", st)
	}
	if st, _ := writeEnd(t, c, root, "fill", 59<<20); st != nfs3OK {
		t.Fatalf("filling to 63 MiB: %d", st)
	}
	if st, _ := writeEnd(t, c, root, "over", 1<<20+1); st != nfs3ErrNoSpc {
		t.Fatalf("write past the 64 MiB budget: %d, want NOSPC", st)
	}
	r.restart()
	c = r.dial()
	root = c.mnt("/")
	st, fh := c.lookup(root, "mmap")
	if st != nfs3OK || !bytes.Equal(fh, mmap) {
		t.Fatalf("LOOKUP after restart: %d", st)
	}
	if st, data, _ := c.read(fh, 4<<20-1, 1); st != nfs3OK || !bytes.Equal(data, []byte{0xa5}) {
		t.Fatalf("READ after restart: %d %x", st, data)
	}
	if st, _ := writeEnd(t, c, root, "after", 512<<10); st != nfs3OK {
		t.Fatalf("512 KiB within the budget after restart: %d", st)
	}
}

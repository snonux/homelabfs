package nfsfront

import (
	"context"
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// BenchmarkWrite4KCommit measures one 4 KiB overwrite plus its commit inside
// files of 64 KiB, 1 MiB and 4 MiB, directly through fsapi.Filesystem (Write
// then a FileDurability Sync on one open handle) and through the NFS front
// end (one WRITE, answered FILE_SYNC). It is a light measurement for the
// NFS1 go/no-go, not a load test. The volume budget is raised to 64 MiB for
// the benchmark only, so a 4 MiB file fits; served volumes keep today's budget.
func BenchmarkWrite4KCommit(b *testing.B) {
	for _, size := range []int{64 << 10, 1 << 20, 4 << 20} {
		name := fmt.Sprintf("%dKiB", size>>10)
		b.Run("direct/"+name, func(b *testing.B) { benchDirect(b, size) })
		b.Run("nfs/"+name, func(b *testing.B) { benchNFS(b, size) })
	}
}

func benchRig(b *testing.B) *rig {
	b.Helper()
	r := &rig{t: b, dir: b.TempDir() + "/vol"}
	r.limits.LogicalBytes, r.limits.IOBytes = 64<<20, 64<<10
	if err := initVolume(r.dir); err != nil {
		b.Fatal(err)
	}
	r.start()
	b.Cleanup(r.stop)
	return r
}

func benchDirect(b *testing.B, size int) {
	r := benchRig(b)
	cred := fsapi.Cred{UID: uint32(os.Geteuid()), GID: uint32(os.Getegid())}
	ctx := context.Background()
	res, err := r.srv.do(ctx, cred, fsapi.Command{Operation: fsapi.Create, Parent: r.vol.Info.Root, Name: "bench", Mode: 0o644, Flags: fsapi.OpenFlags{Access: fsapi.ReadWrite, Create: true, Exclusive: true}})
	if err != nil {
		b.Fatal(err)
	}
	h, g := res.Handle, res.Generation
	chunk := make([]byte, r.vol.Info.IOBytes)
	for off := 0; off < size; off += len(chunk) {
		if _, err := r.srv.do(ctx, cred, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: g, Offset: int64(off), Data: chunk[:min(len(chunk), size-off)]}); err != nil {
			b.Fatal(err)
		}
	}
	page := make([]byte, 4096)
	b.SetBytes(int64(len(page)))
	for i := 0; b.Loop(); i++ {
		page[0] = byte(i)
		off := int64(i*len(page)) % int64(size)
		if _, err := r.srv.do(ctx, cred, fsapi.Command{Operation: fsapi.Write, Handle: h, Generation: g, Offset: off, Data: page}); err != nil {
			b.Fatal(err)
		}
		if _, err := r.srv.do(ctx, cred, fsapi.Command{Operation: fsapi.Sync, Handle: h, Generation: g, Durability: fsapi.FileDurability}); err != nil {
			b.Fatal(err)
		}
	}
}

func benchNFS(b *testing.B, size int) {
	r := benchRig(b)
	c := r.dial()
	root := c.mnt("/")
	st, fh := c.create(root, "bench", createGuarded, 0o644)
	if st != nfs3OK {
		b.Fatal(st)
	}
	chunk := make([]byte, r.vol.Info.IOBytes)
	for off := 0; off < size; off += len(chunk) {
		if st, _, _, _ := c.write(fh, uint64(off), chunk[:min(len(chunk), size-off)], 0); st != nfs3OK {
			b.Fatal(st)
		}
	}
	page := make([]byte, 4096)
	b.SetBytes(int64(len(page)))
	for i := 0; b.Loop(); i++ {
		page[0] = byte(i)
		off := uint64(i*len(page)) % uint64(size)
		if st, _, committed, _ := c.write(fh, off, page, 0); st != nfs3OK || committed != stableFileSync {
			b.Fatal(st, committed)
		}
	}
}

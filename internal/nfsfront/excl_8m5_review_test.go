package nfsfront

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// Lose the directory commit on creation, then the file commit on replay.
// Neither retry may change the object or answer success before both syncs.
func TestReview8m5RepeatedCommitFailures(t *testing.T) {
	r, g := newRecorderRig(t)
	v := [8]byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0}
	dir := r.vol.Info.Root
	c := r.dial()
	root := c.mnt("/")
	attempt := func(fail fsapi.ObjectID, verifier [8]byte, want uint32) []fsapi.Command {
		t.Helper()
		g.reset()
		g.mu.Lock()
		g.failSyncOn = fail
		g.mu.Unlock()
		if got, _, _ := c.createExclusive(root, "review", verifier); got != want {
			t.Fatalf("reply %d, want %d", got, want)
		}
		return g.syncs()
	}
	first := attempt(dir, v, nfs3ErrIO)
	if len(first) != 2 || first[0].Durability != fsapi.FileDurability || first[1].Durability != fsapi.DirectoryDurability || first[1].Object != dir {
		t.Fatalf("first syncs %+v", first)
	}
	if slices.Contains(g.ops(), fsapi.Setattr) {
		t.Fatal("separate verifier update")
	}
	file := first[0].Object
	r.restart()
	c = r.dial()
	root = c.mnt("/")
	if got := attempt(file, v, nfs3ErrIO); len(got) != 1 || got[0].Object != file || got[0].Durability != fsapi.FileDurability {
		t.Fatalf("retry syncs %+v", got)
	}
	for i := range v {
		other := v
		other[i] ^= 0x80
		if got := attempt(fsapi.ObjectID{}, other, nfs3ErrExist); len(got) != 0 {
			t.Fatalf("synced for different verifier %+v", got)
		}
	}
	got := attempt(fsapi.ObjectID{}, v, nfs3OK)
	if len(got) != 2 || got[0].Durability != fsapi.FileDurability || got[0].Object != file || got[1].Durability != fsapi.DirectoryDurability || got[1].Object != dir {
		t.Fatalf("final syncs %+v", got)
	}
}

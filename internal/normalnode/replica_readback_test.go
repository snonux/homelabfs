package normalnode

import (
	"fmt"
	"os"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
)

// Keep the pointer, manifest and every staged chunk intact. Only the
// assembled copy of a named artifact on B's disk becomes unreadable.
func TestReplicaInstalledBytesBeforePinRelease(t *testing.T) {
	ctx := t.Context()
	w, b, disk, stream, through := review4m5PinWorld(t, 5721)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, disk)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, through)
	h, m, err := storeHolder(ctx, w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	c.holders = []receiver.StageSource{h}
	if err := driveReplicaResync(ctx, c); err != nil {
		t.Fatal(err)
	}
	if why, held := pinWhy(t, b, stream, through); held {
		t.Fatal(why)
	}
	v := w.authority.Volumes[0]
	root := fmt.Sprintf("%s/root-%x/", receiver.GatedDirectory(w.authority.Cluster, v.Volume, v.Generation), h.Checkpoint())
	bad := func() {
		t.Helper()
		if cuts, err := closureCuts(ctx, disk, w.authority); err == nil || len(cuts) != 0 {
			t.Errorf("missing proof gave %d cuts, %v", len(cuts), err)
		}
		if _, err := b.partnerPins(ctx, stream, through); err == nil {
			t.Error("credited a damaged checkpoint for B's pin")
		}
		if err := driveReplicaResync(ctx, c); err == nil {
			t.Error("accepted a damaged root on retry")
		}
	}
	checkInstalledDamage(t, disk, root+m.Baseline.Name, bad)
	if len(m.Archive) == 0 {
		t.Fatal("fixture did not seal an archive")
	}
	checkInstalledDamage(t, disk, root+m.Archive[0].Artifact.Name, bad)
}

func checkInstalledDamage(t *testing.T, disk *gcDisk, name string, check func()) {
	t.Helper()
	ctx := t.Context()
	if err := disk.Rename(ctx, name, name+".saved"); err != nil {
		t.Fatal(err)
	}
	check()
	if err := disk.Rename(ctx, name+".saved", name); err != nil {
		t.Fatal(err)
	}
	original := diskFiles(t, disk)[name]
	if len(original) == 0 {
		t.Fatalf("no bytes in %s", name)
	}
	for _, v := range []byte{original[0] ^ 1, original[0]} {
		f, err := disk.Open(ctx, name, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		n, err := f.WriteAt(ctx, []byte{v}, 0)
		if closeErr := f.Close(); err != nil || n != 1 || closeErr != nil {
			t.Fatal(n, err, closeErr)
		}
		if v != original[0] {
			check()
		}
	}
}

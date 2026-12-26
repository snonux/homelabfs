package normalnode

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/checkpoint/baseline"
	"git.buetow.org/homelabfs/internal/checkpoint/closurestore"
	"git.buetow.org/homelabfs/internal/replication/receiver"
)

func TestReplicaReceivesClaimArtifacts(t *testing.T) {
	ctx := t.Context()
	w, b, disk, stream, through := review4m5PinWorld(t, 5740)
	a := w.authority
	m, data, err := closurestore.ReadCurrent(ctx, w.disk, a.Cluster, a.Closure)
	if err != nil {
		t.Fatal(err)
	}
	base, err := baseline.Decode(m, data)
	if err != nil || !base.Ranged() {
		t.Fatalf("want a checkpoint with separate claim artifacts: %v", err)
	}
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, disk)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, through)
	h, _, err := storeHolder(ctx, w.disk, a)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	c.holders = []receiver.StageSource{h}
	if err := driveReplicaResync(ctx, c); err != nil {
		t.Fatal(err)
	}
	v := a.Volumes[0]
	root := fmt.Sprintf("%s/root-%x/", receiver.GatedDirectory(a.Cluster, v.Volume, v.Generation), h.Checkpoint())
	for _, rr := range base.Ranges {
		if !exists(disk, root+rr.Artifact.Name) {
			t.Fatalf("installed a checkpoint without %s", rr)
		}
		checkInstalledDamage(t, disk, root+rr.Artifact.Name, func() {
			if _, err := closureCuts(ctx, disk, a); err == nil {
				t.Error("credited a cut despite damaged claims")
			}
		})
	}
}

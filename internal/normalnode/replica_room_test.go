package normalnode

import (
	"context"
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

func TestReplicaStageNeedsItsOwnRoom(t *testing.T) {
	w, b, disk, stream, through := review4m5PinWorld(t, 5711)
	if err := writePoliciesOnA(t, w); err != nil {
		t.Fatal(err)
	}
	c := readyB(t, w, b, disk)
	copyJournalsTo(t, w, c.round.receiver)
	requireResyncPolicy(t, c, stream, through)
	h, m, err := storeHolder(t.Context(), w.disk, w.authority)
	if err != nil || h == nil {
		t.Fatal(err, h)
	}
	c.holders = []receiver.StageSource{h}
	v := w.authority.Volumes[0]
	stage := receiver.StageDirectory(w.authority.Cluster, v.Volume, v.Generation, h.Checkpoint())
	for name, space := range map[string]SpaceSource{
		"missing": nil,
		"error":   func(context.Context) (vfs.Space, error) { return vfs.Space{}, errInjected },
		"one copy": func(context.Context) (vfs.Space, error) {
			return vfs.Space{Total: roomTotal, Free: roomLimit + m.Baseline.Length}, nil
		},
	} {
		c.o.Space = space
		if err := driveReplicaResync(t.Context(), c); err == nil {
			t.Fatalf("%s: B installed without room for staging and the root", name)
		}
		if exists(disk, stage+"/INTENT") {
			t.Fatalf("%s: checked space after starting a stage", name)
		}
	}
	refuseDuringStage(t, c, disk, stage)
	if _, held := pinWhy(t, b, stream, through); !held {
		t.Fatal("B stopped pinning the stream after a refusal")
	}
	c.o.Space = roomy
	if err := driveReplicaResync(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, held := pinWhy(t, b, stream, through); held {
		t.Fatal("after space returned B did not finish")
	}
}

func refuseDuringStage(t *testing.T, c *CatchUp, disk *gcDisk, stage string) {
	t.Helper()
	c.o.Space = func(ctx context.Context) (vfs.Space, error) {
		if exists(disk, stage+"/manifest") {
			return vfs.Space{Total: roomTotal, Free: roomLimit}, nil
		}
		return roomy(ctx)
	}
	if err := driveReplicaResync(t.Context(), c); !errors.Is(err, ErrArchiveFull) {
		t.Fatalf("journal grew after the manifest: %v", err)
	}
	if !exists(disk, stage+"/manifest") {
		t.Fatal("never reached the manifest")
	}
}

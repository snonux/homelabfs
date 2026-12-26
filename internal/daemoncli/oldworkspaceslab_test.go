//go:build linux || freebsd

package daemoncli

// Two roles of TestGuestVMLab for the pair window of task fl5, condition D6
// (docs/lab/Old-workspaces-pair.md). The daemon there is the product's own homelabfs under
// nfs-supervise; this binary only makes the volume and the keys, is the claim store and asks
// for the guest's stage and its end.

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// labPreparePair makes the volume at HOMELABFS_LAB_VOLUME, which is on the small dataset,
// while keys, records and the claim store are below dir, on another one: they must not run
// out of space with it. The key remove_old_workspaces is on, and there is no guest_vm, which
// the product refuses. 128 MiB is the largest budget, so that the dataset is full first.
func labPreparePair(t *testing.T, dir string) {
	volume := os.Getenv("HOMELABFS_LAB_VOLUME")
	if !filepath.IsAbs(volume) {
		t.Fatal("HOMELABFS_LAB_VOLUME must be absolute")
	}
	labMake(t, dir, func(c *Config, _ *csiFile) {
		c.VolumeDir, c.NFSLogicalBytes, c.RemoveOldWorkspaces = volume, 128<<20, true
	})
}

// labUnstage ends the stage, after which the supervisor accepts a stop.
func labUnstage(t *testing.T, dir string) {
	g, client, boot := labNode(t, dir)
	st, err := client.Status(t.Context(), g.Volume, labView)
	labNoError(t, err)
	if st.Stage == nil {
		t.Fatal("no stage is recorded")
	}
	ref := csirecord.StageRef{Volume: g.Volume, View: labView, Boot: boot, Stage: st.Stage.Generation}
	labNoError(t, client.Unstage(t.Context(), csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}))
	labSaid{Role: "unstage", UID: os.Geteuid(), Boot: boot.String(), Stage: st.Stage.Generation}.say()
}

//go:build linux || freebsd

package daemoncli

// Two roles of TestGuestVMLab for the pair window of task mc5 (docs/lab/Restart-pair.md). The
// daemon and its supervisor there are the product's own homelabfs.

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/csihostapi"
	"git.buetow.org/homelabfs/internal/csirecord"
)

// labPrepareRestart makes the volume at HOMELABFS_LAB_VOLUME with nfs_restart_after_kill, and
// every other key as it is by default. There is no guest_vm, which the product refuses.
func labPrepareRestart(t *testing.T, dir string) {
	volume := os.Getenv("HOMELABFS_LAB_VOLUME")
	if !filepath.IsAbs(volume) {
		t.Fatal("HOMELABFS_LAB_VOLUME must be absolute")
	}
	labMake(t, dir, func(c *Config, _ *csiFile) {
		c.VolumeDir, c.NFSLogicalBytes, c.NFSRestartAfterKill = volume, 128<<20, true
	})
}

// labUnstageBooted ends a stage of an earlier boot of this guest. That boot is over, and its
// mounts with it, so "unmounted" is true of it. The product leaves this to the host, which knows
// from guest_vm that the guest has ended; without that key only a person can say so.
func labUnstageBooted(t *testing.T, dir string) {
	g, client, boot := labNode(t, dir)
	st, err := client.Status(t.Context(), g.Volume, labView)
	labNoError(t, err)
	if st.Stage == nil || st.Stage.Boot == boot {
		t.Fatalf("no stage of an earlier boot is recorded: %+v", st.Stage)
	}
	ref := csirecord.StageRef{Volume: g.Volume, View: labView, Boot: st.Stage.Boot, Stage: st.Stage.Generation}
	labNoError(t, client.Unstage(t.Context(), csihostapi.UnstageRequest{StageRef: ref, Authority: st.Authority}))
	labSaid{Role: "unstage-booted", UID: os.Geteuid(), Stage: st.Stage.Generation}.say()
}

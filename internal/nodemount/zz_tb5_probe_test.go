//go:build linux

package nodemount

import "testing"

// Probe of review tb5, for the review branch only, not to be merged: guestgate.sh's G8 uses one target
// for volume g8-clean, stages 1 to 20, and then for g8-killed from stage 1.
func TestZZTb5KilledAfterClean(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		for s := uint64(1); s <= 20; s++ {
			r.stage(s)
			if _, err := r.unmount(s); err != nil {
				t.Fatal(err)
			}
		}
		id := Identity{Volume: "g8-killed", View: "gate", Stage: 1}
		_, err := r.m.Stage(t.Context(), StageRequest{ID: id, Target: stagePath, Port: port, FileID: rootID})
		t.Logf("stage 1 of g8-killed: %v", err)
		_, uerr := r.m.Unmount(t.Context(), stagePath, id)
		t.Logf("umount of it: %v; mounts now: %d", uerr, len(r.table))
		if err == nil {
			t.Fatal("the stage worked")
		}
	})
}

func TestZZTb5UnmountWithoutRecord(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		_, err := r.unmount(1)
		t.Logf("umount of a stage that never ran: %v; mounts now: %d", err, len(r.table))
	})
}

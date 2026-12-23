//go:build linux

package nodemount

import "testing"

// Probe of review tb5, round 2, for the review branch only, not to be merged:
// the steps of B3 with one target for each volume, as guestgate.sh has it now.
func TestZZTb5TwoTargets(t *testing.T) {
	bubble(t, func(t *testing.T, r *rig) {
		for s := uint64(1); s <= 20; s++ {
			r.stage(s)
			if _, err := r.unmount(s); err != nil {
				t.Fatal(err)
			}
		}
		id := Identity{Volume: "g8-killed", View: "gate", Stage: 1}
		_, err := r.m.Stage(t.Context(), StageRequest{ID: id, Target: stagePath + "-killed", Port: port, FileID: rootID})
		t.Logf("stage 1 of g8-killed at its own target: %v; mounts %d", err, len(r.table))
	})
}

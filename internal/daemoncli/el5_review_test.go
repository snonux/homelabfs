//go:build linux

package daemoncli

import "testing"

// Without trim every start of the daemon leaves its workspace behind, so the room that is kept
// for "one start" is gone after one (review of el5, F2). A known gap of the default: only
// with remove_old_workspaces they go (task fl5, oldworkspaces_test.go).
func TestKnownGapFL5_EachStartLeavesAWorkspace(t *testing.T) {
	c := trimVolume(t)
	count := func() int { return len(workspacesOf(t, c)) }
	before := count()
	for range 3 {
		closeTrimVolume(t, openVolumeWith(t, c, nfsDefault))
	}
	if after := count(); after-before != 3 {
		t.Fatalf("%d workspaces before and %d after 3 starts", before, after)
	}
}

//go:build linux

package daemoncli

import (
	"os"
	"testing"
)

// Without trim every start of the daemon leaves its workspace behind, so the room that is kept
// for "one start" is gone after one (review of el5, F2). A known gap: when it turns
// red, the text and the reserve can change (task fl5).
func TestKnownGapFL5_EachStartLeavesAWorkspace(t *testing.T) {
	c := trimVolume(t)
	count := func() int {
		names, err := os.ReadDir(workspacesDir(c))
		if err != nil {
			t.Fatal(err)
		}
		return len(names)
	}
	before := count()
	for range 3 {
		closeTrimVolume(t, openVolumeWith(t, c, nfsDefault))
	}
	if after := count(); after-before != 3 {
		t.Fatalf("%d workspaces before and %d after 3 starts", before, after)
	}
}

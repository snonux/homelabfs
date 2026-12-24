package activation

import (
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// A disk with a mark of loss, or not read whole, waits as a report does that is missing.
func TestDoubtfulDiskHasAWaitReason(t *testing.T) {
	if got := reasonOf[selection.ReasonDoubtfulDisk]; got != evidence.MissingReport {
		t.Fatalf("doubtful disk is reported as %q", got)
	}
}

package daemoncli

import (
	"errors"
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/hostreg"
)

// An emergency came and went since the start (hostreg.ErrChanged: only a new start judges that anew). A
// takeover takes it for a look that failed, so it waits, and no look of this launch ever ends that wait. The
// test passes while the finding is there (docs/reviews/REVIEW-ad5-t3.md, "T9c and T9d").
func TestReviewT9cShowsAChangedRegistryIsAWaitThatNeverEnds(t *testing.T) {
	if isEmergency(fmt.Errorf("%w: revision 3", hostreg.ErrChanged)) || !isEmergency(fmt.Errorf("x: %w", hostreg.ErrEmergency)) || isEmergency(errors.Join(hostreg.ErrSlowLook)) {
		t.Fatal("told apart now")
	}
}

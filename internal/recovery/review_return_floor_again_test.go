package recovery_test

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/recovery"
)

// Review of 9d5: a later pass of one return takes the digests of the first one for what lies up
// to the floor. A file that is gone since, there or above, is still found, and so is a longer
// journal.
func TestReviewScanAgainFindsAMissingFrame(t *testing.T) {
	for at := uint64(1); ; at++ {
		w, h, _ := basedAt(t, phaseReplied)
		floor := h.Base.Floor
		s, err := recovery.ScanStreamAbove(w.ctx, w.disk, w.stream, segment.OriginLimits{}, &floor)
		if err != nil {
			t.Fatal(err)
		}
		again, err := s.Again(w.ctx, w.disk, segment.OriginLimits{})
		if err != nil || again.Prefix() != s.Prefix() || len(again.Frames) != len(s.Frames) {
			t.Fatalf("the second pass differs: %v", err)
		}
		if at > s.Inspection.VerifiedThrough {
			return
		}
		if err := w.disk.Unlink(w.ctx, fmt.Sprintf("%s/s%020d.hfsn", segment.OriginDirectory(w.stream), at)); err != nil {
			t.Fatal(err)
		}
		if again, err = s.Again(w.ctx, w.disk, segment.OriginLimits{}); err == nil && again.Prefix() == s.Prefix() {
			t.Errorf("frame %d of %d is gone, the floor is at %d, and nobody sees it", at, s.Inspection.VerifiedThrough, floor.Through)
		}
	}
}

package daemoncli

// Attack of the independent review of the long look (task ad5; docs/reviews/REVIEW-ad5-long-look.md) on the repair of a test.

import (
	"os"
	"path/filepath"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
)

// TestAColdStartBehindACutCopy makes the frame that B lacks by itself if C has none behind the copy at B, which is seldom so. Here it is so
// each time, as B has all the frames of C.
func TestReviewLongLookCutCopy(t *testing.T) {
	l := newColdLab(t)
	l.allDown()
	dirs := l.ownJournals(2)
	own := dirs[len(dirs)-1]
	copied := l.copyAt(1, own)
	last, had := l.lastFrame(own)
	for _, n := l.lastFrame(copied); n < had; n++ { // as if B had got them before it went down
		raw, err := os.ReadFile(filepath.Join(own, segment.FrameName(n+1)))
		if err == nil {
			err = os.WriteFile(filepath.Join(copied, segment.FrameName(n+1)), raw, 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	next := filepath.Join(own, segment.FrameName(had+1))
	raw := l.nextFrame(last)
	if err := os.WriteFile(next, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copied, segment.FrameName(had+1)), raw[:200], 0o600); err != nil {
		t.Fatal(err)
	}
	l.cutsNext(1, 100)
	l.rises(1, 41)
	l.rises(2, 42)
	l.settled(1, 2)
	l.finishes(2)
	l.servesAgain()
}

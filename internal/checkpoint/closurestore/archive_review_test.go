package closurestore

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// Whole instances that an interrupted trim left below the anchor are archived too, so the
// capture must count them (review of hb5-archive).
func TestReviewToArchiveCountsLowerInstances(t *testing.T) {
	f := newFixture(t, vfs.Config{}, 7)
	need, err := f.s.ToArchive(testStream, lowerOnly{f.src})
	if err != nil {
		t.Fatal(err)
	}
	refs, err := f.s.Archive(t.Context(), testStream, lowerOnly{f.src})
	if err != nil || len(refs) != 2 {
		t.Fatalf("%+v, %v", refs, err)
	}
	if wrote := refs[0].Artifact.Length + refs[1].Artifact.Length; need != wrote {
		t.Fatalf("%d bytes announced, %d written", need, wrote)
	}
}

package segment

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// The snapshot book reads this node's earlier streams at its start and looks up
// a frame after a failed write (task bb5). Both work the same on a stream whose
// anchors were compacted, also after a crash, and a released position still has
// no answer (task ib5).
func TestScanAndFindAfterCompaction(t *testing.T) {
	f := stacked(t, vfs.Config{}, 3)
	s := f.mustOpen(t)
	f.append(t, s, 4, 6)
	check := func(why string) {
		t.Helper()
		if got, err := scanned(t, f.sim, f.stream, OriginLimits{}); err != nil || !slices.Equal(got, []uint64{4, 5, 6}) {
			t.Fatalf("%s: scan %v %v", why, got, err)
		}
		wantFrame(t, f.sim, f.ref(t, 5), true)
		below := f.ref(t, 5)
		below.Sequence = 3
		if _, err := HasOriginFrame(f.ctx, f.sim, below); err == nil {
			t.Fatalf("%s: a released position has an answer", why)
		}
	}
	check("before")
	if n, err := s.CompactAnchors(f.ctx); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	check("compacted")
	f.sim.Crash()
	check("after a crash")
}

package normalnode

import (
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/segment"
	"git.buetow.org/homelabfs/internal/replication/receiver"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Both nodes have all frames of B. Only the seal of an instance that C left early is shortened by a fault of C's disk, with frame 4 behind it.
// The copy opens now. B's disk is sound: does the attempt say that it was set back, for a frame that nobody ever wrote?
func TestReview9bAShortenedEarlySealAccusesNobody(t *testing.T) {
	for _, size := range []int64{0, 20, 39, 40} {
		for _, restarted := range []bool{false, true} {
			w := newRolling(t, vfs.Lose, vfs.Lose)
			var three int64
			for n := uint64(1); n <= 3; n++ {
				three += int64(len(ownFrame(t, w.b.work, n)))
			}
			w.c.limits = segment.OriginLimits{Roll: three + 10, Instances: 64}
			if w.roll(true, 1<<20, 0) {
				t.Fatal("cut")
			}
			if why, got := denied(t, w.b, w.c); got {
				t.Fatal("without the fault:", why)
			}
			w.b.nextAttempt()
			w.c.nextAttempt()
			seal := receiver.CopyDirectory(w.b.work) + firstSeal
			w.c.cutTo(seal, size)
			if restarted {
				if _, err := w.c.launch(nil).openCopies(t.Context()); err != nil {
					t.Logf("%d bytes: C does not start: %v", size, err)
				}
			}
			why, got := denied(t, w.b, w.c)
			t.Logf("%d bytes, restarted %v: denied %v: %s", size, restarted, got, why)
			if strings.Contains(why, "set back") { // that C's own copy is damaged would be true
				t.Errorf("%d bytes, restarted %v: %s", size, restarted, why)
			}
		}
	}
}

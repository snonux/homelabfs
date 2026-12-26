package daemoncli

import (
	"fmt"
	"os"
	"testing"
)

// An honest power cut is no damage, with the real daemons (REVIEW-cl5-7.md, S4, S5 and the warning for their
// cures): B was writing frame 6 of its own journal and frame 6 of its copy of A's journal when the power went, so
// both end in the beginning of a frame, each of any length. B starts again and stops. Nothing was lost, so B has
// no trace and its own journal can still be repaired. Every byte of each alone is asked below the daemon
// (TestRcl7EveryCutOfAnOwnJournalIsNoDamage in normalnode, TestCl5APowerCutAtEveryByteOfACopyIsNoDamage in
// receiver, which has the seals too); here are the ends and the middle of both together, 4 of the 16 pairs in the
// quick set and all with HFS_CL5_LONG=1.
func TestCl5AnHonestPowerCutOfBoth(t *testing.T) {
	sizes := func(whole int) []int { return []int{0, 1, 150, whole - 1} }
	for i := range 4 {
		for k := range 4 {
			if os.Getenv("HFS_CL5_LONG") == "" && k != (i+1)%4 {
				continue
			}
			t.Run(fmt.Sprintf("own %d, copy %d", i, k), func(t *testing.T) {
				s, ofA, ofB := rcl7Cut(t, i%2 == 1) // and an earlier start that wrote nothing, in half of them
				own, copied := nextFrame(t, ofB, 6), nextFrame(t, ofA, 6)
				s.tear(1, ofB, 6, own, sizes(len(own))[i])
				cl5Must(t, os.WriteFile(s.framePath(1, "replica-v3", ofA, 6), copied[:sizes(len(copied))[k]], 0o600))
				for start := range 2 {
					if planned, said := s.rcl7Again(ofB); !planned || s.rcl6Trace(1) {
						t.Fatalf("start %d: nothing was lost; trace %v, planned %v:\n%.420s", start, s.rcl6Trace(1), planned, said)
					}
				}
			})
		}
	}
}

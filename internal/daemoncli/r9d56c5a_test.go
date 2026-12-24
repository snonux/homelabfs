package daemoncli

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/fsapi"
)

// The review's tests of task 9d5, slice 6c5a (REVIEW-9d5-6c.md, "6c5a"), in real daemons.

// The identical authority again, on every node: before the first write, when a node may
// have files that name no authority, and after writes. It worked before the check of the
// disk moved into every install.
func TestR9d56c5aTheSameAuthorityAgain(t *testing.T) {
	for _, writes := range []int{0, 6} {
		for m := range 3 {
			t.Run(fmt.Sprint("daemon ", m, " after ", writes, " writes"), func(t *testing.T) {
				s := newCheckpointCluster(t)
				s.run(everyFourSlots())
				for n := range writes {
					s.must(1+n%2, createCommand(s.root(1+n%2), fmt.Sprint("file ", n)))
				}
				t.Logf("%d files in its journal root", len(s.journalFiles(m)))
				if err := s.serves[m].node.Replication().Install(s.auth); err != nil {
					t.Fatalf("the same authority again: %v", err)
				}
				s.await("READY again", s.allReady)
				s.await("a write", func() bool {
					r, err := s.call(1, clientRoot, createCommand(s.root(1), "after"))
					return err == nil && (r.Code == fsapi.OK || r.Code == fsapi.Exists)
				})
			})
		}
	}
}

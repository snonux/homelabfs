//go:build linux

package daemoncli

// Attacks on the end of a node between the commit and the first write (docs/reviews/REVIEW-ad5-before-the-commit.md).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	journalsUnder = "normal-journal/origin-v3/*/*/*/*/e00000000000000000002/*/*" // the own ones in the epoch of the successor
	emptyJournal  = "ffffffff-ffff-4fff-bfff-ffffffffffff"
)

// leavesEmpty puts an empty journal beside those that node m has under the successor. A launch leaves that if it ends between the making of the
// directory and the first frame, or if the disk has no room for that frame: C's at S1 of the next takeover, A's right behind its start.
func (l *coldAgain) leavesEmpty(m int) {
	l.t.Helper()
	dirs, err := filepath.Glob(filepath.Join(l.configs[m].ControlDir, journalsUnder))
	if err != nil || len(dirs) == 0 {
		l.t.Fatal(dirs, err)
	}
	if err := os.Mkdir(filepath.Join(filepath.Dir(dirs[0]), emptyJournal), 0o700); err != nil {
		l.t.Fatal(err)
	}
}

// Finding 1. B is lost, nobody serves, and no takeover of the successor begins as long as the empty journal is there. The node that has it leads.
// When it is cured the command is taken: then goesOver and has belong here instead of the wait for the refusal.
func TestReviewCommitShowsAnEmptyJournal(t *testing.T) {
	for _, m := range []int{2, 0} {
		t.Run(itoa(m), func(t *testing.T) {
			l := newCommitted(t, "I4")
			l.endsHere(1)
			l.endsHere(2)
			if m == 2 {
				l.leavesEmpty(2)
			}
			l.rises(1, 51)
			l.rises(2, 52)
			l.settled2(1, 2)
			l.joins(0, 2, 60)
			if m == 0 {
				l.p.await("the first frame of A", func() bool {
					files, _ := filepath.Glob(filepath.Join(l.configs[0].ControlDir, journalsUnder, "s*1.hfsn"))
					return len(files) > 0
				})
				l.endsHere(0)
				l.leavesEmpty(0)
				l.rises(0, 61)
				l.settled2(0)
			}
			l.leads(m)
			l.p.await("the refusal for the empty journal", func() bool {
				r, _, err := l.give(m, "takeover-start", append(l.named2(), "--cold")...)
				if err == nil {
					t.Fatal("finding 1 is cured, turn this round")
				}
				says := fmt.Sprintf("%+v", r.Refused)
				return strings.Contains(says, emptyJournal) && !strings.Contains(says, "the journals are not open yet")
			})
		})
	}
}

// C's node is started twice before A's comes back. The launch in the middle leaves nothing on the disk, and the next takeover ends.
func TestReviewCommitCStartsTwice(t *testing.T) {
	l := newCommitted(t, "I4")
	l.endsHere(1)
	l.endsHere(2)
	l.rises(1, 51) // a launch needs one more node for its join record
	l.rises(2, 52)
	l.settled2(1, 2)
	l.endsHere(2)
	l.rises(2, 53)
	l.settled2(2)
	l.joins(0, 2, 60)
	l.goesOver(2, "--cold")
	l.has(0)
}

//go:build linux

package daemoncli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Behind a takeover the third node (here node 0) has only the launches of its join records in a report. It leads an attempt, its disk is lost in it, and a
// new one is filled from the other two. Before the cure its daemon tried to install the authority that the promise closed once in each tick, and no look at
// its disk came to an end beside that (Node.follows).
func TestReviewDiskLostInAnAttemptBehindATakeover(t *testing.T) { lostBehindATakeover(t, "S5") }

// lostBehindATakeover has the disk of node 0 end with that step of its attempt, and goes on with a new one to the end of the next attempt.
func lostBehindATakeover(t *testing.T, step string) *coldAgain {
	t.Helper()
	l, s, files := firstReturn(t)
	for _, name := range files {
		l.brings(name)
	}
	l.p.startsOnCopy(0)
	l.p.await("A under the successor", func() bool { return l.follows(l.second) })
	l.told("late 1", "late 2")
	l.copied()
	l.endsHere(0)
	dead := l.risesUntil(0, 51, step)
	l.settled2(0)
	l.told("late 3")
	l.copied()
	l.endsHere(1)
	l.leads(0)
	attempt := ""
	l.p.await("the start", func() bool {
		r, _, err := l.give(0, "takeover-start", append(l.named2(), "--stops-recorded")...)
		attempt = r.Attempt
		return err == nil
	})
	done := map[int]bool{}
	l.p.await("the end of the controller's log", func() bool {
		if x := l.controller(0); x.Approval != nil && !done[int(x.Approval.Number)] {
			done[int(x.Approval.Number)] = true
			l.approves(x.Approval, attempt)
		}
		return dead.Load()
	})
	l.endsHere(0)
	l.losesDisk(0)
	if err := os.Mkdir(filepath.Join(l.configs[0].ControlDir, "normal-journal"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := s.diskOf(2)
	out, err := s.nodeFills(0, s.diskOf(1), c, "--new-disk", "--confirm")
	t.Log(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, attempt) {
		t.Errorf("the fill does not name %s", attempt)
	}
	if !strings.Contains(out, "ATTEMPT_LIVE") || strings.Contains(out, "without a takeover") {
		t.Error("the fill does not say that it takes a takeover to go on")
	}
	l.rises(1, 61)
	l.rises(0, 52)
	l.leads(0)
	l.hasFloors(0, l.named2())
	l.goesOver(0, "--stops-recorded", "--supersede", attempt)
	l.has(0)
	return l
}

// A statement of such a new disk is made, whatever the promise on it names (olddir: TestANewDiskLacksAJournalOfTheLostOne).
func TestAStatementOfANewDiskBehindALostAttempt(t *testing.T) {
	l := lostBehindATakeover(t, "S1")
	x := &rolling{snapshotLab: &snapshotLab{wholeLab: l.wholeLab}}
	l.endsHere(0)
	x.unlocked(0)
	if s := x.state(0); len(s.Launches) < 3 || len(s.Streams) == 0 {
		t.Errorf("%+v", s)
	}
}

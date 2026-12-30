package takeover_test

// Attacks of the review of the last part of T12 (docs/reviews/REVIEW-ad5-t12.md, "The third part").

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/exclusion"
	. "git.buetow.org/homelabfs/internal/recovery/takeover"
)

// H1. A guest of A or of C was started again by itself, as after a power cut or an update of its system, and each daemon launch
// has its join record. Nobody recorded the end of the launch before, so C3 can never come to its end. The records say so before
// anything is stopped, and the look of D1 has them. Part 19: "What cannot be fenced is refused before a node is stopped."
func TestReviewT12cAGuestThatWasStartedAgain(t *testing.T) {
	for what, x := range map[string]struct {
		node byte
		life record.Launch
	}{"A": {NodeA, LaunchOf(NodeA, 40)}, "C": {NodeC, LaunchOf(NodeC, 90)}} {
		w := newWhole(t)
		self := LaunchOf(NodeC, LifeC)
		if x.node == NodeC {
			self = x.life
		}
		w.rig.Boot(IDOf(x.node), 41, false)
		w.runs = append(w.runs, exclusion.Run{Daemon: x.life, Guest: w.rig.Guest(IDOf(x.node)).Target, Generations: []record.UUID{IDOf(70)}})
		s := w.Sit(self, NewStageDisk(t, 2))
		a, err := s.Begin()
		if err != nil {
			t.Logf("%s: refused before anything is stopped: %v", what, err)
			continue
		}
		for range 5 {
			_ = s.Waits(a)
		}
		t.Errorf("%s was started again: the command was taken, B and C are stopped for good, and the attempt is %s: %s", what, s.Waits(a), s.Detail(a))
		w.stops(0, 0, 0)
	}
}

// H1, the same end by another way. B or C had a session with a later launch of A that got no join record: A went down again before
// that, or was started without the keys. C4 waits for its record for good (rule 8 of part 11), and D1 knew the launch.
func TestReviewT12cAKnownLaunchWithoutARecord(t *testing.T) {
	w := newWhole(t)
	w.Tells(IDOf(NodeC), LaunchOf(NodeA, 40))
	s := w.Sit(LaunchOf(NodeC, LifeC), NewStageDisk(t, 2))
	a, err := s.Begin()
	if err != nil {
		t.Logf("refused before anything is stopped: %v", err)
		return
	}
	t.Errorf("the command was taken, B and C are stopped for good, and the attempt is %s: %s", s.Waits(a), s.Detail(a))
}

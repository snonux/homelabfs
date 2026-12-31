//go:build linux

package daemoncli

// Attacks of the review of ad5, "a daemon started again in its guest" (docs/reviews/REVIEW-ad5-restart.md).

import (
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
)

// Two attempts, each led by a launch of C that was started again in the same guest: the last one has two launches before it, both of which
// had promised or led an earlier attempt.
func TestReviewRestartTwoAttemptsEachBehindARestart(t *testing.T) {
	l := newWholeLab(t)
	l.stopOne(0)
	last := l.begins(2)
	l.waitsForAPerson()
	for range 2 {
		l.stopOne(2)
		l.startOne(2, l.opts())
		var attempt string
		l.p.await("a command that is taken", func() bool {
			r, _, err := l.give(2, "takeover-start", append(l.named(), "--supersede", last)...)
			attempt = r.Attempt
			return err == nil && attempt != ""
		})
		last = attempt
		l.comesTo(2, "the wait for a person", func(c *admin.TakeoverController) bool { return c.Approval != nil })
	}
	l.approvesEach(last)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != last {
		t.Fatalf("%+v", c)
	}
	l.nowStops(1, 0, 0)
}

// takesOver gives the command at C until it is taken, and approves up to the end.
func (l *coldLab) reviewTakesOver(at int, args []string) {
	l.t.Helper()
	l.leads(at)
	attempt := ""
	l.p.await("a command that is taken", func() bool {
		r, _, err := l.give(at, "takeover-start", args...)
		if err != nil && len(r.Refused) > 0 {
			l.t.Logf("%+v", r.Refused)
		}
		attempt = r.Attempt
		return err == nil && attempt != ""
	})
	l.approvesEach(attempt)
	if c := l.isOver(); c.State != "FINISHED" || c.Attempt != attempt {
		l.t.Fatalf("%+v", c)
	}
}

// The attempt has closed B and C and waits for a person. Then the daemon of B, whose launch the authority names as the partner, is started
// again in its guest: its memory is gone, and B2 has to join an authority that B1 promised away.
func TestReviewRestartOfThePartnerBehindItsOwnPromise(t *testing.T) {
	l := newColdLab(t)
	l.stopOne(0)
	first := l.begins(2)
	l.waitsForAPerson()
	l.stopOne(1)
	l.startsHere(1)
	r, _, err := l.give(2, "takeover-start", append(l.named(), "--supersede", first)...)
	if err == nil {
		t.Fatalf("a B without its memory passes for the one before: %+v", r)
	}
	l.reviewTakesOver(2, append(l.named(), "--cold", "--supersede", first))
	l.nowStops(1, 0, 0)
	l.servesAgain()
}

// B alone was started again, twice, in its guest. C ran on and knew the B of before. A lives until the broker stops it.
func TestReviewRestartOfBAloneTwice(t *testing.T) {
	l := newColdLab(t)
	for range 2 {
		l.stopOne(1)
		l.startsHere(1)
	}
	l.reviewTakesOver(2, append(l.named(), "--cold"))
	l.nowStops(1, 0, 0)
	l.servesAgain()
}

// A former sequencer (A) is back under a successor and is started again in its guest, and so is C, the partner of that successor. Then the
// sequencer of the successor is lost: both of the pair close a launch before them.
func TestReviewRestartOfTheNextPairBehindATakeover(t *testing.T) {
	for _, at := range []int{0, 2} {
		l := newColdAgain(t)
		for _, m := range []int{2, 0} {
			l.stopOne(m)
			l.startsHere(m)
		}
		l.settled2(2, 0)
		before := l.rig.Stops(l.node(1))
		l.reviewTakesOver(at, append(l.named2(), "--cold"))
		if got := l.rig.Stops(l.node(1)) - before; got != 1 {
			t.Fatal("stops of the lost sequencer:", got)
		}
		l.has(0)
	}
}

// B is lost and A stays. C was started again in its guest in the middle of the attempt.
func TestReviewRestartOfCWhileTheOwnerStays(t *testing.T) {
	l := &coldLab{wholeLab: newWholeLab(t)}
	l.losesB()
	l.goesDown(1)
	first := l.ownerStaysOnce("--stops-recorded")
	l.stopOne(2)
	l.startsHere(2)
	l.joined2(2)
	second := l.ownerStaysOnce("--supersede", first, "--stops-recorded")
	if c := l.goesThroughIt(second); c.State != "FINISHED" {
		t.Fatalf("%+v", c)
	}
	l.nowStops(0, 1, 0)
	l.servesWithout("new")
	l.authorityIs(0, 2)
}

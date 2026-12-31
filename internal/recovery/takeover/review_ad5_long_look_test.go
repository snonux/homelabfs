package takeover

// Attacks of the independent review of the line of a busy node (task ad5; docs/reviews/REVIEW-ad5-long-look.md). The test of finding 4
// was turned round with its cure.

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// Finding 4: the line goes when the node has answered, and does not wait for the end of the step. Before the cure the asks of the other node
// and the frames that move went on under "C is at work".
func TestReviewLongLookLineStays(t *testing.T) {
	d := surveyed3(t)
	var last Stand
	s, err := d.open(t.Context(), launch(nodeB, lifeB), newDisk(t, 1, vfs.Lose, vfs.Lose), newDisk(t, 2, vfs.Lose, vfs.Lose), func(s Stand) { last = s })
	if err != nil {
		t.Fatal(err)
	}
	busy, stale, shown := 20, 0, 0
	d.before = func(q *ReportCall) error {
		is := last.Hold == transition.Waiting && strings.Contains(last.Detail, id(nodeC).String()+" is at work")
		if is && busy > 0 {
			shown++
		}
		if is && busy == 0 && q.Ask.To.Node == id(nodeB) {
			stale++
		}
		if is && q.Ask.What >= record.ReportSurvey {
			t.Errorf("the line outlives its step: %+v", last)
		}
		return nil
	}
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if q.Ask.What == record.ReportHolds && q.Ask.To.Node == id(nodeC) && busy > 0 {
			busy--
			*part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy}
		}
		return nil
	}
	if got := s.run(s.start(d.command())); got != atI4 {
		t.Fatal(got)
	}
	if stale != 0 || shown == 0 {
		t.Fatalf("%d asks of B under the line of C, which was there for %d asks", stale, shown)
	}
}

// While a node is busy the status is a wait, and the step still runs. A command that names another attempt or none is refused then, one
// that gives the attempt up or replaces it ends the step first, and nothing hangs.
func TestReviewLongLookCommands(t *testing.T) {
	d := surveyed3(t)
	var busy atomic.Bool
	busy.Store(true)
	d.after = func(q ReportCall, part *record.ReportPart) error {
		if q.Ask.What == record.ReportHolds && busy.Load() {
			*part = record.ReportPart{Ask: q.Ask.Ask, By: part.By, State: record.ReportBusy}
		}
		return nil
	}
	x := d.runnerAtC()
	isBusy := func(a At) bool {
		return inAWait(a) && strings.Contains(a.Stand.Detail, "is at work") && a.Stand.Step == "S2"
	}
	a := x.begins(d.command())
	x.until("busy", isBusy)
	if _, err := x.give(d.command()); !slices.Equal(names(err), []string{BlockAttempt}) || !x.At().Runs {
		t.Fatal(err)
	}
	x.until("busy again", isBusy)
	b := x.begins(naming(d.world, nil, a))
	x.until("the next one busy", func(at At) bool { return isBusy(at) && at.Stand.Attempt == b })
	if s, err := x.giveUp(b); err != nil || !s.Over || s.Reason != "ended-by-a-command" {
		t.Fatalf("%+v, %v", s, err)
	}
	if at := x.idle(); !at.Stand.Over || strings.Contains(at.Stand.Detail, "is at work") || !x.closed() {
		t.Fatalf("%+v", at)
	}
}

package daemoncli

// Attacks of the second look at the last cures (task ad5; docs/reviews/REVIEW-ad5-t3.md). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/takeover"
	"git.buetow.org/homelabfs/internal/recovery/transition"
)

// An attempt that nobody goes on with, or an error beside it, has words of its own, and they replace those that say that a stopped
// node can be missing. They say it too.
func TestReviewLastTheStatusKeepsNotKnown(t *testing.T) {
	const says = "takeover.stopped"
	s := takeover.Stand{Attempt: uuidN(60), Step: "D1", Hold: transition.Waiting, Reason: "discovery", Unsure: true}
	if got := shownController(takeover.At{Stand: s, Runs: true}); !strings.Contains(got.Needs, says) {
		t.Fatalf("one that runs: %+v", got)
	}
	damage := fmt.Errorf("%w: bad", participant.ErrNewer)
	restarted := s
	restarted.Attempt, restarted.Reason, restarted.Over = record.UUID{}, "attempt-unknown", true
	for what, at := range map[string]takeover.At{
		"no attempt":  {Stand: restarted},
		"at a start":  {Open: damage},
		"interrupted": {Stand: s},
		"damaged":     {Stand: s, Runs: true, LastErr: damage, Fails: true},
		"unreadable":  {Stand: s, Open: damage},
	} {
		if got := shownController(at); strings.Count(got.Needs, says) != 1 {
			t.Fatalf("%s: %+v", what, got)
		}
	}
	s.Unsure = false
	for what, at := range map[string]takeover.At{"it is known": {Stand: s, Open: damage}, "nothing": {}} {
		if got := shownController(at); strings.Contains(got.Needs, says) {
			t.Fatalf("%s: %+v", what, got)
		}
	}
}

// Without the certificate: commands of all kinds beside the end of the daemon. The end does not wait for its patience, no line
// of the audit is written behind it, and nothing is ever begun.
func TestReviewLastTheEndBesideCommandsWithoutTheCertificate(t *testing.T) {
	for round := range 60 {
		control := withoutRights(t)
		var ended atomic.Bool
		var late atomic.Int32
		audit := func(ctx context.Context, outcome string) error {
			time.Sleep(time.Duration(round%4) * 100 * time.Microsecond)
			if ended.Load() || outcome == "applied" {
				late.Add(1)
			}
			return ctx.Err()
		}
		var wg sync.WaitGroup
		for n := range 6 {
			wg.Go(func() {
				for range 20 {
					r := startOf(control.c)
					if n%3 == 0 {
						r.Volume = uuidN(8).String()
					}
					if reply, err := control.command(t.Context(), r, audit); err == nil && len(reply.Refused) != 1 || reply.Controller != nil {
						t.Errorf("%+v, %v", reply, err)
					}
				}
			})
		}
		time.Sleep(time.Duration(round%7) * 150 * time.Microsecond)
		since := time.Now()
		if err := control.stop(); err != nil || time.Since(since) > 5*time.Second {
			t.Fatal(err, time.Since(since))
		}
		ended.Store(true)
		if err := control.close(); err != nil {
			t.Fatal(err)
		}
		wg.Wait()
		if late.Load() != 0 {
			t.Fatal("a line behind the end, or something was done")
		}
	}
}

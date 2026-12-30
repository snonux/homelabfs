package takeover

// Attacks of the second look at the last cures (task ad5; docs/reviews/REVIEW-ad5-t3.md). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// B may have stopped and C has, and a person moved away both logs of the one attempt that there was. The log of the volume still names
// it, so the controller knows that it does not know. The stand has no attempt, and says that.
func TestReviewLastNoAttemptDoesNotHideTheStoppedNodes(t *testing.T) {
	w, x, a, dir, _ := damagedInAWait(t)
	if len(x.At().Stand.Stopped) == 0 {
		t.Fatal("nobody was asked")
	}
	if err := errors.Join(x.Stop(time.Minute), x.seat.asks.Close()); err != nil {
		t.Fatal(err)
	}
	attempts := "transition-v1/" + id(theCluster).String() + "/attempts/" + a.String()
	if err := errors.Join(x.disk.Simulator.Rename(t.Context(), dir, "kept"), x.disk.Simulator.Rename(t.Context(), attempts, "kept-too")); err != nil {
		t.Fatal(err)
	}
	x = w.runner(launch(nodeC, 90), x.disk.Cut)
	at := x.At()
	if !x.seat.unsure {
		t.Fatal("the controller does not know that it does not know")
	}
	if s := at.Stand; at.Open != nil || !s.Unsure || !s.Over || !s.Person || s.Attempt.Valid() || s.Name() != "NEEDS_OPERATOR(attempt-unknown)" ||
		!strings.Contains(s.Needs(), "the attempt that etcd has") || !strings.Contains(s.Needs(), NeedsUnsure) {
		t.Fatalf("%+v: %s", at, s.Needs())
	}
}

// The log of the asks is damaged and stays so. A command that failed by it, and then one that is refused before it looks: the
// directory is still told, though a look at the logs clears Fails.
func TestReviewLastARefusedCommandKeepsTheDamage(t *testing.T) {
	_, x, a, dir, _ := damagedInAWait(t)
	if _, err := x.giveUp(a); err == nil {
		t.Fatal("ended over a damaged log")
	}
	for range 2 {
		if _, err := Do(t.Context(), x.Runner, "refused", func(ctx context.Context, t Turn) (int, error) { t.Reread(ctx); return 0, nil }); err != nil {
			t.Fatal(err)
		}
		at := x.At()
		if at.Open == nil && !at.Fails {
			t.Fatalf("%s is damaged, and nobody says so: %+v", dir, at)
		}
	}
}

// While the second attempt runs, those are named whom the first one stopped, whose log of the asks was moved away.
func TestReviewLastARunningAttemptNamesTheEarlierStops(t *testing.T) {
	w, x, a, dir, _ := damagedInAWait(t)
	before := x.At().Stand.Stopped
	if err := x.disk.Simulator.Rename(t.Context(), dir, "kept"); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	looks := 0
	w.nodes[id(nodeB)].look = func(context.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		if looks++; looks == 2 {
			w.nodes[id(nodeB)].err = errors.New("away")
		}
	}
	w.mu.Unlock()
	b := x.begins(naming(w, nil, a)) // without takeover-end before
	at := x.until("waiting in D1", func(at At) bool { return inAWait(at) && at.Stand.Attempt == b && at.Stand.Step == "D1" })
	named := map[record.UUID]bool{}
	for _, n := range at.Stand.Stopped {
		named[n] = true
	}
	for _, n := range before {
		if !named[n] {
			t.Fatalf("%s is stopped, and %+v", n, at.Stand)
		}
	}
}

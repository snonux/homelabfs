package takeover

// Attacks of the review of the cures (task ad5; docs/reviews/REVIEW-ad5-t13.md, "The cures"). A test with Shows in its name
// passes while the finding is there.

import (
	"context"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// D1 was told of a launch and a line stood against the attempt in the same look, so its log of the asks only began: that log
// takes no reservation, and etcd has none. All the same the stand says that the volume serves nothing until a later attempt
// finishes, also after a restart, though every gate is open.
func TestReviewR3ShowsAnAttemptThatOnlyBeganIsCalledReserved(t *testing.T) {
	w, _ := fenced(t)
	s, later, looks := w.atC(), launch(nodeA, 77), 0
	x := w.nodes[id(nodeB)]
	x.look = func(context.Context) {
		w.mu.Lock()
		defer w.mu.Unlock()
		looks++
		x.facts.Launches = nil
		if x.facts.Room = looks != 2; looks == 2 { // that of D1
			x.facts.Launches = []record.Launch{later}
		}
	}
	a := s.start(w.command())
	s.run(a)
	x.look, x.facts.Room, x.facts.Launches = nil, true, nil
	asked, ok, err := s.asked(a.ID())
	if err != nil || !ok || asked.Finds() || asked.Reserved != nil || !slices.Contains(asked.Told, later) {
		t.Fatal(asked, ok, err)
	}
	if by, _ := w.reservedBy(); by != (record.UUID{}) {
		t.Fatalf("etcd has a reservation of %v", by)
	}
	check := func(when string, at Stand, err error) {
		t.Helper()
		if err != nil || !at.Over || !at.Reserved || !strings.Contains(at.Needs(), NeedsReserved) {
			t.Fatalf("%s: cured? %v; %s; %v", when, at, at.Needs(), err)
		}
	}
	at, _, err := s.Last(t.Context(), id(volume))
	check("in this process", at, err)
	_ = s.asks.Close()
	at, _, err = w.sit(launch(nodeC, 90), s.disk).Last(t.Context(), id(volume))
	check("after a restart", at, err)
}

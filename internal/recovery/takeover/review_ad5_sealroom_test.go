package takeover

import (
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Finding 1 of docs/reviews/REVIEW-ad5-seal-and-room.md: S2 will bring C 200 MiB, the controller knows it by the work of both, and nothing
// is said. Whoever cures that turns the want round.
func TestReviewSRShowsALookThatKnowsWhatS2Brings(t *testing.T) {
	w := newWorld(t)
	w.nodes[id(nodeB)].facts.Work = []record.JournalWork{{Stream: streamOf(launch(nodeB, lifeB)), Bytes: 200 << 20}}
	_, l, err := w.atB().look(t.Context(), w.command(), record.UUID{})
	if err != nil {
		t.Fatal(err)
	}
	if len(l) != 0 {
		t.Fatalf("it is refused now: %+v", l)
	}
}

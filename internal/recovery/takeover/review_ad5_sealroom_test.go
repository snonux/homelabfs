package takeover

import (
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// roomOf is a node with room for 65 MiB more than it wants itself, and what it has of B's journal.
func roomOf(has uint64) *record.FactsSpace {
	return &record.FactsSpace{Places: []record.FactsPlace{{Place: record.PlaceJournals, Free: 100 << 20, Wants: 35 << 20}}, Journals: []record.JournalWork{{Stream: streamOf(launch(nodeB, lifeB)), Bytes: has}}}
}

func roomLines(l lines) (out []string) {
	for _, x := range l {
		if x.Name == BlockRoom {
			out = append(out, x.Reason)
		}
	}
	return out
}

// Finding 1 of docs/reviews/REVIEW-ad5-seal-and-room.md, turned round: S2 will bring C 200 MiB, the controller knows it by what both have, and
// refuses it before anything is stopped, wherever it runs.
func TestReviewSRShowsALookThatKnowsWhatS2Brings(t *testing.T) {
	w := newWorld(t)
	w.nodes[id(nodeB)].facts.Work = []record.JournalWork{{Stream: streamOf(launch(nodeB, lifeB)), Bytes: 200 << 20}}
	w.nodes[id(nodeB)].facts.Space, w.nodes[id(nodeC)].facts.Space = roomOf(200<<20), roomOf(0)
	for _, c := range []*seat{w.atB(), w.atC()} {
		_, l, err := c.look(t.Context(), w.command(), record.UUID{})
		if err != nil {
			t.Fatal(err)
		}
		want := "node " + id(nodeC).String() + ": 100 MiB are free in the directory of the journals, and a takeover may need 235, with 200 for what the other node brings"
		if got := roomLines(l); len(l) != 1 || !slices.Equal(got, []string{want}) || !strings.Contains(l[0].Needs, "make room") {
			t.Fatalf("%+v", l)
		}
	}
	w.nodes[id(nodeC)].facts.Space.Places[0].Free = 235 << 20
	if _, l, err := w.atB().look(t.Context(), w.command(), record.UUID{}); err != nil || len(l) != 0 {
		t.Fatalf("with room for all: %+v %v", l, err)
	}
}

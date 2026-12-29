package normalnode

// Attacks of the second look at the last cures (task ad5; docs/reviews/REVIEW-ad5-t3.md).

import (
	"context"
	"errors"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Three healthy nodes whose journals and copies were trimmed by the real trims have no trace of a loss, with the round open and after an end.
func TestReviewLastHealthyTrimmedNodesHaveNoTrace(t *testing.T) {
	w := newTrimWorld(t, 9911)
	for k := range trimKinds {
		w.finish(w.kind(k))
	}
	for i, s := range w.svc {
		if s == nil {
			continue
		}
		if lost, err := s.lostFrames(t.Context()); lost || err != nil {
			t.Errorf("node %d: %v %v", i, lost, err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if lost, err := s.lostFrames(t.Context()); lost || err != nil {
			t.Errorf("node %d behind the end: %v %v", i, lost, err)
		}
		over, cancel := context.WithCancel(t.Context())
		cancel()
		if lost, err := s.lostFrames(over); lost || err != nil && !errors.Is(err, errPlanTime) {
			t.Errorf("node %d without time: %v %v", i, lost, err)
		}
	}
}

// Only the words about a node that left are dropped. One about a node that is admitted stays a wait, whichever stream it names.
func TestReviewLastAWordAboutAnAdmittedNodeStays(t *testing.T) {
	u := newUnopened(t)
	for _, node := range u.auth.Admitted {
		if node == u.c.self.Node {
			continue
		}
		s := record.OriginStream{Origin: node, Journal: id(222)}
		d := planDisk{words: map[record.OriginStream][]record.NormalRef{s: {{Stream: s, Sequence: 3}}}}
		u.c.compareWords(t.Context(), u.auth, &d)
		if !slices.ContainsFunc(d.streams, func(p planStream) bool { return p.stream == s && p.err != nil }) {
			t.Errorf("%s: %+v", node, d.streams)
		}
	}
}

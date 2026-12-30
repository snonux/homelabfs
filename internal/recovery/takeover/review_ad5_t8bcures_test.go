package takeover

// Attacks of the independent review of the cures of T8b (docs/reviews/REVIEW-ad5-t8b.md, "The cures"; task ad5).

import (
	"context"
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/selection"
)

// The answer of the first node is there, that of the second one is lost, and a frame of A comes in at the first one. The answer that
// was there before does not count: both are asked again.
func TestReviewT8bCuresAnOldAnswerIsNoAgreement(t *testing.T) {
	d := surveyed3(t)
	s := d.atC()
	asked := 0
	d.after = func(q ReportCall, _ *record.ReportPart) error {
		if q.Ask.What != record.ReportSurvey {
			return nil
		}
		if asked++; asked != 2 {
			return nil
		}
		b, a := d.papers[id(nodeB)], launch(nodeA, lifeA)
		if q.Ask.To.Node == id(nodeB) {
			b = d.papers[id(nodeC)]
		}
		b.frames[streamOf(a)] = append(b.frames[streamOf(a)], d.filler(a, uint64(len(b.frames[streamOf(a)])+1), 0))
		return errors.New("the answer is lost")
	}
	a := s.start(d.command())
	if got := s.stops(a); !strings.HasPrefix(got, "WAITING(no-answer:") {
		t.Fatal(got, a.detail)
	}
	if got := s.stops(a); got != "NEEDS_OPERATOR(surveys-differ)" {
		t.Fatal(got, a.detail)
	}
	if asked != 4 {
		t.Fatalf("%d asks", asked)
	}
	for _, c := range complete(a) {
		if strings.HasPrefix(c, "S5") {
			t.Fatal(c)
		}
	}
}

// What S4 gets behind S2 has no frames any more. Whoever proves an equivalent from the records and the names is right, and the
// controller goes on beside it.
func TestReviewT8bCuresS4GetsNoFrames(t *testing.T) {
	d := surveyed3(t)
	proves, calls := d.close.Survey.Equivalents, 0
	d.close.Survey.Equivalents = func(ctx context.Context, s Survey) ([]selection.Equivalent, error) {
		calls++
		for _, set := range s.Sets {
			if len(set.Records) == 0 || len(set.Refs) != len(set.Records) || set.Reporter().Node == (record.UUID{}) {
				t.Errorf("a report without what S4 needs: %+v", set)
			}
			if len(set.Frames) != 0 {
				t.Errorf("%d frames are kept for the whole attempt", len(set.Frames))
			}
		}
		return proves(ctx, s)
	}
	s := d.atC()
	a := s.start(d.command())
	if got := s.run(a); got != atM4 || calls == 0 {
		t.Fatal(got, a.detail, calls)
	}
}

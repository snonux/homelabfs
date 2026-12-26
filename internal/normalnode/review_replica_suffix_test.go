package normalnode

import (
	"context"
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/fsservice"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// Keep A's original two selection certificates and independent publication
// frontier. A journal position can hold only one record, even when both
// slots look consistent in isolation.
func TestReviewSuffixJointPositions(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6541)
	for _, mode := range []string{"same acceptance", "acceptances reversed", "same origin position"} {
		t.Run(mode, func(t *testing.T) {
			tail := *in.Published
			tail.Claims = slices.Clone(tail.Claims)
			first, next := *tail.Claims[0].Evidence, tail.Claims[1].Evidence
			first.Acceptances = slices.Clone(first.Acceptances)
			first.Sources = slices.Clone(first.Sources)
			tail.Claims[0].Evidence = &first
			if first.Acceptances[1].Stream != next.Acceptances[0].Stream || first.Acceptances[1].Sequence >= next.Acceptances[0].Sequence {
				t.Fatal("need consecutive remote writes with the same recipient")
			}
			switch mode {
			case "same acceptance":
				first.Acceptances[1] = next.Acceptances[0]
			case "acceptances reversed":
				first.Acceptances[1].Sequence = next.Acceptances[1].Sequence + 1
			case "same origin position":
				reviewMoveSuffixResult(t, &first, next)
			}
			bad := in
			bad.Published = &tail
			rejectBootstrap(t, r, bad)
		})
	}
}

func reviewMoveSuffixResult(t *testing.T, first, next *logicalview.Evidence) {
	t.Helper()
	rec, err := record.DecodeNormal(next.Proof)
	if err != nil {
		t.Fatal(err)
	}
	choice := rec.Payload.(record.SlotSelection).Choice
	result, err := record.DecodeNormal(first.Result)
	if err != nil || result.Stream != choice.Stream || result.Sequence >= choice.Sequence {
		t.Fatal("need one origin stream", err)
	}
	result.Sequence = choice.Sequence
	first.Result, err = record.EncodeNormal(result)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := record.NormalReference(first.Result)
	if err != nil {
		t.Fatal(err)
	}
	first.Sources[0].Through, first.Sources[0].Last = ref.Sequence, ref
}

// The ordinary path gives A DURABLE of the result, not an earlier frame.
// Retaining one good witness cannot explain a second contradictory one.
func TestReviewSuffixResultCoverage(t *testing.T) {
	_, r, in := bootstrapFixture(t, 6542)
	for _, mode := range []string{"short", "different last", "conflict beside good"} {
		t.Run(mode, func(t *testing.T) {
			tail := *in.Published
			tail.Claims = slices.Clone(tail.Claims)
			e := *tail.Claims[1].Evidence
			tail.Claims[1].Evidence = &e
			ref, err := record.NormalReference(e.Result)
			if err != nil || len(e.Sources) != 1 || e.Sources[0].Last != ref {
				t.Fatal("need exact durable result evidence", err)
			}
			s := e.Sources[0]
			s.Last.SHA256[0] ^= 1
			if mode == "short" {
				s = tail.Claims[0].Evidence.Sources[0]
			}
			if mode == "conflict beside good" {
				e.Sources = append(slices.Clone(e.Sources), s)
			} else {
				e.Sources = []record.SourceCoverage{s}
			}
			bad := in
			bad.Published = &tail
			rejectBootstrap(t, r, bad)
		})
	}
}

type reviewSuffixCheck func(logicalview.Check)

func (check reviewSuffixCheck) Check(ctx context.Context, c logicalview.Check) error {
	check(c)
	return ctx.Err()
}

// A caller that reuses the supplied buffer during recovery must not
// turn a checked COMMIT into NO_EFFECT with its certificate unchanged.
// Either copying the original or refusing the change is sufficient.
func TestReviewSuffixDecisionAfterPreflight(t *testing.T) {
	w, r, in := bootstrapFixture(t, 6543)
	last := in.Published.Claims[1].Evidence
	if last.NoEffect {
		t.Fatal("need a COMMIT")
	}
	in.View.Verifier = reviewSuffixCheck(func(c logicalview.Check) {
		if c.Phase == logicalview.Recovery {
			last.NoEffect = true
		}
	})
	before := in.View.Budget.Usage()
	s, err := fsservice.BootstrapReplica(t.Context(), r, in)
	if !last.NoEffect {
		t.Fatal("recovery hook never ran")
	}
	if err != nil {
		if s != nil || before != in.View.Budget.Usage() {
			t.Fatal("leaked rejected bootstrap")
		}
		return
	}
	w.sameAsA(s)
	end := in.Published.Through
	for _, durable := range []bool{false, true} {
		if err := s.MarkBacking(t.Context(), end, durable, []byte("backed")); err != nil {
			t.Fatal(err)
		}
	}
	claims := in.Published.Claims
	ids := []record.UUID{claims[0].Stage.Claim, claims[1].Stage.Claim}
	if err := s.Retire(t.Context(), end, ids, []byte("retired")); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil || before != in.View.Budget.Usage() {
		t.Fatal("leaked private store", err)
	}
}

package participant

import (
	"testing"

	"git.buetow.org/homelabfs/internal/vfs"
)

// D5 asks Takes too, behind the answers that D3 and D4 of the same attempt stored. What D1 let through must not end there: both nodes are stopped by
// then, and the next attempt would be refused as well (second look of docs/reviews/REVIEW-ad5-leftovers.md).
func TestReviewOverTakesAtD5WhatD1Took(t *testing.T) {
	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = answersOfOne
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	if err := s.TakesAttempt(gateAnswer(t, 7).Results[0].Predecessor); err != nil {
		t.Fatal("D1:", err)
	}
	if _, err := s.put(t.Context(), gateAnswer(t, 7)); err != nil {
		t.Fatal("D3:", err)
	}
	if err := s.TakesAttempt(gateAnswer(t, 7).Results[0].Predecessor); err != nil {
		t.Errorf("D5 of the same attempt, with room for %d answers more: %v", maxAnswers-1, err)
	}
}

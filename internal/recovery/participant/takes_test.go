package participant

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/transition"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A takeover begins only if the answers of a whole attempt fit, and a store with room for a few still takes them.
func TestTakesWantsRoomForAWholeAttempt(t *testing.T) {
	if len(transition.Steps) > answersOfOne {
		t.Fatalf("an attempt has %d steps", len(transition.Steps))
	}
	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = answersOfOne + 1
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	for n := range 3 {
		if err := s.Takes(); (err == nil) != (n < 2) || n == 2 && !errors.Is(err, ErrFull) {
			t.Fatalf("with %d answers: %v", n, err)
		}
		if _, err := s.put(t.Context(), gateAnswer(t, byte(n+1))); err != nil {
			t.Fatal(n, err)
		}
	}
}

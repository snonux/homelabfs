package participant

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/vfs"
)

// A takeover begins only if the answers of a whole attempt fit. One that this node answered already goes on until the store is full, and a store with
// room for a few still takes them.
func TestTakesAttemptWantsRoomForAWholeOne(t *testing.T) {
	steps := 0
	for n := range uint16(256) {
		if isStep(n) {
			steps++
		}
	}
	if steps != answersOfOne {
		t.Fatalf("an attempt has %d steps with an answer", steps)
	}
	defer func(n int) { maxAnswers = n }(maxAnswers)
	maxAnswers = answersOfOne + 1
	s := openStore(t, newDisk(t, 1, vfs.Lose))
	began, next := gateAnswer(t, 1).Results[0].Predecessor, record.Hash{0xaa}
	for n := range maxAnswers + 1 {
		if err := s.TakesAttempt(next); (err == nil) != (n < 2) || n >= 2 && !errors.Is(err, ErrFull) {
			t.Fatalf("with %d answers, another authority: %v", n, err)
		}
		if err := s.TakesAttempt(began); (err == nil) != (n < maxAnswers) {
			t.Fatalf("with %d answers, the authority of the attempt: %v", n, err)
		}
		if n == maxAnswers {
			break
		}
		if _, err := s.put(t.Context(), gateAnswer(t, byte(n+1))); err != nil {
			t.Fatal(n, err)
		}
	}
}

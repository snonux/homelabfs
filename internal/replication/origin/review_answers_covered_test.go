package origin

import "testing"

// A choice that waits for a second disk is an operation without its reply: the word of its origin about its answers stays at its slot, also
// after ForgetAnswered and after the choice went.
func TestReviewAnsweredBelowStopsAtAChoiceThatWaits(t *testing.T) {
	w, through := coveredWorld(t)
	*through = 1 << 20
	w.talked(1, 1) // its choice went at once
	*through = 0
	choice, sent := w.committed(2, 2)
	if len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
	below := func(when string) {
		t.Helper()
		w.o.ForgetAnswered()
		if got := w.o.AnsweredBelow(w.hash, 9); got != 2 {
			t.Errorf("%s: below %d", when, got)
		}
	}
	below("no second disk")
	if sent := w.secondDisk(); len(sent) != 0 {
		t.Fatalf("sent %v", sent)
	}
	*through = choice.Sequence
	if sent := w.secondDisk(); len(sent) == 0 {
		t.Fatal("the choice stayed")
	}
	below("the choice went")
}

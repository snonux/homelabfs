package exclusion_test

// An attack of the reviewer on the stop of a launch that no join record names (task ad5, T15; docs/reviews/REVIEW-ad5-t15.md).

import "testing"

// A's guest had three launches: the first with a recorded stop, the second joined and ended by itself, and the third is there now and joined
// nothing. No stop of the third proves the end of the second, so none should be ordered (Excluder.alone). It is: proveNext hands no other
// launch over. Then a person is asked again and again for a stop of the second, which is over. The cure turns this test round.
// The third was started by an older launch guard: where the guard recorded that start, it proves the second over
// (TestALaterGuestOfAThatNobodyJoined).
func TestReviewT15bShowsAStopForNothing(t *testing.T) {
	b, _, _ := overAndBack(t)
	b.end(10)
	second := launch(nodeA, 42)
	b.joins(second, target(b, nodeA))
	b.rig.OldGuard = true
	b.rig.Boot(id(nodeA), 41, true)
	third := target(b, nodeA)
	c := b.attempt(11, second)
	for range 8 {
		_, err := b.step(c)
		if err == nil {
			t.Fatal("a proof of a launch that nobody saw end")
		}
		t.Log(err)
	}
	if b.provenIn(c, b.runs[len(b.runs)-1].Guest) {
		t.Fatal("the second launch is proven to be over")
	}
	if n := b.rig.Stops(id(nodeA)); n != 2 || !b.provenIn(c, third) || len(b.rig.Sent) < 4 {
		t.Fatalf("%d stops, %d requests: it is cured, turn this test round", n, len(b.rig.Sent))
	}
}

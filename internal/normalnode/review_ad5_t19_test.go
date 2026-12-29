package normalnode

// Attack of the independent review of T19 (task ad5; docs/reviews/REVIEW-ad5-t18.md, "Part T19"), finding 1.

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// A real node that kept the promise of C1 names no block for it, as the attempt is in its list of the answered ones. The
// controller looks at exactly these facts right before C3, at each try of C4, and at the start of the next attempt. The next
// launch here has the promise and not the answers, which are on another disk: then the floor is a block. With them it is none
// (TestOwnFactsBehindAPromise).
func TestReviewAd5T19ANodeSaysItsOwnPromiseIsNoBlock(t *testing.T) {
	for _, role := range []int{roleB, roleC} {
		h, n, _ := serves(t, role)
		if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); err != nil {
			t.Fatal(err)
		}
		if f := h.facts(n); slices.Contains(factNames(f), BlockStopped) {
			t.Fatalf("behind D3: %v", factNames(f))
		}
		ask := h.ask(n, participant.StepPromise)
		if _, err := askDoor(t.Context(), n.takeover.door, ask); err != nil {
			t.Fatal(err)
		}
		if f := h.facts(n); slices.Contains(factNames(f), BlockStopped) || !slices.Contains(f.Answered, ask.Key.Attempt) || f.Epoch != 5 {
			t.Fatalf("behind C1: %v %v", factNames(f), f.Answered)
		}
		if f := h.facts(h.restarted(n)); !slices.Contains(factNames(f), BlockNotInstalled) {
			t.Fatalf("the next launch, without the answers: %v", factNames(f))
		}
	}
}

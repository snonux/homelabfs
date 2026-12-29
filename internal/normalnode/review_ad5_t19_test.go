package normalnode

// Attack of the independent review of T19 (task ad5; docs/reviews/REVIEW-ad5-t18.md, "Part T19"), finding 1.

import (
	"slices"
	"testing"

	"git.buetow.org/homelabfs/internal/recovery/participant"
)

// A real node that kept the promise of C1 says STOPPED_HERE from then on, though the attempt is in its list of the answered
// ones; its next launch says NOT_INSTALLED. The controller looks at exactly these facts right before C3, at each try of
// C4, and at the start of the next attempt. The cure turns this round.
func TestReviewAd5T19ANodeSaysItsOwnPromiseIsABlock(t *testing.T) {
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
		if f := h.facts(n); !slices.Contains(factNames(f), BlockStopped) || !slices.Contains(f.Answered, ask.Key.Attempt) {
			t.Fatalf("cured? behind C1: %v %v", factNames(f), f.Answered)
		}
		if f := h.facts(h.restarted(n)); !slices.Contains(factNames(f), BlockNotInstalled) {
			t.Fatalf("cured? the next launch: %v", factNames(f))
		}
	}
}

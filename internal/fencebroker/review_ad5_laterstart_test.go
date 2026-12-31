package fencebroker_test

// The review of "a later start of the guest" (docs/reviews/REVIEW-ad5-later-start.md).

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// Shows: a request to stop a launch that is over by a later start, as one that was stored before that start, is taken by the broker. It proves nothing new, and
// it revokes: the guest that runs has a tombstone without a grant from then on, and its next start needs a proof given up by a person, though the later start is the proof.
func TestReviewShowsARequestAboutALaunchThatIsOverCostsTheNextOne(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
	r.starts(first)
	r.starts(second)
	r.provesBy("before the request", first, second, second, 2)
	r.unknownStop(first, 1)
	r.provesBy("behind it", first, second, second, 2)
	if err := r.b.CheckLaunch(r.VM(0), second); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Fatal("the present launch keeps its permission:", err)
	}
	if err := r.Authorize(third); !errors.Is(err, fencebroker.ErrUnproven) {
		t.Fatal("the later start counts as the proof:", err)
	}
}

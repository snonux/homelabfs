package fencebroker_test

// The review of "a later start of the guest" (docs/reviews/REVIEW-ad5-later-start.md).

import (
	"errors"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
)

// Finding 3, closed: a request to stop a launch that is over by a later start, as one that was stored before that start, is refused before anything of it is
// written but the audit record of every refusal. So it revokes nothing: the guest that runs keeps its permission, needs no grant, and the later start stays the proof.
func TestReviewARequestAboutALaunchThatIsOverRevokesNothing(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
	r.starts(first)
	r.starts(second)
	r.provesBy("before the request", first, second, second, 2)
	before := r.files()
	for range 2 {
		if res, err := r.b.Submit(t.Context(), r.RequestOn(0, first, 1)); !errors.Is(err, fencebroker.ErrInhibited) || res.Outcome != 0 {
			t.Fatal(res, err)
		}
	}
	for name := range r.files() {
		if _, old := before[name]; !old && !strings.HasPrefix(name, "audit/") {
			t.Error("written:", name)
		}
	}
	if r.Stops() != 0 {
		t.Error("a guest was stopped")
	}
	r.provesBy("behind it", first, second, second, 2)
	if err := r.b.CheckLaunch(r.VM(0), second); err != nil {
		t.Fatal(err)
	}
	r.stop(second, 2) // the last launch can be stopped as ever
	r.grant(third)
}

// The store of a build that took such a request has the tombstone. The guest that runs needs a grant for its next start, and the later start is the proof for
// that: no person gives one up. A start by an older guard, which could start the first launch again, is none.
func TestReviewALaterStartIsTheProofForAGrant(t *testing.T) {
	t.Parallel()
	for _, inTurn := range []bool{true, false} {
		r := newRestarter(t)
		first, second, third := r.Old(0), r.Fresh(1), r.Fresh(2)
		r.starts(first)
		if inTurn {
			r.starts(second)
		} else {
			r.put(fencebroker.PutStart(r.store, r.VM(0), second, machine(1, 1)))
		}
		r.Host(true, 0)
		if res, err := r.SubmitAgain(r.RequestOn(0, first, 1)); err != nil || res.Outcome != fencebroker.Unknown {
			t.Fatal(res, err)
		}
		if err := r.b.CheckLaunch(r.VM(0), second); !errors.Is(err, fencebroker.ErrInhibited) {
			t.Fatal(err)
		}
		if err := r.Authorize(third); inTurn && err != nil || !inTurn && !errors.Is(err, fencebroker.ErrUnproven) {
			t.Fatal(inTurn, err)
		}
		if inTurn {
			r.starts(third)
			r.provesBy("the first", first, third, second, 2)
			r.provesBy("the one that had no grant", second, third, third, 8)
		}
	}
}

func (r *rebooter) files() map[string]bool {
	r.t.Helper()
	names, err := r.store.List("")
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

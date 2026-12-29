package normalnode

// Attacks of the review of T9c (docs/reviews/REVIEW-ad5-t3.md, "T9c and T9d"). A test with Shows in its name
// passes while the finding is there; the cure turns it round.

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/participant"
	"git.buetow.org/homelabfs/internal/recovery/promise"
)

// An answer of D3 is stored, and then the write of D4 ends uncertainly: the store has failed, and this launch
// answers nothing more. The facts name a block for it, though Gates.Held says only GATES_STOPPED then.
func TestReviewT9cAFailedStoreBehindAnAnswerIsABlock(t *testing.T) {
	for _, before := range []bool{false, true} {
		h, n, root := serves(t, roleC)
		if before {
			if _, err := askDoor(t.Context(), n.takeover.door, h.ask(n, participant.StepGate)); err != nil {
				t.Fatal(err)
			}
		}
		ask := h.ask(n, participant.StepPreserve)
		root.fail = ask.Key.Attempt.String()
		if _, err := askDoor(t.Context(), n.takeover.door, ask); !errors.Is(err, participant.ErrFailed) {
			t.Fatal(err)
		}
		next := h.ask(n, participant.StepGate)
		next.Key.Attempt = laterAttempt
		if _, err := askDoor(t.Context(), n.takeover.door, next); !errors.Is(err, participant.ErrFailed) {
			t.Fatalf("the next attempt is answered: %v", err)
		}
		if got := slices.Contains(factNames(h.facts(n)), BlockStopped); !got {
			t.Fatalf("answered before %v: STOPPED_HERE is %v", before, got)
		}
	}
}

// A held node says what the last try of an install found. A promise since then closed the authority, and the
// facts of that moment say so, before the next try.
func TestReviewT9cAHeldNodeSaysAPromiseBeforeItsNextTry(t *testing.T) {
	h := gateAnswered(t)
	n := h.start()
	h.held(n, HeldGates, FloorComplete)
	p, err := record.DecodeTransitionPromise(h.promise(5))
	if err != nil {
		t.Fatal(err)
	}
	if r, err := n.Promises().Promise(t.Context(), h.auth, p, h.grants); err != nil || r.Outcome != promise.Accepted {
		t.Fatal(r, err)
	}
	if err := n.promises.Shut(h.auth); !errors.Is(err, promise.ErrClosed) {
		t.Fatal(err)
	}
	if f := h.facts(n); !slices.Contains(factNames(f), BlockNotInstalled) || f.Epoch != 5 {
		t.Fatalf("epoch %d %v", f.Epoch, factNames(f))
	}
	if _, err := n.InstallAuthority(); err == nil {
		t.Fatal("installed")
	}
	if f := h.facts(n); !slices.Contains(factNames(f), BlockNotInstalled) {
		t.Fatalf("after the next try: %v", factNames(f))
	}
}

// A second question is told busy, and leaves the stop function of the look that runs in its place: the end of the
// daemon reaches that look.
func TestReviewT9cABusyQuestionLeavesTheStopOfTheLook(t *testing.T) {
	for _, second := range []bool{false, true} {
		h := newHeldNode(t, &TakeoverOptions{Pause: time.Nanosecond})
		n := h.start()
		begun := make(chan struct{})
		ctx, stop := context.WithTimeout(context.Background(), time.Minute)
		out, err := n.takeover.looks.begin(stop, func() planDisk { close(begun); <-ctx.Done(); return planDisk{} })
		if err != nil {
			t.Fatal(err)
		}
		<-begun
		if second {
			if m := n.tellFacts(t.Context(), record.Launch{Node: id(3), Incarnation: id(31)}); m.State != record.FactsBusy {
				t.Fatalf("%+v", m)
			}
		}
		err = n.takeover.looks.end(time.Now().Add(300 * time.Millisecond))
		if err != nil {
			t.Errorf("a second question %v: %v", second, err)
		}
		stop()
		<-out
	}
}

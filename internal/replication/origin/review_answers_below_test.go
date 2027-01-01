package origin

import (
	"fmt"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// The word of an origin that it awaits nothing below a slot is never taken back, whatever comes between: each order of the two answers, a
// session that ends, a cancel, a denial, ForgetAnswered and a second install. An operation that has its grant holds the word at its slot from
// the grant to the whole answer, also if the origin is gated for good.
func TestReviewAnsweredBelowIsNeverTakenBack(t *testing.T) {
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, accepted := range []bool{false, true} { // which of the two answers comes first
		t.Run(fmt.Sprint("RESULT_ACCEPT first ", accepted), func(t *testing.T) {
			w := resumeWorld(t)
			w.talked(1, 1)
			w.talked(2, 2)
			said := uint64(0)
			below := func(when string, limit, want uint64) {
				t.Helper()
				got := w.o.AnsweredBelow(w.hash, limit)
				if got != want || got < said {
					t.Fatalf("%s: below %d, want %d, and it said %d before", when, got, want, said)
				}
				said = got
			}
			below("two answered", 3, 3)
			if _, err := w.o.Submit(ctx, w.request(3)); err != nil {
				t.Fatal(err)
			}
			if _, err := w.o.Submit(ctx, w.request(4)); err != nil {
				t.Fatal(err)
			}
			w.deny(4, replyDenied, uid(0xc0))
			below("asked, not granted", 3, 3) // the grant comes for a later slot
			grant, ref := w.grant(3, 3, nil)
			must(t, w.o.HandleGrant(ctx, grant))
			below("staged", 9, 3)
			prepared, _ := w.accept(3, 3, ref, 1, ref, 0)
			must(t, w.o.HandleAcceptance(ctx, prepared))
			_, choice := w.source.last(t)
			below("chosen", 9, 3)
			chosen, a := w.accept(3, 3, ref, 2, choice, choice.Sequence)
			must(t, w.o.HandleAcceptance(ctx, chosen))
			selected, certificate := w.selection(3, 3, ref, choice, a, 1)
			must(t, w.o.HandleSelection(ctx, selected))
			_, result := w.source.last(t)
			w.o.ForgetAnswered()
			below("its result is durable", 9, 3)
			cut := record.SelectedRef{Slot: w.slot(3), Certificate: certificate}
			published := w.published(ref, result, cut)
			resulted, _ := w.accept(3, 3, ref, 3, result, result.Sequence)
			if accepted {
				must(t, w.o.HandleAcceptance(ctx, resulted))
			} else {
				must(t, w.o.HandlePublished(ctx, published))
			}
			below("one of the two answers", 9, 3)
			if got := w.o.AnsweredBelow(record.Hash{1}, 9); got != 9 {
				t.Errorf("under another authority: %d", got)
			}
			w.o.Away(uid(0xc0))
			below("away", 9, 3)
			must(t, w.o.Return(nextSession, w.cut()))
			must(t, w.o.Resume(ctx))
			w.o.ForgetAnswered()
			below("returned", 9, 3)
			if accepted {
				published.Header.Session = nextSession
				must(t, w.o.HandlePublished(ctx, published))
			} else {
				must(t, w.o.HandleAcceptance(ctx, resulted))
			}
			below("answered", 9, 9)
			w.o.ForgetAnswered()
			for _, late := range []error{w.o.HandleGrant(ctx, grant), w.o.HandleAcceptance(ctx, resulted), w.o.HandleSelection(ctx, selected)} {
				must(t, late)
			}
			below("each message once more", 9, 9)
		})
	}
}

// A grant that had no room in the journal is taken back and comes again: its slot is open meanwhile, so nobody asks for a word beyond it, and
// once it is staged the word stops there, also if the sync of its end fails and the origin is gated for good.
func TestReviewAnsweredBelowStopsAtAnUncertainWrite(t *testing.T) {
	w := resumeWorld(t)
	w.talked(1, 1)
	if _, err := w.o.Submit(ctx, w.request(2)); err != nil {
		t.Fatal(err)
	}
	grant, ref := w.grant(2, 2, nil)
	if err := w.o.HandleGrant(ctx, grant); err != nil {
		t.Fatal(err)
	}
	w.source.fail = func(record.NormalRecord) bool { return true }
	prepared, _ := w.accept(2, 2, ref, 1, ref, 0)
	if err := w.o.HandleAcceptance(ctx, prepared); err == nil {
		t.Fatal("no fault")
	}
	w.o.ForgetAnswered()
	w.o.Away(uid(0xc0))
	if got := w.o.AnsweredBelow(w.hash, 9); got != 2 || w.o.Blocked() == nil {
		t.Errorf("below %d, %v", got, w.o.Blocked())
	}
}

package logicalview_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/logicalview"
)

// writes9h is a retirement of all, and one more write behind it, as beside a client that writes on and starts that come for its own receipts.
func (f *viewFixture) writes9h(t *testing.T, id *byte, last *record.SelectedRef) {
	t.Helper()
	f.retire(t, *last, *id)
	*id++
	*last = f.publish(t, *id, "x")
}

// A client comes again only when more than one retirement went by since it was told to wait. Each of them came for the receipts of others, and one more
// receipt is there each time. It has waited for a start, and may not wait for ever.
func TestReview9hAClientThatComesBackLate(t *testing.T) {
	for _, between := range []int{1, 2, 3} {
		f := tight9g(t, 400)
		id := byte(50)
		last := f.publish(t, id, "x")
		asked := 0
		for ; asked < 20 && errors.Is(f.view.RoomForTransaction(), logicalview.ErrReceipts); asked++ {
			for range between {
				f.writes9h(t, &id, &last)
			}
		}
		t.Logf("%d retirements between two questions: told to wait %d times", between, asked)
		if asked > 2 {
			t.Errorf("%d retirements between two questions: told to wait each time", between)
		}
	}
}

// A pass stays while no transaction came to its files, and the first that did has used it.
func TestReview9hAPassIsUsedOnce(t *testing.T) {
	f := tight9g(t, 400)
	id := byte(50)
	last := f.publish(t, id, "x")
	refused := func(want bool, when string) {
		t.Helper()
		if err := f.view.RoomForTransaction(); errors.Is(err, logicalview.ErrReceipts) != want || err != nil && !want {
			t.Fatalf("%s: %v", when, err)
		}
	}
	refused(true, "at first")
	f.writes9h(t, &id, &last)
	refused(false, "behind the retirement")
	refused(false, "asked again, as nothing was reserved") // the gate refused for another reason
	r, err := f.view.ReserveTransaction(t.Context(), uid(200))
	if err != nil {
		t.Fatal(err)
	}
	r.Discard() // refused before Prepare
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	refused(false, "behind one that was not prepared")
	r = prepared(t, f, 201)
	r.Discard()
	if err := r.Release(); err != nil {
		t.Fatal(err)
	}
	refused(true, "behind one that was prepared")
}

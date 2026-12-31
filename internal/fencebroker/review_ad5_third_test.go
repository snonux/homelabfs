package fencebroker_test

// The third look of the review of a later start (docs/reviews/REVIEW-ad5-later-start.md): the order of the refusals in admit, and the audit record that is
// left out. A test with Shows in its name passes while the finding is there.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
)

const isOver = "no stop of a launch that is over"

func (r *rebooter) audits() []fencebroker.AuditRecord {
	r.t.Helper()
	all, err := r.b.Audit()
	if err != nil {
		r.t.Fatal(err)
	}
	return all
}

// Guards of today start launches in any order, stops are ordered with and without an inventory, some end and some stay open, and the broker is started anew between any
// two of them. The word "over" is only said of a launch behind which another one was started, and each of those hears it: nothing is stopped for it.
// A request that is refused leaves at most one record, and the same one behind it none unless something else happened.
func TestReviewThirdOverIsNeverSaidOfTheLastLaunch(t *testing.T) {
	t.Parallel()
	said, went := 0, 0
	for seed := range uint64(200) {
		rng := rand.New(rand.NewPCG(seed, 7))
		r := newRestarter(t)
		ls := []codec.NodeLaunch{r.Old(0), r.Fresh(1), r.Fresh(2), r.Fresh(3)}
		var order []int // as the guard permitted them
		asked := map[string]bool{}
		for step := range 20 {
			i := rng.IntN(len(ls))
			switch rng.IntN(6) {
			case 0, 1, 4:
				if r.b.RecordStart(r.VM(0), ls[i]) == nil {
					order = append(order, i)
					clear(asked)
				}
				continue
			case 2:
				r.start(&lifeline{left: -1})
			case 3:
				r.start(&lifeline{left: 1 + rng.IntN(5)}) // it can end within a stop, which leaves that open
			}
			var fails error
			if rng.IntN(2) == 0 {
				fails = errors.New("a later launch runs")
			}
			r.InventoryFails(fails)
			nonce := byte(1 + rng.IntN(2))
			before, stops := len(r.audits()), r.Stops()
			_, err := r.b.Submit(t.Context(), r.RequestOn(0, ls[i], nonce))
			r.InventoryFails(nil)
			r.start(&lifeline{left: -1})
			at := slices.Index(order, i)
			later := at >= 0 && order[len(order)-1] != i
			if over := err != nil && strings.Contains(err.Error(), isOver); over && !later {
				t.Fatalf("seed %d step %d: over is said of launch %d, started %v: %v", seed, step, i, order, err)
			} else if over {
				said++
				if n := len(r.audits()) - before; n > 1 || r.Stops() != stops {
					t.Fatalf("seed %d step %d: %d records, %d stops", seed, step, n, r.Stops()-stops)
				}
				key := fmt.Sprint(i, nonce)
				if n := len(r.audits()) - before; asked[key] && n != 0 {
					t.Fatalf("seed %d step %d: recorded again", seed, step)
				}
				asked[key] = !errors.Is(err, errKilled)
			} else if later && err == nil && r.Stops() != stops {
				t.Fatalf("seed %d step %d: launch %d was stopped behind a later start %v", seed, step, i, order)
			} else {
				went++
				clear(asked)
			}
		}
	}
	if said < 50 || went < 50 {
		t.Fatal(said, went)
	}
	t.Log(said, "times over,", went, "others")
}

// The power goes at the write of the refusal. A broker behind that records it, once, and the audit chain is whole.
func TestReviewThirdAPowerCutAtTheRefusal(t *testing.T) {
	t.Parallel()
	for _, after := range []bool{false, true} {
		r := newRestarter(t)
		first := r.Old(0)
		r.starts(first)
		r.starts(r.Fresh(1))
		before := len(r.audits())
		r.start(&lifeline{left: 0, after: after})
		if _, err := r.b.Submit(t.Context(), r.RequestOn(0, first, 1)); !errors.Is(err, errKilled) || !errors.Is(err, fencebroker.ErrInhibited) {
			t.Fatal(after, err)
		}
		for range 3 {
			r.start(&lifeline{left: -1})
			if _, err := r.b.Submit(t.Context(), r.RequestOn(0, first, 1)); !errors.Is(err, fencebroker.ErrInhibited) {
				t.Fatal(after, err)
			}
		}
		if n := len(r.audits()) - before; n != 1 {
			t.Fatal(after, n, "records")
		}
		if _, err := r.ended(first, r.Fresh(1)); err != nil { // the proof does not mind the record, nor that others were left out
			t.Fatal(after, err)
		}
	}
}

// A guard from before the records in turn started a launch again behind another one. That launch runs, so the broker takes a stop of it, as broker-show says. The one
// between the two is over, and the guard of today still starts neither.
func TestReviewThirdALaunchThatCameAgainCanBeStopped(t *testing.T) {
	t.Parallel()
	r := newRestarter(t)
	first, second := r.Old(0), r.Fresh(1)
	for _, l := range []codec.NodeLaunch{first, second, first} {
		r.put(fencebroker.PutStart(r.store, r.VM(0), l, machine(1, 1)))
	}
	r.denies("the one that runs", first, first, fencebroker.ErrNotFound, "no later start")
	if out := r.shows(in(machine(1, 1))); !strings.Contains(out, "only the last run of it can be stopped") && !strings.Contains(out, "is not proven") {
		t.Error(out)
	} else {
		t.Log(out)
	}
	if _, err := r.b.Submit(t.Context(), r.RequestOn(0, second, 1)); err == nil || !strings.Contains(err.Error(), isOver) {
		t.Error("the one between:", err)
	}
	if err := fencebroker.PermitLaunch(r.store, r.VM(0), first); !errors.Is(err, fencebroker.ErrInhibited) {
		t.Error("the guard would start it once more:", err)
	}
	if res, err := r.b.Submit(t.Context(), r.RequestOn(0, first, 1)); err != nil || res.Outcome != fencebroker.Completed {
		t.Error("the stop of the one that runs:", res, err)
	}
}

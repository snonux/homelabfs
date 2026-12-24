package fencebroker_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-recorded-stop (REVIEW-mb5-authorizer.md, second part).

// interrupted is a broker killed between the tombstone in the store and its copy, at
// the first stop: the one incident that the runbook lets a person settle, because
// nothing relied on the write.
func interrupted(t *testing.T) *asker {
	t.Helper()
	for kill := range 40 {
		a := newAsker(t)
		a.start(&lifeline{left: kill})
		a.Host(false, 0)
		if _, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Old(0), 1)); !errors.Is(err, errKilled) {
			t.Fatal(err)
		}
		if a.differ() {
			return a
		}
	}
	t.Fatal("no kill falls between store and copy")
	return nil
}

// settle finishes the write as the runbook says, and starts the broker.
func (a *asker) settle() {
	a.t.Helper()
	guard := fencebroker.TombstonePath(a.VM(0))
	put(a.t, a.copy, guard, get(a.t, a.store, guard))
	a.start(&lifeline{left: -1})
}

func (a *asker) incidents() (n int) {
	a.t.Helper()
	audits, err := a.b.Audit()
	if err != nil {
		a.t.Fatal(err)
	}
	for _, r := range audits {
		if r.Event == fencebroker.EventIncident {
			n++
		}
	}
	return n
}

// Finding E1, closed: a broker killed at the wrong moment, a request before the write is
// finished by the runbook, and the answers still come: for this launch, whose stop
// completed after the incident, and for each later one.
func TestASettledIncidentEndsNoLaterAnswer(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{false, true} { // a request between the kill and the repair
		a := interrupted(t)
		if asked {
			a.start(&lifeline{left: -1})
			if _, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Old(0), 1)); !errors.Is(err, fencebroker.ErrIncident) {
				t.Fatal(err)
			}
		}
		a.settle()
		first := a.stop(a.Old(0), 1)
		if err := a.Verify(first); err != nil {
			t.Fatalf("the first proof: %v", err)
		}
		if a.incidents() > 0 {
			t.Errorf("asked %v: %d incidents", asked, a.incidents())
		}
		a.accepted("settled before the stop", a.Old(0), first, 1)
		for n := byte(1); n < 4; n++ {
			a.grant(a.Fresh(n))
			a.accepted("a later launch", a.Fresh(n), a.stop(a.Fresh(n), n+1), 1+2*uint64(n))
		}
	}
}

// Finding E1, the other side, closed: whoever meets an incident inside the broker records it,
// once. After the tombstone was put back there is no answer about a launch that ended before,
// and there is one about a launch that ends later.
func TestAnIncidentIsRecordedWhoeverMetIt(t *testing.T) {
	t.Parallel()
	for name, meet := range map[string]func(*asker) error{
		"recorded stop": func(a *asker) error { _, err := a.b.RecordedStop(a.t.Context(), a.question(a.Old(0))); return err },
		"launch":        func(a *asker) error { return a.b.CheckLaunch(a.VM(0), a.Old(0)) },
		"grant":         func(a *asker) error { return a.Authorize(a.Fresh(1)) },
		"guard":         func(a *asker) error { return a.b.Current(a.VM(0), a.Old(0), codec.GuardBinding{}) },
	} {
		incidentMetBy(t, name, meet)
	}
}

func incidentMetBy(t *testing.T, name string, meet func(*asker) error) {
	t.Helper()
	a := newAsker(t)
	first := a.stop(a.Old(0), 1)
	guard := fencebroker.TombstonePath(a.VM(0))
	good := stored(t, a.store)
	without := stored(t, a.store)
	delete(without, guard)
	a.store = memStore(t, without)
	a.start(&lifeline{left: -1})
	for range 3 {
		if err := meet(a); !errors.Is(err, fencebroker.ErrIncident) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	put(t, a.store, guard, good[guard])
	a.start(&lifeline{left: -1})
	if n := a.incidents(); n != 1 {
		t.Errorf("%s: %d incidents", name, n)
	}
	a.refused(name+": put back by hand", a.Old(0), fencebroker.ErrIncident)
	if err := a.Verify(first); err != nil {
		t.Errorf("%s: the first proof: %v", name, err)
	}
	a.grant(a.Fresh(1))
	a.accepted(name+": ended after it", a.Fresh(1), a.stop(a.Fresh(1), 2), 3)
}

// Finding E2, closed: a store and copy that were put back and have forgotten the stop of a
// later launch give no answer under the floor of a node that accepted that stop, however
// long the new history grows. The floor may come from an answer or from the first proof.
func TestTheFloorSeesALongerHistory(t *testing.T) {
	t.Parallel()
	for _, byProof := range []bool{false, true} {
		longerHistory(t, byProof)
	}
}

func longerHistory(t *testing.T, byProof bool) {
	t.Helper()
	a := newAsker(t)
	old, one := a.Old(0), a.Fresh(1)
	first := a.stop(old, 1)
	a.grant(one)
	store, copied := stored(t, a.store), stored(t, a.copy)
	second := a.stop(one, 2)
	a.accepted("the later launch ended for good", one, second, 3)
	if byProof {
		a.floor = a.proofFloor(second)
		a.accepted("under the first proof", one, second, 3)
		a.floor = a.proofFloor(second)
	}

	a.store, a.copy = memStore(t, store), memStore(t, copied)
	a.start(&lifeline{left: -1})
	if err := a.b.CheckLaunch(a.VM(0), one); err != nil {
		t.Fatalf("the ended launch is not permitted again: %v", err)
	}
	a.refused("at once", old, fencebroker.ErrHistory)
	a.grant(a.Fresh(2)) // revision 3, another history
	a.refused("as long as the floor", old, fencebroker.ErrHistory)
	a.grantAgain(one) // revision 4: longer than the floor
	a.refused("longer than the floor", old, fencebroker.ErrHistory)
	a.stop(one, 3) // the same launch ends again, by another request
	a.refused("with as many revocations", old, fencebroker.ErrHistory)
	if a.incidents() != 0 {
		t.Error("a floor that anybody can write was recorded as an incident")
	}
	a.floor = codec.Floor{}
	a.accepted("without a floor, the limit in the text", old, first, 5)
}

// The answers that differ from the takeover specs of ad5 T2 in the review, as decided:
// a later revocation and a revocation by a request that ended UNKNOWN are no obstacle; a
// tombstone that held a grant for a later launch when the end was seen is one.
func TestAnswersAsTheTakeoverSpecsDecide(t *testing.T) {
	t.Parallel()
	unknown := func(a *asker, l codec.NodeLaunch, nonce byte) {
		a.Host(true, 0)
		if res, err := a.b.Submit(a.t.Context(), a.RequestOn(0, l, nonce)); err != nil || res.Outcome != fencebroker.Unknown {
			a.t.Fatalf("%+v %v", res, err)
		}
	}
	t.Run("one more revocation since", func(t *testing.T) {
		t.Parallel()
		a := newAsker(t)
		first := a.stop(a.Old(0), 1)
		a.grant(a.Fresh(1))
		a.stop(a.Fresh(1), 2)
		a.accepted("a later stop", a.Old(0), first, 3)
	})
	t.Run("revoked by a request that ended unknown", func(t *testing.T) {
		t.Parallel()
		a := newAsker(t)
		unknown(a, a.Old(0), 1)
		a.accepted("the end was seen later", a.Old(0), a.stop(a.Old(0), 2), 1)
	})
	t.Run("the attested tombstone held a grant", func(t *testing.T) {
		t.Parallel()
		a := newAsker(t)
		unknown(a, a.Old(0), 1)
		if err := a.b.GiveUpProof(a.t.Context(), a.VM(0), a.Old(0), "a person"); err != nil {
			t.Fatal(err)
		}
		a.grant(a.Fresh(1)) // while L may still run
		a.stop(a.Old(0), 2)
		a.refused("granted before the end was seen", a.Old(0), fencebroker.ErrHistory)
		if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); err != nil {
			t.Errorf("the grant: %v", err)
		}
	})
}

// Finding E3: the views of question, request and present inventory. Whatever differs is
// refused by its name, and a view that lives on elsewhere is never closed.
func TestRecordedStopComparesTheViews(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	first := a.stop(a.Old(0), 1)
	a.grant(a.Fresh(1))
	v := a.Views()
	other := jr.UUID{0xee}
	for name, c := range map[string]struct {
		launch codec.NodeLaunch
		views  []jr.UUID
		named  string
	}{
		"unchanged":                   {a.Old(0), v, ""},
		"a later launch without them": {a.Fresh(1), nil, ""},
		"a later launch, new view":    {a.Fresh(1), []jr.UUID{other}, ""},
		"one was never there":         {a.Old(0), v[:1], fmt.Sprint(v[1])},
		"one more was there":          {a.Old(0), []jr.UUID{v[0], v[1], other}, fmt.Sprint(other)},
		"one is in a later launch":    {a.Fresh(1), v[1:], fmt.Sprint(v[1])},
	} {
		a.Present(c.launch, c.views...)
		q := a.question(a.Old(0))
		answer, err := a.b.RecordedStop(t.Context(), q)
		if c.named == "" {
			if err == nil {
				_, err = a.verify(q, answer)
			}
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		} else if !errors.Is(err, codec.ErrViews) || !strings.Contains(err.Error(), c.named) {
			t.Errorf("%s: %v", name, err)
		}
	}
	a.Present(a.Fresh(1)) // says nothing about any view
	q := a.question(a.Old(0))
	q.Views = append(q.Views, other)
	if _, err := a.b.RecordedStop(t.Context(), q); !errors.Is(err, codec.ErrViews) || !strings.Contains(err.Error(), fmt.Sprint(other)) {
		t.Errorf("asked for a view that the stop did not name: %v", err)
	}
	a.accepted("in the end", a.Old(0), first, 2)
}

// A floor is compared as a whole: a proof of the same revision from another history, or the
// right history with a guard that the store never had, is not in the records.
func TestAFloorIsComparedAsAWhole(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one := a.Old(0), a.Fresh(1)
	a.stop(old, 1)
	a.grant(one)
	store, copied := stored(t, a.store), stored(t, a.copy)
	lost := a.stop(one, 2)
	a.store, a.copy = memStore(t, store), memStore(t, copied)
	a.start(&lifeline{left: -1})
	now := a.stop(one, 3) // revision 3 as well
	a.grant(a.Fresh(2))
	a.floor = a.proofFloor(lost)
	a.refused("the lost proof of this revision", old, fencebroker.ErrHistory)
	a.floor = a.proofFloor(now)
	a.accepted("the present one", one, now, 4)
	later := codec.RecordedStop{Guard: a.floor.Guard(), History: a.floor.History()}
	later.Guard.Revision++
	a.floor = later.Floor()
	a.refused("a guard of a later revision", old, fencebroker.ErrHistory)
}

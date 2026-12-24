package fencebroker_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	jr "git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-recorded-stop-2 (REVIEW-mb5-authorizer.md, fourth part).

// unknownStop is a stop of l that ends UNKNOWN: the guest hangs.
func (a *asker) unknownStop(l codec.NodeLaunch, nonce byte) {
	a.t.Helper()
	a.Host(true, 0)
	if res, err := a.b.Submit(a.t.Context(), a.RequestOn(0, l, nonce)); err != nil || res.Outcome != fencebroker.Unknown {
		a.t.Fatalf("%+v %v", res, err)
	}
}

// Finding H1, closed: L's stop is COMPLETED. The broker is killed between store and copy of a
// later grant, somebody repeats the grant or asks anything, and the runbook settles it: nothing
// relied on the write, so it is recorded as a refusal, once, and L's answers go on. The
// guest is blocked until then all the same.
func TestAnInterruptedGrantEndsNoAnswer(t *testing.T) {
	t.Parallel()
	met := 0
	for kill := range 6 {
		a := newAsker(t)
		first := a.stop(a.Old(0), 1)
		a.accepted("after the stop", a.Old(0), first, 1)
		a.start(&lifeline{left: kill})
		if err := a.Authorize(a.Fresh(1)); err == nil {
			break
		}
		interrupted := a.differ()
		a.start(&lifeline{left: -1})
		if !interrupted {
			continue
		}
		met++
		audits := a.audits()
		for range 3 {
			if err := a.Authorize(a.Fresh(1)); !errors.Is(err, fencebroker.ErrIncident) {
				t.Fatal(err)
			}
			if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); !errors.Is(err, fencebroker.ErrIncident) {
				t.Fatal(err)
			}
			a.refused("not settled", a.Old(0), fencebroker.ErrIncident)
		}
		if _, err := a.b.Submit(t.Context(), a.RequestOn(0, a.Fresh(1), 9)); !errors.Is(err, fencebroker.ErrIncident) {
			t.Fatal(err)
		}
		if n := a.audits() - audits; n != 2 || a.incidents() != 0 {
			t.Errorf("%d records, %d incidents", n, a.incidents())
		}
		a.settle()
		a.grant(a.Fresh(1))
		if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); err != nil {
			t.Fatalf("not settled: %v", err)
		}
		a.accepted("settled", a.Old(0), first, 3)
	}
	if met != 1 {
		t.Errorf("%d kills between store and copy", met)
	}
}

// The other side of H1: a copy that was put back, or a difference that a record relies on,
// stays an incident and ends the answers, although a runbook step makes the two equal.
func TestACopyThatWasPutBackStaysAnIncident(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	copied := stored(t, a.copy)
	a.grant(a.Fresh(1)) // confirmed: its audit record relies on the copy
	a.copy = memStore(t, copied)
	a.start(&lifeline{left: -1})
	if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Fatal(err)
	}
	if a.incidents() != 1 {
		t.Errorf("%d incidents", a.incidents())
	}
	a.settle()
	a.refused("put back", a.Old(0), fencebroker.ErrIncident)
}

func (a *asker) audits() int {
	a.t.Helper()
	recs, err := a.b.Audit()
	if err != nil {
		a.t.Fatal(err)
	}
	return len(recs)
}

func (a *asker) giveUp(l codec.NodeLaunch) {
	a.t.Helper()
	if err := a.b.GiveUpProof(a.t.Context(), a.VM(0), l, "a person"); err != nil {
		a.t.Fatal(err)
	}
}

// Finding H2, closed: a later launch was granted and ran while L's stop was UNKNOWN, and is
// the first to be stopped. Its revocation takes the grant out of the tombstone, but the
// revisions tell that something came between L's revocation and the end that was seen.
func TestAStoppedGrantIsNotForgotten(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.unknownStop(a.Old(0), 1)
	a.giveUp(a.Old(0))
	a.grant(a.Fresh(1))
	if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); err != nil {
		t.Fatal(err)
	}
	second := a.stop(a.Fresh(1), 2)
	a.stop(a.Old(0), 3)
	a.refused("seen too late", a.Old(0), fencebroker.ErrHistory)
	a.accepted("the later launch itself", a.Fresh(1), second, 3)
}

// Finding H3: the guard of a first proof together with the history of an older answer is the
// highest of each, but no floor: the broker then compares only the history, and does
// not see that the proven stop was lost. When this fails the gap is closed: turn it round.
func TestKnownGapAMixedFloorMissesALostProof(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one := a.Old(0), a.Fresh(1)
	first := a.stop(old, 1)
	a.grant(one)
	a.accepted("the older answer", old, first, 2)
	store, copied := stored(t, a.store), stored(t, a.copy)
	a.floor.Guard = a.proofFloor(a.stop(one, 2)).Guard
	mixed := a.floor

	a.store, a.copy = memStore(t, store), memStore(t, copied)
	a.start(&lifeline{left: -1})
	a.grant(a.Fresh(2))
	a.refused("no longer than the floor", old, fencebroker.ErrHistory)
	a.grant(one)
	a.accepted("longer: the gap is closed if this is refused", old, first, 4)
	if err := a.b.CheckLaunch(a.VM(0), one); err != nil {
		t.Errorf("the launch that was proven to have ended: %v", err)
	}
	a.floor = codec.Floor{Guard: mixed.Guard}
	a.refused("the guard alone sees it", old, fencebroker.ErrHistory)
}

// Finding H4: the inventory names a launch of this guest that the broker never granted: a slip
// of the pen in the document of L. The views are then compared as with a later launch, and
// the document that places one of them no longer in L says nothing. When this
// fails the gap is closed: turn it round.
func TestKnownGapAnInventedLaunchHidesAView(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	v := a.Views()
	a.Present(a.Old(0), v[0])
	if _, err := a.b.RecordedStop(t.Context(), a.question(a.Old(0))); !errors.Is(err, codec.ErrViews) {
		t.Fatalf("the right name: %v", err)
	}
	slip := a.Old(0)
	slip.Incarnation[7]++
	a.Present(slip)
	q := a.question(a.Old(0))
	answer, err := a.b.RecordedStop(t.Context(), q)
	if err == nil {
		_, err = a.verify(q, answer)
	}
	if err != nil {
		t.Errorf("%v: the gap is closed", err)
	}
}

// Finding H4, the other side: a later launch is granted and has run, was stopped, and the
// document still describes L with its views. Only a person can notice that.
func TestAnOldInventoryIsBelieved(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	first := a.stop(a.Old(0), 1)
	a.grant(a.Fresh(1))
	a.stop(a.Fresh(1), 2)
	a.accepted("the document of L", a.Old(0), first, 3)
}

// The chain over the audit records: the broker is killed at any write of a later stop, then again
// at any write of its end; a node asks about L. The store is put back to any earlier moment and
// grows. If the floor lets an answer through, nothing that an answer said was lost: only the
// revocation of a launch whose stop is UNKNOWN can be, when both audit records of it are missing.
func TestOnlyAnUnrecordedRevocationEscapesTheFloor(t *testing.T) {
	t.Parallel()
	escaped, asked := 0, 0
	later := func(kill, again int) (a *asker, ok bool) {
		a = newAsker(t)
		a.stop(a.Old(0), 1)
		a.grant(a.Fresh(1))
		a.Host(false, 0)
		a.start(&lifeline{left: kill})
		_, _ = a.b.Submit(t.Context(), a.RequestOn(0, a.Fresh(1), 2))
		if a.differ() {
			return a, false
		}
		a.Advance(fencebroker.TotalBudget)
		a.start(&lifeline{left: again})
		_ = a.b.EndExpired(t.Context()) // killed, or not
		if a.differ() {
			return a, false
		}
		a.start(&lifeline{left: -1})
		return a, true
	}
	for kill := range 12 {
		for again := range 5 {
			a, ok := later(kill, again)
			if !ok {
				continue
			}
			a.Present(a.Old(0), a.Views()...)
			q := a.question(a.Old(0))
			answer, err := a.b.RecordedStop(t.Context(), q)
			if err != nil {
				continue // an open operation
			}
			s, err := a.verify(q, answer)
			if err != nil {
				t.Fatal(err)
			}
			asked++
			_, stopped := a.proofOf(a.Fresh(1))
			// The fake clock makes the records of two runs equal, so each earlier kill is
			// an earlier moment of this very store.
			for back := range kill {
				b := newAsker(t)
				b.stop(b.Old(0), 1)
				b.grant(b.Fresh(1))
				b.Host(false, 0)
				b.start(&lifeline{left: back})
				_, _ = b.b.Submit(t.Context(), b.RequestOn(0, b.Fresh(1), 2))
				if b.differ() {
					continue
				}
				b.start(&lifeline{left: -1})
				for range 2 { // the first may only give a lost state its start
					b.Advance(fencebroker.TotalBudget)
					if err := b.b.EndExpired(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				if err := b.Authorize(b.Fresh(2)); errors.Is(err, fencebroker.ErrUnproven) {
					b.giveUp(b.Fresh(1))
					b.grant(b.Fresh(2))
				}
				b.grant(b.Fresh(3))
				b.floor = codec.Floor{Guard: s.Guard, History: s.History}
				b.Present(b.Old(0), b.Views()...)
				if _, err := b.b.RecordedStop(t.Context(), b.question(b.Old(0))); err != nil {
					continue
				}
				if err := b.Authorize(b.Fresh(1)); err == nil && s.Guard.Revision > 2 { // its revocation is gone
					escaped++
					if stopped {
						t.Errorf("kill %d, %d, back to %d: a proven stop was lost", kill, again, back)
					}
				}
			}
		}
	}
	t.Logf("%d answers, %d revocations escaped", asked, escaped)
	if asked == 0 {
		t.Error("nobody was answered")
	}
}

// proofOf reports whether the broker answers about l itself.
func (a *asker) proofOf(l codec.NodeLaunch) (jr.Hash, bool) {
	a.t.Helper()
	q := a.question(l)
	q.Floor = codec.Floor{}
	answer, err := a.b.RecordedStop(a.t.Context(), q)
	if err != nil {
		return jr.Hash{}, false
	}
	s, err := a.verify(q, answer)
	if err != nil {
		a.t.Fatal(err)
	}
	return s.Proof, true
}

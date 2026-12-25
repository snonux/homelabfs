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
		if err := a.Authorize(a.Fresh(1)); !errors.Is(err, fencebroker.ErrConflict) {
			t.Fatalf("the interrupted one once more: %v", err)
		}
		a.grant(a.Fresh(2))
		if err := a.b.CheckLaunch(a.VM(0), a.Fresh(2)); err != nil {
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

// Finding H3, closed: a floor is one accepted thing as a whole. After a first proof it is the guard
// of that proof without the history of an older answer, and the broker sees that the proven
// stop was lost, however long the new history grows.
func TestAFloorIsNeverMixed(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one := a.Old(0), a.Fresh(1)
	first := a.stop(old, 1)
	a.grant(one)
	a.accepted("the older answer", old, first, 2)
	store, copied := stored(t, a.store), stored(t, a.copy)
	a.floor = a.proofFloor(a.stop(one, 2))
	if a.floor.Guard().Revision != 3 || a.floor.History() != (codec.History{}) {
		t.Fatalf("the floor of a proof: %+v", a.floor)
	}
	a.store, a.copy = memStore(t, store), memStore(t, copied)
	a.start(&lifeline{left: -1})
	for _, l := range []codec.NodeLaunch{a.Fresh(2), one} {
		a.grantAgain(l)
		a.refused("the proven stop is lost", old, fencebroker.ErrHistory)
	}
}

// Finding H4, closed: the inventory names a launch of this guest that cannot have run since: a
// slip of the pen in the document of L, a launch that nobody granted, or one from
// before L. It says nothing about L's views then, and there is no answer.
func TestAnInventedLaunchHidesNoView(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	a.Present(a.Old(0), a.Views()[0])
	if _, err := a.b.RecordedStop(t.Context(), a.question(a.Old(0))); !errors.Is(err, codec.ErrViews) {
		t.Fatalf("the right name: %v", err)
	}
	ask := func(about, lookedAt codec.NodeLaunch) error {
		a.t.Helper()
		a.Present(lookedAt)
		q := a.question(about)
		answer, err := a.b.RecordedStop(t.Context(), q)
		if err == nil {
			_, err = a.verify(q, answer)
		}
		return err
	}
	slip := func(l codec.NodeLaunch, change func(*codec.NodeLaunch)) codec.NodeLaunch { change(&l); return l }
	incarnation := func(l *codec.NodeLaunch) { l.Incarnation[7]++ }
	launch := func(l *codec.NodeLaunch) { l.Launch[7]++ }
	for _, l := range []codec.NodeLaunch{slip(a.Old(0), incarnation), slip(a.Old(0), launch), a.Fresh(1)} {
		if err := ask(a.Old(0), l); !errors.Is(err, fencebroker.ErrCollateral) {
			t.Errorf("%v: %v", l, err)
		}
	}
	a.grant(a.Fresh(1))
	if err := ask(a.Old(0), a.Fresh(1)); err != nil {
		t.Errorf("granted: %v", err)
	}
	for _, l := range []codec.NodeLaunch{slip(a.Fresh(1), incarnation), slip(a.Fresh(1), launch), a.Fresh(2)} {
		if err := ask(a.Old(0), l); !errors.Is(err, fencebroker.ErrCollateral) {
			t.Errorf("beside a grant, %v: %v", l, err)
		}
	}
	a.stop(a.Fresh(1), 2)
	if err := ask(a.Old(0), a.Fresh(1)); err != nil {
		t.Errorf("granted and stopped: %v", err)
	}
	if err := ask(a.Fresh(1), a.Old(0)); !errors.Is(err, fencebroker.ErrCollateral) {
		t.Errorf("a launch from before: %v", err)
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
				b.floor = s.Floor()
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

// Two contradictions that are met in turn are recorded once each. But one that comes again after a
// later stop has COMPLETED is a new one, also with the same words, and ends that launch's answers.
func TestAnIncidentIsRecordedAgainAfterALaterStop(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	guard := fencebroker.TombstonePath(a.VM(0))
	meet := func(raw []byte) {
		t.Helper()
		s := stored(t, a.store)
		delete(s, guard)
		a.store = memStore(t, s)
		if raw != nil {
			put(t, a.store, guard, raw)
		}
		a.start(&lifeline{left: -1})
		if err := a.b.CheckLaunch(a.VM(0), a.Old(0)); !errors.Is(err, fencebroker.ErrIncident) {
			t.Fatal(err)
		}
	}
	settle := func() {
		put(t, a.store, guard, get(t, a.copy, guard))
		a.start(&lifeline{left: -1})
	}
	for range 3 {
		meet(nil)
		meet([]byte("torn"))
	}
	if n := a.incidents(); n != 2 {
		t.Errorf("%d incidents for two that alternate", n)
	}
	settle()
	a.grant(a.Fresh(1))
	second := a.stop(a.Fresh(1), 2)
	a.accepted("ended after them", a.Fresh(1), second, 3)
	meet(nil)
	settle()
	if n := a.incidents(); n != 3 {
		t.Errorf("%d incidents after the first came again", n)
	}
	a.refused("the first came again", a.Fresh(1), fencebroker.ErrIncident)
}

// H4: a grant from before L's end, or one of another guest, makes no name right.
func TestOnlyALaterGrantOfThisGuestNamesALaunch(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	a.stop(a.Old(0), 1)
	a.grant(a.Fresh(1)) // never stopped, and replaced
	a.grant(a.Fresh(2))
	a.stop(a.Fresh(2), 2)
	a.Present(a.Fresh(1))
	if _, err := a.b.RecordedStop(t.Context(), a.question(a.Fresh(2))); !errors.Is(err, fencebroker.ErrCollateral) {
		t.Errorf("granted before the end: %v", err)
	}

	a.Host(false, 0)
	if err := completed(a.b.Submit(t.Context(), a.RequestOn(1, a.Old(1), 3))); err != nil {
		t.Fatal(err)
	}
	other := a.Fresh(3)
	other.Node = a.Old(1).Node
	if err := a.b.AuthorizeRecoveryLaunch(t.Context(), a.VM(1), other, jr.Artifact{Kind: 6, ID: jr.UUID{7}, Length: 1, SHA256: jr.Hash{7}}); err != nil {
		t.Fatal(err)
	}
	a.Present(a.Fresh(3))
	if _, err := a.b.RecordedStop(t.Context(), a.question(a.Fresh(2))); !errors.Is(err, fencebroker.ErrCollateral) {
		t.Errorf("granted to another guest: %v", err)
	}
}

// Findings L2 and L3 for the recorded stop, which counts the grants as the first check does.
func TestARecordedStopCountsGrants(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one, two := a.Old(0), a.Fresh(1), a.Fresh(2)
	half := codec.NodeLaunch{Node: old.Node, Incarnation: old.Incarnation, Launch: one.Launch}
	a.unknownStop(half, 1) // one identity wrong
	a.refused("only half of it was revoked", old, fencebroker.ErrNotFound)
	a.accepted("one identity wrong", old, a.stop(old, 2), 1)

	a = newAsker(t)
	a.unknownStop(old, 1)
	a.unknownStop(two, 2) // both wrong, and nothing was granted
	a.accepted("both wrong", old, a.stop(old, 3), 2)

	a = newAsker(t)
	a.unknownStop(two, 1)
	a.giveUp(two)
	a.grant(one)
	second := a.stop(one, 2)
	a.stop(old, 3)
	a.refused("first revoked after a later launch", old, fencebroker.ErrHistory)
	a.accepted("the later launch itself", one, second, 4)
}

// Which grants before the end of a launch refuse it: every one of another launch from its own first
// on, also if it was granted once more after that. The same grant repeated costs nothing.
func TestWhichGrantsRefuseAnEnd(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		grants []byte // of the fresh launches; 1 is stopped after them
		want   error
	}{
		"its own":              {[]byte{1}, nil},
		"repeated":             {[]byte{1, 1}, nil},
		"another before":       {[]byte{2, 1}, nil},
		"another between":      {[]byte{1, 2, 1}, fencebroker.ErrHistory},
		"another after":        {[]byte{1, 2}, fencebroker.ErrHistory},
		"two before, repeated": {[]byte{2, 3, 1, 1}, nil},
	} {
		a := newAsker(t)
		a.stop(a.Old(0), 1)
		for _, n := range c.grants {
			a.grantAgain(a.Fresh(n))
		}
		first := a.stop(a.Fresh(1), 2)
		if err := a.VerifyOn(first, a.Fresh(1)); (err == nil) != (c.want == nil) {
			t.Errorf("%s: the first check: %v", name, err)
		}
		if c.want != nil {
			a.refused(name, a.Fresh(1), c.want)
			continue
		}
		a.accepted(name, a.Fresh(1), first, uint64(len(c.grants))+2)
	}
}

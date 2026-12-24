package fencebroker_test

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker"
	"git.buetow.org/homelabfs/internal/fencebroker/codec"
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

// Finding E1: one broker killed at the wrong moment, one request before the write is
// finished by the runbook, and this guest never gets a recorded stop again: not for this
// launch, whose stop completed AFTER the incident, and for no later one. The first
// proofs are good all the while. When this fails the gap is closed: turn it round.
func TestKnownGapOneSettledIncidentEndsAllAnswers(t *testing.T) {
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
		if !asked {
			a.accepted("nobody asked in between", a.Old(0), first, 1)
			continue
		}
		a.refused("settled before the stop (else the gap is closed)", a.Old(0), first.Ref, fencebroker.ErrIncident)
		for n := byte(1); n < 4; n++ {
			a.grant(a.Fresh(n))
			a.refused("a later launch (else the gap is closed)", a.Fresh(n), a.stop(a.Fresh(n), n+1).Ref, fencebroker.ErrIncident)
		}
	}
}

// Finding E1, the other side: an incident that only RecordedStop or CheckLaunch saw is
// in no record. After the tombstone was put back the answers go on. So the rule
// counts who asked, not whether the store was continuous.
func TestKnownGapAnIncidentThatNoRequestMetIsForgotten(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	first := a.stop(a.Old(0), 1)
	guard := fencebroker.TombstonePath(a.VM(0))
	good := stored(t, a.store)
	without := stored(t, a.store)
	delete(without, guard)
	a.store = memStore(t, without)
	a.start(&lifeline{left: -1})
	a.refused("tombstone gone", a.Old(0), first.Ref, fencebroker.ErrIncident)
	if err := a.b.CheckLaunch(a.VM(0), a.Old(0)); !errors.Is(err, fencebroker.ErrIncident) {
		t.Fatal(err)
	}
	put(t, a.store, guard, good[guard])
	a.start(&lifeline{left: -1})
	if a.incidents() != 0 {
		t.Error("it is recorded: the gap is closed")
	}
	a.accepted("put back by hand", a.Old(0), first, 1)
}

// Finding E2: the floor notices a store and copy that were put back only until the new
// history is longer than the lost one. The answer about L stays true, but the guard has
// forgotten the stop of a later launch, about which this node has accepted an answer:
// that launch may start again.
func TestKnownGapTheFloorMissesALongerHistory(t *testing.T) {
	t.Parallel()
	a := newAsker(t)
	old, one := a.Old(0), a.Fresh(1)
	first := a.stop(old, 1)
	a.grant(one)
	store, copied := stored(t, a.store), stored(t, a.copy)
	second := a.stop(one, 2)
	a.accepted("the later launch ended for good", one, second, 3)

	a.store, a.copy = memStore(t, store), memStore(t, copied)
	a.start(&lifeline{left: -1})
	if err := a.b.CheckLaunch(a.VM(0), one); err != nil {
		t.Fatalf("the ended launch is not permitted again: %v", err)
	}
	q := a.question(old, first.Ref)
	answer, err := a.b.RecordedStop(q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.verify(q, first.Attestation, answer); !errors.Is(err, codec.ErrGuard) {
		t.Fatalf("the floor at once: %v", err)
	}
	a.grant(a.Fresh(2)) // revision 3, another history
	a.grant(one)        // revision 4: longer than the floor
	a.accepted("L again: the gap is closed if this is refused", old, first, 4)
	if err := a.b.CheckLaunch(a.VM(0), one); err != nil {
		t.Errorf("the ended launch: %v: the gap is closed", err)
	}
	a.refused("the later launch is forgotten", one, second.Ref, fencebroker.ErrNotFound)
}

// Where the answer goes further than the takeover specs of ad5 T2 (cb4a0a56, part 8, "The
// guard after a recovery launch" and "A proof belongs to one attempt"). Each is
// true about L; the texts have to agree which rule holds.
func TestAnswersThatTheTakeoverSpecsRefuse(t *testing.T) {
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
		a.accepted("T2: no continuity", a.Old(0), first, 3)
	})
	t.Run("revoked by a request that ended unknown", func(t *testing.T) {
		t.Parallel()
		a := newAsker(t)
		unknown(a, a.Old(0), 1)
		a.accepted("T2: the operation that revoked it is COMPLETED", a.Old(0), a.stop(a.Old(0), 2), 1)
	})
	t.Run("the attested tombstone held a grant", func(t *testing.T) {
		t.Parallel()
		a := newAsker(t)
		unknown(a, a.Old(0), 1)
		if err := a.b.GiveUpProof(a.t.Context(), a.VM(0), a.Old(0), "a person"); err != nil {
			t.Fatal(err)
		}
		a.grant(a.Fresh(1)) // while L may still run
		first := a.stop(a.Old(0), 2)
		a.accepted("T2: no continuity", a.Old(0), first, 2)
		if err := a.b.CheckLaunch(a.VM(0), a.Fresh(1)); err != nil {
			t.Errorf("the grant: %v", err)
		}
	})
}

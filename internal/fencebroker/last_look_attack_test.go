package fencebroker

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the last look at mb5-recorded-stop-2 (REVIEW-mb5-authorizer.md, fifth part).

// Finding K1: the same error says "refused, nothing happened" and "the guest is down, its launch is
// revoked, and the operation is open". Submit's comment promises only the first. When this
// fails the gap is closed: turn it round.
func TestKnownGapTheErrorDoesNotSayThatTheGuestIsDown(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	answers := map[int]string{}
	for at := range 5 { // refuse at look 1 to 4: admission, tombstone, stop, proof
		r := newRig(t)
		r.exec.exitAfter = 0
		looks := 0
		r.exec.onLook = func() {
			if looks++; looks == at {
				r.exec.inventoryErr = errGone
			}
		}
		res, err := r.b.Submit(t.Context(), raw)
		if at == 0 {
			if err != nil || res.Outcome != Completed {
				t.Fatalf("%v %v", res.Outcome, err)
			}
			continue
		}
		if !errors.Is(err, ErrCollateral) || res.Outcome != 0 || res.Reason != "" || res.Request != (record.Hash{}) {
			t.Errorf("look %d: %+v %v: the gap is closed", at, res, err)
		}
		answers[at] = err.Error()
		if down := !r.exec.vm(uid(0x10)).running; down != (at == 4) {
			t.Errorf("look %d: down %v", at, down)
		}
	}
	if answers[1] != answers[4] {
		t.Errorf("%q and %q: the gap is closed", answers[1], answers[4])
	}
}

// A caller that repeats the same bytes neither loops for good nor sends a stop: each repeat is
// one look and one audit record, and the first after the 120 s ends it. A corrected request
// has to wait until then.
func TestACallerThatRepeatsComesToAnEnd(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	looks := 0
	r.exec.onLook = func() {
		if looks++; looks == 4 {
			r.exec.inventoryErr = errGone
		}
	}
	raw := encode(t, request(t, 0, 1))
	repeats := 0
	for ; repeats < 100; repeats++ {
		res, err := r.b.Submit(t.Context(), raw)
		if err == nil {
			if res.Outcome != Unknown || res.Attestation != nil {
				t.Fatalf("%+v", res)
			}
			break
		}
		if res.Outcome != 0 || r.exec.stopCalls != 1 {
			t.Fatalf("%+v, %d stops", res, r.exec.stopCalls)
		}
		r.exec.inventoryErr = nil
		if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); !errors.Is(err, ErrConflict) {
			t.Fatalf("a corrected request: %v", err)
		}
		r.exec.inventoryErr = errGone
		r.clock.Advance(10 * time.Second)
	}
	if repeats != 12 || countEvents(r, EventRefused) != 2*repeats+1 {
		t.Errorf("%d repeats, %d refusals", repeats, countEvents(r, EventRefused))
	}
}

// Finding K2: part 8 of the takeover specs refuses, in the first check, an attested tombstone that
// itself held a recovery grant. The code signs such a proof, and the verifier takes it; only the
// recorded stop refuses. When this fails the gap is closed: turn it round.
func TestKnownGapTheFirstCheckTakesATombstoneWithAGrant(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	res := mustComplete(t, r, encode(t, request(t, 0, 2)))
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); err != nil {
		t.Errorf("%v: the gap is closed", err)
	}
	if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); err != nil {
		t.Errorf("the grant does not stand: %v", err)
	}
}

// J1 with a clock that is behind after the start of f3: one refusal is final again. The text
// leaves it to the broker process not to ask before the clock is set.
func TestAClockThatIsBehindMakesOneRefusalFinal(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := observedRig(t, raw)
	r.exec.inventoryErr = errGone
	r.clock.Advance(-time.Hour)
	if err := r.b.EndExpired(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != StepUnknown {
		t.Errorf("%+v %v", st, err)
	}
}

// What eventOf calls interrupted: the store is damaged besides, in each kind of record. A real
// incident never hides behind an interrupted write.
func TestNoDamageHidesBehindAnInterruptedWrite(t *testing.T) {
	t.Parallel()
	met := 0
	for _, damage := range []string{"none", "ordinal", "state", "request", "audit", "proof"} {
		r := newRig(t)
		copied := NewMemStore()
		if err := copied.Put(AllowlistPath, allowlistBytes(t)); err != nil {
			t.Fatal(err)
		}
		both, err := WithCopy(r.store, copied)
		if err != nil {
			t.Fatal(err)
		}
		cfg := r.config()
		cfg.Store = both
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		raw := encode(t, request(t, 0, 1))
		res, err := b.Submit(t.Context(), raw)
		if err != nil || res.Outcome != Completed {
			t.Fatalf("%+v %v", res, err)
		}
		// The store gets a grant that never reached the copy.
		v, err := checkVM(r.store, uid(0x10))
		if err != nil {
			t.Fatal(err)
		}
		g := v.guard
		g.Revision++
		g.Recovery = &recoveryGrant{Launch: freshLaunch(), Authorization: recovery}
		next, err := encodeTombstone(g)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.store.Put(guardPath(uid(0x10)), next); err != nil {
			t.Fatal(err)
		}
		d := record.Hash(sha256.Sum256(raw))
		if path := map[string]string{"ordinal": ordinalPath, "state": statePath(d), "request": requestPath(d), "audit": auditPath(2), "proof": attestPath(res.Ref)}[damage]; path != "" {
			r.store.mu.Lock()
			delete(r.store.files, path)
			r.store.mu.Unlock()
		}
		if err := b.CheckLaunch(uid(0x10), freshLaunch()); err == nil {
			t.Errorf("%s: permitted", damage)
		}
		settled := errors.Join(copied.Put(guardPath(uid(0x10)), next), b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), freshLaunch(), recovery))
		q := codec.StopQuestion{Run: uid(0x70), Attempt: uid(1), Promise: record.Hash{1}, Nonce: record.Hash{2}, Target: request(t, 0, 1).Target, Views: request(t, 0, 1).Views}
		answer, err := b.RecordedStop(t.Context(), q)
		if (answer != nil) != (damage == "none") {
			t.Errorf("%s: settled %v, answer %v, %v", damage, settled, answer != nil, err)
		}
		if answer != nil {
			met++
		}
	}
	if met != 1 {
		t.Errorf("%d answers", met)
	}
}

// K2 once more: the later launch was stopped before, so the attested tombstone holds no grant any more, but
// its revision is not that of the revocation. The first check takes this proof too;
// the recorded stop refuses it (TestAStoppedGrantIsNotForgotten).
func TestKnownGapTheFirstCheckTakesAnEndSeenAfterALaterLaunch(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	later := request(t, 0, 2)
	later.Target.Launch = freshLaunch()
	mustComplete(t, r, encode(t, later))
	res := mustComplete(t, r, encode(t, request(t, 0, 3)))
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); err != nil {
		t.Errorf("%v: the gap is closed", err)
	}
}

// The longer time of a recorded exit, for the request sent again: a broker that starts again and again
// keeps the exit open and the guest blocked, sends nothing, and the first one that runs for 120 s ends it.
func TestABrokerThatStartsAgainAndAgain(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := observedRig(t, raw)
	r.exec.inventoryErr = errGone
	stops := r.exec.stopCalls
	for range 20 {
		r.clock.Advance(TotalBudget - time.Second)
		r.restart()
		r.clock.Advance(TotalBudget - time.Second)
		if res, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) || res.Outcome != 0 {
			t.Fatalf("%+v %v", res, err)
		}
		if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrInhibited) {
			t.Fatal(err)
		}
	}
	r.clock.Advance(time.Second)
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown || r.exec.stopCalls != stops {
		t.Errorf("%+v %v, %d stops", res, err, r.exec.stopCalls-stops)
	}
}

// A broker that runs for long gives a later operation no more than its own 120 s, and a clock that went back
// between two looks ends the recorded exit although the broker has just started.
func TestTheLongerTimeHasItsBounds(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{false, true} {
		r := newRig(t)
		r.clock.Advance(time.Hour)
		r.exec.exitAfter = 0
		looks := 0
		r.exec.onLook = func() {
			if looks++; looks == 4 {
				r.exec.inventoryErr = errGone
			}
		}
		raw := encode(t, request(t, 0, 1))
		if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) {
			t.Fatal(err)
		}
		if back {
			r.clock.Advance(-time.Nanosecond)
		} else {
			r.clock.Advance(TotalBudget)
		}
		if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown {
			t.Errorf("back %v: %+v %v", back, res, err)
		}
	}
}

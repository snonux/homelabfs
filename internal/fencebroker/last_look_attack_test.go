package fencebroker

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the last look at mb5-recorded-stop-2 (REVIEW-mb5-authorizer.md, fifth part).

// Finding K1, closed: each refusal says what was done. Only the one after the guest ended has
// ErrStopped, and only one inside an operation has ErrOpen, whose request alone may ask again.
func TestARefusalSaysWhatWasDone(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	answers := map[string]bool{}
	for at, c := range map[int]struct{ open, revoked, stopped bool }{1: {}, 2: {open: true}, 3: {open: true, revoked: true}, 4: {true, true, true}} {
		r := newRig(t)
		r.exec.exitAfter = 0
		looks := 0
		r.exec.onLook = func() {
			if looks++; looks == at { // admission, tombstone, stop, proof
				r.exec.inventoryErr = errGone
			}
		}
		res, err := r.b.Submit(t.Context(), raw)
		if !errors.Is(err, ErrCollateral) || res.Outcome != 0 || res.Reason != "" || res.Request != (record.Hash{}) || res.Attestation != nil {
			t.Errorf("look %d: %+v %v", at, res, err)
		}
		if errors.Is(err, ErrOpen) != c.open || errors.Is(err, ErrStopped) != c.stopped {
			t.Errorf("look %d: %v", at, err)
		}
		answers[err.Error()] = true
		if down := !r.exec.vm(uid(0x10)).running; down != c.stopped || (r.exec.stopCalls != 0) != c.stopped {
			t.Errorf("look %d: down %v, %d stops", at, down, r.exec.stopCalls)
		}
		if _, err := r.store.Get(guardPath(uid(0x10))); (err == nil) != c.revoked {
			t.Errorf("look %d: tombstone %v", at, err)
		}
		if err := r.b.EndExpired(t.Context()); errors.Is(err, ErrStopped) != c.stopped {
			t.Errorf("look %d: EndExpired: %v", at, err)
		}
		r.exec.inventoryErr = nil
		_, err = r.b.Submit(t.Context(), encode(t, request(t, 0, 2)))
		if errors.Is(err, ErrConflict) != c.open {
			t.Errorf("look %d: another request: %v", at, err)
		}
		if c.open {
			mustComplete(t, r, raw)
		}
	}
	if len(answers) != 3 { // looks 2 and 3 say the same: open, no stop sent
		t.Errorf("%d different answers", len(answers))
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

// Finding K2, closed: part 8 of the takeover specs refuses, in the first check, an attested
// tombstone that itself held a recovery grant. The verifier refuses such a proof, and the grant stands.
func TestTheFirstCheckRefusesATombstoneWithAGrant(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	res := mustComplete(t, r, encode(t, request(t, 0, 2)))
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); !errors.Is(err, codec.ErrGuard) || !strings.Contains(err.Error(), "holds a grant for the later launch") {
		t.Errorf("%v", err)
	}
	g, err := ReadGuard(r.store, uid(0x10), oldLaunch(0))
	if err != nil {
		t.Fatal(err)
	}
	before := len(r.audit())
	if err := r.b.Current(uid(0x10), oldLaunch(0), g); !errors.Is(err, ErrHistory) || errors.Is(err, ErrIncident) || len(r.audit()) != before {
		t.Errorf("%v, %d records more", err, len(r.audit())-before)
	}
	if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); err != nil {
		t.Errorf("the grant does not stand: %v", err)
	}
	later := request(t, 0, 3)
	later.Target.Launch = freshLaunch()
	res = mustComplete(t, r, encode(t, later))
	if err := verifier(t, r).Verify(fenceAtt(res, freshLaunch())); err != nil {
		t.Errorf("the later launch, stopped in its turn: %v", err)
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

// K2 once more, closed: the later launch was stopped before, so the attested tombstone holds no grant any
// more, but its revision is not that of the revocation. The first check refuses the proof as the
// recorded stop does (TestAStoppedGrantIsNotForgotten). At the same tombstone the proof about the later launch is good.
func TestTheFirstCheckRefusesAnEndSeenAfterALaterLaunch(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := errors.Join(r.giveUp(oldLaunch(0)), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	later := request(t, 0, 2)
	later.Target.Launch = freshLaunch()
	good := mustComplete(t, r, encode(t, later))
	res := mustComplete(t, r, encode(t, request(t, 0, 3)))
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); !errors.Is(err, codec.ErrGuard) || !strings.Contains(err.Error(), "a later launch may have run before") {
		t.Errorf("%v", err)
	}
	if err := verifier(t, r).Verify(fenceAtt(good, freshLaunch())); err != nil {
		t.Errorf("the later launch: %v", err)
	}
	g, err := ReadGuard(r.store, uid(0x10), oldLaunch(0))
	if err != nil {
		t.Fatal(err)
	}
	before := len(r.audit())
	never := codec.NodeLaunch{Node: freshLaunch().Node, Incarnation: uid(0xe8), Launch: uid(0xe9)}
	for l, want := range map[codec.NodeLaunch]error{oldLaunch(0): ErrHistory, freshLaunch(): nil, never: ErrNotFound} {
		if err := r.b.Current(uid(0x10), l, g); !errors.Is(err, want) {
			t.Errorf("launch %v: %v", l.Launch, err)
		}
	}
	if len(r.audit()) != before {
		t.Error("a refused proof was recorded")
	}
}

// A stop that ended UNKNOWN and a second request without any later launch between them: the revision
// is still that of the revocation, and the first check takes the proof.
func TestTheFirstCheckTakesASecondStop(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	res := mustComplete(t, r, encode(t, request(t, 0, 2)))
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); err != nil {
		t.Error(err)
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

package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-before-run (REVIEW-mb5-before-run.md).

// Finding J1: the exit of the guest is recorded, f3 starts again, and the broker process calls
// EndExpired at its start, before the inventory can be read. That one refusal ends the
// operation, seconds old. Nobody can observe the exit a second time, so the proof is
// lost for good. When this fails the gap is closed: turn it round.
func TestKnownGapOneEarlyRefusalLosesARecordedExit(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	met := false
	for writes := 1; writes < 12; writes++ {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.store.CrashAfter(writes)
		if _, err := r.b.Submit(t.Context(), raw); err == nil {
			break
		}
		r.restart()
		d := record.Hash(sha256.Sum256(raw))
		if st, err := readState(r.store, d); err != nil || st.Step != StepObserved {
			continue
		}
		if proofs, err := r.store.List("attest/"); err != nil || len(proofs) != 0 {
			continue
		}
		met = true
		r.exec.notContinuous = true // the supervisor's memory went with the restart of f3
		r.exec.inventoryErr = errGone
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatal(err)
		}
		if spent := r.clock.Now().Sub(t0); spent >= TotalBudget {
			t.Fatalf("%v: not early", spent)
		}
		if st, err := readState(r.store, d); err != nil || st.Step != StepUnknown {
			t.Errorf("%+v %v: the gap is closed", st, err)
		}
		r.exec.inventoryErr = nil // mounted a moment later
		for nonce := byte(2); nonce < 5; nonce++ {
			if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, nonce))); err != nil || res.Outcome != Unknown {
				t.Errorf("request %d: %v %v: the proof is not lost", nonce, res.Outcome, err)
			}
		}
	}
	if !met {
		t.Error("no kill left a recorded exit without its proof")
	}
}

// clockBack steps the clock back by a nanosecond when the host is asked for the nth time.
func (r *rig) clockBack(t *testing.T, nth int) *Broker {
	t.Helper()
	cfg := r.config()
	cfg.Executor = &backAt{backwards: backwards{Executor: r.exec, clock: r.clock}, nth: nth}
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type backAt struct {
	backwards
	nth, asked int
}

func (e *backAt) Observe(ctx context.Context, c Call) (Observation, error) {
	if e.asked++; e.asked == e.nth {
		e.by = time.Nanosecond
	}
	return e.backwards.Observe(ctx, c)
}

// The price of the author's choice, the smallest step at any observation of a stop: UNKNOWN,
// revoked, no recovery launch meanwhile. One new request brings the proof, and the operation after it
// is not touched by the old jump.
func TestTheSmallestStepBackCostsOneRequest(t *testing.T) {
	t.Parallel()
	ended := 0
	for nth := 1; nth <= 4; nth++ {
		r := newRig(t)
		r.exec.exitAfter = 2
		r.exec.onLook = func() { r.clock.Advance(time.Second) }
		b := r.clockBack(t, nth)
		res, err := b.Submit(t.Context(), encode(t, request(t, 0, 1)))
		if err != nil {
			t.Fatal(err)
		}
		if res.Outcome == Completed {
			continue
		}
		ended++
		if err := b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), freshLaunch(), recovery); !errors.Is(err, ErrUnproven) {
			t.Errorf("step %d: %v", nth, err)
		}
		if res, err = b.Submit(t.Context(), encode(t, request(t, 0, 2))); err != nil || res.Outcome != Completed {
			t.Errorf("step %d: the new request: %v %v", nth, res.Outcome, err)
		}
	}
	if ended != 3 {
		t.Errorf("%d steps ended the operation", ended)
	}
}

// Finding J2: a build meets an audit record of a newer one. Refusing is right, but it is
// the word for a damaged store, and a broker of that build writes an incident of the guest into the
// audit, which stays. Event 11 stands for the next new one, as 10 does for the build on
// main. When this fails the gap is closed: turn it round.
func TestKnownGapANewerRecordIsCalledDamage(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	n := uint64(len(r.audit())) + 1
	w := &writer{}
	w.u64(n)
	w.u8(uint8(EventProofGivenUp) + 1)
	w.hash(record.Hash{1})
	w.uuid(uid(0x11)) // about another guest
	w.u8(0)
	w.time(wireTime(t0))
	w.blob([]byte("something new"))
	if err := r.store.Put(auditPath(n), frame(magicAudit, w.b)); err != nil {
		t.Fatal(err)
	}
	if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrCorrupt) {
		t.Errorf("%v: the gap is closed", err)
	}
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); !errors.Is(err, ErrCorrupt) {
		t.Errorf("%v: the gap is closed", err)
	}
	raw, err := r.store.Get(auditPath(n + 1))
	if err != nil {
		t.Fatalf("%v: nothing was written: the gap is closed", err)
	}
	if a, err := decodeAudit(raw); err != nil || a.Event != EventIncident || a.VM != uid(0x10) {
		t.Errorf("%+v %v: the gap is closed", a, err)
	}
}

// The audit order of a proof given up, under kills: somebody asks for the proof again, and the
// broker is killed up to three times, at any write. The old word counts no more, unless each
// kill took one audit record of the new request and none is left.
func TestAskingAgainUnderKills(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 2))
	forgotten, ran := 0, 0
	for kills := range 9 * 7 * 5 {
		r := unproven(t, true)
		if err := r.giveUp(oldLaunch(0)); err != nil {
			t.Fatal(err)
		}
		r.exec.exitAfter = -1
		r.exec.vms = map[record.UUID]*vmState{}
		r.store.CrashAfter(1 + kills%9)
		_, _ = r.b.Submit(t.Context(), raw)
		r.restart()
		r.store.CrashAfter(kills / 9 % 7)
		_, _ = r.b.Submit(t.Context(), raw)
		r.restart()
		r.clock.Advance(TotalBudget)
		r.store.CrashAfter(kills / 63)
		_ = r.b.EndExpired(t.Context())
		for range 2 {
			r.restart()
			r.clock.Advance(TotalBudget)
			if err := r.b.EndExpired(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		ran++
		audits, err := r.b.Audit()
		if err != nil {
			t.Fatal(err)
		}
		traces := 0
		for _, a := range audits {
			if a.Request == record.Hash(sha256.Sum256(raw)) {
				traces++
			}
		}
		switch err := r.authorize(freshLaunch()); {
		case err == nil && traces == 0:
			forgotten++
		case !errors.Is(err, ErrUnproven):
			t.Errorf("kills %d, %d records: %v", kills, traces, err)
		}
	}
	t.Logf("%d runs, %d forgot the new request", ran, forgotten)
}

// A new request that is refused at once does not take back what was given up, because only
// stored operations count.
func TestARefusedRequestTakesNothingBack(t *testing.T) {
	t.Parallel()
	r := unproven(t, true)
	if err := r.giveUp(oldLaunch(0)); err != nil {
		t.Fatal(err)
	}
	r.exec.inventoryErr = errGone
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); !errors.Is(err, ErrCollateral) {
		t.Fatal(err)
	}
	if err := r.authorize(freshLaunch()); err != nil {
		t.Error(err)
	}
}

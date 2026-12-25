package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of mb5-before-run (REVIEW-mb5-before-run.md).

// observedRig was killed after the exit was recorded and before the proof was stored. f3
// started again since: nobody can observe the exit a second time.
func observedRig(t *testing.T, raw []byte) *rig {
	t.Helper()
	for writes := 1; writes < 12; writes++ {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.store.CrashAfter(writes)
		_, _ = r.b.Submit(t.Context(), raw)
		r.restart()
		st, err := readState(r.store, record.Hash(sha256.Sum256(raw)))
		if proofs, listErr := r.store.List("attest/"); err == nil && listErr == nil && st.Step == StepObserved && len(proofs) == 0 {
			r.exec.notContinuous = true
			return r
		}
	}
	t.Fatal("no kill left a recorded exit without its proof")
	return nil
}

// Finding J1, closed: the broker process starts before the inventory can be read. A refusal
// leaves the recorded exit open within its 120 s, whoever asks, and it is proven as soon as a look
// says yes. If none does, it ends with the first refusal after them, and the guest is not blocked.
func TestAnEarlyRefusalKeepsARecordedExit(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for _, resubmit := range []bool{false, true} {
		for _, after := range []time.Duration{0, 110 * time.Second, TotalBudget} { // the inventory is mounted
			r := observedRig(t, raw)
			r.exec.inventoryErr = errGone
			ask := func() error {
				if resubmit {
					_, err := r.b.Submit(t.Context(), raw)
					return err
				}
				return r.b.EndExpired(t.Context())
			}
			for spent := time.Duration(0); spent < after; spent += 10 * time.Second {
				if err := ask(); !errors.Is(err, ErrCollateral) || !errors.Is(r.b.CheckLaunch(uid(0x10), freshLaunch()), ErrInhibited) {
					t.Fatalf("%v: %v", spent, err)
				}
				r.clock.Advance(10 * time.Second)
			}
			want := StepUnknown
			if after < TotalBudget {
				r.exec.inventoryErr, want = nil, StepCompleted
			}
			if err := ask(); err != nil {
				t.Error(err)
			}
			if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != want || len(r.b.seen) != 0 {
				t.Errorf("resubmit %v, after %v: %+v %v", resubmit, after, st, err)
			}
		}
	}
}

// f3 was away for 10 minutes. A recorded exit gets 120 s from the start of the broker process: the first
// look refuses, the second proves. If each one refuses, it ends after them. No stop is sent.
func TestALongRestartKeepsARecordedExit(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for _, proven := range []bool{true, false} {
		r := observedRig(t, raw)
		r.clock.Advance(10 * time.Minute)
		r.restart()
		stops := r.exec.stopCalls
		r.exec.inventoryErr = errGone
		if err := r.b.EndExpired(t.Context()); !errors.Is(err, ErrCollateral) {
			t.Fatalf("the first look: %v", err)
		}
		r.clock.Advance(TotalBudget - time.Second)
		want := StepCompleted
		if proven {
			r.exec.inventoryErr = nil
		} else {
			want = StepUnknown
			if err := r.b.EndExpired(t.Context()); !errors.Is(err, ErrCollateral) {
				t.Fatalf("a second before the end: %v", err)
			}
			r.clock.Advance(time.Second)
		}
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != want || r.exec.stopCalls != stops {
			t.Errorf("proven %v: %+v %v, %d stops", proven, st, err, r.exec.stopCalls-stops)
		}
	}
}

// Everything without a recorded exit keeps its bound: after the same 10 minutes the operation
// ends at once, without a look or a stop, whoever comes first.
func TestALongRestartEndsWhatHasNoExit(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	seen := map[Step]bool{}
	for writes := 1; writes < 12; writes++ {
		for _, resubmit := range []bool{false, true} {
			r := newRig(t)
			r.exec.exitAfter = -1
			r.store.CrashAfter(writes)
			_, _ = r.b.Submit(t.Context(), raw)
			r.clock.Advance(10 * time.Minute)
			r.restart()
			was, err := readState(r.store, record.Hash(sha256.Sum256(raw)))
			if err != nil || was.Step.terminal() {
				continue // no start is stored, or it ended before the kill
			}
			seen[was.Step] = true
			stops, looks := r.exec.stopCalls, 0
			r.exec.onLook = func() { looks++ }
			if resubmit {
				_, err = r.b.Submit(t.Context(), raw)
			} else {
				err = r.b.EndExpired(t.Context())
			}
			st, readErr := readState(r.store, was.Request)
			if err != nil || readErr != nil || st.Step != StepUnknown || r.exec.stopCalls != stops || looks != 0 {
				t.Errorf("%d writes: %+v %v %v, %d stops, %d looks", writes, st, err, readErr, r.exec.stopCalls-stops, looks)
			}
		}
	}
	if !seen[StepAccepted] || !seen[StepGuarded] || !seen[StepStopping] {
		t.Errorf("steps met: %v", seen)
	}
}

// A broker that started under a clock a year ahead gives no recorded exit a year.
func TestAWrongBrokerStartDoesNotCount(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := observedRig(t, raw)
	const ahead = 365 * 24 * time.Hour
	r.clock.Advance(ahead)
	r.restart()
	r.clock.Advance(10*time.Minute - ahead)
	r.exec.inventoryErr = errGone
	if err := r.b.EndExpired(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != StepUnknown {
		t.Errorf("%+v %v", st, err)
	}
}

// The result names the clock when that is why the operation ended.
func TestTheReasonNamesTheClock(t *testing.T) {
	t.Parallel()
	for _, by := range []time.Duration{0, time.Second} {
		r := newRig(t)
		r.exec.exitAfter = -1
		cfg := r.config()
		cfg.Executor = &backwards{Executor: r.exec, clock: r.clock, by: by}
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r.exec.onLook = func() { r.clock.Advance(10 * time.Second) }
		res, err := b.Submit(t.Context(), encode(t, request(t, 0, 1)))
		if err != nil || res.Outcome != Unknown || strings.Contains(res.Reason, "clock") != (by > 0) {
			t.Errorf("back by %v: %+v %v", by, res, err)
		}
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

// newer adds a record of the next build to the audit, about another guest.
func (r *rig) newer(change func([]byte) []byte) {
	r.t.Helper()
	n := uint64(len(r.audit())) + 1
	w := &writer{}
	w.u64(n)
	w.u8(uint8(EventProofGivenUp) + 1)
	w.hash(record.Hash{1})
	w.uuid(uid(0x11))
	w.u8(0)
	w.time(wireTime(t0))
	w.blob([]byte("something new"))
	w.u8(7) // a field that this build does not know
	if err := r.store.Put(auditPath(n), change(frame(magicAudit, w.b))); err != nil {
		r.t.Fatal(err)
	}
}

// Finding J2b, closed: an audit record of a newer build refuses everything, but by its own
// name, and the older broker writes nothing beside it. A damaged one stays damage.
func TestANewerRecordIsNoDamage(t *testing.T) {
	t.Parallel()
	for _, damaged := range []bool{false, true} {
		r := unproven(t, true)
		r.newer(func(b []byte) []byte {
			if damaged {
				b[len(b)-1] ^= 1
			}
			return b
		})
		names, err := r.store.List("")
		if err != nil {
			t.Fatal(err)
		}
		want, other := ErrNewer, ErrCorrupt
		if damaged {
			want, other = other, want
		}
		submit := func(raw []byte) error { _, err := r.b.Submit(t.Context(), raw); return err }
		wrongRun := request(t, 0, 3)
		wrongRun.Run = uid(0x7a)
		for name, err := range map[string]error{
			"launch":        r.b.CheckLaunch(uid(0x10), freshLaunch()),
			"grant":         r.authorize(freshLaunch()),
			"give up":       r.giveUp(oldLaunch(0)),
			"guard":         r.b.Current(uid(0x10), oldLaunch(0), codec.GuardBinding{}),
			"new request":   submit(encode(t, request(t, 0, 2))),
			"old request":   submit(encode(t, request(t, 0, 1))),
			"wrong request": submit(encode(t, wrongRun)),
			"store check":   CheckRecords(r.store, uid(0x10)),
		} {
			if name == "wrong request" && damaged {
				continue // refused for its run, and recorded
			}
			if !errors.Is(err, want) || errors.Is(err, other) || errors.Is(err, ErrIncident) {
				t.Errorf("damaged %v, %s: %v", damaged, name, err)
			}
		}
		if after, err := r.store.List(""); err != nil || !damaged && len(after) != len(names) {
			t.Errorf("%d records before, %d after: %v", len(names), len(after), err)
		}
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

// A broker that has been running for long counts from the operation's start, the later one.
func TestAnOldBrokerKeepsARecordedExit(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.clock.Advance(24 * time.Hour)
	r.exec.exitAfter = 0
	looks := 0
	r.exec.onLook = func() {
		if looks++; looks == 4 { // admission, tombstone, stop, proof
			r.exec.inventoryErr = errGone
		}
	}
	raw := encode(t, request(t, 0, 1))
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) || looks != 4 {
		t.Fatalf("%v, %d looks", err, looks)
	}
	r.clock.Advance(TotalBudget - time.Second)
	r.exec.inventoryErr = nil
	mustComplete(t, r, raw)
}

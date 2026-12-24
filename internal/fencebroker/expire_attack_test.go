package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/journal/record"
)

// Attacks of the review of f8b768ec (REVIEW-mb5-authorizer.md, third part).

// storm is one stop that is killed twice, at any write, and refused at one look or at every
// look from there on; afterwards time passes and nobody but EndExpired comes.
type storm struct {
	kill, again, refuse int
	forGood, resubmit   bool
}

func (s storm) run(t *testing.T, raw []byte) (ends [2]bool) {
	t.Helper()
	r := newRig(t)
	r.exec.exitAfter = 1
	looks := 0
	r.exec.onLook = func() {
		looks++
		r.exec.inventoryErr = nil
		if s.refuse > 0 && (looks == s.refuse || s.forGood && looks > s.refuse) {
			r.exec.inventoryErr = errGone
		}
	}
	call := func() (done bool) {
		res, err := r.b.Submit(t.Context(), raw)
		return err == nil && res.Outcome == Completed
	}
	proven := false
	r.store.CrashAfter(s.kill)
	proven = call()
	r.restart()
	r.store.CrashAfter(s.again)
	if s.resubmit {
		proven = call() || proven
	} else {
		r.clock.Advance(TotalBudget)
		_ = r.b.EndExpired(t.Context()) // killed, or refused: the next one shows it
	}
	for range 2 { // the first may only give a lost state its start
		r.restart()
		r.clock.Advance(TotalBudget)
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	proven = call() || proven

	ops, err := readOperations(r.store)
	if err != nil || len(ops) > 0 && ops[0].open {
		t.Fatalf("%+v: still open: %+v %v", s, ops, err)
	}
	proofs, err := r.store.List("attest/")
	if err != nil {
		t.Fatal(err)
	}
	vm, old := uid(0x10), oldLaunch(0)
	launch := r.b.CheckLaunch(vm, old)
	revoked := errors.Is(launch, ErrInhibited)
	if launch != nil && !revoked {
		t.Fatalf("%+v: %v", s, launch)
	}
	switch running := r.exec.vm(vm).running; {
	case proven != (len(proofs) == 1):
		t.Errorf("%+v: proven %v, %d proofs", s, proven, len(proofs))
	case proven && (running || !revoked):
		t.Errorf("%+v: counted as stopped: running %v, revoked %v", s, running, revoked)
	case r.exec.stopCalls > 0 && !revoked, !running && !revoked:
		t.Errorf("%+v: %d stops, running %v, and it is not revoked", s, r.exec.stopCalls, running)
	}
	if revoked { // the way to start again
		if err := r.b.GiveUpProof(t.Context(), vm, old, "a person"); (err == nil) == proven {
			t.Errorf("%+v: proven %v, given up: %v", s, proven, err)
		}
		if err := r.b.AuthorizeRecoveryLaunch(t.Context(), vm, freshLaunch(), request(t, 0, 1).Authorization); err != nil {
			t.Errorf("%+v: no recovery launch: %v", s, err)
		}
		if err := r.b.CheckLaunch(vm, freshLaunch()); err != nil {
			t.Errorf("%+v: the recovery launch: %v", s, err)
		}
	}
	return [2]bool{proven, revoked}
}

// Whatever is killed and refused: a guest that is counted as stopped is down and revoked,
// a guest that was sent a stop is revoked, and each guest has a way to start.
func TestNoKillAndRefusalMixUpAStop(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	met := map[[2]bool]int{}
	for kill := 1; kill <= 12; kill++ {
		for again := range 9 {
			for refuse := range 6 {
				for mode := range 4 {
					met[storm{kill, again, refuse, mode&1 != 0, mode&2 != 0}.run(t, raw)]++
				}
			}
		}
	}
	if met[[2]bool{true, true}] == 0 || met[[2]bool{false, true}] == 0 || met[[2]bool{false, false}] == 0 {
		t.Errorf("ends met: %v", met)
	}
}

// Finding F2, closed: the clock of f3 was ahead when the request came, the broker was
// killed at any write, and the clock was put right. The operation ends with the next
// EndExpired, or with the same request, and nothing is sent for it.
func TestAStartInTheFutureIsOver(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for _, resubmit := range []bool{false, true} {
		for writes := 2; writes <= 9; writes++ {
			r := newRig(t)
			r.exec.exitAfter = -1
			const ahead = 365 * 24 * time.Hour
			r.clock.Advance(ahead)
			r.store.CrashAfter(writes)
			if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
				t.Fatal(err)
			}
			r.clock.Advance(-ahead)
			r.restart()
			ops, err := readOperations(r.store)
			if err != nil {
				t.Fatal(err)
			}
			if ops[0].state.Step == 0 {
				continue // its state is lost, so it starts now
			}
			stops := r.exec.stopCalls
			if resubmit {
				if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown {
					t.Errorf("%d writes: %v %v", writes, res.Outcome, err)
				}
			} else if err := r.b.EndExpired(t.Context()); err != nil {
				t.Errorf("%d writes: %v", writes, err)
			}
			st, err := readState(r.store, record.Hash(sha256.Sum256(raw)))
			if err != nil || st.Step != StepUnknown || r.exec.stopCalls != stops {
				t.Errorf("%d writes: %+v %v, %d stops", writes, st, err, r.exec.stopCalls-stops)
			}
			_, guarded := r.store.Get(guardPath(uid(0x10)))
			if err := r.b.CheckLaunch(uid(0x10), oldLaunch(0)); (guarded != nil) != (err == nil) {
				t.Errorf("%d writes: launch: %v", writes, err)
			}
		}
	}
}

// The clock goes back, but not behind the start, between two looks of one broker: nobody
// knows any more how much of the 120 s is left. The operation ends, no further stop is sent and
// no exit counts that was seen after the jump.
func TestAClockThatGoesBackEndsTheOperation(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for at := 3; at <= 5; at++ { // the look before the first stop, the second, the third
		r := newRig(t)
		r.exec.exitAfter, r.exec.loseStopReply = -1, 3
		looks, stops := 0, 0
		r.exec.onLook = func() {
			if looks++; looks == at {
				r.clock.Advance(-15 * time.Second)
				stops = r.exec.stopCalls
				return
			}
			r.clock.Advance(20 * time.Second)
		}
		res, err := r.b.Submit(t.Context(), raw)
		if err != nil || res.Outcome != Unknown || looks != at || r.exec.stopCalls != stops {
			t.Errorf("look %d: %v %v, %d looks, %d stops after it", at, res.Outcome, err, looks, r.exec.stopCalls-stops)
		}
		if spent := r.clock.Now().Sub(t0); spent >= TotalBudget {
			t.Errorf("look %d: ended only after %v", at, spent)
		}
	}
}

// backwards sets the clock back while the host is asked.
type backwards struct {
	Executor
	clock *fakeClock
	by    time.Duration
}

func (e *backwards) Observe(ctx context.Context, c Call) (Observation, error) {
	o, err := e.Executor.Observe(ctx, c)
	e.clock.Advance(-e.by)
	e.by = 0
	return o, err
}

// The same between the question to the host and its answer.
func TestAnExitSeenWhileTheClockWentBackDoesNotCount(t *testing.T) {
	t.Parallel()
	for by, want := range map[time.Duration]Outcome{0: Completed, time.Second: Unknown, time.Hour: Unknown} {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.exec.onLook = func() { r.clock.Advance(10 * time.Second) }
		cfg := r.config()
		cfg.Executor = &backwards{Executor: r.exec, clock: r.clock, by: by}
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if res, err := b.Submit(t.Context(), encode(t, request(t, 0, 1))); err != nil || res.Outcome != want {
			t.Errorf("back by %v: %v %v", by, res.Outcome, err)
		}
	}
}

// Between two calls the broker remembers too, and the operation stays over
// although the clock comes past the old time again.
func TestAClockThatWentBackIsNotForgotten(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	raw := encode(t, request(t, 0, 1))
	looks := 0
	r.exec.onLook = func() {
		if looks++; looks == 2 { // before the first stop: the operation stays open
			r.exec.inventoryErr = errGone
		}
	}
	r.clock.Advance(time.Hour)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCollateral) {
		t.Fatal(err)
	}
	r.clock.Advance(60 * time.Second)
	if err := r.b.EndExpired(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(-30 * time.Second)
	st, err := readState(r.store, record.Hash(sha256.Sum256(raw)))
	if err != nil || st.Step.terminal() || !r.b.over(st) {
		t.Fatalf("%+v %v", st, err)
	}
	r.clock.Advance(40 * time.Second)
	if !r.b.over(st) {
		t.Error("the jump is forgotten")
	}
	if err := r.b.EndExpired(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st, err = readState(r.store, st.Request); err != nil || st.Step != StepUnknown || len(r.b.seen) != 0 {
		t.Errorf("%+v %v, %d remembered", st, err, len(r.b.seen))
	}
}

// An exit that is recorded waits for nothing: its proof is signed at the start of the next
// broker, while the authorization still says yes.
func TestARecordedExitIsProvenAtOnce(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	met := false
	for writes := 1; ; writes++ {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.store.CrashAfter(writes)
		if _, err := r.b.Submit(t.Context(), raw); err == nil {
			break
		}
		r.restart()
		if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != StepObserved {
			continue
		}
		met = true
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != StepCompleted {
			t.Errorf("%d writes: %+v %v", writes, st, err)
		}
	}
	if !met {
		t.Error("no kill left a recorded exit")
	}
}

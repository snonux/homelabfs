package fencebroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
)

func countEvents(r *rig, want AuditEvent) (n int) {
	for _, ev := range r.audit() {
		if ev == want {
			n++
		}
	}
	return n
}

// withoutPlan is a broker on the same store that knows no plan for the stored requests.
func (r *rig) withoutPlan() *Broker {
	r.t.Helper()
	cfg := r.config()
	cfg.Plans[0].Run = uid(0x7a)
	b, err := New(cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	return b
}

// Killed at every write of a stop, then nobody sends the request again. EndExpired ends
// each operation once its time is over, without a stop, without the plan and without a
// tombstone that was not there; only a recorded exit waits for its plan.
func TestExpiredOperationsEndByThemselves(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	seen := map[Step]int{}
	for writes := 1; ; writes++ {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.store.CrashAfter(writes)
		if _, err := r.b.Submit(t.Context(), raw); err == nil {
			break
		} else if !errors.Is(err, ErrCrashed) {
			t.Fatal(err)
		}
		r.restart()
		early := r.withoutPlan().EndExpired(t.Context()) // too early: gives a lost state its start
		ops, err := readOperations(r.store)
		if err != nil {
			t.Fatal(err)
		}
		if exit := ops[0].state.Step == StepObserved; exit != errors.Is(early, ErrBinding) || !exit && early != nil {
			t.Fatalf("%d writes: %v", writes, early) // a recorded exit asks for its plan at once
		}
		was := ops[0].state.Step
		seen[was]++
		_, guarded := r.store.Get(guardPath(uid(0x10)))
		stops, looks := r.exec.stopCalls, 0
		r.exec.onLook = func() { looks++ }
		r.clock.Advance(TotalBudget)
		err = r.withoutPlan().EndExpired(t.Context())
		if was == StepObserved {
			if !errors.Is(err, ErrBinding) || !errors.Is(r.b.CheckLaunch(uid(0x10), freshLaunch()), ErrInhibited) {
				t.Errorf("%d writes: a recorded exit without its plan: %v", writes, err)
			}
			err = r.b.EndExpired(t.Context())
		}
		if err != nil {
			t.Fatalf("%d writes: %v", writes, err)
		}
		if ops, err = readOperations(r.store); err != nil || ops[0].open || (ops[0].state.Step == StepCompleted) != (was >= StepObserved && was != StepUnknown) {
			t.Errorf("%d writes: step %d became %+v, %v", writes, was, ops[0].state, err)
		}
		if _, after := r.store.Get(guardPath(uid(0x10))); (guarded == nil) != (after == nil) {
			t.Errorf("%d writes: the tombstone was %v, is %v", writes, guarded, after)
		}
		if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); (err == nil) != (guarded != nil) {
			t.Errorf("%d writes: launch: %v", writes, err)
		}
		if r.exec.stopCalls != stops || looks > 0 && was != StepObserved {
			t.Errorf("%d writes: %d stops, %d looks", writes, r.exec.stopCalls-stops, looks)
		}
		audits := len(r.audit())
		if err := r.b.EndExpired(t.Context()); err != nil || len(r.audit()) != audits {
			t.Errorf("%d writes: a second time: %v", writes, err)
		}
	}
	for _, step := range []Step{StepAccepted, StepGuarded, StepStopping, StepObserved, StepCompleted} {
		if seen[step] == 0 {
			t.Errorf("no kill left step %d: %v", step, seen)
		}
	}
}

// One guest's contradiction does not stop the end of another guest's operation, and it is
// recorded once, not with every call.
func TestEndExpiredBesideAnIncident(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.inventoryErr = nil
	mustComplete(t, r, encode(t, request(t, 0, 1)))
	r.store.CrashAfter(3)
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 1, 2))); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	bad := request(t, 0, 3)
	bad.Target.Launch = freshLaunch()
	raw := encode(t, bad)
	d := record.Hash(sha256.Sum256(raw))
	if err := errors.Join(r.store.Put(requestPath(d), raw), r.b.putState(opState{Request: d, Step: StepGuarded, Started: wireTime(t0), GuardRevision: 9})); err != nil {
		t.Fatal(err)
	}
	r.clock.Advance(TotalBudget)
	for range 3 {
		if err := r.b.EndExpired(t.Context()); !errors.Is(err, ErrIncident) {
			t.Fatal(err)
		}
	}
	if n := countEvents(r, EventIncident); n != 1 {
		t.Errorf("%d incidents written", n)
	}
	if err := r.b.CheckLaunch(uid(0x11), codec.NodeLaunch{Node: uid(0x21), Incarnation: uid(0xe0), Launch: uid(0xe8)}); err != nil {
		t.Errorf("the other guest: %v", err)
	}
}

// A proof needs a look directly before it, also after a kill between the exit and the proof.
// Only bytes that are stored already are completed without one.
func TestEachProofIsLookedAt(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	met := map[bool]int{}
	for writes := 1; ; writes++ {
		r := newRig(t)
		r.exec.exitAfter = 0
		r.store.CrashAfter(writes)
		if _, err := r.b.Submit(t.Context(), raw); err == nil {
			break
		}
		r.restart()
		st, err := readState(r.store, sha256.Sum256(raw))
		if err != nil || st.Step != StepObserved {
			continue
		}
		proofs, err := r.store.List("attest/")
		if err != nil {
			t.Fatal(err)
		}
		stored := len(proofs) == 1
		met[stored]++
		r.exec.inventoryErr = errGone
		res, err := r.b.Submit(t.Context(), raw)
		if err != nil || (res.Outcome == Completed) != stored {
			t.Fatalf("%d writes, stored %v: %+v %v", writes, stored, res, err)
		}
		if err := r.b.CheckLaunch(uid(0x10), oldLaunch(0)); !errors.Is(err, ErrInhibited) {
			t.Errorf("%d writes: the launch may start: %v", writes, err)
		}
		if stored {
			continue
		}
		if proofs, err := r.store.List("attest/"); err != nil || len(proofs) != 0 || countEvents(r, EventRefused) != 1 {
			t.Errorf("%d writes: %v %v", writes, proofs, err)
		}
		r.exec.inventoryErr = nil
		r.exec.vms = map[record.UUID]*vmState{}
		if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 2))); err != nil || res.Outcome != Completed || res.Ordinal != 2 {
			t.Errorf("%d writes: a new request: %+v %v", writes, res, err)
		}
	}
	if met[true] == 0 || met[false] == 0 {
		t.Errorf("kills met: %v", met)
	}
}

// The end of the context at the look before the proof decides nothing, and the audit record
// of the proof names what allowed it.
func TestALookBeforeTheProofThatIsCut(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	r := newRig(t)
	r.exec.exitAfter = 0
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.exec.onLook = func() {
		if ops, err := readOperations(r.store); err == nil && len(ops) > 0 && ops[0].state.Step == StepObserved && ctx.Err() == nil {
			cancel()
			r.exec.inventoryErr = ctx.Err()
		} else {
			r.exec.inventoryErr = nil
		}
	}
	if _, err := r.b.Submit(ctx, raw); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	mustComplete(t, r, raw)
	recs, err := r.b.Audit()
	if err != nil {
		t.Fatal(err)
	}
	last := recs[len(recs)-1]
	if last.Event != EventCompleted || last.Detail != "inventory authorization" || slices.Contains(r.audit(), EventRefused) {
		t.Errorf("%+v", last)
	}
}

// A look before the tombstone that takes the rest of the budget revokes nothing.
func TestALateLookRevokesNothing(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	looks := 0
	r.exec.onLook = func() {
		if looks++; looks == 2 {
			r.clock.Advance(TotalBudget)
		}
	}
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 1))); err != nil || res.Outcome != Unknown || r.exec.stopCalls != 0 {
		t.Errorf("%+v %v", res, err)
	}
	if err := r.b.CheckLaunch(uid(0x10), oldLaunch(0)); err != nil {
		t.Error(err)
	}
}

// The new end hides no loss: with a tombstone or an audit record that knows more it is an
// incident.
func TestAnEndWithoutATombstoneHidesNoLoss(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	d := record.Hash(sha256.Sum256(raw))
	r := newRig(t)
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(t.Context(), raw); err != nil || res.Outcome != Unknown {
		t.Fatalf("%+v %v", res, err)
	}
	if err := r.b.putState(opState{Request: d, Step: StepUnknown, Started: wireTime(t0), Reason: "made up"}); err != nil {
		t.Fatal(err)
	}
	if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrIncident) {
		t.Errorf("behind the audit and the tombstone: %v", err)
	}
	v := vmRecords{exists: true, guard: tombstone{Guard: guardID(uid(0x10)), VM: uid(0x10), Revision: 1, Revoked: []revocation{{Launch: oldLaunch(0), Request: d}}}}
	if err := v.checkGuarded(r.store, uid(0x10)); !errors.Is(err, ErrIncident) {
		t.Errorf("named by the tombstone: %v", err)
	}
	for name, st := range map[string]opState{
		"an attempt": {Attempts: 1}, "an ordinal": {Ordinal: 1}, "a proof": {Attestation: hashOf(1)},
	} {
		st.Request, st.Step, st.Reason = d, StepUnknown, "x"
		if st.valid() {
			t.Errorf("revision 0 with %s is valid", name)
		}
	}
}

// Stores written by the build before this rule (f49a17fa). They open, nothing in them is
// read otherwise, and what was open there ends by the new rule.
func TestStoresOfAnEarlierBuild(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	for name, c := range map[string]struct {
		outcome Outcome
		launch  error
	}{"accepted": {Unknown, nil}, "refused": {Unknown, ErrInhibited}, "completed": {Completed, ErrInhibited}} {
		b, err := os.ReadFile("testdata/old-" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var files map[string]string
		if err := json.Unmarshal(b, &files); err != nil {
			t.Fatal(err)
		}
		r := newRig(t)
		for path, content := range files {
			b, err := hex.DecodeString(content)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.store.Put(path, b); err != nil {
				t.Fatal(err)
			}
		}
		r.exec.inventoryErr = errGone
		r.restart()
		r.clock.Advance(TotalBudget)
		if err := r.b.EndExpired(t.Context()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		res, err := r.b.Submit(t.Context(), raw)
		if err != nil || res.Outcome != c.outcome || r.exec.stopCalls != 0 {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		if err := r.b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, c.launch) {
			t.Errorf("%s: launch: %v", name, err)
		}
		if name == "refused" && !strings.HasPrefix(res.Reason, "no positive completion") {
			t.Errorf("%s: %q", name, res.Reason)
		}
	}
}

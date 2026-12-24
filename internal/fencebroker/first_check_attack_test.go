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

// Attacks of the review of mb5-k1k2 (REVIEW-mb5-authorizer.md, sixth part).

// on is a request about any launch of the first VM.
func on(t testing.TB, l codec.NodeLaunch, nonce byte) []byte {
	t.Helper()
	req := request(t, 0, nonce)
	req.Target.Launch = l
	return encode(t, req)
}

// wrongStop asks for a stop of a launch that never was: the host sees no end of it.
func (r *rig) wrongStop(l codec.NodeLaunch, nonce byte) {
	r.t.Helper()
	was := r.exec.exitAfter
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(r.t.Context(), on(r.t, l, nonce)); err != nil || res.Outcome != Unknown {
		r.t.Fatalf("%+v %v", res, err)
	}
	r.exec.exitAfter = was
	r.exec.vms = map[record.UUID]*vmState{}
}

func (r *rig) firstCheck(res Result, l codec.NodeLaunch) error {
	return verifier(r.t, r).Verify(fenceAtt(res, l))
}

// Finding L2, closed: no grant, so an honest proof is taken. In both cases a
// request named a wrong launch, and so did the inventory that a person wrote beside it.
func TestAWrongRequestDoesNotEndTheProof(t *testing.T) {
	t.Parallel()
	old := oldLaunch(0)
	halfRight := codec.NodeLaunch{Node: old.Node, Incarnation: old.Incarnation, Launch: uid(0xf1)}
	never := codec.NodeLaunch{Node: old.Node, Incarnation: uid(0xf2), Launch: uid(0xf3)}
	for name, before := range map[string]func(*rig){
		// The old launch is revoked by its incarnation, so guard never writes a revocation of its own.
		"one identity wrong": func(r *rig) { r.wrongStop(halfRight, 1) },
		// Its stop ended UNKNOWN; the wrong request adds a revision, but it allowed nothing.
		"both wrong, after an UNKNOWN": func(r *rig) { r.wrongStop(old, 1); r.wrongStop(never, 2) },
	} {
		r := newRig(t)
		before(r)
		r.exec.exitAfter = 0
		res := mustComplete(t, r, on(t, old, 3))
		if err := r.firstCheck(res, old); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		g, err := ReadGuard(r.store, uid(0x10), old)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.b.Current(uid(0x10), old, g); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if countEvents(r, EventRecoveryLaunch) != 0 {
			t.Errorf("%s: something was granted", name)
		}
		if _, err := r.b.Submit(t.Context(), on(t, old, 4)); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: another request about it: %v", name, err)
		}
	}
	// The other order costs nothing: the old launch gets a revocation of its own.
	r := newRig(t)
	r.wrongStop(never, 1)
	r.exec.exitAfter = 0
	if err := r.firstCheck(mustComplete(t, r, on(t, old, 2)), old); err != nil {
		t.Errorf("the wrong request first: %v", err)
	}
}

// Finding L3, closed: L was never revoked before, and a later launch that was granted, ran and was stopped
// left its grant in the count. The end of L that is seen only then is refused, and the proof about the later launch is good.
func TestALateFirstRevocationHidesNoLaterLaunch(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	old, never := oldLaunch(0), codec.NodeLaunch{Node: oldLaunch(0).Node, Incarnation: uid(0xf2), Launch: uid(0xf3)}
	r.wrongStop(never, 1)
	if err := errors.Join(r.giveUp(never), r.authorize(freshLaunch()), r.b.CheckLaunch(uid(0x10), freshLaunch())); err != nil {
		t.Fatal(err)
	}
	r.exec.exitAfter = 0
	if err := r.firstCheck(mustComplete(t, r, on(t, freshLaunch(), 2)), freshLaunch()); err != nil {
		t.Errorf("the later launch: %v", err)
	}
	res := mustComplete(t, r, on(t, old, 3))
	if err := r.firstCheck(res, old); !errors.Is(err, codec.ErrGuard) || !strings.Contains(err.Error(), "a later launch may have run before") {
		t.Error(err)
	}
}

// Kills at every write of a second request after an UNKNOWN, of the first request and of a grant that is
// tried afterwards: the proof is taken as long as no grant reached the store before it.
func TestNoKillCostsAnHonestProof(t *testing.T) {
	t.Parallel()
	taken := 0
	for first := range 10 {
		for second := range 12 {
			r := newRig(t)
			r.exec.exitAfter = -1
			r.store.CrashAfter(first + 1)
			_, _ = r.b.Submit(t.Context(), on(t, oldLaunch(0), 1))
			r.restart()
			for range 2 {
				r.clock.Advance(TotalBudget)
				if err := r.b.EndExpired(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			r.exec.vms = map[record.UUID]*vmState{}
			r.exec.exitAfter = 0
			raw := on(t, oldLaunch(0), 2)
			r.store.CrashAfter(second + 1)
			_, _ = r.b.Submit(t.Context(), raw)
			r.restart()
			res, err := r.b.Submit(t.Context(), raw)
			if err != nil || res.Outcome != Completed {
				t.Fatalf("kills %d, %d: %+v %v", first, second, res, err)
			}
			if err := r.firstCheck(res, oldLaunch(0)); err != nil {
				t.Errorf("kills %d, %d: %v", first, second, err)
			}
			taken++
		}
	}
	if taken != 120 {
		t.Errorf("%d", taken)
	}
}

// Finding L4, for the text of step 8: what a run does with a store in which one plan is lost. The broker ends an operation without an
// exit though its plan is not configured, so a start that wants the plans of all open operations refuses more
// than it has to. A recorded exit whose plan is lost never ends, also not after its time.
func TestWhatALostPlanCosts(t *testing.T) {
	t.Parallel()
	raw := encode(t, request(t, 0, 1))
	without := func(r *rig) *Broker {
		cfg := r.config()
		if cfg.Plans = nil; !errors.Is(func() error { _, err := New(cfg); return err }(), ErrConfig) {
			t.Error("New takes a broker without any plan")
		}
		cfg.Plans = []Plan{fixturePlan()}
		cfg.Plans[0].Run = uid(0x7a) // another one is there
		b, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	r := newRig(t)
	r.exec.exitAfter = -1
	r.store.CrashAfter(6)
	_, _ = r.b.Submit(t.Context(), raw)
	r.store.Restart()
	r.clock.Advance(TotalBudget)
	if err := without(r).EndExpired(t.Context()); err != nil {
		t.Errorf("no exit: %v", err)
	}
	if st, err := readState(r.store, record.Hash(sha256.Sum256(raw))); err != nil || st.Step != StepUnknown {
		t.Errorf("no exit: %+v %v", st, err)
	}

	r = observedRig(t, raw)
	b := without(r)
	for range 5 {
		r.clock.Advance(time.Hour)
		if err := b.EndExpired(t.Context()); !errors.Is(err, ErrBinding) || errors.Is(err, ErrOpen) {
			t.Errorf("a recorded exit: %v", err)
		}
	}
	if err := b.CheckLaunch(uid(0x10), freshLaunch()); !errors.Is(err, ErrInhibited) {
		t.Errorf("a launch: %v", err)
	}
}

// For the text of step 8: a run that ends only "when no operation is open" never ends beside a contradiction,
// and it holds the store all the time, so that the other two guests cannot start either.
func TestAContradictionStaysOpenForGood(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = -1
	r.store.CrashAfter(6)
	_, _ = r.b.Submit(t.Context(), encode(t, request(t, 0, 1)))
	r.restart()
	r.store.mu.Lock()
	delete(r.store.files, guardPath(uid(0x10)))
	r.store.mu.Unlock()
	for range 5 {
		r.clock.Advance(time.Hour)
		if err := r.b.EndExpired(t.Context()); !errors.Is(err, ErrIncident) {
			t.Fatal(err)
		}
	}
	ops, err := readOperations(r.store)
	if err != nil || len(ops) != 1 || !ops[0].open {
		t.Errorf("%+v %v", ops, err)
	}
}

// A grant under the same identities on another guest is none of this launch.
func TestAGrantOnAnotherGuestDoesNotCount(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	old, never := oldLaunch(0), codec.NodeLaunch{Node: oldLaunch(0).Node, Incarnation: uid(0xf2), Launch: uid(0xf3)}
	r.exec.exitAfter = 0
	mustComplete(t, r, encode(t, request(t, 1, 1)))
	twin := codec.NodeLaunch{Node: oldLaunch(1).Node, Incarnation: old.Incarnation, Launch: old.Launch}
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), uid(0x11), twin, recovery); err != nil {
		t.Fatal(err)
	}
	r.wrongStop(never, 2)
	if err := errors.Join(r.giveUp(never), r.authorize(freshLaunch())); err != nil {
		t.Fatal(err)
	}
	mustComplete(t, r, on(t, freshLaunch(), 3))
	res := mustComplete(t, r, on(t, old, 4))
	if err := r.firstCheck(res, old); !errors.Is(err, codec.ErrGuard) || !strings.Contains(err.Error(), "a later launch may have run before") {
		t.Error(err)
	}
}

// The first check wants the present tombstone, also when only a revocation came after the attested one.
func TestTheFirstCheckWantsThePresentTombstone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.exec.exitAfter = 0
	res := mustComplete(t, r, on(t, oldLaunch(0), 1))
	if err := r.firstCheck(res, oldLaunch(0)); err != nil {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{} // the host shows no end of the wrong one
	r.wrongStop(codec.NodeLaunch{Node: oldLaunch(0).Node, Incarnation: uid(0xf2), Launch: uid(0xf3)}, 2)
	if err := r.firstCheck(res, oldLaunch(0)); !errors.Is(err, codec.ErrGuard) || !strings.Contains(err.Error(), "is at revision 2, attested 1") {
		t.Error(err)
	}
}

package fencebroker

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"git.buetow.org/homelabfs/internal/fencebroker/codec"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/fence"
)

func verifier(t testing.TB, r *rig) *codec.Verifier {
	t.Helper()
	al := allowlistBytes(t)
	v, err := codec.NewVerifier(codec.Pins{
		Form: codec.Form1, Run: uid(0x70), Recovery: uid(0x71), PlanSHA256: planDigest,
		AllowlistSHA256: sha256.Sum256(al), Allowlist: al,
	}, r.b, r.b)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func fenceAtt(res Result, l codec.NodeLaunch) fence.Attestation {
	return fence.Attestation{Ref: res.Ref, Launch: record.Launch{Node: l.Node, Incarnation: l.Incarnation}, Views: []record.UUID{uid(0x75), uid(0x76)}}
}

func mustComplete(t testing.TB, r *rig, raw []byte) Result {
	t.Helper()
	res, err := r.b.Submit(t.Context(), raw)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if res.Outcome != Completed || len(res.Attestation) == 0 || sha256.Sum256(res.Attestation) != res.Ref {
		t.Fatalf("result %+v", res)
	}
	return res
}

func TestCompletesWithVerifiedAttestation(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = 2
	res := mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	if r.exec.stopCalls != 1 || res.Ordinal != 1 {
		t.Fatalf("stops %d ordinal %d", r.exec.stopCalls, res.Ordinal)
	}
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	want := []AuditEvent{EventAccepted, EventGuarded, EventStopSignalled, EventCompleted}
	if got := r.audit(); !equalEvents(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
}

func equalEvents(a, b []AuditEvent) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Every wrong target, binding or authorization is refused before any durable
// action: no stop, no tombstone, only an audit record.
func TestRefusesWrongTargetAndBinding(t *testing.T) {
	cases := map[string]struct {
		mut  func(*codec.Request, *rig)
		want error
	}{
		"VM not enrolled (production)": {func(q *codec.Request, _ *rig) { q.Target.VM = uid(0xee) }, ErrTarget},
		"node of another VM":           {func(q *codec.Request, _ *rig) { q.Target.Launch.Node = uid(0x21) }, ErrTarget},
		"enrolled but not in the plan": {func(q *codec.Request, _ *rig) { q.Target = codec.Target{VM: uid(0x12), Launch: oldLaunch(2)} }, ErrTarget},
		"allowlist digest":             {func(q *codec.Request, _ *rig) { q.AllowlistSHA256 = hashOf(1) }, ErrTarget},
		"policy digest":                {func(q *codec.Request, _ *rig) { q.PolicySHA256 = hashOf(2) }, ErrBinding},
		"unknown run":                  {func(q *codec.Request, _ *rig) { q.Run = uid(0xe1) }, ErrBinding},
		"recovery":                     {func(q *codec.Request, _ *rig) { q.Recovery = uid(0xe2) }, ErrBinding},
		"plan digest":                  {func(q *codec.Request, _ *rig) { q.Form1.PlanSHA256 = hashOf(3) }, ErrBinding},
		"authorization":                {func(_ *codec.Request, r *rig) { r.auth.err = errors.New("no"); r.restart() }, ErrBinding},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			q := request(t, 0, 0x5a)
			c.mut(&q, r)
			_, err := r.b.Submit(t.Context(), encode(t, q))
			if !errors.Is(err, c.want) {
				t.Fatalf("err %v, want %v", err, c.want)
			}
			assertUntouched(t, r)
		})
	}
	t.Run("malformed bytes", func(t *testing.T) {
		r := newRig(t)
		raw := encode(t, request(t, 0, 0x5a))
		raw[len(raw)-1] ^= 1
		if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, codec.ErrMalformed) {
			t.Fatalf("err %v", err)
		}
		assertUntouched(t, r)
	})
}

func assertUntouched(t testing.TB, r *rig) {
	t.Helper()
	if r.exec.stopCalls != 0 {
		t.Fatalf("%d stops", r.exec.stopCalls)
	}
	if names, _ := r.store.List("guard/"); len(names) != 0 {
		t.Fatalf("guard written: %v", names)
	}
	if names, _ := r.store.List("ops/"); len(names) != 0 {
		t.Fatalf("operation written: %v", names)
	}
	if got := r.audit(); !equalEvents(got, []AuditEvent{EventRefused}) {
		t.Fatalf("audit %v", got)
	}
}

// Production, shared live-canary and guest-plus-host profiles are refused.
func TestRefusesNonNativeProfiles(t *testing.T) {
	r := newRig(t)
	for _, p := range []Profile{0, ProfileSharedCanary, ProfileGuestPlusHost, 9} {
		cfg := r.config()
		cfg.Profile = p
		if _, err := New(cfg); !errors.Is(err, ErrProfile) {
			t.Fatalf("profile %d: %v", p, err)
		}
	}
	cfg := r.config()
	cfg.Key = seedKey(0x12)
	if _, err := New(cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("foreign key: %v", err)
	}
	cfg = r.config()
	cfg.Plans[0].Targets[0].Collateral = nil
	if _, err := New(cfg); !errors.Is(err, ErrConfig) {
		t.Fatalf("plan without collateral: %v", err)
	}
}

func TestCollateralMustBeEnumerated(t *testing.T) {
	cases := map[string]func(*rig){
		"unlisted role on the VM": func(r *rig) {
			r.exec.inventory = append(r.exec.inventory, Role{Kind: RoleWorkload, Subject: uid(0xa0)})
		},
		"inventory unavailable": func(r *rig) { r.exec.inventoryErr = errors.New("unreachable") },
		"predecessor volume not enumerated": func(r *rig) {
			cfg := r.config()
			cfg.Plans[0].Targets[0].Collateral = collateral()[1:]
			r.exec.inventory = collateral()[1:]
			b, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.b = b
		},
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			mut(r)
			if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); !errors.Is(err, ErrCollateral) {
				t.Fatalf("err %v", err)
			}
			assertUntouched(t, r)
		})
	}
}

func TestIdenticalResumesConflictingFails(t *testing.T) {
	r := newRig(t)
	raw := encode(t, request(t, 0, 0x5a))
	first := mustComplete(t, r, raw)
	again := mustComplete(t, r, raw)
	if string(again.Attestation) != string(first.Attestation) || again.Ordinal != first.Ordinal || r.exec.stopCalls != 1 {
		t.Fatalf("identical request did not resume: stops %d", r.exec.stopCalls)
	}
	// A different request for the revoked launch conflicts.
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5b))); !errors.Is(err, ErrConflict) {
		t.Fatalf("second request for a stopped launch: %v", err)
	}
	// The same nonce with other bytes is a replay.
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 1, 0x5a))); !errors.Is(err, ErrConflict) {
		t.Fatalf("nonce replay: %v", err)
	}
	// An open operation blocks any other request for the same VM.
	r2 := newRig(t)
	r2.store.CrashAfter(3) // request, state and audit; the tombstone never lands
	if _, err := r2.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); !errors.Is(err, ErrCrashed) {
		t.Fatalf("crash: %v", err)
	}
	r2.restart()
	if _, err := r2.b.Submit(t.Context(), encode(t, request(t, 0, 0x5b))); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflicting request during an open operation: %v", err)
	}
	mustComplete(t, r2, encode(t, request(t, 0, 0x5a)))
}

// A paused VM never exits: the action ends UNKNOWN at the total budget,
// keeps the tombstone and produces no attestation.
func TestTimeoutIsUnknown(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	r.exec.observeDelay = 2 * time.Second
	res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil {
		t.Fatal(err)
	}
	elapsed := r.clock.Now().Sub(t0)
	if res.Outcome != Unknown || res.Attestation != nil || elapsed < TotalBudget || elapsed > TotalBudget+RPCBudget {
		t.Fatalf("result %+v after %v", res, elapsed)
	}
	if err := r.b.CheckLaunch(uid(0x10), oldLaunch(0)); !errors.Is(err, ErrInhibited) {
		t.Fatalf("old launch after UNKNOWN: %v", err)
	}
	if ev := r.audit(); ev[len(ev)-1] != EventUnknown {
		t.Fatalf("audit %v", ev)
	}
	// Resubmitting the identical request does not stop again or attest.
	again, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil || again.Outcome != Unknown || r.exec.stopCalls != 1 {
		t.Fatalf("again %+v %v stops %d", again, err, r.exec.stopCalls)
	}
	// A fresh request for the same launch starts a new bounded action.
	r.exec.exitAfter = 0
	r.exec.vms = map[record.UUID]*vmState{}
	mustComplete(t, r, encode(t, request(t, 0, 0x5b)))
}

// An RPC that answers after 10 s on the clock is a lost reply; the stop is
// tried at most three times.
func TestRPCBudgetAndAttempts(t *testing.T) {
	r := newRig(t)
	r.exec.failStop = 99
	res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil || res.Outcome != Unknown || r.exec.stopCalls != Attempts {
		t.Fatalf("res %+v err %v stops %d", res, err, r.exec.stopCalls)
	}
	r = newRig(t)
	r.exec.stopDelay = RPCBudget + time.Second
	r.exec.exitAfter = -1
	res, err = r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil || res.Outcome != Unknown || r.exec.stopCalls != Attempts {
		t.Fatalf("late replies: res %+v err %v stops %d", res, err, r.exec.stopCalls)
	}
	// A late Observe reply is not positive even if it says exited.
	r = newRig(t)
	r.exec.exitAfter = 0
	r.exec.observeDelay = RPCBudget + time.Second
	res, err = r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil || res.Outcome != Unknown {
		t.Fatalf("late observe: res %+v err %v", res, err)
	}
}

// The stop acted but its reply was lost: the broker observes and completes
// without escalating.
func TestLostReplyCompletes(t *testing.T) {
	r := newRig(t)
	r.exec.loseStopReply = 1
	r.exec.exitAfter = 0
	mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	if r.exec.stopCalls > 2 {
		t.Fatalf("stops %d", r.exec.stopCalls)
	}
}

// A replayed reply about another launch, another host boot or without
// supervisor continuity is never positive completion.
func TestDuplicateOrStaleReplyIsNotPositive(t *testing.T) {
	stale := oldLaunch(1)
	cases := map[string]func(*fakeExecutor){
		"reply for another launch": func(f *fakeExecutor) { f.staleLaunch = &stale },
		"host rebooted":            func(f *fakeExecutor) { f.hostBoot = uid(0xbb) },
		"no supervisor continuity": func(f *fakeExecutor) { f.notContinuous = true },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.exec.exitAfter = 0
			mut(r.exec)
			res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
			if err != nil || res.Outcome != Unknown || res.Attestation != nil {
				t.Fatalf("res %+v err %v", res, err)
			}
		})
	}
	// A duplicated request delivery is answered from the stored operation.
	r := newRig(t)
	raw := encode(t, request(t, 0, 0x5a))
	a, b := mustComplete(t, r, raw), mustComplete(t, r, raw)
	if a.Ref != b.Ref || r.exec.stopCalls != 1 {
		t.Fatalf("duplicate delivery re-ran the stop")
	}
}

// putsOfCleanRun counts the durable writes of one successful operation.
func putsOfCleanRun(t *testing.T) int {
	r := newRig(t)
	r.exec.exitAfter = 1
	before := r.store.Puts()
	mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	return r.store.Puts() - before
}

// The broker crashes after every durable write and is restarted over the
// same store; the identical request always ends in one verifiable
// attestation, never a stop before the tombstone and at most three stops.
func TestRestartAtEveryStep(t *testing.T) {
	n := putsOfCleanRun(t)
	if n < 8 {
		t.Fatalf("clean run has only %d writes", n)
	}
	for i := range n {
		r := newRig(t)
		r.exec.exitAfter = 1
		raw := encode(t, request(t, 0, 0x5a))
		r.store.CrashAfter(i)
		if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
			t.Fatalf("crash after %d writes: %v", i, err)
		}
		r.restart()
		res := mustComplete(t, r, raw)
		if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); err != nil {
			t.Fatalf("crash after %d: verify %v", i, err)
		}
		atts, _ := r.store.List("attest/")
		if len(atts) != 1 || r.exec.stopCalls > Attempts {
			t.Fatalf("crash after %d: %d attestations, %d stops", i, len(atts), r.exec.stopCalls)
		}
	}
}

// A restart does not renew the 120 s budget: it runs from the durable start.
func TestRestartKeepsTotalBudget(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	r.store.CrashAfter(5) // through the GUARDED state
	raw := encode(t, request(t, 0, 0x5a))
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.clock.Advance(TotalBudget - time.Second)
	r.restart()
	res, err := r.b.Submit(t.Context(), raw)
	if err != nil || res.Outcome != Unknown || r.clock.Now().Sub(t0) > TotalBudget+RPCBudget {
		t.Fatalf("res %+v err %v at %v", res, err, r.clock.Now().Sub(t0))
	}
}

func TestMissingGuardIsIncident(t *testing.T) {
	r := newRig(t)
	r.store.CrashAfter(5)
	raw := encode(t, request(t, 0, 0x5a))
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	r.store.Delete(guardPath(uid(0x10)))
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrIncident) {
		t.Fatalf("missing guard: %v", err)
	}
	if r.exec.stopCalls != 0 {
		t.Fatalf("stopped without a guard")
	}
	if ev := r.audit(); ev[len(ev)-1] != EventIncident {
		t.Fatalf("audit %v", ev)
	}
}

func TestRejoinInhibition(t *testing.T) {
	r := newRig(t)
	vm := uid(0x10)
	fresh := codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0x6f), Launch: uid(0x6e)}
	if err := r.b.CheckLaunch(vm, oldLaunch(0)); err != nil {
		t.Fatalf("never-fenced VM: %v", err)
	}
	res := mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	for _, l := range []codec.NodeLaunch{oldLaunch(0), fresh} {
		if err := r.b.CheckLaunch(vm, l); !errors.Is(err, ErrInhibited) {
			t.Fatalf("launch %v before authorization: %v", l, err)
		}
	}
	auth := record.Artifact{Kind: 6, ID: uid(0x78), Length: 64, SHA256: hashOf(0x67)}
	reuse := fresh
	reuse.Incarnation = oldLaunch(0).Incarnation
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), vm, reuse, auth); !errors.Is(err, ErrInhibited) {
		t.Fatalf("recovery launch reusing the old incarnation: %v", err)
	}
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), vm, fresh, auth); err != nil {
		t.Fatal(err)
	}
	r.restart()
	if err := r.b.CheckLaunch(vm, fresh); err != nil {
		t.Fatalf("authorized recovery launch: %v", err)
	}
	if err := r.b.CheckLaunch(vm, oldLaunch(0)); !errors.Is(err, ErrInhibited) {
		t.Fatalf("old launch after recovery authorization: %v", err)
	}
	// The guard moved on: the old attestation no longer proves continuity.
	if err := verifier(t, r).Verify(fenceAtt(res, oldLaunch(0))); !errors.Is(err, codec.ErrGuard) {
		t.Fatalf("old attestation after a recovery launch: %v", err)
	}
	if ev := r.audit(); ev[len(ev)-1] != EventRecoveryLaunch {
		t.Fatalf("audit %v", ev)
	}
}

func TestRecoveryLaunchRefusedWhileOperationOpen(t *testing.T) {
	r := newRig(t)
	r.store.CrashAfter(5)
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	fresh := codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0x6f), Launch: uid(0x6e)}
	auth := record.Artifact{Kind: 6, ID: uid(0x78), Length: 64, SHA256: hashOf(0x67)}
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), fresh, auth); !errors.Is(err, ErrConflict) {
		t.Fatalf("recovery launch during an open stop: %v", err)
	}
}

// UNKNOWN never closes a domain, so the successor ServingGate stays shut; a
// completed, verified attestation closes the launch's domains and opens it.
func TestUnknownGatesServingGate(t *testing.T) {
	for _, outcome := range []Outcome{Unknown, Completed} {
		t.Run(outcome.String(), func(t *testing.T) {
			r := newRig(t)
			if outcome == Unknown {
				r.exec.exitAfter = -1
			}
			res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
			if err != nil || res.Outcome != outcome {
				t.Fatalf("res %+v err %v", res, err)
			}
			closer, gate := closeSet(t, r)
			ctx := t.Context()
			if outcome == Unknown {
				for _, k := range closer.Status().Waiting {
					if err := closer.Unknown(k, res.Reason); err != nil {
						t.Fatal(err)
					}
				}
				// Without an attestation there is nothing to verify; a
				// guessed reference is refused.
				if _, err := closer.Fence(ctx, fenceAtt(Result{Ref: hashOf(0x01)}, oldLaunch(0))); !errors.Is(err, fence.ErrNotPositive) {
					t.Fatalf("forged attestation: %v", err)
				}
			} else if _, err := closer.Fence(ctx, fenceAtt(res, oldLaunch(0))); err != nil {
				t.Fatal(err)
			}
			err = gate.Activate(closer.Status(), fence.Installed{Transition: uid(0x09), Manifest: hashOf(0x44)})
			if outcome == Unknown && (!errors.Is(err, fence.ErrGated) || gate.Admit(fence.Read) == nil) {
				t.Fatalf("UNKNOWN activated: %v", err)
			}
			if outcome == Completed && (err != nil || gate.Admit(fence.Read) != nil) {
				t.Fatalf("completed fence did not activate: %v", err)
			}
		})
	}
}

type completions struct{ records []fence.Completion }

func (c *completions) AppendCompletion(_ context.Context, x fence.Completion) error {
	c.records = append(c.records, x)
	return nil
}

func closeSet(t *testing.T, r *rig) (*fence.Closer, *fence.ServingGate) {
	t.Helper()
	pred := sha256.Sum256([]byte("predecessor"))
	l := oldLaunch(0)
	launch := record.Launch{Node: l.Node, Incarnation: l.Incarnation}
	promise := record.TransitionPromise{Transition: uid(0x09), PredecessorAuthority: pred, RegistryRevision: 1, Epoch: 5, Term: 7,
		Exclusions: []record.NormalRef{{Stream: record.OriginStream{Cluster: uid(0x30), Volume: uid(0x01), Generation: uid(0x51), Configuration: uid(0x52), Epoch: 1, Origin: uid(0x20), Journal: uid(0x53)},
			Sequence: 1, Creator: launch, Kind: record.NormalCloseKind, SHA256: hashOf(0x45)}}}
	inv := []fence.Domain{
		{Key: fence.Key{Kind: fence.SequencerGate, Launch: launch, Predecessor: pred}},
		{Key: fence.Key{Kind: fence.View, Launch: launch, View: uid(0x75), Predecessor: pred}, Mounted: true},
	}
	closer, err := fence.NewCloser(fence.CloserConfig{Promises: []record.TransitionPromise{promise}, Inventory: inv, Log: &completions{}, Verifier: verifier(t, r)})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := fence.NewSuccessorGate(t.Context(), fence.GateConfig{Closure: uid(0x08), Authority: hashOf(0x46), Launch: record.Launch{Node: uid(0x21), Incarnation: uid(0x61)}, Log: &fence.MemLog{}}, uid(0x09), hashOf(0x44))
	if err != nil {
		t.Fatal(err)
	}
	return closer, gate
}

var (
	launch1  = codec.NodeLaunch{Node: uid(0x20), Incarnation: uid(0x6f), Launch: uid(0x6e)}
	recovery = record.Artifact{Kind: 6, ID: uid(0x78), Length: 64, SHA256: hashOf(0x67)}
)

func requestFor(t testing.TB, l codec.NodeLaunch, nonce byte) []byte {
	q := request(t, 0, nonce)
	q.Target.Launch = l
	return encode(t, q)
}

func lastEvent(t testing.TB, r *rig) AuditEvent {
	t.Helper()
	ev := r.audit()
	return ev[len(ev)-1]
}

// Review round 1: a tombstone missing for a VM with a guarded operation is a
// manual incident, never a fresh guard.
func TestMissingGuardAfterUnknownIsIncident(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a)))
	if err != nil || res.Outcome != Unknown {
		t.Fatalf("res %+v err %v", res, err)
	}
	r.store.Delete(guardPath(uid(0x10)))
	stops := r.exec.stopCalls
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5b))); !errors.Is(err, ErrIncident) {
		t.Fatalf("fresh request after a lost guard: %v", err)
	}
	if r.exec.stopCalls != stops || lastEvent(t, r) != EventIncident {
		t.Fatalf("stops %d, audit %v", r.exec.stopCalls, r.audit())
	}
	if _, err := r.store.Get(guardPath(uid(0x10))); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a fresh tombstone was written: %v", err)
	}
}

func TestMissingGuardAfterCompletedKeepsRevocation(t *testing.T) {
	r := newRig(t)
	mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	r.store.Delete(guardPath(uid(0x10)))
	if _, err := r.b.Submit(t.Context(), requestFor(t, launch1, 0x5b)); !errors.Is(err, ErrIncident) {
		t.Fatalf("request for a new launch after a lost guard: %v", err)
	}
	if lastEvent(t, r) != EventIncident {
		t.Fatalf("audit %v", r.audit())
	}
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), oldLaunch(0), recovery); !errors.Is(err, ErrIncident) {
		t.Fatalf("revoked launch authorized after a lost guard: %v", err)
	}
}

func TestCollateralViewsAndVolumeRoles(t *testing.T) {
	cases := map[string][]Role{
		"view not enumerated":           collateral()[:4],
		"predecessor volume as a mount": append([]Role{{Kind: RoleMount, Subject: uid(0x01)}}, collateral()[1:]...),
	}
	for name, roles := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			cfg := r.config()
			cfg.Plans[0].Targets[0].Collateral = roles
			r.exec.inventory = roles
			b, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			r.b = b
			if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); !errors.Is(err, ErrCollateral) {
				t.Fatalf("err %v", err)
			}
			assertUntouched(t, r)
		})
	}
}

// A tombstone revision that moved under an open operation is an incident.
func TestGuardRevisionDriftIsIncident(t *testing.T) {
	r := newRig(t)
	raw := encode(t, request(t, 0, 0x5a))
	r.store.CrashAfter(5)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	g, _ := r.store.Get(guardPath(uid(0x10)))
	tomb, err := decodeTombstone(g)
	if err != nil {
		t.Fatal(err)
	}
	tomb.Revision++
	g, _ = encodeTombstone(tomb)
	_ = r.store.Put(guardPath(uid(0x10)), g)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrIncident) {
		t.Fatalf("revision drift: %v", err)
	}
	if r.exec.stopCalls != 0 || lastEvent(t, r) != EventIncident {
		t.Fatalf("stops %d audit %v", r.exec.stopCalls, r.audit())
	}
}

// A later stop of the authorized recovery launch revokes it and clears the
// grant.
func TestStopOfRecoveryLaunchClearsGrant(t *testing.T) {
	r := newRig(t)
	mustComplete(t, r, encode(t, request(t, 0, 0x5a)))
	if err := r.b.AuthorizeRecoveryLaunch(t.Context(), uid(0x10), launch1, recovery); err != nil {
		t.Fatal(err)
	}
	r.exec.vms = map[record.UUID]*vmState{}
	mustComplete(t, r, requestFor(t, launch1, 0x5b))
	if err := r.b.CheckLaunch(uid(0x10), launch1); !errors.Is(err, ErrInhibited) {
		t.Fatalf("stopped recovery launch still allowed: %v", err)
	}
	g, _ := r.store.Get(guardPath(uid(0x10)))
	if tomb, err := decodeTombstone(g); err != nil || tomb.Recovery != nil || len(tomb.Revoked) != 2 {
		t.Fatalf("tombstone %+v %v", tomb, err)
	}
}

// A stored request is re-bound on resume: a plan change across a restart
// refuses it.
func TestResumeRebindsStoredRequest(t *testing.T) {
	r := newRig(t)
	raw := encode(t, request(t, 0, 0x5a))
	r.store.CrashAfter(3)
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.store.Restart()
	cfg := r.config()
	cfg.Plans[0].Recovery = uid(0xe3)
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.b = b
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrBinding) {
		t.Fatalf("resume under a changed plan: %v", err)
	}
	if r.exec.stopCalls != 0 {
		t.Fatalf("stopped under a changed plan")
	}
}

// The guard step itself refuses to recreate a lost tombstone when an
// accepted operation resumes on a VM with a guarded predecessor.
func TestGuardStepRefusesLostTombstone(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); err != nil || res.Outcome != Unknown {
		t.Fatalf("res %+v err %v", res, err)
	}
	raw := encode(t, request(t, 0, 0x5b))
	r.store.CrashAfter(3) // request, state and audit of the new operation
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	r.store.Delete(guardPath(uid(0x10)))
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrIncident) {
		t.Fatalf("resume after a lost guard: %v", err)
	}
	if lastEvent(t, r) != EventIncident {
		t.Fatalf("audit %v", r.audit())
	}
}

// Review round 2: a corrupt tombstone is a manual incident too, at
// admission and at the guard step, audited as EventIncident (not refused).
func TestCorruptGuardIsIncident(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); err != nil || res.Outcome != Unknown {
		t.Fatalf("res %+v err %v", res, err)
	}
	if err := r.store.Put(guardPath(uid(0x10)), []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	stops := r.exec.stopCalls
	if _, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5b))); !errors.Is(err, ErrIncident) {
		t.Fatalf("admission over a corrupt guard: %v", err)
	}
	if r.exec.stopCalls != stops || lastEvent(t, r) != EventIncident {
		t.Fatalf("stops %d, audit %v", r.exec.stopCalls, r.audit())
	}
}

func TestGuardStepCorruptTombstoneIsIncident(t *testing.T) {
	r := newRig(t)
	r.exec.exitAfter = -1
	if res, err := r.b.Submit(t.Context(), encode(t, request(t, 0, 0x5a))); err != nil || res.Outcome != Unknown {
		t.Fatalf("res %+v err %v", res, err)
	}
	raw := encode(t, request(t, 0, 0x5b))
	r.store.CrashAfter(3) // request, state and audit of the new operation
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrCrashed) {
		t.Fatal(err)
	}
	r.restart()
	if err := r.store.Put(guardPath(uid(0x10)), []byte("garbage")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.Submit(t.Context(), raw); !errors.Is(err, ErrIncident) {
		t.Fatalf("guard step over a corrupt tombstone: %v", err)
	}
	if lastEvent(t, r) != EventIncident {
		t.Fatalf("audit %v", r.audit())
	}
}

package loss

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
)

// An emergency-active hold ends the attempt: once the emergency workflow
// ends (End), a loss-resume with the same plan and approval is refused and
// does nothing further. Only a superseding plan under a new transition can
// continue the closure.
func TestR08EmergencyHoldIsTerminal(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool {
		if e.Step == L2Reserved && e.Complete {
			w.emergency.Register()
		}
		return false
	}
	w.audit = nil
	r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if r.Result == nil || r.Result.Hold != HoldEmergencyActive || r.Result.At != L3Preserved {
		t.Fatalf("result %+v", r.Result)
	}
	w.store.Crash = nil
	w.emergency.End()
	w.audit = nil
	r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
	if r.Error == "" || (r.Result != nil && r.Result.Serving) {
		t.Fatalf("resume after the emergency ended: %+v %s", r.Result, r.Error)
	}
	w.heldAfterL2(t, []string{"loss-resume:requested", "loss-resume:rejected"})
	// The same machine object refuses too.
	m, err := New(ctx, plan, approval, w.store, w.effects())
	if !errors.Is(err, ErrRefused) || m != nil {
		t.Fatalf("New over an emergency-ended attempt: %v", err)
	}
}

// A Run that holds with emergency-active refuses any further Run on the
// same machine.
func TestEmergencyHoldRefusesRunAgain(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool {
		if e.Step == L2Reserved && e.Complete {
			w.emergency.Register()
		}
		return false
	}
	m, err := New(ctx, plan, approval, w.store, w.effects())
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := m.Run(ctx); res.Hold != HoldEmergencyActive {
		t.Fatalf("first run %+v", res)
	}
	w.store.Crash = nil
	w.emergency.End()
	if res, err := m.Run(ctx); !errors.Is(err, ErrRefused) || res.Serving {
		t.Fatalf("second run %+v %v", res, err)
	}
	w.noEffectsAfterL2()
}

// Review yz4 round 2: an emergency that starts and ends between two
// rechecks (Member false again, Revision moved) must still hold the step:
// (a) while the controller is down after L2, (b) during L3 with no crash.
func TestR08EmergencyExitBetweenRechecksHolds(t *testing.T) {
	t.Run("a: register and end while down after L2", func(t *testing.T) {
		w := newR08(t)
		w.offer()
		plan := w.plan(1, 0)
		approval := w.approve(plan)
		w.store.Crash = func(e Entry) bool { return e.Step == L2Reserved && e.Complete }
		if r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, "")); r.Error == "" {
			t.Fatal("crash expected")
		}
		w.store.Crash = nil
		w.emergency.Register()
		w.emergency.End()
		r := w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, approval, ""))
		if r.Result == nil || r.Result.Serving || r.Result.Hold != HoldEmergencyActive {
			t.Fatalf("resume after an emergency came and went: %+v %s", r.Result, r.Error)
		}
		w.noEffectsAfterL2()
	})
	t.Run("b: register and end during L3", func(t *testing.T) {
		w := newR08(t)
		w.offer()
		plan := w.plan(1, 0)
		approval := w.approve(plan)
		w.store.Crash = func(e Entry) bool {
			if e.Step == L3Preserved && !e.Complete {
				w.emergency.Register()
				w.emergency.End()
			}
			return false
		}
		r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
		if r.Result == nil || r.Result.Serving || r.Result.Hold != HoldEmergencyActive {
			t.Fatalf("accept-loss across an emergency during L3: %+v %s", r.Result, r.Error)
		}
	})
}

// After L1 a resume still verifies its approval token: against the plan and
// against the digest stored at L1. Junk bytes, or a fresh approval of the
// same plan, are rejected and nothing after the reached step happens.
func TestR08ResumeVerifiesApproval(t *testing.T) {
	for name, token := range map[string]func(w *r08, plan []byte) []byte{
		"junk":         func(*r08, []byte) []byte { return []byte("junk") },
		"another plan": func(w *r08, _ []byte) []byte { return w.approve(w.plan(2, 0)) },
		"re-approval, new nonce": func(w *r08, plan []byte) []byte {
			w.cmd.Nonce = func() [32]byte { return sha256.Sum256([]byte("another nonce")) }
			return w.approve(plan)
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newR08(t)
			w.offer()
			plan := w.plan(1, 0)
			approval := w.approve(plan)
			w.store.Crash = func(e Entry) bool { return e.Step == L3Preserved && e.Complete }
			r := w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
			if r.Error == "" {
				t.Fatal("crash expected")
			}
			w.store.Crash = nil
			bad := token(w, plan)
			w.audit = nil
			r = w.cmd.Handle(ctx, operator, w.request(admin.OpLossResume, plan, bad, ""))
			if r.Error == "" || (r.Result != nil && r.Result.Reached != L3Preserved) {
				t.Fatalf("resume with a bad token: %+v %s", r.Result, r.Error)
			}
			if got := w.events(); len(got) != 2 || got[0] != "loss-resume:requested" || got[1][:len("loss-resume:rejected")] != "loss-resume:rejected" {
				t.Fatalf("audit %v", got)
			}
			if st := w.cmd.Handle(ctx, reader, w.request(admin.OpLossStatus, plan, nil, "")); st.Reached == nil || *st.Reached != L3Preserved {
				t.Fatalf("status %+v", st)
			}
			for n := range nodeCount {
				if len(w.promises[nodeID(n)].seen) > 0 {
					t.Fatal("promise persisted after a bad token")
				}
			}
			if len(w.fences.records) > 0 || len(w.installed) > 0 {
				t.Fatal("fenced or installed after a bad token")
			}
		})
	}
}

// A stored attempt bound to plan P refuses plan P' of the same transition:
// P' never inherits P's L2 facts.
func TestStoredAttemptRefusesAnotherPlan(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool { return e.Step == L2Reserved && e.Complete }
	m, err := New(ctx, plan, approval, w.store, w.effects())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Run(ctx); !errors.Is(err, ErrCrash) {
		t.Fatalf("crash expected: %v", err)
	}
	w.store.Crash = nil
	other := w.plan(1, 1)
	if _, err := New(ctx, other, approval, w.store, w.effects()); !errors.Is(err, ErrRefused) {
		t.Fatalf("plan P' over P's attempt: %v", err)
	}
}

// A completion whose write is durable but reports a crash still advances
// the reached step, so the rejected event names the durable step.
func TestCrashedCompletionAuditsDurableStep(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	w.store.Crash = func(e Entry) bool { return e.Step == L3Preserved && e.Complete }
	w.audit = nil
	w.cmd.Handle(ctx, operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if got := w.events(); !slices.Equal(got, []string{"accept-loss:requested", "accept-loss:rejected:L3"}) {
		t.Fatalf("audit %v", got)
	}
}

type wrongPromise struct{ lineage }

func (wrongPromise) Promise(pred record.NormalAuthority, _ record.UUID, r Reservation) record.TransitionPromise {
	return lineage{}.Promise(pred, record.UUID{0: 0xEE}, r)
}

type wrongRevision struct{ lineage }

func (wrongRevision) Promise(pred record.NormalAuthority, t record.UUID, r Reservation) record.TransitionPromise {
	p := lineage{}.Promise(pred, t, r)
	p.RegistryRevision++
	return p
}

// L4 refuses a promise of another transition or registry revision before
// any fence or promise is persisted.
func TestFenceRefusesForeignPromise(t *testing.T) {
	for name, l := range map[string]Lineage{"transition": wrongPromise{}, "revision": wrongRevision{}} {
		t.Run(name, func(t *testing.T) {
			w := newR08(t)
			w.offer()
			plan := w.plan(1, 0)
			approval := w.approve(plan)
			fx := w.effects()
			fx.Lineage = l
			m, err := New(ctx, plan, approval, w.store, fx)
			if err != nil {
				t.Fatal(err)
			}
			res, err := m.Run(ctx)
			if err == nil || res.Reached != L3Preserved {
				t.Fatalf("run %+v %v", res, err)
			}
			for n := range nodeCount {
				if len(w.promises[nodeID(n)].seen) > 0 {
					t.Fatal("foreign promise persisted")
				}
			}
			if len(w.fences.records) > 0 {
				t.Fatal("fenced under a foreign promise")
			}
		})
	}
}

type failingVerify struct{ DirPreserver }

func (failingVerify) Verify(context.Context, record.UUID, Preserve, record.Hash) error {
	return errors.New("manifest mismatch")
}

// L3 completes only after the preserver re-verifies each manifest.
func TestPreserveRequiresVerify(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	approval := w.approve(plan)
	fx := w.effects()
	fx.Preserver = failingVerify{fx.Preserver.(DirPreserver)}
	m, err := New(ctx, plan, approval, w.store, fx)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := m.Run(ctx); err == nil || res.Reached != L2Reserved {
		t.Fatalf("run %+v %v", res, err)
	}
}

// The token's acknowledged suffix count must match the plan.
func TestApprovalAcknowledgesSuffixes(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 0)
	a, err := admin.DecodeLossApproval(w.approve(plan))
	if err != nil {
		t.Fatal(err)
	}
	a.Acknowledged.ExcludedSuffixes = "0"
	b, err := admin.EncodeLossApproval(a)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := DecodePlan(plan)
	if _, err := verifyApproval(plan, b, p); !errors.Is(err, ErrRefused) {
		t.Fatalf("suffix count not acknowledged: %v", err)
	}
}

// Preview refuses a report whose former launch has no positive exclusion.
func TestPreviewRefusesRouteNone(t *testing.T) {
	w := newR08(t)
	w.offer()
	rep, err := admin.DecodeRecoveryEvidence(w.report)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Exclusions) == 0 {
		t.Fatal("no exclusions in the report")
	}
	rep.Exclusions[0].Route = string(evidence.RouteNone)
	w.report, err = admin.EncodeRecoveryEvidence(rep)
	if err != nil {
		t.Fatal(err)
	}
	rev, _ := w.registry.Revisions(ctx, closureID)
	_, err = Preview(PreviewInput{Evidence: w.report, Transition: record.UUID{0: 0x7A, 15: 1}, RegistryRevision: rev.Registry,
		PolicyRevision: rev.Policy, Cuts: []record.NormalCut{w.cut()}, Preserve: w.preserveList(), A: newLaunch(n0), B: newLaunch(n1)})
	if err == nil || !strings.Contains(err.Error(), "no positive exclusion") {
		t.Fatalf("route none previewed: %v", err)
	}
}

// The L2 boundary: a reserved serial equal to observed_max_serial is a
// reissued serial and holds.
func TestReserveHoldsAtObservedMaxSerial(t *testing.T) {
	w := newR08(t)
	w.offer()
	plan := w.plan(1, 1) // the registry allocates serial 1
	approval := w.approve(plan)
	m, err := New(ctx, plan, approval, w.store, w.effects())
	if err != nil {
		t.Fatal(err)
	}
	if res, err := m.Run(ctx); err != nil || res.Hold != HoldRegistryRollback {
		t.Fatalf("run %+v %v", res, err)
	}
}

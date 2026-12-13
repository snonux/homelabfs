package activation

import (
	"errors"
	"testing"

	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
	"git.buetow.org/homelabfs/internal/journal/record"
)

// Sim E01 (Emergency.md "Planned validation", row E01; Simulation.md
// "Activation scenario E01"): activation without positive exclusion is
// refused despite quorum loss, a valid admin identity, an old etcd majority
// or a higher claimed epoch; a wrong, partial or replayed proof, a hung
// stop or a missing guard cannot activate. Every refusal leaves the
// registry, both registry stores, the step store, coordination and the
// local stores exactly as they were before the refused call.

// TestE01Activates is the positive path: PLANNED through EMERGENCY_ACTIVE
// with the selected graph durable on the designated node.
func TestE01Activates(t *testing.T) {
	w := newWorld(t)
	req, plan := w.request()
	tr, err := w.controller().Apply(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if tr != plan.Transition {
		t.Fatalf("transition %x, want %x", tr, plan.Transition)
	}
	c, _ := w.current()
	if c.Phase != em.PhaseEmergencyActive || c.Revision != 7 || c.Transition != plan.Transition {
		t.Fatalf("control phase %d revision %d", c.Phase, c.Revision)
	}
	if c.Current == nil || *c.Current != newLaunch() {
		t.Fatalf("current launch %+v", c.Current)
	}
	kinds := map[em.Kind]int{}
	for _, e := range c.Evidence {
		kinds[e.Kind]++
	}
	if kinds[em.KindLaunchEvidence] != 1 || kinds[em.KindSelection] != 1 || len(c.Evidence) != 2 {
		t.Fatalf("evidence %+v", c.Evidence)
	}
	im := w.local.syncs[[2]em.UUID{plan.Transition, id(0x99)}]
	if len(im.Records) != 2 {
		t.Fatalf("imports %d, want W's COMMIT and 66's DECLINE", len(im.Records))
	}
	if im.Records[0].Original.Normal != nref(originW, 10, record.NormalChoiceKind) {
		t.Fatalf("first import %+v is not W's unique COMMIT", im.Records[0].Original)
	}
	if w.policy.installs != 1 || len(w.activator.activated) != 1 {
		t.Fatalf("mirror installs %d activations %d", w.policy.installs, len(w.activator.activated))
	}
	// An identical retry resumes the finished attempt and changes nothing.
	before := w.state()
	if _, err := w.controller().Apply(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	wantUnchanged(t, before, w.state())
}

// plannedCase is one refusal before the INTENT CAS: it writes nothing.
type plannedCase struct {
	name string
	mut  func(w *world, req *Request)
	want error
}

func plannedCases(t *testing.T) []plannedCase {
	return []plannedCase{
		{"quorum loss", func(w *world, _ *Request) {
			w.policy.set(func(p *fakePolicy) { p.err = errors.New("etcd: no quorum") })
		}, registry.ErrCoordination},
		{"old etcd majority already in emergency mode", func(w *world, _ *Request) {
			w.policy.set(func(p *fakePolicy) { p.obs.Mode = em.PolicyModeEmergency; p.obs.ModificationRevision = 99 })
		}, registry.ErrLossHold},
		{"loss_hold on the scope closure", func(w *world, _ *Request) {
			w.policy.set(func(p *fakePolicy) { p.obs.LossHolds = []em.LossHold{{Closure: id(0x99), Transition: id(0x0e)}} })
		}, registry.ErrLossHold},
		{"approval of another plan (digest)", func(w *world, req *Request) {
			_, ref := w.current()
			_, other := w.plan(planSpec{expected: ref, transition: 0x03, generation: 0x24, action: em.ActionActivate})
			req.Approval = w.approval(mustRef(t, other), approvalSpec{transition: 0x03, action: em.ActionActivate})
		}, ErrApproval},
		{"approval of another action", func(w *world, req *Request) {
			req.Approval = w.approval(mustRef(t, req.Plan), approvalSpec{transition: 0x03, action: em.ActionExit})
		}, ErrApproval},
		{"replayed approval of an earlier transition", func(w *world, req *Request) {
			req.Approval = w.approval(mustRef(t, req.Plan), approvalSpec{transition: 0x02, action: em.ActionActivate})
		}, ErrApproval},
	}
}

func plannedCases2(t *testing.T) []plannedCase {
	return []plannedCase{
		{"approval window not yet open", func(w *world, _ *Request) { w.now = em.Time{Seconds: 1699999999} }, ErrWindow},
		{"approval window expired", func(w *world, _ *Request) { w.now = em.Time{Seconds: 1700000600} }, ErrWindow},
		{"stale CAS predecessor", func(w *world, req *Request) {
			p, pb := w.plan(planSpec{expected: em.ObjectRef{Kind: em.KindControl, Length: 600, SHA256: hash(0xc4)},
				transition: 0x03, generation: 0x23, action: em.ActionActivate})
			req.Plan, req.Approval = pb, w.approval(mustRef(t, pb), approvalSpec{transition: 0x03, action: p.Action})
		}, ErrPredecessor},
		{"admit is not an activation", func(w *world, req *Request) {
			_, ref := w.current()
			p, pb := w.plan(planSpec{expected: ref, transition: 0x03, generation: 0x23, action: em.ActionAdmit})
			req.Plan, req.Approval = pb, w.approval(mustRef(t, pb), approvalSpec{transition: 0x03, action: p.Action})
		}, ErrAction},
		{"missing guard", func(w *world, _ *Request) { w.guards.err = errors.New("broker: guard unknown") }, ErrGuard},
		{"guard revision 0", func(w *world, _ *Request) { w.guards.g.Revision = 0 }, ErrGuard},
		{"approval of another policy", func(w *world, req *Request) {
			req.Approval = w.approval(mustRef(t, req.Plan), approvalSpec{transition: 0x03, action: em.ActionActivate,
				mut: func(a *em.Approval) { a.PolicySHA256 = hash(0xb4) }})
		}, ErrApproval},
		{"approval of another cluster", func(w *world, req *Request) {
			req.Approval = w.approval(mustRef(t, req.Plan), approvalSpec{transition: 0x03, action: em.ActionActivate,
				mut: func(a *em.Approval) { a.Cluster = id(0x0f) }})
		}, ErrApproval},
		{"approval of another registry", func(w *world, req *Request) {
			req.Approval = w.approval(mustRef(t, req.Plan), approvalSpec{transition: 0x03, action: em.ActionActivate,
				mut: func(a *em.Approval) { a.Registry = id(0x0b) }})
		}, ErrApproval},
		{"corrupt plan bytes", func(_ *world, req *Request) {
			req.Plan = append([]byte(nil), req.Plan...)
			req.Plan[len(req.Plan)-1] ^= 1
		}, ErrPlan},
	}
}

// TestE01RefusesAtPlanned: refusals before the INTENT CAS write nothing.
func TestE01RefusesAtPlanned(t *testing.T) {
	for _, tc := range append(plannedCases(t), plannedCases2(t)...) {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			req, _ := w.request()
			tc.mut(w, &req)
			before := w.state()
			_, err := w.controller().Apply(t.Context(), req)
			t.Log(err)
			wantErr(t, err, tc.want)
			wantUnchanged(t, before, w.state())
		})
	}
}

// toExcluding drives a fresh world to the registry phase EXCLUDING.
func toExcluding(t *testing.T, w *world) (*Controller, Request, em.Plan) {
	t.Helper()
	req, plan := w.request()
	c := w.controller()
	if _, err := c.Start(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if err := c.Step(t.Context(), plan.Transition); err != nil {
		t.Fatal(err)
	}
	if ctl, _ := w.current(); ctl.Phase != em.PhaseExcluding {
		t.Fatalf("phase %d, want EXCLUDING", ctl.Phase)
	}
	return c, req, plan
}

// exclusionCase is one refusal inside EXCLUDING.
type exclusionCase struct {
	name string
	mut  func(w *world, req Request, plan em.Plan)
	want error
}

func exclusionCases() []exclusionCase {
	nl := newLaunch()
	return []exclusionCase{
		{"no proof despite quorum loss", func(w *world, _ Request, _ em.Plan) {
			delete(w.excl.proof, nl)
			w.policy.set(func(p *fakePolicy) { p.err = errors.New("etcd: no quorum") })
		}, ErrExclusion},
		{"no proof although the approved admin identity started the attempt", func(w *world, _ Request, _ em.Plan) {
			delete(w.excl.proof, nl)
		}, ErrExclusion},
		{"no proof despite an old etcd majority", func(w *world, _ Request, _ em.Plan) {
			delete(w.excl.proof, nl)
			w.policy.set(func(p *fakePolicy) { p.obs.ModificationRevision = 500; p.obs.RegistryRevision = 500 })
		}, ErrExclusion},
		{"proof of a peer claiming a higher epoch", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches(), func(e *em.LaunchEvidence) {
				e.Node = launch(0x55, 0x8a, 0x8b)
			})
		}, ErrExclusion},
	}
}

func exclusionCases2() []exclusionCase {
	nl := newLaunch()
	return []exclusionCase{
		{"wrong proof (another plan)", func(w *world, req Request, _ em.Plan) {
			_, ref := w.current()
			_, other := w.plan(planSpec{expected: ref, transition: 0x03, generation: 0x24, action: em.ActionActivate})
			w.excl.proof[nl] = w.evidence(other, true, oldLaunches())
		}, ErrExclusion},
		{"partial proof (one old launch uncovered)", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches()[:2], func(e *em.LaunchEvidence) {
				e.Attestation.SHA256 = hash(0x51)
			})
		}, ErrExclusion},
		{"replayed proof of an earlier attempt", func(w *world, req Request, _ em.Plan) {
			_, ref := w.current()
			_, old := w.plan(planSpec{expected: ref, transition: 0x02, generation: 0x21, action: em.ActionActivate})
			w.excl.proof[nl] = w.evidence(old, true, oldLaunches())
		}, ErrExclusion},
		{"relabelled proof of an earlier attempt", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, false, nil, func(e *em.LaunchEvidence) {
				e.Attestation.SHA256 = hash(0x52)
			})
		}, ErrExclusion},
		{"hung stop", func(w *world, _ Request, _ em.Plan) {
			w.excl.err = errors.New("broker: guest did not exit within 120 s")
		}, ErrExclusion},
		{"proof of another registry", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches(), func(e *em.LaunchEvidence) { e.Registry = id(0x0b) })
		}, ErrExclusion},
		{"stale guard digest in the proof", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches(), func(e *em.LaunchEvidence) { e.GuardSHA256 = hash(0x9b) })
		}, ErrExclusion},
		{"partial proof listing fewer old launches", func(w *world, req Request, _ em.Plan) {
			// The double attests full coverage, so only CheckLaunchEvidence's
			// comparison with the plan's old launches can refuse it.
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches(), func(e *em.LaunchEvidence) {
				e.OldLaunches = oldLaunches()[1:]
				e.Attestation.SHA256 = hash(0x53)
			})
		}, ErrExclusion},
		{"stale guard in the proof", func(w *world, req Request, _ em.Plan) {
			w.excl.proof[nl] = w.evidence(req.Plan, true, oldLaunches(), func(e *em.LaunchEvidence) { e.GuardRevision = 2 })
		}, ErrExclusion},
		{"missing guard", func(w *world, _ Request, _ em.Plan) {
			w.guards.err = errors.New("broker: guard registry unreadable")
		}, ErrGuard},
	}
}

// TestE01RefusesWithoutPositiveExclusion: inside EXCLUDING nothing but
// verified, complete, current LaunchEvidence advances the attempt.
func TestE01RefusesWithoutPositiveExclusion(t *testing.T) {
	for _, tc := range append(exclusionCases(), exclusionCases2()...) {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			c, req, plan := toExcluding(t, w)
			tc.mut(w, req, plan)
			before := w.state()
			err := c.Step(t.Context(), plan.Transition)
			t.Log(err)
			wantErr(t, err, tc.want)
			wantErr(t, w.controller().Run(t.Context(), plan.Transition), tc.want)
			wantUnchanged(t, before, w.state())
		})
	}
}

// TestE01ProductionVerifierRefuses: without a verifier the controller uses
// the refusing production default, so no activation passes EXCLUDING.
func TestE01ProductionVerifierRefuses(t *testing.T) {
	w := newWorld(t)
	_, _, plan := toExcluding(t, w)
	cfg := w.config()
	cfg.Verifier = nil
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	before := w.state()
	err = c.Step(t.Context(), plan.Transition)
	wantErr(t, err, ErrExclusion)
	wantErr(t, err, em.ErrVerifierUnimplemented)
	wantUnchanged(t, before, w.state())
}

// toSelecting drives a fresh world to the registry phase SELECTING.
func toSelecting(t *testing.T, w *world) (*Controller, em.Plan) {
	t.Helper()
	c, _, plan := toExcluding(t, w)
	if err := c.Step(t.Context(), plan.Transition); err != nil {
		t.Fatal(err)
	}
	return c, plan
}

// TestE01SelectionGates: a closure whose all-origin survey does not select
// stays gated with an evidence report, and a survey that names an origin
// the plan did not fence is refused.
func TestE01SelectionGates(t *testing.T) {
	t.Run("missing W report", func(t *testing.T) {
		w := newWorld(t)
		c, plan := toSelecting(t, w)
		in := survey()
		in.Reports = in.Reports[1:]
		w.survey.in[id(0x99)] = in
		before := w.state()
		err := c.Step(t.Context(), plan.Transition)
		wantErr(t, err, ErrBlocked)
		var b *BlockedError
		if !errors.As(err, &b) || len(b.Report) == 0 || b.Closure != id(0x99) {
			t.Fatalf("blocked error %v without an evidence report", err)
		}
		wantUnchanged(t, before, w.state())
	})
	t.Run("unfenced origin", func(t *testing.T) {
		w := newWorld(t)
		c, plan := toSelecting(t, w)
		in := survey()
		in.Origins = append(in.Origins, rlaunch(0x88, 0x89))
		w.survey.in[id(0x99)] = in
		before := w.state()
		wantErr(t, c.Step(t.Context(), plan.Transition), ErrSurvey)
		wantUnchanged(t, before, w.state())
	})
	t.Run("survey unreadable", func(t *testing.T) {
		w := newWorld(t)
		c, plan := toSelecting(t, w)
		w.survey.err = errors.New("survey: peer silent")
		before := w.state()
		wantErr(t, c.Step(t.Context(), plan.Transition), ErrSurvey)
		wantUnchanged(t, before, w.state())
	})
}

// TestE01ResumeRefusals: resume cannot enlarge authority: an unknown or
// superseded transition and an expired execution window both wait.
func TestE01ResumeRefusals(t *testing.T) {
	w := newWorld(t)
	_, _, plan := toExcluding(t, w)
	before := w.state()
	wantErr(t, w.controller().Run(t.Context(), id(0x04)), ErrUnknownTransition)
	w.now = em.Time{Seconds: 1700000700}
	wantErr(t, w.controller().Run(t.Context(), plan.Transition), ErrWindow)
	wantUnchanged(t, before, w.state())
}

// TestE01SecondPlanConflicts: a different plan for the same transition, or
// any plan while an attempt is open, is refused.
func TestE01SecondPlanConflicts(t *testing.T) {
	w := newWorld(t)
	toExcluding(t, w)
	before := w.state()
	_, ref := w.current()
	p, other := w.plan(planSpec{expected: ref, transition: 0x03, generation: 0x24, action: em.ActionActivate})
	_, err := w.controller().Apply(t.Context(), Request{Plan: other,
		Approval: w.approval(mustRef(t, other), approvalSpec{transition: 0x03, action: p.Action})})
	wantErr(t, err, ErrConflict)
	wantUnchanged(t, before, w.state())
}

package loss

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/journal/record"
	"git.buetow.org/homelabfs/internal/recovery/evidence"
	"git.buetow.org/homelabfs/internal/recovery/fullrestart"
)

// The SN10 rollback entry point over the R08 pools: the closure is stopped
// (every old launch positively excluded), the report is RECOVERING, not
// BLOCKED, and offers RESTORE_BASELINE for one validated set whose cut is
// K2 and whose suffix (K3) is excluded. L1-L7 then run without a promise in L4
// and with the retirement before the install.

var setCheckpoint = record.Hash{0x5e, 0x0c}

const setDigest = "s01-set-digest"

var setTerms = record.Hash{0x7e, 0x4a}

func (w *r08) rollbackReport(validated bool) {
	w.t.Helper()
	in := evidence.Input{Cluster: clusterID, Closure: closureID, Observer: newLaunch(n1), ObservedAt: at,
		Reasons: []evidence.WaitReason{evidence.UncertainResult}, Authorities: []record.NormalAuthority{oldAuthority()},
		Baselines: []evidence.Baseline{{Artifact: setDigest, Checkpoint: setCheckpoint, ExcludedSlots: 1, Validated: validated}}}
	for n := range nodeCount {
		g := w.guard
		in.Origins = append(in.Origins, evidence.Origin{Launch: oldLaunch(n), InReplicas: true, Report: evidence.Complete})
		in.Exclusions = append(in.Exclusions, fullrestart.Exclude(oldLaunch(n), true, &g, nil))
	}
	b, _, err := evidence.Encode(in)
	if err != nil {
		w.t.Fatal(err)
	}
	w.report = b
}

func (w *r08) rollbackInput(transition byte) RollbackInput {
	rev, _ := w.registry.Revisions(context.Background(), closureID)
	em, _ := w.emergency.Observe(context.Background(), closureID)
	return RollbackInput{Artifact: setDigest, Suffixes: []record.LossSuffix{w.suffix()}, Terms: setTerms, PreviewInput: PreviewInput{Evidence: w.report,
		Transition: record.UUID{0: 0x7B, 15: transition}, RegistryRevision: rev.Registry, PolicyRevision: rev.Policy, EmergencyRevision: em.Revision,
		Cuts: []record.NormalCut{w.cut()}, Baselines: []record.Hash{setCheckpoint}, Preserve: w.preserveList(), A: newLaunch(n0), B: newLaunch(n1)}}
}

func rollbackConfirm(plan []byte) string {
	d := admin.LossDigest(plan)
	return admin.LossActionConfirmText(admin.ActionRestoreBaseline, closureID.String(), fmt.Sprintf("%x", d[:]))
}

func TestRollbackPreviewRefusals(t *testing.T) {
	w := newR08(t)
	w.rollbackReport(true)
	if _, err := Preview(w.rollbackInput(1).PreviewInput); err == nil {
		t.Fatal("accept-loss preview of a report that is not BLOCKED")
	}
	cases := map[string]func(*RollbackInput){
		"unknown set":       func(in *RollbackInput) { in.Artifact = "other" },
		"other baseline":    func(in *RollbackInput) { in.Baselines = []record.Hash{{0x01}} },
		"no baseline":       func(in *RollbackInput) { in.Baselines = nil },
		"two baselines":     func(in *RollbackInput) { in.Baselines = append(in.Baselines, record.Hash{0x01}) },
		"bad report":        func(in *RollbackInput) { in.Evidence = []byte("{}") },
		"no terms":          func(in *RollbackInput) { in.Terms = record.Hash{} },
		"no suffix or cuts": func(in *RollbackInput) { in.Cuts = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			in := w.rollbackInput(1)
			mutate(&in)
			if _, err := PreviewRollback(in); err == nil {
				t.Fatal("rollback preview accepted")
			}
		})
	}
	// Not validated: no RESTORE_BASELINE offer, so no rollback plan.
	w.rollbackReport(false)
	if _, err := PreviewRollback(w.rollbackInput(1)); err == nil {
		t.Fatal("rollback preview without a validated set")
	}
	w.untouched()
}

func TestRollbackApproveAndRun(t *testing.T) {
	w := newR08(t)
	w.rollbackReport(true)
	p, err := PreviewRollback(w.rollbackInput(1))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Baselines) != 1 || p.Baselines[0] != setCheckpoint || len(p.Suffixes) != 1 || len(p.Former) != nodeCount {
		t.Fatalf("plan %+v", p)
	}
	plan, _, err := EncodePlan(p)
	if err != nil {
		t.Fatal(err)
	}
	// A plan built around another checkpoint: the report's only
	// RESTORE_BASELINE does not name it, so approve has nothing to
	// acknowledge.
	q := p
	q.Baselines = []record.Hash{{0x01}}
	other, _, err := EncodePlan(q)
	if err != nil {
		t.Fatal(err)
	}
	q = p
	q.Terms = record.Hash{}
	bare, _, err := EncodePlan(q)
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]admin.LossRequest{
		"a plan without terms":    withAction(w.request(admin.OpLossApprove, bare, nil, rollbackConfirm(bare)), admin.ActionRestoreBaseline),
		"accept-loss action":      w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)),
		"accept-loss text":        withAction(w.request(admin.OpLossApprove, plan, nil, confirmFor(plan)), admin.ActionRestoreBaseline),
		"baseline is not offered": withAction(w.request(admin.OpLossApprove, other, nil, rollbackConfirm(other)), admin.ActionRestoreBaseline),
	}
	for name, r := range refused {
		if rep := w.cmd.Handle(context.Background(), operator, r); rep.Error == "" || rep.Approval != nil {
			t.Fatalf("%s: approval issued", name)
		}
	}
	rep := w.cmd.Handle(context.Background(), operator, withAction(w.request(admin.OpLossApprove, plan, nil, rollbackConfirm(plan)), admin.ActionRestoreBaseline))
	if rep.Error != "" {
		t.Fatalf("approve: %s", rep.Error)
	}
	a, err := admin.DecodeLossApproval(rep.Approval)
	if err != nil || a.Action != admin.ActionRestoreBaseline || a.Acknowledged.ExcludedSlots != "1" || a.Acknowledged.ExcludedSuffixes != "1" {
		t.Fatalf("approval %+v %v", a, err)
	}
	w.untouched()
	w.runRollback(t, p, plan, rep.Approval)
}

// runRollback runs L1-L7 with a restore-baseline token and checks the
// accept-loss oracle: one generation, preserved trees, kind 19, the
// excluded suffix and the identity mapping.
func (w *r08) runRollback(t *testing.T, p Plan, plan, approval []byte) {
	t.Helper()
	run := w.cmd.Handle(context.Background(), operator, w.request(admin.OpAcceptLoss, plan, approval, ""))
	if run.Error != "" || run.Result == nil || !run.Result.Serving {
		t.Fatalf("run: %s %+v", run.Error, run.Result)
	}
	for n := range nodeCount {
		if len(w.promises[nodeID(n)].seen) > 0 {
			t.Fatalf("a rollback stored a promise at N%d", n)
		}
	}
	if w.retired != 1 {
		t.Fatalf("retired %d times", w.retired)
	}
	if len(w.installed) != 1 || w.registry.Generations != 1 {
		t.Fatalf("installed %d, generations %d", len(w.installed), w.registry.Generations)
	}
	w.checkPreserved(t, p.Transition)
	// Kind 19 on new A and B; K3 is in the excluded suffix and its old
	// identity is refused from now on.
	loss := w.checkRecorded(t, *run.Result.Reservation)
	if !record.LossExcludes(loss, k3Grant) || record.LossExcludes(loss, k2Selection) {
		t.Fatal("rollback did not exclude exactly the suffix after the set's cut")
	}
	w.checkIdentities(t, *run.Result.Reservation)
	if !strings.Contains(strings.Join(w.events(), ","), "accept-loss:applied:L7") {
		t.Fatalf("events %v", w.events())
	}
}

// The approval of one action is none of the other, whatever the token says, and a machine without a retirement runs no rollback.
func TestAnApprovalOfTheOtherAction(t *testing.T) {
	w := newR08(t)
	w.rollbackReport(true)
	p, err := PreviewRollback(w.rollbackInput(1))
	if err != nil {
		t.Fatal(err)
	}
	plan, _, err := EncodePlan(p)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := DecodePlan(plan); err != nil || back.Terms != setTerms || !back.Rollback() {
		t.Fatalf("%+v, %v", back, err)
	}
	if _, err := Approve(plan, confirmFor(plan), operator, [32]byte{1}, 1); !errors.Is(err, ErrRefused) {
		t.Fatalf("accept-loss of a rollback: %v", err)
	}
	token, err := ApproveAction(admin.ActionRestoreBaseline, plan, rollbackConfirm(plan), operator, [32]byte{1}, 1)
	if err != nil || CheckApproval(plan, token) != nil {
		t.Fatalf("%v, %v", err, CheckApproval(plan, token))
	}
	a, err := admin.DecodeLossApproval(token)
	if err != nil {
		t.Fatal(err)
	}
	a.Action = admin.OpAcceptLoss
	if token, err = admin.EncodeLossApproval(a); err != nil {
		t.Fatal(err)
	}
	if err := CheckApproval(plan, token); !errors.Is(err, ErrRefused) {
		t.Fatalf("a token of the other action: %v", err)
	}
	fx := w.effects()
	fx.Retirer = nil
	if _, err := New(t.Context(), plan, token, w.store, fx); !errors.Is(err, ErrRefused) {
		t.Fatalf("without a retirement: %v", err)
	}
	w.untouched()
}

func withAction(r admin.LossRequest, action string) admin.LossRequest {
	r.Action = action
	return r
}

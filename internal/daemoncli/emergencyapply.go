package daemoncli

// EW1b C5: approve, apply and resume under all_origin_emergency_apply
// (docs/spec/Emergency-daemon-wiring.md, "Apply key"). The key needs the
// boot-gate key and is absent by default; without it every Recovery-level
// emergency request is denied and audited once as before (C2).
//
// With the key:
//   - Each audited request writes EmergencyEvent lines to the admin audit
//     file: one "denied" line, or "requested" before anything else and then
//     "applied" or "rejected". If the first append fails nothing happens.
//   - The approval replay state is durable (hostreg.ReplayStore under the
//     binding's witness directory): an approval is admitted only after its
//     record is synced, and a restart reads the records back.
//   - Defaults (fail closed, feature deferred): this process holds no
//     approval key, so emergency-approve is denied (the spec has the host
//     broker sign approvals); it pins no broker key, so it has no approval
//     verifier and every apply is rejected before its approval is consumed;
//     it has no activation controller (C6), so nothing can be applied; and
//     emergency-resume is denied until that controller exists. The
//     verifier and the effect are test-only seams (nil in the daemon).

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"git.buetow.org/homelabfs/internal/admin"
	"git.buetow.org/homelabfs/internal/admin/emergencyadmin"
	"git.buetow.org/homelabfs/internal/emergency/registry"
	em "git.buetow.org/homelabfs/internal/journal/emergency"
)

var (
	// errNoApprovalSigner: approvals are signed by the host broker's
	// administrative socket; the daemon holds no key and signs nothing.
	errNoApprovalSigner = errors.New("emergency: this process signs no approvals; the host broker does")
	// errNoApprovalVerifier: no broker key is pinned in this process, so an
	// approval's signature cannot be checked.
	errNoApprovalVerifier = errors.New("emergency: no approval verifier in this process")
	// errNoActivationController: nothing in this process applies a plan.
	errNoActivationController = errors.New("emergency: no activation controller in this process")
	// errAuditUnavailable: the audit append failed; nothing was done.
	errAuditUnavailable = errors.New("audit unavailable; control denied")
)

// emergencyEffect applies an admitted plan. C6 supplies the activation
// controller; tests supply a double.
type emergencyEffect func(ctx context.Context, op string, plan emergencyadmin.EmergencyPlanDocument, approval emergencyadmin.EmergencyApprovalDocument) error

// applyState is what all_origin_emergency_apply adds to the command.
type applyState struct {
	auditLine func(context.Context, []byte) error
	// guard is the durable approval guard; guardErr says why there is none
	// (a missing or damaged replay state refuses effects, not the start).
	guard    *emergencyadmin.EmergencyApprovalGuard
	guardErr error
	// approvals and effect are nil in the daemon (see the file comment).
	approvals registry.ApprovalVerifier
	effect    emergencyEffect
	now       func() time.Time
}

func (e *emergencyCommand) event(peer admin.Peer, op, outcome string) emergencyadmin.EmergencyEvent {
	return emergencyadmin.EmergencyEvent{Time: e.apply.now().UTC(), Peer: peer, NodeID: e.nodeID, Operation: op, Outcome: outcome}
}

func (e *emergencyCommand) record(ctx context.Context, ev emergencyadmin.EmergencyEvent) error {
	line, err := emergencyadmin.EncodeEmergencyEvent(ev)
	if err != nil {
		return err
	}
	return e.apply.auditLine(ctx, line)
}

// serveApply answers one Recovery-level request with the apply key set.
func (e *emergencyCommand) serveApply(ctx context.Context, peer admin.Peer, r emergencyadmin.EmergencyRequest, allowed bool) (json.RawMessage, error) {
	deny := func(reason error) (json.RawMessage, error) {
		if err := e.record(ctx, e.event(peer, r.Operation, admin.LossDenied)); err != nil {
			return nil, errAuditUnavailable
		}
		return nil, reason
	}
	switch {
	case !allowed:
		return deny(errors.New("control denied or unsupported"))
	case r.Operation == emergencyadmin.OpEmergencyApprove:
		return deny(errNoApprovalSigner)
	case r.Operation != emergencyadmin.OpEmergencyApply:
		return deny(errNoActivationController)
	}
	plan, err := emergencyadmin.DecodeEmergencyPlan(r.Plan)
	if err != nil {
		return deny(errors.New("invalid request"))
	}
	approval, err := emergencyadmin.DecodeEmergencyApproval(r.Approval)
	if err != nil {
		return deny(errors.New("invalid request"))
	}
	sum := emergencyadmin.EmergencyApprovalDigest(r.Approval)
	digest := hex.EncodeToString(sum[:])
	ev := e.event(peer, r.Operation, admin.LossRequested)
	ev.Transition, ev.Action, ev.PlanSHA256 = &plan.Transition, &plan.Action, &plan.PlanSHA256
	ev.ApprovalSHA256, ev.NotBefore, ev.NotAfter = &digest, &approval.NotBefore, &approval.NotAfter
	ev.Approver = &emergencyadmin.EmergencyAuditApprover{Realm: approval.Approver.Realm, Subject: approval.Approver.Subject, UID: approval.UID}
	// Audit before effect: without the "requested" line nothing is checked,
	// consumed or done.
	if err := e.record(ctx, ev); err != nil {
		return nil, errAuditUnavailable
	}
	effectErr := e.applyPlan(ctx, r, plan, approval)
	ev.Time, ev.Outcome = e.apply.now().UTC(), admin.LossApplied
	if effectErr != nil {
		ev.Outcome = admin.LossRejected
	}
	if err := e.record(ctx, ev); err != nil {
		return nil, errors.Join(effectErr, errAuditUnavailable)
	}
	if effectErr != nil {
		return nil, effectErr
	}
	return json.RawMessage(`{"applied":true}`), nil
}

// applyPlan checks, consumes and applies, in that order. Everything that
// can refuse without the approval being consumed refuses first.
func (e *emergencyCommand) applyPlan(ctx context.Context, r emergencyadmin.EmergencyRequest, plan emergencyadmin.EmergencyPlanDocument, approval emergencyadmin.EmergencyApprovalDocument) error {
	a := e.apply
	switch {
	case a.approvals == nil:
		return errNoApprovalVerifier
	case a.effect == nil:
		return errNoActivationController
	case a.guard == nil:
		return a.guardErr
	}
	object, err := emergencyadmin.EmergencyApprovalToObject(approval)
	if err != nil {
		return err
	}
	planObject, err := em.DecodePlanObject(plan.Object, e.minor)
	if err != nil {
		return err
	}
	if err := a.approvals.VerifyApproval(object, planObject); err != nil {
		return err
	}
	// The replay record is durable when Admit returns nil; only then may
	// the effect start.
	if err := a.guard.Admit(r.Operation, r.Plan, r.Approval, a.now()); err != nil {
		return err
	}
	return a.effect(ctx, r.Operation, plan, approval)
}

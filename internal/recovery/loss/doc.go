// Package loss is the accept-loss decision machine and the normal3 loss
// record of task RC17 (gr3; docs/spec/Takeover.md, "Accept-loss command",
// "Normal recovery generation and the emergency generation",
// "Generation-scoped request identity" and "Normal3 loss record").
//
// A closure whose survey is BLOCKED (RC16 fullrestart) has no automatic
// route. RC17 computes the ACCEPT_LOSS offer (Offer) that the evidence
// report carries, and the only way out of BLOCKED besides gaining evidence
// or a baseline restore is this sequence. An intentional whole-closure
// rollback to a validated recovery set (SN10) enters the same steps through
// PreviewRollback and a restore-baseline approval (ApproveAction) instead
// of an ACCEPT_LOSS offer; L1-L7 do not change:
//
//	L0 PLANNED       Preview: the plan binds the report digest, the cut, the
//	                 excluded suffixes, every former launch with its route,
//	                 the holders to preserve, the prospective A and B, the
//	                 registry, policy and emergency revisions. No effect.
//	L1 APPROVED      Approve writes the token (exact --confirm text); the
//	                 machine verifies it against the exact plan bytes, the
//	                 current evidence digest, the registry and policy
//	                 revisions and the emergency state, then persists it.
//	L2 RESERVED      One registry transaction: loss_hold, reservation, fresh
//	                 recovery generation, next namespace serial. A serial
//	                 not above observed_max_serial holds (registry-rollback).
//	L3 PRESERVED     Old copies renamed into loss-preserved/<transition>/,
//	                 synced, manifest re-verified. Nothing deleted.
//	L4 FENCED        Every former launch re-excluded, its domains closed
//	                 through the RC08 Closer, the new promise persisted at
//	                 A and B (RC07 store interface).
//	L5 MATERIALIZED  Baseline plus cut in fresh private roots on A and B.
//	L6 RECORDED      Kind 19 directly after new A's first OriginOpen, a
//	                 verified durable copy on B.
//	L7 INSTALLED     New authority, namespace set, rejection mapping; the
//	                 loss_hold leaves by CAS. Old uncertain IDs (tag 1, or
//	                 any other namespace) are refused from here on.
//
// Each step writes an intent before acting and a completion with its
// verified facts after (Store); a new Machine over the same store resumes
// the same transition and never repeats a completed step, so it never
// allocates a second generation or serial. The emergency registry is read
// again before each of L3..L7. Command is the admin side with the spec's
// audit outcomes (denied, requested, applied, rejected); the admin1.0
// server does not dispatch it (W2).
//
// Pre-zq3 and simulation only: the side effects are interfaces, the
// registry is MemRegistry because internal/coord has no loss_hold or
// namespace serial yet, and loss activation stays gated until grants carry
// typed request identities (W2). Nothing here is wired into fsservice,
// normalnode or a daemon. The R08 scenario runs in r08_test.go.
package loss

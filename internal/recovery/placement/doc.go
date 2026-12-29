// Package placement is the placement move controller of EM21 (Takeover.md,
// "Joint node and replica-set admission (nr3)"): admitting a node D into S,
// moving one replica of one volume V from X to D, and the re-install that
// supersedes a placement attempt stuck past the INTENT of its I6.
//
// It reuses internal/recovery/transition: the attempt runs on the RC09
// Controller and step store with the PLACEMENT or ADMIT step set, and Actions
// supplies the DISCOVERED, INSTALLING and SERVING actions (D1, D2, D5, P1,
// I6, I7, P2, I8, I1–I5, V1). Check is the plan refusal rule, Begin creates
// an attempt only for a plan that passes it, Successor builds the I1
// authority, and Participant is the node side of every per-participant step
// (its I3 verifies the kind-28 graph and then calls the caller's
// transition.InstallLocal). Races serialize on the RC10 closure reservation
// (coord.Reserve at D2): a losing plan ends at D2 and is never merged.
//
// Catch-up reuses delivery.Sender (NewSender addresses D) and the receiver's
// staging: D opens its receiver under StagingView, a private view that adds D
// to R(V) and is never installed or activated, stages the pinned closure
// checkpoint with receiver.AdvanceResync and follows the suffix; Collect and
// Ready turn the receiver's durable state into the P1 receipt and the kind-29
// readiness record.
//
// Nothing here is wired into fsservice, normalnode or the daemon (EW3), and
// the package starts no attempt by itself. Not covered: owner handoff (kz3),
// retirement from S, replication-factor changes and X's protected release
// (8r3).
package placement

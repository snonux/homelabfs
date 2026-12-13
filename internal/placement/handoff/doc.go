// Package handoff is the preferred-owner handoff controller of SN17
// (docs/spec/Preferred-owner.md, "One resumable cooperative transition per
// closure", its crash rules and the SN14/SN17 addenda).
//
// One attempt moves a closure's sequencer A to the policy's winner A' in
// five phases: reserve and gate, close and survey, reconcile and transfer,
// install, reopen. The durable intent is the HFSNPLA attempt log in old A's
// private control root:
//
//	placement-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsnpla
//	placement-v1/<cluster>/attempts/<attempt>/evidence/<hex>.bin
//
// The step rule is the recovery/transition one: an INTENT is synced before a
// phase's side effect, every resend carries the same (attempt, phase) key,
// and a COMPLETE names only evidence bodies that are stored and verified. A
// restart re-verifies every completed phase before anything runs. CANCELED
// is possible only before phase 2's INTENT, after the predecessor's gates
// and authority are reconciled; after the close an attempt only finishes or
// is superseded. A lost transfer or lost continuity falls through to the
// crash-recovery gates: the attempt never reopens and waits to be superseded.
//
// Helpers bind the controller to existing parts: ReserveClosure and
// ActivateClosure use the RC10 closure reservation (coord), CooperativeClose
// reads the RC08 close machine (recovery/fence) with NoFence, a verifier
// that refuses every attestation, so a handoff stops no VM and revokes no
// healthy origin. The phase actions are interfaces; nothing here is wired
// into fsservice, normalnode or a daemon.
package handoff

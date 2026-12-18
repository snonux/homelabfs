// Package transition is the crash-transition controller skeleton of RC09
// (Takeover.md, "Crash-transition controller addendum (RC02)").
//
// It runs one attempt through the seven transition phases DISCOVERED …
// SERVING using the R10 step list, and keeps the durable controller record
// (HFSNTRX) in the controller node's private control root:
//
//	transition-v1/<cluster>/attempts/<attempt>/r<ordinal20>.hfsntrx
//	transition-v1/<cluster>/volumes/<volume>/r<ordinal20>.hfsntrx
//
// The step rule is structural: an INTENT record is synced before any side
// effect, every retry resends the identical request under the idempotency key
// (attempt, code, instance), and a COMPLETE record is written only from
// evidence of the step's classes that the phase action verified. A restart
// re-verifies every completed step before it continues; it never repeats a
// completed side effect. WAITING retries with bounded backoff on the
// injected clock; NEEDS_OPERATOR and QUARANTINED stop the controller.
// There is no automatic failback: a superseded or finished attempt never
// resumes, and nothing here reopens an old authority. Supersession by
// another attempt on the same node is detected when an attempt is loaded
// (Store.Load); an attempt still running in memory learns it only from a
// participant's refusal of its lower promise (C1), which is the real guard.
//
// Discover (discover.go, SN24) is the pure part of D1 and D5: the transitive
// closure of the seed volumes over verified dependency facts, or
// WAITING(discovery). No Discoverer that reads those facts exists yet (W1).
//
// The phase actions (Discoverer, Closer, Surveyor, Selector, Materializer,
// Installer) are interfaces. Materialize and Install (RC12) implement the
// MATERIALIZING and INSTALLING actions against participant interfaces
// (MaterializeNodes, InstallNodes, Activator), and InstallLocal is the I3
// participant side. This package wires no real participant, etcd or
// broker and touches no serving path; normalnode.TransitionParticipant
// (task 255) answers I3 and V1 through a node's Replication. Its Status is emitted only through
// the opt-in admin "transition" operation (W1: normalnode.AdminTransitions,
// observation only). The trigger fixes the
// step set (StepsFor): SEQUENCER and COLD run 26 steps, PARTNER runs the 23
// steps of RC02b, including the PARTNER-only I6–I10 (codes 102–106); a
// record of a step outside the attempt's set fails closed on load. I7 is the
// only per-participant step that may run without an instance. The RC12
// Materialize and Install actions implement the SEQUENCER/COLD scopes only
// and refuse I6–I10; PARTNER-scoped participant actions are supplied through
// the action interfaces (the R10 harness does so). PLACEMENT and ADMIT
// (EM21) run the 14 and 12 steps of the joint-admission profiles, with the
// PLACEMENT-only P1 and P2 (codes 107 and 108); their actions are
// internal/recovery/placement.
package transition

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
// The phase actions (Discoverer, Closer, Surveyor, Selector, Materializer,
// Installer) are interfaces. Materialize and Install (RC12) implement the
// MATERIALIZING and INSTALLING actions against participant interfaces
// (MaterializeNodes, InstallNodes, Activator), and InstallLocal is the I3
// participant side. This package wires no real participant, etcd or
// broker, touches no serving path, and its Status is shaped like
// admin.VolumeStatus but is not emitted (W1 wires it). The PARTNER trigger is
// a fail-closed WAITING(partner-steps) hold after D1 until RC02b defines its
// steps.
package transition

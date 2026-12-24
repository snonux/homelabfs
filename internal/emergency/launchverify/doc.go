// Package launchverify is the production LaunchEvidence verifier of
// verifier_version 2, coverage form 2 (EW1b C4): the pinned strict
// native-vm-stop-v1 codec, full coverage and guard continuity. It reads
// the host broker's store and writes nothing.
//
// Three rules have no text in the format spec. Each is the fail-closed
// default the observer decided on 2026-12-19 (docs/spec/Emergency-daemon-
// wiring.md, "Launch evidence verifier (C4)"):
//
//  1. Coverage. One attestation names one target, so the evidence's one
//     attestation Artifact is an attestation set (EncodeSet): exactly one
//     signed attestation per old launch of the Plan, in the Plan's order.
//     An old launch without its own matching attestation refuses; none is
//     inferred from another.
//  2. Guard. Every VM the Plan fences must have its own broker tombstone
//     that revokes the fenced launch and equals the binding its
//     attestation signed, and passes fencebroker.FirstCheck: no later
//     launch was allowed before the end was seen. The evidence's single guard revision and digest
//     must equal DeriveGuard over exactly those tombstones.
//  3. Pins. A request's run must equal the Plan's run (and the binding's)
//     and its recovery must equal the Plan's transition. Exact matches,
//     no default.
//
// Every other verifier_version or form, and every incomplete pin set, is
// the refusing default of the emergency package. No configuration key
// selects a verifier (D11).
package launchverify

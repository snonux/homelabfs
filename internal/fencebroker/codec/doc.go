// Package codec implements the pinned native-vm-stop-v1 fence artefact
// formats: the stop request (forms 1 and 2), the Ed25519-signed attestation,
// the broker allowlist, a strict attestation Verifier for the
// recovery/fence close machine, and the signed recorded stop with its check
// (recorded.go; nothing outside the broker uses it yet).
//
// The byte layouts are normative in docs/spec/Takeover.md, section "Pinned
// fence artefact formats (SN18)", and the form-2 binding in
// docs/spec/Emergency-format.md; the recorded stop is in
// docs/spec/Fence-store.md. Every decoder is strict: unknown kind,
// version, form or mechanism UUID fails closed, every byte is consumed, sets
// are strictly sorted, and each accepted value has exactly one encoding.
//
// The package performs no I/O and grants no fence authority. The broker that
// signs attestations, its durable store and its executor are separate work.
package codec

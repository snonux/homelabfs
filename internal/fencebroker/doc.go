// Package fencebroker is the native-vm-stop-v1 broker state machine (SN19,
// docs/spec/Takeover.md "Approved isolated fence policy" and "Broker state
// machine (SN19)").
//
// A Broker accepts one stop request at a time under its inhibition lock and
// drives it through durable steps: ACCEPTED (exact request stored),
// GUARDED (restart-inhibition tombstone durable), STOPPING (attempt counted
// before each graceful stop), OBSERVED (positive completion and the action
// ordinal recorded) and COMPLETED (signed attestation stored), or UNKNOWN.
// Before any durable action it checks the request against the pinned
// policy, the allowlist (hfs-test0..2 only), one approved plan, the
// collateral enumeration of every role on the VM and the controller
// authorization. An identical request resumes its one operation; a
// different request for the same VM while an operation is open, a reused
// nonce or a new request for an already stopped launch is refused.
//
// Budgets are 120 s total from the durable start, 10 s per RPC and three
// stop attempts, all on the injected Clock; a restart never renews them.
// Only an observation of the exact launch, on the pinned host boot, with
// supervisor continuity and every exclusion fact set is positive
// completion. Anything else ends UNKNOWN: no attestation is signed, a
// tombstone that was written stays, and the recovery/fence close machine therefore
// keeps the domain unclosed and the successor ServingGate shut. The inventory and the
// authorization are looked at again before the tombstone, each stop and the proof.
// An operation that nobody asks for any more is ended by EndExpired.
//
// Only ProfileNative is accepted; the shared canary, Rocky/9p probe and
// guest-plus-host profiles are refused. The Executor (ACPI stop and
// supervisor observation) and the Store are interfaces: the SSH executor and
// the enrolment preflight are in sshexec, the file store is in filestore.
// Nothing here performs I/O or runs in the lab.
package fencebroker

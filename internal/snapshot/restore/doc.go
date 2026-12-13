// Package restore is the SN10 restore-before-serve validator of
// docs/spec/Backup-policy.md ("Restore routes"). A recovery set captured by
// the SN09 barrier is restored only into new private resources with
// publication disabled; Validate then checks, before anything is offered:
//
//   - the seal against the pinned signer and the set digest;
//   - the manifest's bindings to the set's kind 24 CUT and RELEASED records
//     (set, barrier ref, checkpoint digest, cuts, allowlist and plan);
//   - the allowlist (run, cluster, closure) and one storage entry per
//     allowlist entry, each matching exactly one verified hold-ack;
//   - the external inventory chain: every component RECEIVED_VERIFIED;
//   - every restored component against its storage entry's dataset and
//     snapshot GUIDs, with publication disabled and a target that is no live
//     directory of an admitted replica;
//   - the closure checkpoint (checkpoint/closure.VerifyObject and
//     VerifyFrames) and every origin stream through its source cut in the
//     restored journals (segment.ReadOriginLocal, the read-only verifier
//     behind segment.InspectOriginSource);
//   - the coordination export digest and length.
//
// Only then does it classify the result. Every component of exactly one
// node, restored while that node is stopped, is the stale-replica route
// (RouteRejoin: the replica stays recovery-only and catches up under the
// current authority). Every component of every node, restored while the
// whole closure is stopped, is the intentional rollback route
// (RouteRollback: a RESTORE_BASELINE offer feeding the RC17 steps L1-L7).
// A restored node whose daemon still runs is refused: rolling one live
// sibling back beneath a running daemon is never a restore
// (docs/Journal-storage.md, "Snapshots of separate datasets").
//
// Validate is pure apart from read-only journal reads. It creates, renames
// or deletes nothing, grants no authority and publishes nothing; a refusal
// names its reason and leaves every resource unchanged. Pre-zq3: nothing is
// wired into the admin server, the serving path or the lab; the simulator
// evidence is simtest trace_s01_test.go (S01).
package restore

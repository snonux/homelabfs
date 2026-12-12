// Package recovery is the per-closure restart reconciliation state machine
// of the all-origin protocol (task R19; docs/spec/Takeover.md, "All-origin
// restart and readiness addendum (R17)"). It covers the 7r3 origin-only and
// replica-only restart of a node O under a continuous sequencer A. A restart
// of A's or B's own node waits for the full transition (er3/fr3).
//
// Successor side, Machine, one per closure, in the addendum's order:
//
//   - STARTING: verified hints only; nothing of the old journal is read.
//   - EXCLUDING: revocation confirmed by every node a hint names as A (all
//     of S without hints) plus facts 2 and 3, encoded as the HFSNEXA
//     exclusion attestation. Anything missing is WAITING(exclusion).
//   - LOCAL_VERIFY: read-only ScanStream of every local origin stream
//     (segment.InspectOriginSource plus the verified frames).
//   - DISCOVERING: the authority verified from A and the etcd pointer, the
//     scope, and A's continuity. If the verified A is not among the
//     revocations (the hints did not name it), the closure waits for its
//     confirmation, then discards the scans and repeats LOCAL_VERIFY.
//   - RECONCILING: one LifetimeReport per earlier open launch per stream
//     (BuildReports), sent to A, which checks them against its ledger
//     (Reconcile), appends and syncs the LifetimeSeal (SealFrame) and
//     installs the successor explicitly (Install, authz.ExpectIncarnation).
//   - INSTALLING: release of sealed torn tails, the identical report bytes,
//     then a DECLINE for every sealed unresolved grant, all idempotent; then
//     the fresh frontend domain is registered.
//   - SERVING. Resend lists the frames of pending grants for M; Coverage
//     seeds A's barrier coverage (sequencer.SeedCoverage).
//
// Each phase persists its intent (Store) before its first side effect:
// EXCLUDING before Revoke, DISCOVERING before a re-exclusion's Revoke,
// RECONCILING before the first submission and INSTALLING before the first
// append. LOCAL_VERIFY and a DISCOVERING without re-exclusion only read and
// record no intent.
// Status.Readiness maps phases and holds onto Alive, RecoveryReady,
// ServingReady and the admin RECOVERING/SERVING/BLOCKED states.
//
// Classify maps an in-flight slot onto the six boundary classes of
// Takeover.md:180-187 (staged, decline, pending, result, published,
// replied). An unknown A, an unknown B for an owner-origin slot, or any
// unknown deciding fact is WAITING; nothing unknown makes a claim eligible
// for a fresh operation, so a claim keeps its original result. A replied
// claim restarts as published: O's reply knowledge is RAM, lost in the
// crash, and A cannot know it.
//
// Decisions taken here (under the owner's delegation; the owner may
// override):
//
//   - Closed launches. An earlier launch needs no report once a later
//     report names it as Old and every grant that report lists as staged has
//     a choice and a result in the stream. A stream with no open launch
//     still reports the previous lifetime, as A's positive proof of its
//     contents. Reports carry, unlisted, the stream's choices and results
//     for the staged grants (a later launch's DECLINE) as context for A.
//     Closure is per stream: if A's ledger lists an unpublished grant of the
//     submitted Old on a stream where Old is already closed (no report), the
//     successor proves nothing about it and reconciliation waits
//     (unknown-boundary). The way out is A publishing the grant (its choice
//     and result are durable on the closed stream); then the next attempt
//     keeps it as published. If A cannot publish it (its result was never
//     protected), the volume stays WAITING: a liveness gap, never a wrong
//     result.
//   - Install allows A's current expectation to be a sealed old launch, the
//     attested previous lifetime (a successor that crashed before its report
//     wrote nothing and needs no seal), or the successor. The submission
//     carries the exact attestation, and A checks that it records A's own
//     revocation.
//   - R08 leftover: a barrier that was BarrierSynced but never attested
//     stays BarrierBlocked. Its fsync failed, its frame is only verified
//     prefix, and A ends it without DONE (sequencer.EndRevokedBarriers).
//   - R05/R08 leftover: the successor's coverage seeds the sequencer
//     (sequencer.SeedCoverage), never shrinking recorded coverage and, at an
//     equal prefix, only re-seeding the same entry.
//   - R04 leftover: under 7r3 A and its verifier are continuous, so the
//     trusted cut is never re-seeded here; a replaced A is seeded by the er3
//     install step (transition.InstallLocal, sequencer.SeedReplacedA).
//
// Not covered yet (gaps): nothing is wired into the real origin, memory or
// sequencer runtime, fsservice, normalnode or the daemon (pre-zq3). The
// sequencer still binds an outstanding slot to the old launch and accepts
// only the grant origin's choice, so adopting a pending slot or a successor
// DECLINE there is future work. Replica catch-up (CATCHING_UP through the
// R15 receiver and the R16 delivery.Sender) is a background activity after
// SERVING that does not gate it, and is not wired to this machine yet. The
// sim tests drive A as a ledger model over real frames, a real
// OriginSource on a crashable disk and A's real authorizer.
package recovery

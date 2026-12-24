// Package receiver is the replica receiver of async delivery (task R15, the
// R12 addendum of docs/spec/Replication-protocol.md and the receiver-checkpoint
// section of docs/spec/Normal-format.md).
//
// A receiver r stores exact foreign frames of volume v into per-stream copies
// under replica-v3/ with the segment.OriginSource file rules and R13 rollover,
// applies the D5 table (duplicate no-op, conflict preserved under
// replica-quarantine-v3/ and ingest stopped, hole reported, reject before
// append) and keeps one durable checkpoint per foreign stream as a top-level
// NormalFrontier in r's own origin stream, under the D7 write rule, batching
// interval and per-instance budget.
//
// Resync (RC21, Checkpoints.md E5): AdvanceResync stages a pinned closure
// checkpoint D in verified, resumable chunks under replica-gated-v3/ for a
// durable BASELINE_REQUIRED policy, installs it (install root, install-time
// seals and RESYNC anchors in the copies, atomic root pointer) and leaves
// the suffix to ordinary Ingest. ResyncPhase derives the phase from files
// alone. Nothing staged is visible before the root pointer names D.
//
// A copy whose last write a kill cut off opens again: the beginning of that frame
// or seal is set aside unchanged; its origin sends the frame again, and the next
// frame writes the seal again (cut.go). A copy that lost confirmed frames is LOST until it
// has them again, and a cut frame in it stays until its origin sent that frame (lost.go). A copy that fails to open or verify for any other reason (other
// damage, a stray name) blocks only that stream (StateFailed); stray names in
// v's copy tree are reported by Strays. A torn frame in r's own stream, a
// checkpoint included, makes the caller's OpenRollingOriginSource fail closed
// (R13) before Open runs; repairing any of these belongs to R17/R18.
//
// Pre-zq3: nothing here is wired into transport, the daemon or serving. It
// grants no serving, selection, release or GC rights; discharge and source
// release stay with the sender (R16) and RC20.
package receiver

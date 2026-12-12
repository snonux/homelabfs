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
// interval and per-instance budget. A pinned base for a stream whose prefix is
// gone is staged only under replica-gated-v3/ behind an explicit
// resynchronization approval (8r3).
//
// A copy that fails to open or verify (a torn final frame, a stray name)
// blocks only that stream (StateFailed); stray names in v's copy tree are
// reported by Strays. A torn frame in r's own stream, a checkpoint included,
// makes the caller's OpenRollingOriginSource fail closed (R13) before Open
// runs; repairing either belongs to R17/R18, never to this package.
//
// Pre-zq3: nothing here is wired into transport, the daemon or serving. It
// grants no serving, selection, release or GC rights; discharge and source
// release stay with the sender (R16) and 8r3.
package receiver

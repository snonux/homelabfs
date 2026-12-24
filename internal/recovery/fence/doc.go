// Package fence is the per-domain close machine and the serving gate (RC08,
// docs/spec/Takeover.md "Promise persistence and positive domain close
// addendum (RC01)", P6 and P7).
//
// Two parts:
//
//   - The close machine. A Participant is one domain's side of the close
//     handshake: it stops admitting appends, syncs and receipts under the
//     predecessor, persists the transition promise through the RC07 store
//     (every volume synced), waits for the work it had already admitted, and
//     only then answers CLOSED(P). A Closer is the controller's per-attempt
//     inventory: every domain moves OPEN -> CLOSING -> CLOSED on positive
//     evidence only (a CLOSED(P) reply bound to the domain's exact promise, or
//     a verified fence attestation covering it), or to UNKNOWN on silence,
//     timeouts or a stop whose result is unknown. UNKNOWN is never a close.
//     Each close is written as a FENCE_COMPLETED record before it counts.
//
//   - The ServingGate. A node's gate for one closure. Detected authority
//     uncertainty gates admissions and completions, reads included, and is
//     written as AUTHORITY_UNCERTAIN_DETECTED and FENCE_REQUESTED records
//     with their own ordinals. Quorum returning reopens nothing: the gate
//     reopens under the unchanged authority only after a passing G-06 check,
//     grant counters equal to the floor, a written FENCE_REQUEST_WITHDRAWN
//     and the controller's recorded acknowledgement of it. A successor gate
//     opens only on a complete close set of one transition and a completed
//     install of the same manifest.
//
// A fence attestation is only an input: it closes the domains it covers and
// never supplies data, a report or a frontier. Mounted cache domains close
// only by a covering attestation; a cooperative close of a mounted domain and
// publication into one stay refused until gap G-08 is decided.
//
// Records are typed values behind the RecordLog and CompletionLog
// interfaces; internal/recovery/participant encodes them and keeps the answers
// of a node. Nothing in this package is wired into fsservice, normalnode or a
// daemon.
package fence

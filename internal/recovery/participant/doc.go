// Package participant is a node's side of the first takeover steps, D3, D4, C1
// and C2, with answers that outlive the process (slice T5 of
// docs/design/Takeover-in-the-daemon.md; the formats are in
// docs/spec/Takeover, part 7, "Stored answers and record codecs").
//
//   - Node answers one Request: it stops the rights that this launch holds
//     under a predecessor (D3), flushes what it holds in RAM (D4), syncs the
//     promise (C1) and closes each right through fence.Participant (C2).
//   - Store keeps each answer under its idempotency key (attempt, step, node).
//     An answer is durable before it is given, so a repeat gets the same bytes,
//     also after a restart, and never another answer.
//   - The codecs also give the P7 records and FENCE_COMPLETED of package fence
//     their bytes. No log for them is here.
//
// An answer names the launch that made it. A later launch of the node hands a
// stored answer on, but makes none in the name of an earlier launch: without a
// stored CLOSED(P) the earlier launch needs its own exclusion.
//
// No answer is an error of Handle: uncertainty to the one who asked, never a
// no. Views are closed at C3, which is not here. No daemon calls this package.
package participant

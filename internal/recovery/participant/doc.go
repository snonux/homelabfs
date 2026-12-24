// Package participant keeps a node's answers to the first takeover steps, D3,
// D4, C1 and C2, so that they outlive the process (slice T5 of
// docs/design/Takeover-in-the-daemon.md, first half; the formats are in
// docs/spec/Takeover, part 7, "Stored answers and record codecs").
//
//   - Request, Answer and their bytes. An answer names the launch that made
//     it. A later launch may hand a stored answer on, but makes none in the
//     name of an earlier launch.
//   - Store keeps each answer under its idempotency key (attempt, step, node).
//     An answer is durable before it may be given, so a repeat gets the same
//     bytes, also after a restart, and never another answer.
//   - The codecs also give the P7 records and FENCE_COMPLETED of package fence
//     their bytes. No log for them is here.
//
// The steps themselves are not here yet, so nothing makes an answer outside of
// tests, and no daemon imports this package.
package participant

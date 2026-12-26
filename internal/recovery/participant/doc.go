// Package participant is a node's side of the first takeover steps, D3, D4, C1
// and C2 (slice T5 of docs/design/Takeover-in-the-daemon.md; the formats are in
// docs/spec/Takeover, part 7, "Stored answers and record codecs").
//
//   - Request, Answer and their bytes. An answer names the launch that made
//     it. A later launch may hand a stored answer on, but makes none in the
//     name of an earlier launch.
//   - Store keeps each answer under its idempotency key (attempt, step, node).
//     An answer is durable before it may be given, so a repeat gets the same
//     bytes, also after a restart, and never another answer.
//     One Store at a time has the directory. What cannot be read blocks its
//     attempt only.
//   - Node answers the steps for one launch, over one fence.Participant for each
//     right that the launch holds. It stops the rights of every predecessor
//     that is named before the first effect, and never starts one again.
//     Its Response names the launch that gives the answer. A stored
//     CLOSED(P) counts only while P is on disk. A request without an answer is
//     refused by name: ErrNotYet, or ErrNever with a reason.
//   - The codecs also give the P7 records and FENCE_COMPLETED of package fence
//     their bytes. No log for them is here.
//   - Asker runs a stored request through a local door or a fresh takeover
//     session. Its caller supplies the controller log (T9). No daemon starts
//     it or uses a reply to close a domain.
//
// Views close at C3, which is not here. The requests come by the takeover sessions
// (session.go), or from the controller at its own node (normalnode.AskSelf), in a daemon
// only with all_origin_takeover.
package participant

// Package origintxn is the all-origin transaction phase machine of task SN23
// (docs/spec/Transactions.md, "Byte schemas and phase rules"). It drives the
// semantic records of one cross-volume rename or link (normal3 kinds 40-53)
// through the closure's single sequencer order: every record is one phase
// grant, protected by the exact P1-P7 exchange of the phase rule, under one
// closure reservation that lasts from TxnClaim to TxnResult.
//
// Three roles exchange explicit messages, so a simulator can drop, hold,
// duplicate and reorder them:
//
//   - Sequencer is A: it orders every slot, holds the reservation, resolves
//     the request once through the Planner, selects each slot (P5), checks
//     RESULT_ACCEPT (P7), collects the positive view-barrier evidence,
//     advances visibility after TxnComplete is protected and answers retries
//     from its claim index before any path resolution;
//   - Origin is O: it syncs the fragment that encloses the exact phase-grant
//     bytes with its COMMIT or DECLINE (P3) and the fixed result (P6);
//   - Memory is M (A for a remote origin, B for the owner origin): it retains
//     the candidate, the choice and the result in RAM and emits the three
//     acceptances (P2, P4, P7). A known RAM loss refuses every later phase.
//
// Decisions (2026-12-13 under the owner's delegation; the owner may
// override), recorded in Transactions.md "Phase machine (SN23 addendum)":
//
//   - the merged R05-R07 roles (replication/sequencer, origin, memory) accept
//     kind 3 grants only (memory.parseGrant refuses a fragment that encloses
//     a phase grant), and this task may not change them. The package
//     therefore carries its own phase-capable A, O and M with the same
//     contracts and frames (kinds 4-7 and 11 are unchanged);
//   - the engine has no serials of its own: Config.Order gives out the slots, and
//     sequencer.Machine is the only one a daemon may use. Alone serves tests and
//     the simulator, and only under it does SubmitOrdinary take an operation;
//   - A builds every phase grant from the Planner's single resolution, so O
//     sends no phase content: no HFSNCTL kind is allocated, and the original
//     request, a cancel and a retry travel as the caller's messages;
//   - the index kinds 46 and 47, closure joins and anchor retirement are not
//     issued.
//
// Recover folds the origins' durable journals over all earlier authorities
// into one history, and NewSuccessor continues it under a new authority: after
// a restart of A as after a takeover ("Restart, resume and takeover" in the
// same document). Survey reads what one origin's log alone proves.
//
// fsservice.TransactionService embeds A and O (W7). Nothing here is wired into
// normalnode or the daemon, and the fail-closed boundary of the normal3 grant
// path stays in place.
package origintxn

// Package selection is the SELECTING phase of the all-origin crash
// transition (task RC11; docs/spec/Takeover.md, "All-origin transition state
// machine" and the slot rules after it). Select is a pure function: it reads
// verified survey evidence and returns one ordered, contiguous cut with its
// source coverage, or typed block reasons. It never reads a disk, a clock or
// the network, and it never verifies hashes, signatures or storage sync: the
// caller passes only evidence it has already verified, and the adapters
// (GrantOf, ChoiceOf, CloseReport, SealReport, EquivalentOf, ...) only change
// representation.
//
// Select applies, in this order:
//
//   - Frontier. The complete issued-grant frontier needs a positive basis
//     (A's continuously retained sealed ledger, a complete durable closure
//     manifest, a complete sealed survey of every used sequencer/partner
//     ledger, or the rule for a lost sequencer in lost.go). A selected-cut maximum is no basis. Every serial in
//     (Base, Through] needs exactly one exact grant whose predecessor is the
//     previous serial; a gap is an unknown frontier.
//   - Origins. Every listed old origin lifetime, and every origin of a grant
//     in range, needs a sealed close report (OriginCloseReport SEALED_EMPTY or
//     COMPLETE from the origin itself, or A's LifetimeSeal that names the
//     successor's reports) or an accepted equivalent (Takeover.md:88-97):
//     positive exclusion plus a proven frontier that covers all its grants. A
//     placement majority, silence or an archive without a frontier proof is
//     never an equivalent.
//   - Slots, in predecessor order (Takeover.md:99-114), through
//     recovery.Classify: a selected or exact durable COMMIT is adopted with
//     the grant's fixed result; an exact durable DECLINE gives NO_EFFECT; an
//     unchosen grant gives NO_EFFECT only when its origin's own sealed report
//     closes the lifetime. An equivalent never proves absence, but beside the
//     disks of all others that of a lost sequencer is not needed (lost.go).
//     Anything else is an unknown choice.
//   - Disks (Takeover, part 1, "A seal can end too early"). A sealed report proves
//     absence only next to the sealed disk of every admitted node. A journal that
//     ends below what a disk says of it, or has another frame there, quarantines the
//     closure. So does a missing choice of a slot that a disk names as selected. A
//     disk that was not read whole or has a mark of loss holds it.
//   - Sources. Each chosen slot's choice and fragment frames, and a COMMIT's
//     dependencies, must lie inside a durable prefix some holder preserved.
//
// Contradictions quarantine the whole closure: two different bytes for one
// position, two grants for one serial, COMMIT and DECLINE for one grant, a
// selection against the durable choice, a choice from another creator than
// the grant's origin, or a sealed report contradicted by a choice or by the
// frontier.
//
// Decisions taken here (decided 2026-12-12 under the owner's delegation; the
// owner may override):
//
//   - A sealed report closes its origin lifetime as a whole. Its IssuedThrough
//     above the verified frontier, or a choice above its IssuedThrough, is a
//     contradiction, never an extension of the frontier.
//   - Publication and reply are not inputs: the er3 cut is always published as
//     a fresh view (Takeover.md, worked check 2), so Classify sees them as No.
//     Within a complete survey a missing selection or result is No as well.
//   - Grant bytes come from the verified ledger/survey evidence and are not
//     origin source frames; only choices, fragments and dependencies need
//     holder coverage.
//
// Transactions (task SN24, txn.go): a transaction phase grant (normal3 kinds
// 40-53) is one slot, which Select resolves like any other (PhaseOf adapts
// it). SelectTransactions then reads the ready cut and gives one verdict per
// transaction: keep its result, resume a selected decision, abort a bound or
// prepared but undecided one in a new term, or continue from a bare claim.
// Takeover.md, "SN24 implementation decisions", records the choices.
//
// Not covered: the forwarded close-report kind (RC02) plugs in through the
// Report interface. Nothing here writes the successor's decision or the
// resumed phases.
package selection

// Package fullrestart is the survey side of a full-cluster cold restart
// (task RC16, gr3; docs/spec/Takeover.md, "Full-cluster restart (gr3)",
// "Exclusion after a cold reboot" and "R08 and R09 simulation step lists").
//
// A cold boot of every node is the ordinary all-origin transition entered
// with every predecessor launch unknown; there is no separate restart
// algorithm. A Coordinator holds one closure's survey:
//
//   - every node that boots is RECOVERING with its workload gates closed.
//     The coordinator has no serving, grant or publication operation at
//     all: SELECTED hands the cut to MATERIALIZING (RC09/RC12), and only
//     the transition's install opens service;
//   - the survey waits for a sealed report or an accepted equivalent from
//     every member launch of every predecessor S, including origins outside
//     R, and for positive exclusion of every predecessor launch by one of
//     the four cold-reboot routes (Exclude). A node's own claim of a reboot
//     is never exclusion;
//   - only a complete survey reaches selection, which is RC11's
//     selection.Select over the union of the verified contributions. Node
//     arrival order, the first nodes up, the largest sequence or epoch and
//     report arrival time never select: contributions are merged in launch
//     order, so the cut is a pure function of the final evidence set;
//   - otherwise the closure is RECOVERING within the survey bound, BLOCKED
//     after it (Expire) or at once on a contradiction, and Evaluate builds
//     the RC04 evidence report (package evidence, admin codec). Gaining
//     evidence later resumes the survey; nothing else leaves BLOCKED here
//     (baseline restore and accept-loss belong to or3 and RC17; RC17
//     hands its computed ACCEPT_LOSS offer in through OfferLoss).
//
// The coordinator is pure and clockless: Evaluate takes the observation
// time only for the report's diagnostic observed_at, and the survey bound
// is the caller's Expire. Callers pass only verified evidence: the
// coordinator does not check hashes, signatures or storage sync (as RC11).
//
// Decisions (decided 2026-12-12 under the owner's delegation; the owner may
// override), recorded in Takeover.md "RC16 implementation decisions":
// RECOVERING versus BLOCKED is the survey bound; a contribution replaces the
// previous one of the same launch, and a newer launch of a node drops the
// older launch's contribution; each predecessor authority, volume and
// sequencer launch is reported once, and a sequencer launch's issued
// frontier only from its own ledger (Contribution.Ledger); the report's
// lost_ram is true for every excluded predecessor launch and unknown
// otherwise; selection blocks map to
// wait reasons as unknown-frontier and missing-report to missing-report,
// unknown-source to missing-source, unknown-dependency to
// missing-dependency, unknown-choice to uncertain-result, contradiction to
// contradiction; the cut digest is the RC13 harness's (serial, grant hash,
// outcome) digest.
package fullrestart

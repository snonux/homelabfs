// Package promotion is the RC14 part of the all-origin fr3 rules
// (docs/spec/Takeover.md, "Promotion, partner replacement and returning
// owner (fr3)" and "RC14 promotion decisions"). It holds four pure pieces
// the transition actions use; none reads a disk, a clock or the network:
//
//   - Choose applies RC03's pair rules: the eligible set (in the installed R
//     of every closure member, admitted, Alive, RecoveryReady in a verified
//     launch, compatible lineage, reservation held), the replaced node and a
//     returning former A as B' only, the A' ranking (explicit preference,
//     else the former B with intact RAM, else the longest verified coverage,
//     else the smallest node UUID) and the B' ranking. A PARTNER attempt
//     keeps the continuous A and ranks only B', never the revoked launch.
//     Pair.Candidates feeds transition.MaterializeConfig.Candidates (M1).
//   - PlanTail is R01: the owner-origin B's sealed RAM tail and A's intact
//     disk are both sources, and every tail frame is made durable at A' and
//     B' during MATERIALIZING (TailPersisted). B never holds an operation of
//     a remote origin W: a foreign frame in B's tail quarantines.
//   - PlanFetch and Serve are R04: a lagging replica chosen as A' fetches the
//     selected graph from the survey sources, its lag taken from
//     delivery.Derive (UNKNOWN counts as holding nothing), and its workload
//     I/O stays gated until the graph is durable on it and on a distinct
//     ready B' and it has applied the cut.
//   - ClassifyHead, PartnerGate and Assess are the B-loss profile and R06:
//     losing B gates owner-origin grants, plus every grant behind an
//     unretained owner-origin head slot, until a new B' that retains it is
//     installed; one VM failure is mapped to one path per closure (lost A:
//     crash path, lost B: partner profile, lost replica: delivery
//     obligations only).
//
// Decisions taken here are recorded in Takeover.md ("RC14 promotion
// decisions"), each decided 2026-12-12 under the owner's delegation; the
// owner may override.
package promotion

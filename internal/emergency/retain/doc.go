// Package retain is the emergency retention, stop-writes and archive check
// of task EM17 (docs/spec/Emergency.md, "Retention, archive and stop-writes
// policy"; docs/spec/Emergency-format.md, Archive kind 11, Retrieval kind
// 13, Retention kind 14 and "EM17 emergency retention decisions").
//
// It has four parts, all pure or driven through narrow interfaces:
//
//   - Ledger (admit.go) is the stop-writes admission ledger over one
//     validated em.Budget. Admission forecasts the worst-case completion of
//     the whole closure (redo, result, checkpoint and decision bytes on
//     every closure volume) and refuses before any volume passes stop_at.
//     The volume reserve above stop_at serves only accepted completion and
//     recovery work; Budget.ReserveBytes serves only emergency control and
//     exit records. There is no abort: a ticket leaves only by Complete.
//   - CheckObligations and CheckCarry (obligation.go) keep one Obligation
//     for every assigned replica and never drop a replica or volume across
//     generation and configuration changes.
//   - VerifyArchive (archive.go) checks a complete immutable recovery set:
//     the kind-11 Archive and the kind-13 Retrieval it names, the admitted
//     destination and binding, the archive budget, live holds and keys, and
//     a full reread of every retrieved file. Any failure is ErrArchive.
//   - Gate (trim.go) runs internal/retention's v3 trim executor only after
//     VerifyArchive succeeded, caps the trim at the verified cut and
//     re-verifies under the executor's own retention lease; AfterDiskLoss
//     (diskloss.go) offers only verified independent cuts and otherwise
//     leaves the closure unavailable for an explicit loss choice.
//
// The package is PRE-zq3: it touches no serving path, writes nothing itself
// and runs nothing in the lab.
package retain

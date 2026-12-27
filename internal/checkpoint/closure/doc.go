// Package closure verifies and captures the all-origin closure checkpoint
// manifest (task RC22; docs/spec/Checkpoints.md "Ordered closure
// checkpoint" and E6). The byte codec is record.EncodeClosureCheckpoint /
// record.DecodeClosureCheckpoint (HFSNOBJ object kind 2).
//
//   - Verify is a pure function of a decoded manifest and explicit inputs
//     (installed authority, obligation inventory, predecessor manifest). It
//     checks the E6 semantic rules, including the W2 case: a manifest whose
//     K selects a fragment of an origin outside R is refused unless that
//     origin's stream is listed with a cut covering the fragment.
//
//   - VerifyFrames adds byte evidence for the slot-to-fragment mapping and
//     the unresolved grants.
//
//   - Capture builds a manifest from a committed view (in tests, a simtest
//     world: A's synced ledger plus every origin's durable source), then
//     runs both verifiers.
//
//   - Decisions (task SN24, decisions.go): a manifest names transaction
//     frames (kinds 40-53) only when Inputs.Transactions carries the typed
//     graph that record.VerifyJournalTxnGraph accepts; Decisions must then be
//     exactly the selected phase grants of the open transactions at K.
//     Capture refuses phase grants. CaptureMixed maps a mixed chain as
//     HFSNOBJ 3.5.
//
// Not covered: no service, daemon or fsservice integration; no baseline or
// archive production (Meta supplies artifact refs); no semantic compaction;
// no publication, root pointer or retention decision. ReplicaPolicy refs
// (kind 33, RC18) cannot be named yet, so any policy is refused.
package closure

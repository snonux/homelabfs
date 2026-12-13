// Package local is the designated survivor's local-only journal for
// emergency serving (EM14, lr3; Emergency.md "Local-only commit and
// visibility" and "Independent durable control and restart",
// Emergency-format.md "Journal 2.0: complete derivation and local proofs").
//
// The emergency protection predicate replaces the normal partner receipt:
// an operation completes only when its complete ordered frames, its
// commit or decision and every transitive dependency are synced on this
// node by this launch, an E_PROTECT (kind 130) naming them is appended and
// synced, and the protected witness on independent control storage names
// that proof. Journal tracks actual syncs: Append and PutObject only write,
// Sync makes bytes durable, and Protect refuses (writing nothing) until the
// target, the contiguous prefix of every affected stream and the graph of
// everything they name verify over the synced bytes alone
// (em.VerifyEmergencyGraph). The only success value is a Completion.
//
// Any failed write, sync or witness publication (ENOSPC included) gates the
// journal for the rest of the launch: no admission, sync or completion
// follows, no success is returned, and the frames stay on disk as an
// uncertain operation.
//
// Restart builds the next launch's journal. It takes the EM13 boot decision
// (gate.RecoveringEmergency for exactly this launch) and the current
// Control, requires the selected manifest (every kind-3 Selection the
// Control cites) byte-exact on disk, and replays the stream from its first
// sequence along the E_PROTECT chain. It reads no applied tree, and a
// stream shorter than the witness refuses. The new launch inherits no
// receipts: it re-syncs every byte it accepts before it reports an outcome,
// frames carry its own incarnation, and unprotected frames of the old
// launch are moved to quarantine/ and reported as uncertain, never
// replayed.
//
// The package does not fence the old launch: a Journal handle of a launch
// that is still running keeps writing and can republish the witness.
// Exclusion of the old process is the fence evidence of the fresh launch.
//
// The disk layout (frames/, objects/, evidence/, quarantine/ named by
// SHA-256, and the PROTECTED witness) is a simulation layout, not the 2.x
// segment format: structural frames (kinds 67/68) and segment rotation
// belong to the segment writer. The graph is verified over the whole
// journal on each Protect, so one journal holds at most em.MaxGraphVertices
// frames until checkpoints trim it.
//
// PRE-zq3: nothing wires this into the serving path, the daemon or the lab.
package local

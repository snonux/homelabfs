// Package simtest composes the pre-integration replication roles into one
// deterministic multi-node model and checks its external histories with the
// concurrent history oracle (sim.CheckConcurrentHistory). It is test
// infrastructure for task R09 (dz3 traces, Replication-protocol.md "Concrete
// conflicting and uncertain histories"); nothing here is wired into
// fsservice, normalnode or the daemon.
//
// Composition:
//
//   - every machine is a sim.Node with a fresh cluster incarnation and
//     crashable simulated disks (vfs.Simulator behind the node's crash fence);
//   - A runs the sequencer (R05) with the evidence verifier (R04), the
//     committed logical view, and the memory recipient (R07) for remote
//     origins, sharing one creator stream through an owned ledger whose
//     durable append to A's OriginSource is a separate, blockable step
//     (Decision 2, G-13: the grant's sync is not a precondition for sending);
//     the verifier's unimplemented phases (candidate, backing, retirement,
//     recovery) are delegated to an allow-all checker, as in the R05 tests;
//   - B runs a memory recipient for owner-origin writes;
//   - remote origins run origin.Origin (R06) on a segment.OriginSource on
//     their own simulated disk;
//   - every message is checked by the sender's and receiver's normal-role
//     authz.Authorizer (R03) as a transport frame on a READY session before
//     its handler runs.
//
// Glue the harness supplies, because no wire schema or runtime exists yet:
//
//   - the control/DATA path is an in-process bus with per-link FIFO order,
//     seeded interleaving across links, and explicit drop, hold and
//     duplicate faults; nothing is encoded onto sim.Network sockets;
//   - G-09: the request document that maps a client intent to a grantable
//     command is undecided, so the harness gives A the planning command and
//     builds O's immutable claim from the granted intent after checking its
//     client-visible fields (kind, object, offset unless append, data, size,
//     mode, names) against the original intent. O's own grant checks
//     (authority, sequencer, launch, recipient, credentials, request
//     identity, payload binding) run unchanged;
//   - owner-origin (O = A) has no origin runtime yet (origin.New refuses it),
//     so the harness writes A's origin frames itself in A's ledger.
package simtest

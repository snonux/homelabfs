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
//   - a Host owns the five machines and the bus; each World is one closure
//     on it whose Rotation places roles A-E on the machines (SN02). Several
//     closures may share a host, so one machine crash hits all of them; the
//     bus interleaves their traffic while faults stay per closure;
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
//   - BARRIER/DONE (R08) run end to end: an origin's SubmitBarrier reaches
//     A's Machine.SubmitBarrier, A's captured body reaches the origin's
//     HandleBarrier, the synced barrier frame and its DURABLE reach M=A's
//     memory.RetainBarrier, and the receipt drives Machine.CompleteBarrier,
//     whose DONE reaches the origin's HandleBarrierDone;
//   - every normal-path message is checked by the sender's (against the
//     lifetime the frame addresses) and the receiver's normal-role
//     authz.Authorizer (R03) as a transport frame on a READY session before
//     its handler runs. REQUEST (G-09) and the barrier messages (no wire
//     schema, no R01 rule; the authorizer refuses a NormalBarrier record as
//     live DATA) travel unchecked; a barrier's DURABLE is checked.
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
//     so the harness writes A's origin frames itself in A's ledger; owner
//     barriers are not modelled.
//
// Placement (EM21, M01 and F05 suites, trace_placement_test.go): the
// placement controller of internal/recovery/placement runs on a fence-armed
// world with D's real staging receiver; the harness and its glue are
// described in placement_helpers_test.go and placement_catchup_test.go and
// in Simulation.md "EM21 implementation of M01 and F05".
//
// Restart reconciliation and lost replies (SN03, R02/R03 suites):
//
//   - an origin restart runs the real R19 machine (RecoverOrigin) against A's
//     continuous ledger: the successor DECLINEs a staged grant and A seals
//     and installs it; A adopting that DECLINE for the slot is still
//     deferred (memory and sequencer accept a choice only from the grant's
//     own launch, recovery/doc.go:79-81), so the slot stays outstanding;
//   - a lost client reply (LoseReply) followed by a same-ID retry is
//     modelled at the same origin, also after A crashed and the RC13
//     controller served the successor; a cross-origin retry is not;
//   - a lost PUBLISHED is replayed byte for byte from A's publication log
//     after a reconnect (LogPublications, ReplayPublished); the sequencer
//     itself keeps no released announcement, so the log is glue;
//   - a remote origin's durable COMMIT whose acceptance by M = A never
//     happened (R02 b1) is adopted by the RC13 crash path;
//   - B restarting while A stays continuous runs the RC02b PARTNER attempt
//     with W slots only.
//
// Still deferred:
//
//   - an owner-origin A crash inside its own COMMIT sync, and every crash
//     "inside a sync" under the Keep or Tear loss modes: sim.Node crashes
//     its disks under Lose only and the origin source has no failpoint
//     between write and sync;
//   - an A crash with its grant only in RAM or its selection only in RAM
//     (blocked ledger): the RC13 survey reads grants from A's durable ledger
//     only, not from the origins' synced fragments;
//   - owner-origin head slots in the PARTNER attempt, and B's new
//     incarnation as B';
//   - the owner-origin case where A also loses its unique disk;
//   - releasing retained barrier frames (memory.ReleaseBarrier) and an
//     uncertain barrier sync, which holds A's closure until recovery.
package simtest

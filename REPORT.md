# Replication chain split: 4r3 → 5r3 → 7r3

Planning report, 2026-12-12. Report only: no code, spec, task or README change.
Baseline: `ab400f0` (main at time of writing). Host: `vm` (cloud container, `uname -n`).
Nothing here was run against the lab, and no test was executed for this report.

Labels: **R-nn** is a proposed task. **G-nn** is a spec gap (section 4).
**Pre-zq3** means the task may start now: spec, types, codecs, pure state
machines and model or sim tests that do not wire into the serving path.
**Post-zq3** means the task changes fsservice's mutation path or the daemon's
behaviour, so it waits for the zq3 real-daemon gate (ordering rule of 2026-10-28).

---

## 1. What exists today

### Reserved placeholders (no code at all)

| Package | Contents |
|---|---|
| `internal/replication` | `doc.go` only: "Implementation is pending; this package reserves the component boundary." |
| `internal/recovery` | `doc.go` only, same wording. |
| `internal/journal` (root) | `doc.go` only. The real code is in the `record` and `segment` subpackages. |

### Representation (ez3, done): `internal/journal/record` normal 3.0

- All 13 closed record kinds exist as types and codecs (`normal_types.go`, with
  kind tags at :282): `OriginOpen`, `OriginSeal`, `NormalGrant` :80,
  `OriginChoice` :100 (COMMIT=1/DECLINE=2), `MemoryAcceptance` :116 (phase
  PREPARED=1/CHOICE=2/RESULT=3), `SlotSelection` :129 (COMMIT/NO_EFFECT),
  `NormalResult` :139, `NormalBarrier` :233, `NormalFrontier` :157,
  `NormalRecovery` :174, `OriginFragment` :110, `OriginCloseReport` :199,
  `TransitionPromise` :189.
- Identity types: `Launch` :8, `OriginStream` :12, `NormalRef` :20,
  `NormalAuthority` :37 (S kept separate from R), `OrderedSlot` :50,
  `SelectedRef` :57.
- Codec functions: `EncodeNormal`/`DecodeNormal` (`normal_codec.go:23,44`),
  `NormalAuthorityHash` :97, `VerifyNormalGraph` :116 (byte-graph consistency
  only, see `docs/spec/Normal-format.md:177-183`).
- How the protocol messages map onto kinds: PREPARED_ACCEPT, COMMIT_ACCEPT and
  RESULT_ACCEPT are `MemoryAcceptance` phases 1/2/3. The SELECTED certificate
  is `SlotSelection`.
- **Absent:** there is no PUBLISHED record, no request-submission message
  (O→A), no read-routing message, and no receiver durable-checkpoint record.
  The v1 `ReplicaProgress` (`payload.go:336`) is v1 only.

### Origin journal storage: `internal/journal/segment`

- `OriginSource` (`origin_source.go:23`; `OpenOriginSource` :41, `Append` :96,
  `Read` :132) writes one exclusive file per frame and fsyncs the file and then
  the directory before `Append` returns. It enforces contiguity and creator
  bytes. An identical re-append is a no-op; changed bytes at the same key fail.
- Hard cap of 4096 frames / 64 MiB per source. No rolling or rotation.
- **No torn-tail repair.** A partial frame poisons the writer and makes reopen
  fail closed, keeping the bytes (`origin_source_test.go:97`;
  `Normal-format.md:202-205`).
- v1 `Writer`/`Recover` does detect torn tails and accepts a `Repair` callback
  (`types.go:59-68`, `recovery.go:98`), but it works on v1 records only.

### Committed RAM view (fz3, done): `internal/logicalview`, `fsservice.LogicalPlanner`

- `logicalview.Store` (`types.go:172`) holds a baseline plus ordered overlay.
  Lifecycle: `Begin` (observation pinned to the visible cut) → `Stage` (one
  outstanding slot) → `Select(Evidence)` → `Publish(Evidence)` (`store.go:82,
  104,150,196`).
- `Frontiers` keeps Received, Durable, Selected, Visible, Installed and Durable
  separate (`types.go:136-145`). `WriteRecovery`/`Restore` are at `recovery.go:73,91`.
- The `Verifier` interface (`types.go:68`) is called for each phase (Candidate,
  Selection, Publication, Backing*, Retirement, Recovery). It **deliberately has
  no implementation.**
- `fsservice.LogicalPlanner.Plan` (`logical.go:84`) plans against a committed
  observation without appending anything. Its doc comment (`logical.go:30-33`)
  says the replication sequencer must serialize Plan/Stage/Select/Publish.
  Only tests call it.

### Current mutation seam: `internal/fsservice` (v1, single owner)

- The `Protocol` interface is `Check`/`Protect` plus `apply.Authorizer`
  (`types.go:49-53`), and `Proposal` is at `types.go:31-35`.
- The path is `Service.mutate` (`mutation.go:26`) → `prepareMutation` :122 →
  `protect` (`service.go:345`) → `journalProtected` (`service.go:387-454`).
  That function does a local MUTATION+COMMIT append, then runs
  `Protocol.Protect` concurrently with `writer.Flush`, then re-checks, then
  calls `applied.Advance`.
- No production `Protocol` exists; only test stubs and the disposable
  validation profile (`service.go:420-422`).
- This seam is owner-local by construction: the origin plans and commits
  locally. The all-origin flow inverts that, so A plans and grants. See G-07.

### Transport (1r3, done): `internal/transport`

- Closed 1.0 kind set (`codec.go:19-42`) and Control/Live/Bulk classes (:46-52).
- The `Authorizer` interface is at `endpoint.go:28`. It is default-deny for
  OpenStream..StatusReply when unset (`endpoint.go:363-370`). **No
  implementation exists.**
- `normal_codec.go` has the 24-byte `HFSNCAP` capability descriptor and a v3
  envelope limited to Data/Accepted/Progress/StatusReply (`:100-118`). It is
  not negotiated by any Endpoint (`:14`).
- `reconnect.go`: bounded backoff redial with no assumed continuity.
- `internal/normalnode` (`node.go:48`): load registry → fresh exclusive
  incarnation → listener. Every node starts RECOVERING, and there is no serving gate.

### Other building blocks

- `internal/cluster`: `Lifetime.Start` (`lifetime.go:63`) creates a fresh,
  never-resumed incarnation. `CheckOrigin` (`registry.go:181`) gives all-origin
  eligibility. Registry roles are still Primary/Sync/Async (:25-33).
- `internal/admission` (6r3, done): six pools including CatchUp, Recovery and
  Memory. `Lease.Accept/Finish/Transfer`, the `FinishGrant` action
  ("opens next serial slot"), and a fair per-closure `Scheduler`. No `Policy`
  implementation.
- `internal/sim`: `sim.Network` implements `transport.Network` with partition,
  loss, duplicate, delay and pause (`network.go:82-181`). `sim.Node` runs real
  services with a real Endpoint, crashable disks, `Restart`/`Crash`/`Pause`
  (`node.go:47-286`) and an injectable Authorizer.
- The concurrent history oracle (iz3) exists: `CheckConcurrentHistory`
  (`concurrent_check.go:35`). This is enough for multi-node model tests
  without the lab.
- `internal/normalpublic` (g04): a separate HFSPUB01 public-claim ledger with
  its own Choice/Selection/Result types (`types.go:104-119`, `ledger.go:132`).
  It overlaps conceptually with normal3; see G-09.
- `internal/checkpoint` and `internal/apply` are v1 `FrameRef` only. The
  `APPLIED` record (`progress.go:20-27`) is not keyed to `NormalRef`.
- `spec/tla/AllOrigin*.cfg` holds the bounded dz3 TLC model and results. The
  traces in `Replication-protocol.md:415-448` are the natural acceptance
  oracle for the runtime tests below.

**Summary.** The normal3 codecs, origin-source storage, logical view, transport
framing, admission budgets, sim network and concurrent oracle all exist. All
four role behaviours (sequencer, origin, memory recipient, replica receiver) do
not exist yet, and neither do the evidence verifier, the transport authorizer,
any delivery or recovery logic, or the fsservice/daemon wiring.

---

## 2. The split

22 tasks. Within one parent, IDs are roughly in dependency order. Each task
lists only the dependencies that block it; done tasks (ez3, fz3, 6r3, 1r3,
iz3, g04, f04) are not repeated.

### Dependency graph

```mermaid
flowchart TD
  subgraph S0["Spec (pre-zq3)"]
    R01[R01 msg-schema addendum]
    R12[R12 async-delivery spec]
    R17[R17 restart/readiness spec]
  end
  subgraph C4["4r3 components (pre-zq3)"]
    R02[R02 normal3 codec ext]
    R03[R03 normal authorizer + negotiation]
    R04[R04 evidence Verifier]
    R05[R05 sequencer SM]
    R06[R06 origin SM]
    R07[R07 memory-recipient SM]
    R08[R08 barrier path]
    R09[R09 sim harness + trace tests]
  end
  subgraph C5["5r3 components (pre-zq3)"]
    R13[R13 OriginSource rolling + cursor]
    R14[R14 obligation derivation]
    R15[R15 receiver ingest + checkpoint]
    R16[R16 sender/catch-up loop]
  end
  subgraph C7["7r3 components (pre-zq3)"]
    R18[R18 origin torn-tail reconcile]
    R19[R19 restart reconciliation SM]
  end
  ZQ3{{zq3 gate}}
  subgraph W["Wiring (post-zq3)"]
    R10[R10 fsservice origin adapter]
    R11[R11 daemon wiring + READY]
    R20[R20 4r3 sim acceptance via fsservice]
    R21[R21 async delivery wiring + lag]
    R22[R22 readiness + 7r3 acceptance]
  end
  R01-->R02-->R03
  R02-->R05 & R06 & R07
  R04-->R05
  R05 & R06 & R07-->R08
  R03 & R08-->R09
  R12-->R14 & R15
  R02-->R15
  R13-->R15 & R16
  R14 & R15 & R03-->R16
  R17-->R18
  R13-->R18
  R17 & R09 & R14-->R19
  R18-->R19
  R09-->R10
  ZQ3-->R10 & R11
  R10 & R03-->R11
  R11-->R20
  R16 & R11-->R21
  R19 & R21 & R20-->R22
```

### 4r3: coordinated all-origin sync replication and the commit gate

**R01: Message-schema addendum for the missing normal messages** (spec, **pre-zq3**)
- Specify the messages the protocol uses but normal3 does not define (G-01):
  O→A request submission with the immutable claim
  (`Replication-protocol.md:127-136`), PUBLISHED (:197-199), read-route
  request/reply to A's view (:225-227), cancel→DECLINE request (:289-291), and
  the session READY exchange (:53-61).
- Also settle G-13: when A's grant frame is durable in A's stream.
- Choose between new closed kinds (normal 3.1) and transport-only control
  messages. Keep v1 and E2 goldens untouched (`Normal-format.md:9-15,104-107`).
- Deps: none. Files: `docs/spec/Replication-protocol.md` (§Commit),
  `docs/spec/Normal-format.md`, `docs/spec/Transport.md`.
- Verify: doc review against the dz3 traces. Every phase in the
  `Replication-protocol.md:168-204` handshake must map to a named message.

**R02: Normal3 codec extension** (code, **pre-zq3**)
- Implement R01's records/messages with canonical encoding, an independent
  literal vector like `testdata/normal3_open.hex`, negative and fuzz cases.
- Extend the `transport/normal_codec.go` kind mapping.
- Deps: R01. Files: `internal/journal/record/normal_{types,codec,validate}.go`,
  `testdata/`, `internal/transport/normal_codec.go`.
- Verify: `go test ./internal/journal/record ./internal/transport`, the new
  literal-vector test, and a fuzz smoke run.

**R03: Normal-role Authorizer and capability negotiation** (code, **pre-zq3**)
- Implement `transport.Authorizer` (`endpoint.go:28`) against an installed
  `NormalAuthority`. It distinguishes the origin, sequencer, designated memory
  recipient and historical forwarder (`Transport.md:5-9`).
- Admit any O in S, including O outside R (`registry.go:181`).
- Advertise and require `HFSNCAP`.
- Bind both live incarnations per session. Reject any frame from a known-stale
  incarnation, and never import readiness from a predecessor connection
  (`Replication-protocol.md:53-56,359-365`).
- Deps: R02. Files: new `internal/replication/authz/`, plus
  `internal/transport/endpoint.go` (negotiation hook only).
- Verify: a table test of role × kind × incarnation, an "outside-R origin
  accepted" case, a stale-incarnation receipt rejected, and default-deny kept
  when no authority is installed.

**R04: `logicalview.Verifier` evidence implementation** (code, **pre-zq3**)
- Implement Candidate, Selection and Publication checks. Selection requires
  `valid grant + O durable COMMIT/fragment + M COMMIT_ACCEPT` with O≠M, where
  M=A for a remote origin and M=B when O=A (`Replication-protocol.md:181-187`;
  `Logical-views.md:28-34`).
- Use `VerifyNormalGraph` and reject self-counting.
- Publication checks the protected result and the domain acks passed in
  (empty-domain only until G-08 is resolved).
- Deps: none (existing types). Files: new `internal/replication/verify/`.
- Verify: unit tests covering self-memory rejected, B substituted for A
  rejected, a missing COMMIT_ACCEPT rejected, and NO_EFFECT only from a durable DECLINE.

**R05: Sequencer (A) state machine** (code, **pre-zq3**)
- Pure per-closure serial-grant machine: fair queue (`admission.Scheduler`) →
  plan on the committed cut (`LogicalPlanner.Plan`) → install the reservation
  → send the grant → wait for evidence → `Store.Select` → RESULT_PROTECTED →
  `Store.Publish` → next grant (`Replication-protocol.md:117-160,168-204`).
- No timer frees a slot; NO_EFFECT is allowed only from a durable DECLINE.
- Network and disk sit behind interfaces.
- Deps: R02, R04. Files: new `internal/replication/sequencer/`.
- Verify: deterministic unit traces for append/append offsets 0/2,
  chmod-before-write denial, a paused-grant hole blocking O2, and DECLINE→NO_EFFECT.

**R06: Origin (O) state machine** (code, **pre-zq3**)
- Submit the request → independently check the grant against its own request,
  payload and authority (:134-136) → durable `OriginFragment` via an
  `OriginSource` interface, overlapping with the send to M → COMMIT only after
  PREPARED_ACCEPT → result fragment → verify PUBLISHED → reply.
- Cancellation may choose DECLINE only before COMMIT (:289-291). A sync
  error/timeout is uncertain (:178).
- Deps: R02. Files: new `internal/replication/origin/`.
- Verify: unit traces for a lost PREPARED_ACCEPT, a sync error leading to
  uncertain/blocked rather than retry, a delayed grant after DECLINE refused,
  and a same-claim retry returning the original result.

**R07: Memory recipient (M) state machine and acceptance ledger** (code, **pre-zq3**)
- Verify authority, predecessor and slot, intent and redo, and complete
  dependencies. Reserve Memory-pool credits, copy and own the bytes, then emit
  PREPARED, CHOICE and RESULT acceptances (:168-194).
- When acting as B, also verify A's grant against the installed sequencer.
- Release only on verified durable coverage or a protected transfer, never on
  reply, disconnect or timeout (:207-210).
- Deps: R02. Files: new `internal/replication/memory/`.
- Verify: unit tests for credit exhaustion refusing before acceptance, release
  refused on disconnect, and B rejecting a grant from a non-installed sequencer.

**R08: BARRIER path for fsync, fdatasync and directory fsync** (code, **pre-zq3**)
- A `NormalBarrier` enters the sequencer queue, captures an all-origin
  selected cut, has O sync it and M retain it, and returns before the next
  grant (`Replication-protocol.md:262-273`; `Durability.md`).
- Deps: R05, R06, R07. Files: `internal/replication/{sequencer,origin,memory}/barrier*.go`
  (new files only).
- Verify: a unit trace where a barrier after O1 and O2 commits covers both
  streams and a later write is excluded.

**R09: Multi-node sim harness and dz3 trace tests** (test code, **pre-zq3**)
- Compose R03 through R08 on `sim.Node`/`sim.Network` with crashable disks.
- Encode the eight trace families in `Replication-protocol.md:424-448`
  (overlap/append/create/rename/truncate/chmod, hole and DECLINE, outside-R
  origin with A's disk blocked and RAM reads seeing the result, lost
  receipts, owner-origin self rejection and a late B receipt).
- Check every history with `CheckConcurrentHistory`.
- This is the model-level form of 4r3's "concurrent SAME-volume origins,
  delayed owner disk, no candidate reads".
- Deps: R03, R08. Files: new `internal/replication/simtest/`, plus a factory
  in `internal/sim` if needed (new file).
- Verify: `go test -race ./internal/replication/...` under a bounded seed set.
  The oracle must report "linearizable" for every trace, and each negative
  trace must be caught.

**R10: fsservice all-origin origin adapter** (code, **post-zq3**)
- Add an origin-side mutation path that routes an admitted command to R06
  instead of `journalProtected` (`service.go:387`).
- Route reads on non-owners to A's committed view (`Replication-protocol.md:225-227`).
- On the A side, connect `LogicalPlanner` to R05.
- Keep the v1 `Protocol` and the disposable profile untouched. Do not relax v1 checks.
- Needs G-07 and G-08 resolved first.
- Deps: R09, zq3. Files: `internal/fsservice/` (new `normal_origin.go`,
  `normal_reads.go`; a minimal hook in `mutation.go`).
- Verify: existing `go test ./internal/fsservice` unchanged and green, plus new
  tests in which a staged candidate is never visible to `Observe`.

**R11: Daemon wiring and session READY** (code, **post-zq3**)
- `normalnode` attaches the replication services and loads the installed
  authority (G-06).
- Establish sessions per `Replication-protocol.md:53-61`: exchange manifests,
  fragments, grants and ledgers. A missing dependency gates READY.
- Deps: R10, R03, zq3. Files: `internal/normalnode/`, `internal/daemoncli/`
  (flags/config only).
- Verify: a sim test with three nodes starting, gating until READY, and no
  serving before the authority is installed.

**R20: 4r3 acceptance in sim through real fsservice** (test, **post-zq3**)
- Re-run R09's families through R10/R11 using real `fsservice` and the journal
  on sim disks: concurrent same-volume origins, A's backing apply delayed while
  committed RAM reads succeed, and no candidate reads.
- This is the closure evidence for 4r3. Native `br3` stays downstream.
- Deps: R11. Files: `internal/replication/simtest/fsservice_*_test.go`.
- Verify: race-enabled bounded run with the oracle verdicts recorded. No lab run.

### 5r3: async replication with persistent delivery obligations and catch-up

**R12: Async-delivery spec addendum** (spec, **pre-zq3**)
- Decide who owns and sends the obligation for each fragment (each origin, or
  A as historical forwarder) (G-02).
- Decide how a replica stores foreign streams (G-03) and the persisted
  receiver durable-checkpoint record, whether a `NormalFrontier` use or a new
  kind. The codec part lands in R15.
- Specify gap and duplicate handling, and lag reporting as source vectors
  (`Replication-protocol.md:394-411`; `Journal-storage.md:39,77`).
- Deps: none. Files: `docs/spec/Replication-protocol.md` (§Retention),
  `docs/Journal-storage.md`, plus one new subsection in `Normal-format.md`
  appended after R01 merges.
- Verify: doc review. Every 5r3 clause must map to a mechanism.

**R13: OriginSource rolling and catch-up cursor** (code+spec, **pre-zq3**)
- Lift the 4096-frame/64 MiB single-instance cap with sealed rollover
  instances, and add a forward cursor for streaming exact original frames.
- `Normal-format.md:202-205` must be amended in the same change.
- No deletion; GC stays with 8r3.
- Deps: none. Files: `internal/journal/segment/origin_source*.go`,
  `docs/spec/Normal-format.md` (storage seam paragraph).
- Verify: `go test ./internal/journal/segment` with a test that crosses
  rollover, a restart that re-verifies all instances, and a cursor that resumes
  at an exact `NormalRef`.

**R14: Delivery-obligation derivation** (code, **pre-zq3**)
- Pure function from (A's grant/selection stream, origin fragments, persisted
  receiver checkpoints, placement R) to per-replica obligations, holes,
  duplicates and lag vectors.
- Nothing in RAM ACKs or the send queue counts as delivery
  (`Replication-protocol.md:396-402`).
- Deps: R12. Files: new `internal/replication/delivery/obligations.go`.
- Verify: table tests where outside-origin fragments are owed to R, a restart
  re-derives identical obligations, and a hole is reported rather than skipped.

**R15: Replica receiver: ingest, gap detection, durable checkpoint** (code, **pre-zq3**)
- Store exact foreign frames into per-stream copies (R13), idempotent on
  duplicates and refusing conflicts.
- On a gap, emit Need/Fetch.
- Persist the receiver durable checkpoint (R12 record; codec added here).
- Unknown base goes to a private gated destination (:399-401).
- Deps: R12, R13, R02 (codec files merged). Files: new
  `internal/replication/receiver/`, plus a small addition to
  `internal/journal/record/normal_*` if R12 adds a kind.
- Verify: unit tests for duplicate no-op, a conflicting frame quarantined,
  a gap leading to Need, and the checkpoint surviving a crash between frame
  sync and checkpoint sync.

**R16: Sender and catch-up loop** (code, **pre-zq3**)
- Retry across disconnect and restart on the Bulk class with CatchUp
  admission credits. Reconnect resends exact original frames.
- After a restart, recompute from journal plus checkpoints (R14) rather than
  from a queue. Report lag.
- Deps: R14, R15, R03, R13. Files: new `internal/replication/delivery/sender.go`.
- Verify: a sim test that partitions the replica mid-stream, restarts the
  sender and replica, and ends converged with every outside-origin fragment
  present and the lag vector at zero.

**R21: Async delivery wiring and lag observation** (code, **post-zq3**)
- Start R15/R16 in the daemon and expose lag through the normal3 admin
  observation (`Normal-format.md:223-227`).
- Deps: R16, R11. Files: `internal/normalnode/`, `internal/admin/`.
- Verify: an R20-style sim run in which an offline replica catches up after
  rejoin and admin lag returns to zero.

### 7r3: restart recovery and replica readiness

**R17: Restart and readiness spec addendum** (spec, **pre-zq3**)
- Map the three readiness conditions to all-origin phases (G-05).
- Fix 7r3's scope: an origin- or replica-only restart under a continuous A
  (`Takeover.md:167-172`). A or B restarts go to WAITING for er3/fr3 (G-12).
- Define the origin torn-tail policy (G-04), the owner and authority
  discovery source (G-06), and the A grant-ledger and M acceptance-ledger
  persistence needed for reconciliation (G-10).
- Deps: none. Files: `docs/spec/Takeover.md` (new all-origin readiness
  subsection), `docs/Recovery.md`, `docs/spec/Static-cluster.md` (cross-ref).
- Verify: doc review that every 7r3 clause names its mechanism and the
  incoming boundary classes at `Takeover.md:180-187`.

**R18: OriginSource torn-tail reconciliation** (code, **pre-zq3**)
- Classify a partial final frame. Preserve its bytes and repair only through
  an explicit callback per R17, mirroring v1 `RecoveryOptions.Repair`.
- Treat a COMMIT whose sync was uncertain per `Replication-protocol.md:178`.
- Deps: R17, R13 (same files, so serialize after it). Files:
  `internal/journal/segment/origin_source*.go`.
- Verify: crash-sim tests that a short write yields a torn classification
  with bytes kept, repair without the callback is refused, and a full frame is
  never truncated.

**R19: Restart reconciliation state machine** (code, **pre-zq3**)
- Per-volume RECOVERING. Positively exclude the old lifetime, reconcile issued
  grants and choices with A's ledger, and fetch the missing suffix via
  R15/R16. Install the new incarnation explicitly.
- Classify each in-flight slot into the six boundary classes
  (`Takeover.md:180-187`). An unknown A or B goes to WAITING, never to fresh UUID eligibility.
- Deps: R17, R18, R09, R14. Files: `internal/recovery/`.
- Verify: unit traces for each boundary class plus a sim test restarting O
  between every pair of protocol phases. The same claim must keep its
  original result.

**R22: Readiness gating and 7r3 acceptance** (code+test, **post-zq3**)
- Expose Alive, RecoveryReady and ServingReady per volume (admin
  `RECOVERING/SERVING/BLOCKED`, `Administration.md:134`). fsservice serves only
  on ServingReady.
- Sim acceptance: O restart, replica restart with catch-up, B restart blocking
  owner-origin completions while remote O+A continue
  (`Cluster-and-ownership.md:55-60`), and A restart going to WAITING.
- Deps: R19, R21, R20. Files: `internal/admin/`, `internal/normalnode/`,
  `internal/fsservice/status.go`.
- Verify: a race-enabled bounded sim run in which no read or write is
  admitted before ServingReady.

---

## 3. Order for parallel work

The long poles are the three spec addenda (they unblock everything), then the
three role state machines, then the sim harness. That is the critical path to
the zq3 boundary. Start them first.

| Wave | Can run together | Notes |
|---|---|---|
| 0 (now) | R01, R12, R17, R04, R13 | Three spec docs on separate sections. Only R01 edits `Normal-format.md` structurally; R12 and R13 append after it (serialize those small doc edits). R04 and R13 are code with no spec dependency. |
| 1 | R02; R14 (after R12); R18 (after R17+R13) | R02 is the gate for the role machines. |
| 2 | R03, R05, R06, R07, R15 | Separate new subpackages, so no collisions. R15 touches the record codec only after R02 has merged. |
| 3 | R08, R16 | |
| 4 | R09, R19 | R09 is the 4r3 model-level closure. R19 needs the harness. |
| — | **zq3 gate (owner-approved lab run)** | Everything above is pre-zq3: 17 of 22 tasks. |
| 5 | R10, then R11 | R10 also needs G-07 and G-08 decided. |
| 6 | R20, R21 | Run in parallel. |
| 7 | R22 | |

Collision map:
- `internal/journal/record/normal_*`: R02, then R15.
- `internal/journal/segment/origin_source*`: R13, then R18.
- `internal/transport`: R02, then R03.
- `internal/fsservice`: R10 only, plus R22's `status.go`.
- `internal/normalnode`: R11, then R21, then R22.
- Every other task creates its own subpackage under `internal/replication/`
  or uses `internal/recovery`.

---

## 4. Spec gaps that would block implementation

| # | Gap | Where | Blocks |
|---|---|---|---|
| G-01 | The handshake requires PUBLISHED, an O→A request with the immutable claim, and non-owner read routing to A. Normal3's closed kinds have no PUBLISHED, request or read-route message, and the transport normal seam accepts only Data/Accepted/Progress/StatusReply. | `Replication-protocol.md:127-136,197-199,225-227`; `Normal-format.md:86-102,215-219` | R01/R02 → all of 4r3 |
| G-02 | Who owns and sends the async delivery obligation for an outside-origin fragment (the origin, or A as forwarder) is not stated. The persisted receiver durable-checkpoint record is undefined; `NormalFrontier` is an observation, and fsservice delegates the obligation to the unspecified Protocol. | `Replication-protocol.md:32-34,396-402`; `Normal-format.md:161-165`; `Filesystem-service.md:54-55` | R12 → 5r3 |
| G-03 | Whether a replica may hold byte copies of a foreign origin stream under the same `origin-v3/.../<origin>/` path, given "creator node equals stream origin". The 4096-frame/64 MiB cap with no rotation conflicts with journal-derived persistent delivery and long retention. | `Normal-format.md:76-77,196-205` | R13, R15 |
| G-04 | 7r3 asks for torn-tail reconciliation, but the normal3 source store forbids automatic repair and blocks reopen, and fsservice "never repairs/truncates a torn tail". Only v1 defines a repair path. It is not decided who authorizes repairing an origin's partial final frame, or how a possibly-synced COMMIT in it is treated. | `Normal-format.md:202-205`; `Filesystem-service.md:44-46`; `Journal-format.md:592-600`; `Replication-protocol.md:178` | R17/R18 |
| G-05 | The three readiness conditions (Alive/RecoveryReady/ServingReady) are defined only in the Takeover v1 appendix, which is declared historical scope. The all-origin phases (DISCOVERED…SERVING) differ from the v1 state list, and admin exposes RECOVERING/SERVING/BLOCKED. There is no authoritative all-origin mapping. | `Takeover.md:200-207,418-424,437-438` vs `:60-68`; `Administration.md:134` | R17 → R22 |
| G-06 | "Owner discovery" and authority installation: how a (re)starting node obtains the current installed `NormalAuthority` is not specified. etcd is barred from normal I/O and an allocation is not authority, and no authority installer exists. | `Replication-protocol.md:36-43`; `Public-claims.md:3-6` (no authority installer); `Takeover.md:281-288` | R11, R17, R19 |
| G-07 | The fsservice seam is v1 owner-local: `Service` requires an owner stream from genesis and plans and commits locally before `Protect`. In all-origin, A plans via `LogicalPlanner`, and O only verifies and journals a grant. It is unspecified whether a non-owner origin still runs a `Service`, and how origin-side journaling composes with the existing source writer. The follower facility is explicitly "future replication work". | `Filesystem-service.md:39-57,104-110`; `logical.go:30-33` | R10 |
| G-08 | The publication gate requires positive barriers over every reader/cache domain. View barriers (qz3) are design-only and unimplemented, and empty-domain publication "confers no mounted frontend capability". 4r3 ("reply only after the gate") has no listed dependency that provides mounted-frontend barriers. Decide whether 4r3 closes on internal/empty-domain publication with mounted publication gated elsewhere. | `Replication-protocol.md:241-260`; `View-barriers.md:3-8`; `Logical-views.md:36-43` | R04, R10, R20 |
| G-09 | Normal3 grants admit only internal ordinary single-home documents. Application requests with anchor/session/request-number identity live in the separate HFSPUB01 `normalpublic` format. Which representation a grant carries for real application writes, and how the two claim ledgers relate, is unstated. | `Normal-format.md:49-53`; `Replication-protocol.md:80-81,277-285`; `Public-claims.md:1-15` | R05/R06, R10 |
| G-10 | M's acceptance ledger "persists asynchronously" with no format or location. Origin-only restart reconciliation needs A's "continuously retained, sealed grant ledger", which has no record or storage definition. | `Replication-protocol.md:207-210`; `Takeover.md:88-93,167-172` | R07, R19 |
| G-11 | Role naming: the registry and Cluster-and-ownership still describe primary/synchronous/asynchronous replicas, but B is a synchronous dependency only for owner-origin writes. Normal3 says A and B are distinct admitted *replicas*; the protocol does not require B ∈ R. Config mapping of B is unspecified. | `Cluster-and-ownership.md:9`; `registry.go:25-33`; `Normal-format.md:119-121`; `Replication-protocol.md:20-32` | R03, R11 |
| G-12 | 7r3's boundary with takeover is unclear. Restarting A, or installing a replacement B incarnation, requires the complete transition (er3/fr3/gz3 runtime), so 7r3 alone can complete only origin- or replica-only restarts. The reconciliation table lists 7r3 prerequisites as gz3+fz3, not 5r3, although the tracker says 7r3 depends on 5r3. | `Replication-protocol.md:63-72`; `Takeover.md:167-172`; `reviews/20261030-task-reconciliation.md:32` | R17, R22 |
| G-13 | Grant durability: normal3 says the grant's creator is A "in A's origin stream", but the protocol only requires A to install the reservation in its owned (RAM) ledger before sending. Whether A must durably append the grant frame before sending, and what a lost unsynced grant frame means for recovery, is open. | `Normal-format.md:130-131`; `Replication-protocol.md:140` | R01, R05, R19 |

Gaps G-01, G-02, G-06, G-07, G-08 and G-09 are the ones most likely to need the
owner's decision rather than an agent's spec edit. G-08 in particular decides
whether 4r3 can close in sim before the platform barrier work lands.

## Notes

- The repository rule to update README on progress was not applied, because
  this job is report-only and was asked to commit `REPORT.md` alone. No task,
  spec or code state changed.
- No lab, VM or SSH operation was performed. Every lab or native run implied
  downstream (br3, jr3) keeps its own approval requirements.

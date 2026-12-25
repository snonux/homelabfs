# Deterministic core simulation, part 4 of 5: F03, F05, the random runner, SN24, M03, E01, E02

> **What:** part 4 of 5 of [Deterministic core simulation](../Simulation.md),
> lines 1286-1744 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for F03, the random fault runner and its row mapping,
> transaction closure takeover (SN24), mixed-version M03 and emergency
> E01/E02. **Sections:** Transaction closure takeover (SN24); Mixed-version
> scenario M03 (EM07); Activation scenario E01 (EM12); Survivor restart
> scenario E02 (EM14). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### F03: etcd-only partition, then replication-only partition

Implementation status (SN06, task z05, 2026-12-13): implemented in
`internal/replication/simtest/coordfault.go` and `trace_f03_test.go`. Every
cell runs on 8 seeds × 3 rotations; the three-primary cell partitions
machine 0 (V1's A, V2's C, V3's B) on 8 seeds; the four negatives are
refuted. Harness choices, **decided 2026-12-13 under the owner's
delegation; the owner may override:** the serving path has no gate hook, so
a bus fault enforces each node's `ServingGate` (requests into a gated A and
A's grants, publications and replies are held; PUBLISHED to a gated origin
is held); the replication-only partition is a bus Drop; each closure keeps
its own coord memory, and the three-primary partition is applied to the
machine's client in all three; acceptances as M are not gated, so the P7
open question below needed no choice and Takeover.md is unchanged; the
three-primary phase 2 and the B/C phase-2 cells place owner and remote
writes so that no later write needs the other kind's grant (neither memory
recipient learns the other's grants in the harness).

Row: "Partition etcd traffic only, then replication traffic only.
Independently enforce authority and data readiness; no assumption that one
implies the other." The rules are [P7](../Takeover.md#detected-versus-fence-completed-records-p7)
and the RC01 close rules. Common setup as for F01, with the RC08 gate machine.
The etcd-only partition is `MemoryClient.SetPartition` on one node's client
(`coord/memory.go:92`); the replication-only partition drops that node's bus
links. Each phase runs with the partitioned node in every role (A, B, C) and
with rotation; the A-role steps are below, and the B and C roles are listed
after them.

| Step | Action | Assertion |
| --- | --- | --- |
| 1 | Run the workload. | Oracle PASS. |
| 2 | **Phase 1.** Partition A's coord client only. The bus stays intact. | — |
| 3 | A's background watch fails. | A writes `AUTHORITY_UNCERTAIN_DETECTED`, gates admissions and completions for the closure, and writes `FENCE_REQUESTED`. B–E detect nothing. Calls admitted at A after detection, and remote slots that need A's publication, stay pending or unavailable; none returns success although every replication link works. |
| 4 | Variant `heal`: heal A's client. | Gate check: A stays gated until the G-06 check passes, `GetGrant` returns the floor counters and the controller records `FENCE_REQUEST_WITHDRAWN`; then the closure reopens under `Auth1`. Oracle PASS. |
| 5 | Variant `promote`: the controller (its client is fine) allocates `P2`; B–E persist `P2` and reply `CLOSED(P2)`; the close request reaches A over the bus. | `P2`'s counters rise strictly above A's floor, so A persists it without an etcd read (P2 order) and its grant gate closes cooperatively over the healthy bus. A's view domain is mounted: A answers `REFUSED` for it and the controller refuses a cooperative close. Gate check: the successor's gate is closed, `WAITING(exclusion)` naming A's view domain. A working bus closes no mounted domain. |
| 6 | Continue `promote`: simulated fence of A, then the transition to A' = B, B' = C. | The gate opens only now. Oracle PASS. |
| 7 | **Phase 2** (after `heal`). Drop every bus link to and from A. Every coord client is healthy. | A writes no detection record; `Auth1` stays installed. A completes no write: owner-origin needs B's acceptance and remote origins cannot reach A, so those calls stay pending or indeterminate. A's reads may succeed from its committed view, as in F01 step 3. A healthy authority is no substitute for data readiness. |
| 8 | Variant `promote2`: the controller allocates `P2`; B–E close. | The close request cannot reach A, and A's view domain is mounted, so A's domains have no close record whatever A reads from coordination. Gate check: the successor's gate stays closed, `WAITING(exclusion)`, although coordination holds the allocation. Then fence, transition and oracle PASS as in F01 steps 7–9. |

**Other roles.** Phase 1 at B or C: that node detects and gates its own
admissions and completions; A's closure keeps its authority, and reopening at
that node needs the same three conditions as step 4. Phase 2 at B is a
partner loss and follows the head-slot rule (as R03 without the restart);
phase 2 at C is R05's partition (delivery only). In the three-primary world
each phase partitions one node, which holds a different role in each closure,
and each closure must show its own role's outcome.

Negative histories (each must be refuted):

- **ready-on-links:** in step 4 A reopens because the bus is healthy, without
  the G-06 check or a recorded withdrawal. The gate check flags the reopen.
- **cooperative-mounted-close:** in step 5 the controller counts A's reply as
  a cooperative close of A's mounted view domain. The gate check flags the
  close record; A's client reads after the successor's first committed write
  and the oracle FAILs on the stale read.
- **activate-on-etcd:** in step 8 the successor's gate opens on the
  allocation in coordination without a close record for A. The gate check flags it; A's
  client reads after the successor's first committed write and the oracle
  FAILs on the stale read.
- **ack-on-authority:** in step 7 A replies success to an owner-origin write
  without B's acceptance. The no-early-success check flags it.

Open question, owned by the Takeover P7 text (SN06 raises it there if its
implementation needs a choice): whether a node's P7 gate also stops its
acceptances as M, or only its frontend admissions and completions. The F03
cells assert only the outcomes above, which hold either way.

### F05

F05 (race promotion, partner replacement, workload relocation and
fourth-node admission) is owned by the emergency split: EM18 defines the M01
and F05 simulations and EM21 implements them (orchestrator decision,
2026-12-13). This section defines no F05 steps; the matrix row above points
at the EM21 traces.

### Random fault runner: seed record and minimised history

[Integration-tests.md:90](../../Integration-tests.md#success-criteria-and-rollout-gates)
says random fault runs supplement deterministic tests and "should preserve
seeds and minimized failing histories". SN07 builds the runner over the SN02
world. Each item below is decided.

**Scope.** A random run never replaces a deterministic cell, and a random
pass never fills a cell of the matrix. A run that happened to produce
overlapping same-volume calls says so in its record (`overlap`), but it still
does not count as a CC cell.

**Inputs.** One master seed. From it, independent labelled streams (as in
`internal/sim`): `plan` (the workload, from `GenerateConcurrentPlan`), `bus`
(the world's interleaving seed), `faults` (the schedule) and `layout` (the
rotation, or the three-primary world). Bounds: at most 16 calls and 16 reads
per run (the oracle's limits), at most 8 faults, a step budget and a search
state limit, all recorded.

**Fault alphabet.** Crash (RAM lost, disk intact) of one node; pause and
resume at an owned failpoint; bus Drop, Hold with later release, and
Duplicate on one link; lost reply (drop of a client reply, PUBLISHED or
REPLIED); coord client partition (`SetPartition`); quorum loss (`SetQuorum`);
lost commit reply (`LoseNextCommitReply`); and disk loss of one node's copy
store. Loss of an origin's own disk or of A's disk is drawn only with the
R08 expectation (the closure must block). Every fault the schedule opens is
healed before the final phase; a lost disk is never healed. Faults are keyed
by event identity (bus label with its per-link ordinal, call recorder ID, or
named failpoint), never by a global step index, so a reduced schedule still
hits the same events.

**Verdict.** `PASS`: the oracle passes, every gate check and harness
assertion holds, and after the final heal the world reaches `SERVING` with
zero lag within the step budget. `FAIL`: the oracle fails, a check is
flagged, or the world is stuck after every fault was healed and no disk was
lost (eventual progress, Integration-tests.md:31). `BLOCKED`: the world waits with a named reason that a lost disk makes legitimate (the R08 block). `INCONCLUSIVE`: the oracle's own
`INCONCLUSIVE`, or an exhausted budget before the final phase.

**Seed record.** One JSON document per run, format
`homelabfs.sim-faults/1`, canonical: sorted keys, no wall-clock time, virtual
time only, binary data in base64. Fields: `format`, `runner` (the source
commit), `seed`, `streams` (the labelled seeds), `layout` (drawn from the `layout` stream unless given on the command line, and recorded either way), `bounds`,
`families` (the invariants checked), `plan` (the generated plan), `faults`
(an ordered list of entries, each with the event key it fires on (bus label
with its per-link ordinal, call recorder ID, or named failpoint), the kind,
the target node, link or client, and parameters; never a step index), `verdict`, `reason`, `checks` (each flagged check with its
machine and message), `oracle` (verdict and states explored), `overlap`, and
`trace` (file name and SHA-256 of the encoded `ConcurrentTrace`), `epochs` (each closure's authority, promise and grant counters at every transition) and `decisions` (each recovery attempt with its trigger, selected cut digest, wait reasons and final phase), as Integration-tests.md:31 asks. Running the
runner again from a record's `seed`, `layout` and `bounds` at the same
`runner` commit must reproduce the record byte for byte. Wall-clock timings
go to a separate log, never into the record.

**Minimised history.** Only for `FAIL`, never for `BLOCKED` or
`INCONCLUSIVE`. Two stages, each on fresh executions from the same seed.
Stage 1 removes faults from the schedule one at a time, keeping a removal
only if the rerun still fails with the same failure class (oracle, a named
check, or stuck). Stage 2 runs only when the oracle verdict itself is `FAIL`:
with the stage-1 schedule held fixed (the oracle requires unchanged fault
evidence across reproductions), `MinimizeConcurrentTrace` with a
fresh-execution callback removes calls and reads, keeping a reduction only
on an oracle `FAIL` (`sim/concurrent_history.go:243`, at most 128 attempts).
A failure from a named check or a stuck world gets stage 1 only. Because
`MinimizeConcurrentTrace` accepts a reproduction only when its `Faults` are
equal (`sim/concurrent_probe.go:237`), the runner writes each fault into the
`ConcurrentTrace` with `Kind` and `Detail` taken from the fault's kind and
event key and `At` set to the fault's index in the schedule, not to a virtual
time or call ordinal; stage 2 never removes a call or read that a fault's
event key names. Offline deletion of writes is never used (see the
[oracle section](01-engine-oracle-takeover-faults.md#concurrent-all-origin-observation-oracle-iz3)). The
artefact `minimized-<seed>.json` holds format `homelabfs.sim-faults-min/1`,
the SHA-256 of the original seed record, the reduced schedule, the reduced
`ConcurrentTrace`, the attempts used and the reproduced failure class. It is
never longer than the original, and no global minimality is claimed.

**Output.** Everything goes to a run-owned directory given on the command
line, outside the repository: `seed-<seed>.json`, `trace-<seed>.json`,
`minimized-<seed>.json` and the failed disks of a failing run. Nothing is
deleted on failure.

**Implementation status (SN07, task 015, 2026-12-13, pre-zq3).**
`simtest/random.go` implements the runner over the SN02 world;
`mage simFaults` runs it (`HOMELABFS_SIM_SEED`, `HOMELABFS_SIM_RUNS`,
`HOMELABFS_SIM_OUT`, with the runner commit taken from `git rev-parse HEAD`),
and `mage simSuites` runs the deterministic R/F set (the simtest package and
the R08/R09 pure fixtures; later suites register in `mage_sim.go`). CI is
unchanged (the trigger is the owner's call). Where the world cannot yet do
what the paragraphs above ask, the runner does less. Each item below is
**decided 2026-12-13 under the owner's delegation; the owner may override**:

- *Events.* A fault-free reference execution of the same seed lists the bus
  events. Faults are drawn only from those events, keyed
  `bus:<label>/<from>-><to>#<n>`, where `n` counts first delivery attempts of
  original messages per label and role link. Bus copies and released messages
  are not counted. A fault whose event does not occur in the faulted execution
  is recorded with `fired: false`. Each fault entry carries that flag. The
  heal phase removes the injector.
- *Alphabet drawn today:* hold (released at heal), drop, duplicate, lost reply
  (a drop of `published` or A's `reply`), crash of a receiving origin machine
  C, D or E (restarted and learned at heal), and pause of A's ledger-sync
  failpoint (`Ledger.Blocked`, cleared and flushed at heal). The world has no
  consumer for the other kinds yet, so they are not drawn. A coord partition,
  quorum loss and a lost commit reply need SN06's F03 gate world. Disk loss
  needs a copy store in the world. Crashes of A or B need R19. Each kind
  registers with the runner when its world lands.
- *Workload.* The world's G-09 glue resolves write, truncate and chmod to an
  object at submit, but the oracle addresses them by path. A generated rename
  of `f` would therefore produce histories that the glue causes, not the
  system. The runner maps each generated rename to an exclusive create of its
  destination name. All calls are submitted before the bus runs, so `overlap`
  holds whenever there are at least two calls. Reads are `read:faulted`
  (before heal) and `read:final`.
- *Layout.* Only the rotations ρ0–ρ2 are drawn. The three-primary world joins
  the layout stream when a closure-aware workload exists.
- *BLOCKED, widened.* The world has no retransmission, no same-ID retry after
  a lost reply and no origin restart reconciliation. A call left unresolved
  after heal is therefore `BLOCKED` when a fired drop, lost reply or crash
  explains it, and the reason names the fault and the missing runtime.
  Unresolved calls with no such fault are `FAIL` (`stuck`). This also covers
  an injector that was never healed (a negative test). A's failure to send to
  a crashed origin's lifetime is the crash's effect, not a flagged check.
- *Record.* The record also carries `class`, the failure class. `epochs` holds
  the single closure's epoch 1, promise count 0 and grant count. `decisions`
  is empty, because the world runs no recovery attempt. There are no failed
  disks to write, because simulated disks live in memory.
- *Verify (run on 2026-12-13).* `mage simSuites` passes. Two `mage simFaults`
  runs with seed 11 and 4 runs produce byte-identical directories.
  `TestSimFaultsPlantedBugMinimized` plants a fabricated byte in the last
  read, and stage 2 returns a failing history with fewer calls. Of 60 seeds,
  every fault-free run passed. With 8 faults, the runs were mostly `BLOCKED`,
  plus `PASS` and some `INCONCLUSIVE` (the oracle's state budget, from
  unresolved calls). No `FAIL` remained once the two glue effects above were
  excluded.

### Row-to-step mapping (SN01)

| Integration row | Required result (summary) | Sim steps |
| --- | --- | --- |
| R02 | Never report premature success; resolve uncertain operations consistently without duplicate append or rename. | R02 step 3 (no early success) in classes `a1`–`b1`, and `a4` (an acknowledged reply survives A's RAM-only selection); step 4 (consistent resolution, exactly once); step 5 in `c1`–`c4` (same result, no duplicate append or rename); the early-success, accept-without-assertion, duplicate-append, duplicate-rename and rollback-assumed negatives; the CC cell for overlapping calls. |
| R03 | Partner rejoins recovering; owner backfills before treating it as ready; no false progress from the old incarnation. | R03 step 3 (B's node `RECOVERING`, head-slot gate), 4 (old receipts refused), 5–6 (backfill before ready, install), plus the old-incarnation-progress, ready-before-backfill and missing-as-absent negatives. |
| R05 | New owner retains delivery obligations; every required change arrives after reconnect or valid baseline recovery. | R05 steps 3 and 5 (writes do not wait, retention keeps owed frames), 4 (obligations re-derived at A'), 6–7 (convergence, `baseline` variant, comparison with the external record), plus the dropped-obligation, release-owed and install-from-ram negatives. |
| F03 | Authority and data readiness enforced independently. | F03 steps 3–6 (etcd-only: gated despite healthy links, a working bus closes no mounted domain, fence before opening), 7–8 (replication-only: no write despite healthy authority, an allocation is no close), the B and C roles, plus the ready-on-links, cooperative-mounted-close, activate-on-etcd and ack-on-authority negatives. |
| F05 | One valid configuration and history. | Not defined here: EM18. |

## Transaction closure takeover (SN24)

Status: implemented pre-zq3, task SN24 (`g15`), 2026-12-13, as
`internal/replication/simtest/trace_txn_recovery_test.go`. It is simulator
evidence only. Each choice is *decided 2026-12-13 under the owner's
delegation; the owner may override.*

**Setup.** One carrier world runs the SN23 transaction T (a cross-volume
rename through origin D, outside R) until the bus holds one message, then the
R10 workload in one of its six boundary classes, then A crashes (RAM lost,
disks intact). The RC09 controller runs one `SEQUENCER` or `COLD` attempt to
A' = B. `D1` and `D5` call `transition.Discover`; `L2` calls
`selection.Select` and `selection.SelectTransactions` over the transaction
chain and binds the verdicts into its COMPLETE evidence.

| Class | Held message | Verdict | Successor view |
|---|---|---|---|
| `bound` | first begin grant to D | `ABORT`, term 2 | no effect |
| `prepared-one` | D's result of the first prepare | `ABORT`, term 2 | no effect |
| `prepared` | D's result of the second prepare (PREPARED, undecided) | `ABORT`, term 2 | no effect |
| `decision-staged` | the decision grant to D | `ABORT`, term 2 | no effect |
| `decision-chosen` | D's durable COMMIT choice of the decision | `RESUME` COMMIT | whole rename |
| `install-one` | D's result of the first install | `RESUME` COMMIT | whole rename |
| `barrier` | the view-barrier request | `RESUME` COMMIT | whole rename |
| `complete` | A's reply (the `TxnResult` is protected) | `KEEP` COMMIT | whole rename |

**Runs.** Every class over the 8 seeds without a crash; a controller crash
at each of the 104 `SEQUENCER` failpoints and at every fourth `COLD`
failpoint, the class, the R10 class and the seed rotating with the failpoint;
and every class at every `L2` failpoint.

**Oracle.** The R10 oracle parts for the carrier's history; the verdict is
the expected one and byte-equal before the attempt and after it; the
successor's whole-closure read shows the rename on both volumes or on none;
two retries of T's bytes through C and E get the same status, origin and
stable result bytes; and `CheckConcurrentHistory` passes the transaction
trace, which includes A's reads before the crash.

**Negatives.** A successor that ignores a selected COMMIT A had published
(class `complete`) and one that applies one participant's redo only are
refuted by the history oracle. When D's durable decision choice disappears
after `L2` completed, the recorded evidence no longer verifies after a
controller restart and nothing is activated or served.

**Glue.** Besides the R10 and SN23 glue: the carrier's one-volume closure and
the two-volume transaction closure are separate authorities on the same
machines, so `D1` discovers both and `L2` resolves both chains (one authority
with both chains needs W7); A's phase-grant ledger is read as A's sealed
durable ledger (`origintxn` keeps it in RAM); and no successor engine writes
the term-2 decision and the resumed phases, so the successor's view is the
baseline plus the redo of the prepares a selected COMMIT names, and a retry is
answered from the selected `TxnResult` or, without one, from the verdict
digest that `L2` binds. `PARTNER` is not run: A stays continuous there and
finishes T itself.

## Mixed-version scenario M03 (EM07)

Status: scenario definition, task EM07 (`rr3` track of the emergency/membership
split), 2026-12-13, pre-zq3. **Implemented** by EM09 in
`internal/compat/simtest` (`m03_test.go`, runs 1–7) with the EM08 negotiation
package and the EM09 inventory; its shape decisions are
[Versioning EM09 decision 7](../Versioning.md#em09-implementation-decisions). The version rules it checks are in [Versioning](../Versioning.md).
This is simulator evidence only, not lab evidence for the M03
[integration row](../../Integration-tests.md#integration-test-matrix); EW2 owns
the lab run.

**Setup.** Three simulated nodes with real pool directories and fixed
capability sets: N0 reads v1 only (today's 1.0 greeting and v1 journal), N1
reads v1 and normal3 (`HFSNCAP` features 3), N2 reads v1, normal3 and E2
(`emergency-2`, test-double codecs until EM01/EM03 exist). Unit U1 is an
untouched v1 unit on all three. Unit U3 is a normal3 unit placed on N1 and N2,
whose reader inventory names N0 as able to touch it. Every pool file is
hashed with SHA-256 before the first step.

**Runs.**

1. *Negotiation.* Each ordered pair dials in each family. Only exact matches
   form a session: 1.0 sessions everywhere, normal3 only N1↔N2, E2 nowhere
   (only N2 offers it). Every refusal closes the connection with no session.
   The side that read the unsupported version records `UNSUPPORTED_VERSION`
   with the found version: the acceptor for a dialer's HELLO, the dialer for
   an acceptor's HELLO (or HELLO_OK) it rejects. A dialer whose connection was closed
   by the acceptor records only `REFUSED`. No dialer redials in another
   family, and no session changes family after its HELLO. The N1↔N2 normal3
   session is transport capability only: it negotiates here although U3 is
   still closed, and carries no U3 stream until run 3 opens U3.
2. *Rolling installation.* N0's binary is replaced by N1's capability set
   while U1 keeps serving. U1 stays v1 throughout; installing a binary
   upgrades no unit and publishes no capability.
3. *Whole unit stays closed.* While N0 is still v1-only and not barred, U3
   does not open on N1 or N2 (a reader that can touch U3 cannot read it), and
   no U3 stream (OPEN_STREAM, READY) is admitted on the N1↔N2 session from
   run 1. After N0 is upgraded, or durably barred, U3 opens; a barred N0
   never gets a U3 session.
4. *Downgrade.* N1 is restarted on a v1-only binary. It classifies U3's
   `origin-v3/` frames and markers as `UNSUPPORTED_VERSION`, opens no U3
   session, and writes nothing.
5. *Foreign identity.* N2's U1 store marker is swapped for a valid marker of
   another volume, and N0's `cluster.json` for one naming another cluster.
   Both classify as `FOREIGN` and stop before replay, serving or acceptance.
6. *Unknown, newer and mislabelled versions.* A store marker with major 2,
   a normal3 frame labelled with a minor no kind of the reader defines, a
   kind-1 frame labelled 3.1, a kind-19 frame labelled 3.0, and an `HFSNCAP`
   with a feature bit that no family defines each classify as `UNSUPPORTED_VERSION` (normal3 binds each
   kind to exactly one minor, [Versioning](../Versioning.md) S3); a truncated
   marker classifies as `CORRUPT`.
7. *Crash.* A crash of each node at each step above, then restart: the same
   classification results, with no partial upgrade state.

**Checks.** After every run, every pool file's SHA-256 equals its value
before the first step (no rewrite, format, skip, truncate, rename or delete);
every `UNSUPPORTED_VERSION`, `FOREIGN` or `CORRUPT` record names the surface,
path (or peer and family) and found version, and is made by the node that
read the bytes; a `REFUSED` record names only the peer and family; and no node ever
holds a session whose family differs from the unit it serves.

## Activation scenario E01 (EM12)

Status: implemented by task EM12 (`lr3` track of the emergency/membership
split), 2026-12-13, pre-zq3, in
`internal/emergency/activation/e01_sim_test.go` and `e01_crash_sim_test.go`.
Run it with `go test ./internal/emergency/activation -run E01`. This is
simulator evidence only, not lab evidence for the E01 row in
[Emergency](../Emergency.md#planned-validation-and-interruption-outcomes); EW1
owns the lab run. The controller rules are in
[Emergency, EM12 activation controller](../Emergency.md#activation-sequence-and-fencing-evidence).

The world is one host: an enrolled 2.1 registry (`internal/emergency/registry`
on `MemStore`), coordination with the emergency mirror, the broker's guard
state and LaunchEvidence, the D11 test-double verifier, the all-origin survey
and the designated node's local store and activator. The cluster has members
44/55/66 with 44 designated, an outside origin W = 77 and one closure 99 of
volume 11. Serial 1 is granted to W, and W holds the only durable COMMIT;
serial 2 is granted to 66, which durably declined. Old launches 44/46 (the
survivor's own old view), 55, 66 and 77 must be excluded.

Steps and expected outcomes:

1. **Positive path.** One apply moves ENROLLED to INTENT, EXCLUDING,
   SELECTING, LOCAL_DURABLE, ACTIVATING and EMERGENCY_ACTIVE (revision 7).
   The final record cites one LaunchEvidence and one Selection and names the
   new launch 44/79/7a as current. The local store holds two `E_IMPORT`
   bodies, W's COMMIT first. The mirror is installed once. An identical retry
   changes nothing.
2. **Refusals at PLANNED** (nothing written): quorum loss (coordination
   unreadable), an old etcd majority already in emergency mode, `loss_hold`
   on the scope closure, an approval of another plan digest, another action,
   an earlier transition (replay), another policy, cluster or registry, a
   window that is not yet open or has expired, a stale CAS predecessor, a
   non-activation action, a missing guard or guard revision 0, and corrupt
   plan bytes.
3. **Refusals in EXCLUDING** (the registry stays at EXCLUDING and nothing is
   written): no proof despite quorum loss, despite a valid admin identity or
   despite an old etcd majority; proof from a peer claiming a higher epoch
   (not the proposed launch); a wrong proof (another plan); a partial proof
   (one old launch uncovered); a replayed proof of an earlier attempt; a
   relabelled, unattested proof; a proof of another registry; a proof that
   lists fewer old launches than the plan; a hung stop; a stale guard
   revision or digest in the proof; a missing guard; a guard that moves
   between the evidence check and the CAS of one step (no registry record is
   written; attempt-local step outputs may remain and are re-checked); stored evidence that
   no longer verifies on resume; and the production verifier, which refuses
   with `ErrVerifierUnimplemented`. Coverage continues: a guard change in
   SELECTING, LOCAL_DURABLE or ACTIVATING also leaves the attempt waiting
   without a write.
4. **Gates in SELECTING** (nothing written unless stated): 66's report
   replaced by an equivalent with a proven frontier activates only because the
   verified evidence excludes 66; a missing W close report blocks
   with a recovery evidence report; a survey that names an origin the plan
   did not fence is refused; an unreadable survey waits.
5. **Resume:** an unknown transition and an expired approval window wait
   without writing. A second plan while an attempt is open conflicts.
   Four controllers running one attempt at once end with one activation at
   revision 7; a process that dies after storing its evidence resumes with
   that stored evidence, not a fresh attestation.
6. **Crash at every step.** Every durable write (registry objects and
   pointers in both stores, step store, mirror, local sync, activator) is a
   crash point. At each point the write is either lost or completed with its
   acknowledgement lost. The process restarts by reopening the registry from
   the surviving stores and repeats the identical apply. Every run ends with
   the byte-identical final record of the crash-free run, the same
   transition, one mirror install, one local sync and one activation.

Every refusal compares a snapshot of the registry record, both registry
stores, the step store, coordination, the local store and the activator
before and after the refused call.

## Survivor restart scenario E02 (EM14)

Status: implemented by task EM14 (`lr3` track of the emergency/membership
split), 2026-12-13, pre-zq3, in `internal/emergency/local/e02_sim_test.go`
and `review1_test.go`.
Run it with `go test ./internal/emergency/local -run E02`. This is simulator
evidence only, not lab evidence for the E02 row in
[Emergency](../Emergency.md#planned-validation-and-interruption-outcomes); EW1
owns the lab run. The rules are in
[Emergency, EM14 local-only journal](../Emergency.md#local-only-commit-and-visibility).

The world is one survivor 44 of members 44/55/66 with one closure 99 of
volume 11: a journal disk and a separate control disk (both `vfs.Simulator`
behind a step-counting fault wrapper), a 2.0 EMERGENCY_ACTIVE Control that
cites one Selection, and the EM13 boot gate and Authorizer. A relaunch crashes
both disks, publishes a higher Control revision naming the new launch and
runs the boot gate.

1. **Restart.** Two protected operations, one synced but unprotected and one
   unsynced frame; after the relaunch the boot decision keeps generation 23
   and designated node 44, both outcomes are replayed exactly, the unprotected
   frames are reported uncertain and not completed, a frame of the old
   incarnation is refused, and a third operation continues the chain.
2. **Shorter stream, applied tree.** With an `applied/tree` file present, a
   lost last proof, all frames lost, a lost Selection, a lost or corrupt
   witness and the witness of a longer journal each refuse; the refused
   restart writes nothing.
3. **Boot binding.** Refuse, Normal and Barred decisions, the previous launch,
   another Control than the decision's and another generation refuse.
4. **Crash after each sync boundary.** A crash at every write, file sync,
   directory sync, rename and witness step of an operation: the earlier
   outcome is always replayed, a crash on the journal disk never leaves a
   replayed second outcome, a crash during witness publication replays it,
   and the journal completes a further operation after restart. Forty seeds
   repeat acknowledged operations under random data and namespace loss.
5. **Old peers.** 55 and 66 boot barred from the registry's current Control,
   are refused as a rollback when they restore the pre-emergency Control
   against their witness, cannot restart the journal even when old state
   alone tells them "normal", and the survivor's Authorizer (emergency mode
   from the same Control) pins them to the barred incarnation and denies
   their `Data`, `Accepted`, `Receipt` and `Need` frames.

6. **Restart rules** (review round 1). The restart file-syncs every accepted
   frame and object itself, then the directories, and syncs no quarantined
   file; a witness with the same count but another head, two frames at one
   position and a second proof without a predecessor refuse; a proof durable
   beyond the witness is replayed and the witness is durably raised. Outside
   E02, activation over a journal disk that already holds files (the witness
   lost) refuses and writes nothing.

The ENOSPC rows (`TestENOSPCGatesWithoutSuccess`) inject ENOSPC at every
storage step of one operation on either disk: no completion is returned and
the journal stays gated.


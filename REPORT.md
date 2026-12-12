# Planning report: splitting the recovery chain dr3 → er3 → fr3 → gr3 and 8r3

Date: 2026-12-12. Branch `plan-report/20261212-recovery-split`, based on `main`
at `f2ce681`. This report changes no code, spec or tracker state.

The new tasks are named **RC01–RC22** (pre-zq3) and **W1–W4** (post-zq3). The
prefix `RC` was chosen because `R`, `F`, `D`, `P` and `K` are already used for
integration-test scenarios, and `R01–R22` is also used for the replication
split's work items.

Gate rule used, from the task brief: anything that wires `fsservice`,
`normalnode` or `daemoncli`, or runs in the lab, is post-zq3. Specs, codecs,
pure state machines, TLA models and sim tests in new or existing `internal/`
packages are pre-zq3.

---

## 1. What exists today

### 1.1 Specs

| Area | State | Where |
| --- | --- | --- |
| All-origin recovery unit, evidence table, seven-phase transition (`DISCOVERED` → `CLOSING` → `SURVEYING` → `SELECTING` → `MATERIALIZING` → `INSTALLING` → `SERVING`), slot-resolution rules, rules for replacing a missing report, worked coverage checks | Decided, conceptual: no codecs ("All records below are conceptual successor evidence") | `docs/spec/Takeover.md:12-153`, esp. `:53-56`, `:60-68`, `:88-114`, `:143-153` |
| Crash takeover vs cooperative handoff | Decided. Handoff is `kz3`/`lz3`, not er3 | `Takeover.md:116-126`; `docs/spec/Preferred-owner.md:123-197` |
| Explicit serving authority, no clock lease; daemon gating on detected authority loss | Decided (v1 appendix, still normative on this point) | `Takeover.md:925-953` |
| Approved physical fence `native-vm-stop-v1` (hfs-test0..2 only) | Decided. Mechanism UUID, codec and allowlist digest belong to `lv3` | `Takeover.md:127-135`, `:962-999` |
| Durable controller record and resumable steps | Only in the v1 appendix. Field list exists, no layout | `Takeover.md:1032-1079`, fields `:1043-1049` |
| Promise rules (monotonic, load before accept, never lowered by restoring an older disk) | v1 appendix only. No all-origin persistence site | `Takeover.md:75-77`, `:1088-1105` |
| Restart/readiness addendum R17 (7r3 scope: origin-only and replica-only restart under a continuous A) | Decided and implemented (R18, R19) | `Takeover.md:202-813` |
| R01 message schemas (G-01, G-13) and R12 async delivery (G-02, G-03) | Decided | `docs/spec/Replication-protocol.md:225-428`, `:612-760` |
| Manual recovery evidence (report fields) | Field list only, no schema | `docs/Recovery.md:150-157`; `Takeover.md:1238-1248` |
| Accept-loss command | **Not specified.** The admin spec forbids loss hooks | `docs/spec/Administration.md:174` |
| Trim/GC rules, resync as a recorded policy transition, alert fields | Decided in prose | `docs/Journal-storage.md:88-113`; `docs/spec/Checkpoints.md:76-106` |
| All-origin closure checkpoint manifest | Prose only, no field layout or code | `Checkpoints.md:7-45` |
| Scenarios R01, R04, R06–R10, F01, F02, F04, D04, D05 | Lab-matrix rows only. **None is defined in `docs/spec/Simulation.md`** | `docs/Integration-tests.md:39-58` |

### 1.2 TLA models

- `spec/tla/Takeover.tla` is the v1 single-volume B/C model. It has the
  invariants `OldEpochRejected` and `ActivationGate`, and the bug switches
  `stale-epoch` and `skip-fence` (`Takeover.tla:47-59`, `:263`, `:274-277`).
- `spec/tla/AllOrigin.tla` has six seeded crash-recovery graphs
  (`AllOriginRecovery*`), a blocked survey (`AllOriginBlockedRecovery`), the
  owner-loss case without a transition (`AllOriginOwnerLoss`), and 7r3 restart.
  Its limits:
  - the new pair is fixed to B/C (`AllOrigin.tla:572`);
  - nothing happens after activation, so there is no returning owner;
  - there is no all-node reboot or restart order, no multi-volume case and no
    loss generation;
  - the `Staged` seed hit its time cap (`AllOrigin-results.md:53`).
- `Coordination.tla` covers the per-volume grant CAS and the policy watch.

### 1.3 Code

| Package | What it gives the chain |
| --- | --- |
| `internal/journal/record` | Normal 3.0 kinds 1–13, including `NormalRecovery`, `OriginCloseReport` (UNKNOWN/SEALED_EMPTY/COMPLETE), `ReportEquivalent`, `ResultObservation` and `TransitionPromise` (`normal_types.go:169-232`). Normal 3.1 kinds 14–15 `LifetimeReport`/`LifetimeSeal`. The v1 `Promise` (48) and `LossRecovery` types (`payload.go:215`, `:283`) cannot be read by normal3. `OriginCloseReport` requires `Reporter.Node == Origin.Node` (`Takeover.md:214-218`), so it cannot carry a forwarded report. |
| `internal/recovery` (R19) | The per-closure **7r3 restart** machine `STARTING` → `SERVING`, with WAITING/NEEDS_OPERATOR/QUARANTINED holds. It has per-phase intent `Store`, `Classify` (the six boundary classes), `BuildReports`, seals, attestation-bound install and `Readiness`. A or B restart is explicitly out of scope (`recovery/doc.go:1-5`, `:75-86`). This is a good template for the er3 controller, but it is not that controller. |
| `internal/replication/authz` (R03) | Binds incarnations per session. A changed incarnation is admitted only after an explicit `ExpectIncarnation` (`authz.go:121`). Nothing compares durable promise epochs. |
| `internal/replication/{sequencer,origin,memory,verify}` | Role machines. `sequencer.SeedCoverage` (`restart.go:20`), `verify.Trust` (`verifier.go:122`). Re-seeding Trust after a replaced A is left to er3 (`recovery/doc.go:68-70`). G-08: publication is refused for any mounted cache domain (`sequencer/types.go:31`, `verify/selection.go:119-122`). |
| `internal/replication/simtest` (R09) | Five `sim.Node`s on an in-process seeded bus with crashable disks, checked by `sim.CheckConcurrentHistory`. No transition, promotion or loss path. |
| `internal/replication/delivery` (R14/R16) | `Derive` gives lag vectors with `BytesBehind`. A missing checkpoint gives `StateUnknown` (`obligations.go:584`); `CHECKPOINT_BLOCKED` exists; UNAVAILABLE is not derived (`:86`). `Sender` scans from sequence 1 (`sender.go:241-269`). |
| `internal/replication/receiver` (R15) | Ingests foreign frames, receiver checkpoint. `StageGatedBase` writes one blob to `replica-gated-v3/<suffix>/base` and "never enters the copy … installing it belongs to the transition (8r3)" (`ingest.go:170-189`). |
| `internal/journal/segment` | `OriginSource` with rollover (R13), cursor, torn-tail inspection and release, `HFSNEXA` attestation (R18). `discover` requires frames exactly 1..N (`origin_source.go:258-301`). |
| `internal/checkpoint`, `internal/apply` | v1, single local stream: `Publish`, `Recover`, `Trim` with `RetentionDependency`/`Grant` gates (`checkpoint.go:64-293`), `apply.Resume`. The only `RetentionDependency` is a test fixture. |
| `internal/coord` (cr3) | Policy snapshot and watch, per-volume grant CAS (`client.go:93`), memory and etcd backends. "Allocations permit beginning takeover only" (`coord/doc.go`). Has no closure-wide reservation, which `Takeover.md:888-895` requires. |
| `internal/cluster` | Lifetime and incarnation manifest (`lifetime.go:63`), registry `History{Generation, Configuration, Epoch, CoordinatorTerm}`. |
| `internal/admin` | `status` and `test-fault` only (`types.go`). |

### 1.4 Coverage of each task's Verify item

| Task | Verify item | Covered today? |
| --- | --- | --- |
| dr3 | Sim F01, F02, F04 pass; restart tests show old epochs rejected | **No.** The F scenarios have no simulator definition. Partial pieces: authz refuses an unannounced incarnation; coord refuses a stale CAS; the v1 TLA `OldEpochRejected`. No durable promise store exists, so "old epoch rejected after restart" is untested. |
| er3 | Sim crashes the controller at every step (R10) with the oracle passing | **No.** R19 sim restarts an *origin* between every protocol phase (7r3), not a transition controller. There is no controller. |
| fr3 | R01, R04, R06, R07 pass in the sim | **No.** Only the TLA seeded graphs (`AllOriginRecovery*`) model an A crash. |
| gr3 | Varied restart orders pass; R08 blocks and proceeds only through the explicit command | **No.** `AllOriginBlockedRecovery` models only the block. There is no restart-order model and no command. |
| 8r3 | Offline async replica blocks deletion; repeated interrupted snapshot installs pass the oracle | **No.** Building blocks exist (`Derive` UNKNOWN on missing checkpoint, v1 `Trim` gate flags, `StageGatedBase` stub), but there is no v3 trim, no resync record and no resumable staging. |

---

## 2. The split

Each task fits one worker. "Touches" lists the files or packages it changes,
so tasks in the same wave do not collide. Suggested normal-format kinds are
placeholders. Each spec task fixes its own numbers, and I suggest reserving
them now so that codec tasks only append to the kind list:

- 16: RC01, promise persistence (if in a stream)
- 17–18: RC02, forwarded close report and transition manifest
- 19: RC04, normal3 loss record
- 20–22: RC05, release/anchor, resync policy, closure checkpoint manifest

### 2.1 Dependency graph

```mermaid
graph TD
  RC01[RC01 spec: promises and domain close] --> RC07[RC07 promise store and stale-incarnation rejection]
  RC07 --> RC08[RC08 close/serving gate and F01/F02/F04 sim]
  RC02[RC02 spec: controller record, step list, manifest] --> RC09[RC09 controller skeleton and step store]
  RC02 --> RC10[RC10 closure-wide coord reservation]
  RC11[RC11 survey verification and slot selection]
  RC07 --> RC12[RC12 materialize and install]
  RC09 --> RC12
  RC11 --> RC12
  RC02 --> RC12
  RC08 --> RC13[RC13 transition sim harness and R10]
  RC10 --> RC13
  RC12 --> RC13
  RC03[RC03 spec: promotion, replacement, returning owner] --> RC14[RC14 pair choice, promotions, B replacement; R01/R04/R06]
  RC13 --> RC14
  RC03 --> RC15[RC15 returning former owner; R07]
  RC13 --> RC15
  RC03 --> RC06[RC06 TLA AllOrigin extension]
  RC04[RC04 spec: full restart, evidence report, accept-loss] --> RC06
  RC04 --> RC16[RC16 full-cluster restart and evidence report; R09]
  RC11 --> RC16
  RC13 --> RC16
  RC04 --> RC17[RC17 accept-loss machine and loss record; R08]
  RC08 --> RC17
  RC16 --> RC17
  RC05[RC05 spec: v3 release, anchored suffix, resync, closure checkpoint] --> RC18[RC18 release/anchor codec and anchored-suffix OriginSource]
  RC05 --> RC22[RC22 closure checkpoint manifest and verifier]
  RC19[RC19 retention lease calculator and reporting; D05]
  RC18 --> RC20[RC20 delivery base awareness and v3 trim executor]
  RC19 --> RC20
  RC18 --> RC21[RC21 resync transition and resumable staging; D04]
  RC22 --> RC21
  RC13 --> W1[W1 post-zq3: wire gate and controller]
  W1 --> W2[W2 post-zq3: admin evidence and accept-loss]
  RC17 --> W2
  RC20 --> W3[W3 post-zq3: daemon GC and resync]
  RC21 --> W3
  W1 --> W3
  W2 --> W4[W4 post-zq3: native lab F/R/D scenarios]
  W3 --> W4
```

Five tasks have no dependency and can start at once: RC01–RC05 (specs),
RC11 (selection on existing record types) and RC19 (lease calculator from
rules already decided in `Journal-storage.md:88-113`). That is seven.

### 2.2 Spec tasks (long poles; all pre-zq3, all independent)

**RC01 — Spec: all-origin promise persistence and positive domain close (dr3)**
- Add a Takeover.md addendum that fixes the following:
  - where a participant persists the highest `TransitionPromise`: control root or its own origin stream (`Takeover.md:63` vs the v1-only `:1099-1105`);
  - the monotonicity graph rule, which `VerifyNormalGraph` does not check (`Normal-format.md:171-174`);
  - the rule that a node incarnation cannot revive old session rights;
  - the per-domain close handshake (sequencer grant gate, origin choice right, reader/cache view domain, physical fence attestation as an input);
  - separate "detected" and "fence completed" records for F04 (`Takeover.md:944-953`, `Integration-tests.md:52`).
- Define F01, F02 and F04 as simulator scenarios in `Simulation.md`.
- Fix the stale clock wording at `Integration-tests.md:78` ("expired read permissions") and `Security.md:79`.
- Deps: none. **Gate: pre-zq3.**
- Touches: `docs/spec/Takeover.md` (new section only), `docs/spec/Simulation.md`, `docs/spec/Normal-format.md`, `docs/Integration-tests.md`, `docs/Security.md`.
- Verify: spec review against `Architecture.md`, `Cluster-and-ownership.md` and the 2026-10-30 reviews; every F row maps to a sim step list.

**RC02 — Spec: crash-transition controller record, R10 step list and transition manifest (er3)**
- Specify:
  - the step-record layout (control root, outside payload, `Takeover.md:1043-1052`);
  - an explicit intent/complete sub-step list for each of the seven phases, which R10 then enumerates;
  - which v1 rows of `Takeover.md:1071-1079` stay normative (`:255` says the v1 controller section is normative, `:816-823` says the appendix is historical);
  - the closure-wide etcd predecessor key codec, left as "implementation work" at `Takeover.md:894-895` (`Coordination.md:106-108` is per volume);
  - a forwarded sealed-report kind and a transition-manifest kind;
  - entry from `WAITING(sequencer-transition)` / `WAITING(partner-transition)` (`Recovery.md:102`);
  - admin status fields: wait reason, source replica, bytes remaining, operator-needed.
- Deps: none. **Gate: pre-zq3.**
- Touches: `docs/spec/Takeover.md` (new section), `docs/spec/Coordination.md`, `docs/spec/Normal-format.md`, `docs/spec/Administration.md` (status fields only).
- Verify: review; the step list is a table that RC13 can turn into failpoints one to one.

**RC03 — Spec: promotion, partner replacement and returning owner in all-origin terms (fr3)**
- Restate R01, R04, R06 and R07 (`Integration-tests.md:39-45`) in M/A/B/W terms. R01's "partner volatile tail" only fits owner-origin writes; for a remote W the source is W's disk.
- Specify:
  - how the prospective A/B pair is chosen (the model hard-codes B/C);
  - the scope of gating when B is lost (`Recovery.md:98` gates owner-origin only, v1 `Takeover.md:1185-1192` gates everything);
  - whether a replacement B must come from the fixed members (`Takeover.md:1194-1202`);
  - per-slot "required source vs divergent suffix" classification for a returning A;
  - that failback happens only through `kz3` demand after cooldown (`task-reconciliation.md:36`).
- Deps: none. **Gate: pre-zq3.**
- Touches: `docs/spec/Takeover.md` (new section), `docs/Integration-tests.md` (R rows), `docs/Recovery.md`.
- Verify: review; each restated row names its AllOrigin seed or the new cfg from RC06.

**RC04 — Spec: full-cluster restart, manual recovery evidence report, accept-loss command (gr3)**
- Define:
  - the evidence report schema (`Recovery.md:152-157`, `Takeover.md:1238-1243`);
  - the destructive command name, approval token and audit, amending `Administration.md:174`;
  - how a normal-mode recovery generation relates to the emergency generation and plan/approval flow (`Emergency.md:92-95`, `:151-177`, `:400-404`);
  - generation-scoped request IDs (`Emergency.md:133-144`, task `qw3`);
  - what "loss namespace" means in normal3 (`task-reconciliation.md:37` vs `Normal-format.md:12`, `:190`);
  - exclusion after a cold reboot (`Takeover.md:1228-1229`);
  - a normal3 loss record (v1 `LossRecovery`, `payload.go:283`, is unreadable by normal3).
- Deps: none. **Gate: pre-zq3.**
- Touches: `docs/spec/Takeover.md` (new section), `docs/spec/Administration.md`, `docs/Recovery.md`, `docs/spec/Normal-format.md`.
- Verify: review; R08 and R09 sim step lists are written down.

**RC05 — Spec: v3 release, anchored suffix, resync transition and closure checkpoint layout (8r3)**
- Specify:
  - a v3 source-release record and stream anchor, replacing "contiguous from sequence 1" (`Normal-format.md:215-216`; `Replication-protocol.md:736-738`);
  - all-origin `Grant` categories for origin, home, transaction, result and snapshot pins (the v1 `Grant` at `checkpoint.go:73-80` has only four flags);
  - the resync policy record, persisted across promotions (`Journal-storage.md:111`);
  - a chunked, resumable staging protocol;
  - the holder survey behind UNAVAILABLE (`obligations.go:86`);
  - the closure checkpoint field layout (`Checkpoints.md:19-27` is prose only).
- Fix the "slowest assigned replica" wording (`Journal-storage.md:102`): release is a union over origin obligations and replica coverage, not a minimum.
- Deps: none. **Gate: pre-zq3.**
- Touches: `docs/spec/Checkpoints.md`, `docs/Journal-storage.md`, `docs/spec/Replication-protocol.md` (R12 addendum), `docs/spec/Normal-format.md`.
- Verify: review; D04 and D05 sim step lists are written down.

**RC06 — TLA: extend AllOrigin for pair choice, post-activation return, all-node restart and loss generation**
- Parameterize the new pair (`AllOrigin.tla:572`).
- Allow the old A to return after activation.
- Add an all-node reboot with restart-order nondeterminism and a loss-generation action that has permanent rejection of old IDs.
- Add positive cfgs, witness cfgs and negative cfgs (for example "promote by max sequence", "auto failback").
- Deps: RC03, RC04. **Gate: pre-zq3.**
- Touches: `spec/tla/AllOrigin.tla`, new `spec/tla/AllOrigin*.cfg`, `spec/tla/AllOrigin-results.md`, `spec/tla/check_all_origin.py`, `spec/tla/README.md`.
- Verify: TLC runs recorded; each negative cfg finds its counterexample.

### 2.3 dr3: durable promises and positive fencing

**RC07 — Promise store and stale-incarnation rejection**
- New package `internal/recovery/promise`:
  - durably stores the highest promise (epoch, term, registry revision, transition lineage) on `vfs`, synced before any acknowledgement;
  - is loaded before network acceptance;
  - rejects older or equal-but-different promises; exhaustion fails closed; restoring an older disk never lowers it (per RC01).
- Extend `authz` so a frame or session bound to an incarnation or epoch below the stored promise is refused, even after `ExpectIncarnation`.
- Add the kind-16 codec only if RC01 puts promises in a stream.
- Refs: `Takeover.md:63`, `:75-77`, `:1099-1105`.
- Deps: RC01. **Gate: pre-zq3.**
- Touches: new `internal/recovery/promise/`, `internal/replication/authz/` (new file, plus a hook in `authz.go`), possibly a new `internal/journal/record/normal_promise*.go`.
- Verify: crash tests on `vfs.Simulator` at every sync boundary. After a restart an old epoch, term or incarnation is refused. Mutation tests on the comparison. This is the "restart tests show old epochs rejected" half of dr3.

**RC08 — Domain-close and serving-gate machine, with sim F01, F02 and F04**
- New package `internal/recovery/fence` with two parts.
- Per-domain close: OPEN → CLOSING → CLOSED, with positive evidence, or UNKNOWN.
  - The close is serialized with pending appends, syncs and receipts behind interfaces.
  - The promise is persisted through RC07 before the close is acknowledged.
  - A physical fence attestation is only an input.
- `ServingGate`:
  - detected authority uncertainty blocks admissions and completions, reads included;
  - "detected" and "fence completed" are recorded separately;
  - restored quorum does not reopen the gate (`Takeover.md:944-953`).
- Cache domains close only on a positive acknowledgement. Mounted-domain publication stays refused until G-08 is decided.
- Sims in `simtest`:
  - F01: old A partitioned with its process alive;
  - F02: pause, then replay of old messages and old descriptors;
  - F04: coord memory backend loses its leader, then quorum.
- Deps: RC07. **Gate: pre-zq3.**
- Touches: new `internal/recovery/fence/`, new `internal/replication/simtest/{fence.go,trace_fence_test.go}`.
- Verify: F01, F02 and F04 traces pass `CheckConcurrentHistory` over 8+ seeds; negative histories (stale read after transfer, gate reopened on quorum) are refuted. This is dr3's sim half.

### 2.4 er3: per-volume recovery controller

**RC09 — Transition controller skeleton and durable step store**
- New package `internal/recovery/transition`:
  - phases `DISCOVERED`…`SERVING`, using RC02's record and step list;
  - intent before side effect, the same recovery ID on retry, completion only from verified evidence;
  - bounded retry with backoff on `sim.Clock`;
  - no automatic failback;
  - one serialized decision per closure;
  - a `Status` struct (wait reason, source replica, bytes remaining, operator-needed) shaped like `admin.VolumeStatus` but not wired.
- Each phase action is an interface: Discoverer, Closer, Surveyor, Selector, Materializer, Installer. The structure follows `internal/recovery/machine.go`.
- Deps: RC02. **Gate: pre-zq3.**
- Touches: new `internal/recovery/transition/`.
- Verify: unit tests with fake actions; a crash at each intent on `vfs.Simulator` resumes the same attempt and never repeats a completed side effect.

**RC10 — Closure-wide coordination reservation**
- Add a closure reservation to `internal/coord`: an atomic predecessor CAS across every member volume's grant, plus RC02's key codec, in the memory and etcd backends.
- A discovered larger closure invalidates a subset reservation (`Takeover.md:62`, `:888-895`).
- The reservation still authorizes recovery only.
- Deps: RC02. **Gate: pre-zq3.** coord is not on the I/O path.
- Touches: `internal/coord/` (new `closure.go`, extended `contract_test.go`); optionally `spec/tla/Coordination.tla` plus a cfg.
- Verify: the shared contract test passes on both backends; a racing subset and superset reservation leaves exactly one winner.

**RC11 — Survey verification and slot selection**
- New package `internal/recovery/selection`, a pure function. Inputs: verified reports (`OriginCloseReport`, `LifetimeSeal`, `ReportEquivalent`, and later the forwarded kind behind an interface) and A's ledger. It:
  - verifies the complete issued-grant frontier;
  - resolves each slot by `Takeover.md:99-114`;
  - accepts a missing report only with exclusion plus a verified equivalent (`:88-97`);
  - returns an ordered cut with source coverage, or typed block reasons (unknown frontier/source/dependency, or a contradiction that quarantines the closure).
- Reuses `recovery.Classify`.
- Deps: none. It works on existing types and is the main long-pole pull-forward. **Gate: pre-zq3.**
- Touches: new `internal/recovery/selection/`.
- Verify: table tests for every worked schedule in `Takeover.md:143-153` (K1–K4 cases); negative tests (a placement majority, silence or an archive hash alone never resolves a slot).

**RC12 — Materialize and install**
- `MATERIALIZING`: write the complete selected graph durably to the prospective A and a distinct B, verified by actual-incarnation durable receipts, never by applied maxima (`Takeover.md:66`, `:116-118`).
- `INSTALLING`:
  - install the successor authority with higher epoch and term through RC07;
  - call `authz.ExpectIncarnation`;
  - re-seed `verify.Trust` and `sequencer.SeedCoverage` for a replaced A (the R04 leftover at `recovery/doc.go:68-70`);
  - open a fresh frontend generation.
- Adds the forwarded-report and manifest codec (RC02's kinds).
- Deps: RC02, RC07, RC09, RC11. **Gate: pre-zq3.**
- Touches: new `internal/recovery/transition/{materialize,install}.go`, `internal/replication/sequencer/` (a new file for the replaced-A seed), new `internal/journal/record/normal_transition*.go`.
- Verify: unit and crash tests; refuses B == A, an applied-maxima-only receipt, or a shorter disk with a new UUID; golden vectors for the new kinds.

**RC13 — Transition sim harness and R10**
- Extend `simtest` with a transition driver. Start from A crashes with interleaved origins, seeded from the six `AllOriginRecovery*` classes, so all six boundary classes appear.
- Crash the controller and each participant at every RC02 sub-step.
- Oracle: `CheckConcurrentHistory`, plus no double activation, no lost history and a bounded restart count.
- Deps: RC08, RC10, RC12. **Gate: pre-zq3.**
- Touches: new `internal/replication/simtest/{transition.go,trace_transition_test.go}`.
- Verify: this is er3's Verify item (R10).

### 2.5 fr3: promotions, partner replacement, returning owner

**RC14 — Pair choice, B-tail promotion, lagging replica as A, B replacement (sim R01, R04, R06)**
- Choose the prospective pair by RC03's rules.
- Owner-origin B's RAM tail is persisted during `MATERIALIZING` (R01).
- A lagging replica chosen as A stays blocked until the history is fetched and applied and a ready B exists. The fetch plan comes from the survey sources and `delivery.Derive` (R04).
- When B is lost, only owner-origin completions are gated; a new B is installed by a transition and catches up.
- With three closures on different A's, one VM failure is handled per closure (R06).
- Deps: RC03, RC13. **Gate: pre-zq3.**
- Touches: new `internal/recovery/promotion/`, new `internal/replication/simtest/trace_promotion_test.go`.
- Verify: R01, R04 and R06 sims pass the oracle.

**RC15 — Returning former owner (sim R07)**
- A returning A or B enters RECOVERING.
- Each slot of its local suffix is classified as a required source (kept and used) or a divergent uncommitted suffix. A divergent suffix is preserved by renaming it into an evidence tree, generalizing `segment/origin_source_torn.go`, and the stream continues under the new launch.
- It catches up through the R15 receiver and R16 sender. There is no reclaim path; failback is `kz3`.
- Deps: RC03, RC13. **Gate: pre-zq3.**
- Touches: new `internal/recovery/rejoin/`, new `internal/journal/segment/origin_source_quarantine.go`, new `internal/replication/simtest/trace_rejoin_test.go`.
- Verify: the R07 sim passes the oracle; a negative test shows an auto-failback attempt refused.

### 2.6 gr3: full-cluster restart and manual recovery

**RC16 — Full-cluster restart survey and evidence report (sim R09)**
- After a cold boot every node is RECOVERING.
- The cluster waits for reports or equivalents from every origin in S, including origins outside R (`Recovery.md:104-106`), with exclusion per RC04.
- Selection goes through RC11 and never by maximum sequence or "first two nodes up".
- When blocked, it builds RC04's evidence report as a pure struct with an `admin` codec type. The admin server is not changed.
- Deps: RC04, RC11, RC13. **Gate: pre-zq3.**
- Touches: new `internal/recovery/fullrestart/`, new `internal/recovery/evidence/`, new `internal/admin/evidence_codec.go` (type and codec only).
- Verify: R09 sims with permuted restart orders and a delayed original owner; the report fields match RC04's schema.

**RC17 — Accept-loss decision machine and normal3 loss record (sim R08)**
- New package `internal/recovery/loss`. The sequence is: plan built from the evidence report → explicit approval token → old copies preserved first → former members fenced through RC08 → new recovery generation authority and loss record (RC04's kind) → permanent rejection of old uncertain IDs.
- The command is an admin request type plus an audit record definition only.
- Deps: RC04, RC08, RC16. **Gate: pre-zq3.**
- Touches: new `internal/recovery/loss/`, new `internal/journal/record/normal_loss*.go`, new `internal/admin/loss_codec.go`.
- Verify: R08 sim (A disk plus B RAM lost before persistence). It blocks with no automatic route, and proceeds only after approval; preserved copies stay byte-identical.

### 2.7 8r3: retention and checkpoint resync

**RC18 — Release/anchor codec and anchored-suffix OriginSource**
- Add RC05's release and anchor kinds.
- `OriginSource` and replica copies open from an anchored base (first retained sequence, previous hash, release ref) instead of requiring 1..N (`origin_source.go:258-301`, `receiver.go:263`); the cursor starts from the base.
- Deps: RC05. **Gate: pre-zq3.**
- Touches: new `internal/journal/record/normal_retention*.go`, `internal/journal/segment/` (new `origin_source_anchor.go`, plus a hook in `discover`).
- Verify: golden vectors and fuzz; open-after-trim tests; an unanchored gap is still refused.

**RC19 — Retention lease calculator and reporting (sim D05)**
- New package `internal/retention`, a pure calculator. Retention is the union of:
  - origin source-release obligations;
  - replica durable checkpoints, through `delivery.Derive`;
  - catch-up and transfer pins;
  - recovery holds, through an interface;
  - home, transaction, result, snapshot, backup and PITR pins;
  - plus a safety window.
- Missing progress counts as unknown and blocks.
- Reports oldest retained position and age, bytes awaiting each replica (`Lag.BytesBehind`), reclaimable bytes and blocked reasons; emits an admission backpressure signal (`Journal-storage.md:88-113`).
- Deps: none; the rules are already decided. **Gate: pre-zq3.**
- Touches: new `internal/retention/`.
- Verify: unit tests for every blocking category. D05 sim: slow async disk, a full queue and reserve exhaustion give backpressure, no dropped update and bounded RAM.

**RC20 — Delivery base awareness and v3 trim executor**
- `Derive` and `Sender` accept a retained base, so a trimmed prefix is not reported as HOLE or CONFLICT (`obligations.go:368-376`, `:552-553`; `sender.go:241-269`). UNAVAILABLE comes from the RC05 holder-survey input.
- `retention.Trim` deletes whole sealed instances only, under a fresh lease, with reclaim intent and an ordered unlink plus directory sync (`Checkpoints.md:87-100`).
- `fsservice` keeps its genesis-only no-trim rule.
- Deps: RC18, RC19. **Gate: pre-zq3.**
- Touches: `internal/replication/delivery/` (new `base.go`, plus hooks), new `internal/retention/trim.go`.
- Verify: an offline async replica blocks deletion (8r3 Verify, first half); crash tests at every trim boundary; lag after a trim stays CURRENT or BEHIND, never CONFLICT.

**RC21 — Resync policy transition and resumable staging (sim D04)**
- A recorded transition BEHIND → RESYNC_REQUIRED → STAGING → REPLAYING → CURRENT.
- Chunked, resumable staging into `replica-gated-v3`, verified against an RC22 manifest, promoted atomically, then the suffix is replayed through the receiver. Nothing is exposed partially. This replaces the single-blob `StageGatedBase`.
- Deps: RC18, RC22. **Gate: pre-zq3.**
- Touches: `internal/replication/receiver/` (new `resync.go`, `stage.go`), new `internal/replication/simtest/trace_resync_test.go`.
- Verify: D04 sim with repeated interrupts and crashes during staging (8r3 Verify, second half).

**RC22 — All-origin closure checkpoint manifest and verifier**
- Codec and verifier for RC05's closure manifest: origin source cuts, slot-to-fragment mapping, decisions, results, claims and pins (`Checkpoints.md:7-45`).
- Capture comes from a sim committed view. There is no service integration and no semantic compaction.
- Deps: RC05. **Gate: pre-zq3.**
- Touches: new `internal/checkpoint/closure/`, new `internal/journal/record/normal_closure*.go`.
- Verify: golden vectors; a manifest missing an outside-R origin's required fragment is refused (the W2 case, `Checkpoints.md:23-27`).

### 2.8 Post-zq3 wiring (wait for the owner's GO)

| Task | Description | Deps | Touches |
| --- | --- | --- | --- |
| **W1** | Wire the promise store, serving gate and transition controller into `normalnode`, `fsservice` and the daemon. Expose the RC09 Status on the admin socket. | RC13, plus replication split R10/R11/R20–R22 | `internal/normalnode`, `internal/fsservice`, `internal/daemoncli`, `internal/admin/server.go` |
| **W2** | Evidence report and accept-loss command in `daemoncli`/admin, with audit. | W1, RC17 | `internal/daemoncli`, `internal/admin` |
| **W3** | Daemon retention GC and resync. Needs `fsservice` baseline-plus-suffix bootstrap first (`Checkpoints.md:121`, `service.go:564`). | W1, RC20, RC21 | `internal/fsservice`, `internal/normalnode`, `internal/daemoncli` |
| **W4** | Native lab F01/F02/F04/R01–R10/D04/D05 through `tools/lab` and `labrunner/native_scenarios.go`. Disruptive VM windows need explicit approval. | W2, W3 | `internal/labrunner`, `tools/lab`, `docs/lab/results` |

---

## 3. Order for parallel work

Critical path:

> RC02 → RC09 → RC12 → RC13 → RC16 → RC17

with RC01 → RC07 → RC08 joining at RC13, and RC11 joining at RC12. Pull
RC01, RC02 and RC11 forward first.

| Wave | Runs in parallel | Notes |
| --- | --- | --- |
| 1 | RC01, RC02, RC03, RC04, RC05, RC11, RC19 | Seven workers. The specs only touch new Takeover.md sections, so they do not collide; merge them one at a time. RC11 and RC19 need no new spec. |
| 2 | RC06, RC07, RC09, RC10, RC18, RC22 | All in different packages. RC06 needs RC03 and RC04. |
| 3 | RC08, RC12, RC20, RC21 | RC12 is on the critical path. 8r3 (RC20, RC21) runs alongside. |
| 4 | RC13 | Single harness task. Keep it small by building on the existing `simtest` World. |
| 5 | RC14, RC15, RC16 | Separate subpackages and test files. |
| 6 | RC17 | Then W1–W4 after zq3. |

The 8r3 strand (RC05 → RC18/RC19/RC22 → RC20/RC21) is independent of
dr3–gr3 and can be given to separate workers throughout. Of the 26 tasks,
22 are pre-zq3 and only W1–W4 wait for zq3.

---

## 4. Spec gaps that would block implementation

| # | Gap or contradiction | Where | Blocks | Resolved by |
| --- | --- | --- | --- | --- |
| 1 | No all-origin persistence site or graph rule for `TransitionPromise`; the only exact rules are v1 | `Takeover.md:63` vs `:1088-1105`; `Normal-format.md:171-174` | RC07 | RC01 |
| 2 | The v1 controller section is declared normative for all-origin, yet the v1 appendix is declared historical; which step rows apply is unclear | `Takeover.md:255` vs `:816-823`, `:1071-1079` | RC09 | RC02 |
| 3 | The all-origin phases have no sub-step or failpoint list, so "crash at every step" cannot be enumerated | `Takeover.md:60-68`; `Integration-tests.md:48` | RC13 | RC02 |
| 4 | Closure-wide etcd predecessor check is "implementation work"; the API is per volume | `Takeover.md:894-895`; `Coordination.md:106-108` | RC10 | RC02 |
| 5 | `OriginCloseReport` cannot carry a forwarded report; there is no transition-manifest kind ("conceptual") | `Takeover.md:53-56`, `:214-218` | RC11 forwarded input, RC12 | RC02 |
| 6 | Cache-domain fencing has no mechanism; G-08 is open only in code comments; publication to mounted domains is refused | `Replication-protocol.md:463-466`; `sequencer/types.go:31`; `verify/selection.go:119-122` | RC08 cache domains (tests limited to empty domains) | Separate G-08 decision; not in these tasks |
| 7 | The only physical fence covers hfs-test0..2; any other S or domain needs a new policy | `Takeover.md:131-133` | RC08 (sim only), W4 | Owner decision |
| 8 | Architecture says every write needs a synchronous partner, contradicting O+A without B | `Architecture.md:29` vs `:25`; `Replication-protocol.md:33` | RC03, RC14 | RC03 (doc fix) |
| 9 | R01, R04 and R07 use primary/partner/async vocabulary; the matching rules exist only in the historical v1 appendix | `Integration-tests.md:39-45`; `Takeover.md:1176-1212`, `:816-823` | RC14, RC15 | RC03 |
| 10 | Scope of B-loss gating differs: owner-origin only vs everything plus a possible guest restart | `Recovery.md:98` vs `Takeover.md:1185-1192` | RC14 | RC03 |
| 11 | Replacement B from the fixed three vs any admitted node is unspecified | `Takeover.md:1194-1202`; `Replication-protocol.md:41-45` | RC14 | RC03 |
| 12 | fr3 lists only `gz3` as a new prerequisite, but a returning A goes to `WAITING(sequencer-transition)`, which is er3 | `task-reconciliation.md:36`; `Recovery.md:102` | Tracker deps | Tracker already lists er3 for fr3; keep it |
| 13 | No accept-loss command exists, and the admin spec forbids loss hooks | `Administration.md:174`; `Takeover.md:1245-1248` | RC17, W2 | RC04 |
| 14 | Normal-mode recovery generation vs emergency generation; `RequestID` carries no generation, so loss activation is "unsupported and gated" (qw3) | `Emergency.md:92-95`, `:133-144`, `:400-404`; `Takeover.md:866-883` | RC17 | RC04, plus `qw3` |
| 15 | "Loss namespace" wording in the gr3 scope is an emergency concept that normal3 does not reinterpret | `task-reconciliation.md:37`; `Normal-format.md:12`, `:190` | RC17 | RC04 |
| 16 | "Reported shutdown or reboot is not proof", but no exclusion route after a cold reboot is defined | `Takeover.md:1228-1229` | RC16 | RC04 |
| 17 | No evidence-report schema | `Recovery.md:152-157`; `Takeover.md:1238-1243` | RC16 | RC04 |
| 18 | Every v3 stream must be contiguous from sequence 1; "until 8r3 defines release" no prefix may go | `Normal-format.md:215-216`; `Replication-protocol.md:736-738`; `origin_source.go:258-301` | RC18, RC20 | RC05 |
| 19 | The all-origin closure checkpoint has no field layout | `Checkpoints.md:19-27` | RC21, RC22 | RC05 |
| 20 | "Slowest assigned replica" reads as a minimum over replicas, but the same line says replica progress cannot release an outside origin | `Journal-storage.md:102` | RC19 | RC05 |
| 21 | The v1 `Grant` has no fields for origin, home, transaction or result pins; the comment assumes single-node | `checkpoint.go:73-90`; `Checkpoints.md:80-85` | RC19, RC20 | RC05 |
| 22 | UNAVAILABLE needs a holder survey that is not specified | `obligations.go:86`; `Journal-storage.md:113` | RC19, RC20 | RC05 |
| 23 | Archives keep every prefix frame within the apply limits and there is no semantic compaction, which bounds any D05 "long outage" claim | `Checkpoints.md:148-161` | RC19 claims | Note only; out of scope |
| 24 | `fsservice` is genesis-only and cannot survive a trim | `Checkpoints.md:121`; `service.go:564`; `journal_index.go:159-161` | W3 | Post-zq3 bootstrap work |
| 25 | Stale text: "Until R02 lands … `WAITING(codec-3.1)`", but kinds 14–15 are implemented | `Takeover.md:690-692` | Nothing (cleanup) | Any spec task touching Takeover.md |
| 26 | No AllOrigin model of a returning owner after activation, restart order or loss generation; the `Staged` seed is incomplete | `AllOrigin.tla:572`; `AllOrigin-results.md:53`; `Takeover.md:195-199` | Model evidence for fr3/gr3 | RC06 |
| 27 | F01, F02, F04, R01–R10, D04 and D05 have no simulator definition | `docs/spec/Simulation.md` (absent); `Integration-tests.md:39-58` | All sim Verify items | RC01–RC05 (each defines its own) |
| 28 | The ID collision (R01–R22 work items vs R01–R10 scenarios) is a source of confusion in docs and commits | `README.md`; `Integration-tests.md` | Nothing | New tasks use `RC`/`W` |

---

*Report-only. No code, spec, tracker or lab state was changed. The README was
not updated, because the brief asked for `REPORT.md` to be committed alone.*

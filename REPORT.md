# Pre-zq3 split: hr3, or3, qr3, lz3, lv3, 8w3, 9w3, ur3

Planning report only. No code or spec was changed. Written 2026-12-13 against
`main` at `38656f5`, on host `vm`.

Rule used (from the task brief): a part is **pre-zq3** if it is a spec, a type,
a wire codec, a pure state machine, a TLA or sim model, or a sim/unit test in a
new or existing `internal/` package, and touches nothing in `internal/fsservice`,
`internal/normalnode` or `internal/daemoncli`. A part is **post-zq3** if it
changes fsservice's mutation path, the daemon's behaviour, or runs in the lab.

Task IDs: `SN01`–`SN26` plus one shared prerequisite, `X01`. `W5`–`W11`
continue the existing `W1`–`W4` wiring series and are all post-zq3.

---

## 1. What exists today

### hr3: simulator suites for R01–R10 and F01–F05

All existing suites use the seed set `{1,2,3,5,8,13,21,34}`
(`internal/replication/simtest/helpers_test.go:15`). In every world NodeA is
the sequencer (`world.go:25-34`), and each world has exactly one volume
(`world.go:78`). Faults run over an in-process seeded bus with Drop, Hold and
Duplicate (`bus.go:13-25,113`), not over `sim.Network` sockets (`doc.go:35-37`).

| Family | Covered today | What is missing for hr3 |
|---|---|---|
| R01 | `simtest/trace_promotion_test.go:488` (owner-origin, 3 classes × 8 seeds), `:576` (remote W) | Role rotation; owner and W slots interleaved in one world (Simulation.md:637) |
| R02 | Partly. `trace_uncertain_test.go:143,174`; R10 classes `published`/`replied` | "Kill before local sync", "after one branch", lost reply with same-ID retry; A restarting between phases is deferred (`simtest/doc.go:49-60`) |
| R03 | Partly. `trace_owner_test.go:20,123` (B loses RAM, late receipt) | Backfill-to-ready. Blocked on RC02b `I6`–`I10`, which no merged part implements (Simulation.md:514-517) |
| R04 | `trace_promotion_test.go:602` (6 classes × 8 seeds) | Role rotation |
| R05 | **None.** Only the sender sim `replication/delivery/sender_sim_test.go` exists | The whole suite |
| R06 | `trace_promotion_test.go:696`, but as three separate worlds | One world with three closures on different A sharing one VM fault (Simulation.md:639-642) |
| R07 | `trace_rejoin_test.go:429-515` | Successor post-activation catch-up, which waits for W1 (Simulation.md:654-659) |
| R08 | `recovery/loss/r08_*_test.go`, pure 3-node fixtures | A run in the simtest world (Simulation.md:824-827) |
| R09 | `trace_fullrestart_test.go:45-181` (120 orders); `recovery/fullrestart/*_test.go` | Nothing (the only suite that rotates roles and orders) |
| R10 | `trace_transition_test.go:54-195` (104 controller + 76 participant failpoints) | Concurrent in-flight origins (Simulation.md:535-541); PARTNER coverage |
| F01 | `trace_fence_test.go:135-200`, including F01-J with two closures | The successor is a copy of A's view (`simtest/fence.go:38-42`) |
| F02 | `trace_fence_test.go:260-343` | Pause is a flag (`fence.go:45-46`) |
| F03 | **None** (lab definition only, `labrunner/native_scenarios.go:75-83`) | The whole suite |
| F04 | `trace_fence_test.go:398-487` | Leader loss is harness glue (`fence.go:49-70`) |
| F05 | **None** (the lab marks it unsupported, `native_scenarios.go:106-108`) | The whole suite |

Infrastructure that already exists:

- **Coord fake:** `coord/memory.go:66` `SetQuorum`, `:92` per-client
  `SetPartition` (an etcd-only partition), `:104` `LoseNextCommitReply`.
- **Network:** `sim.Network` has per-link partition, loss, duplicate, delay
  and `Pause` (`sim/network.go:20-27,107,116`).
- **Oracles:** `CheckConcurrentHistory` (`sim/concurrent_check.go:31`, spec
  Simulation.md:194-342) and the serial `CheckHistory`.
- **Generators and minimisers:** `GenerateConcurrentPlan` and
  `MinimizeConcurrentTrace` (`sim/concurrent_history.go:243`) exist but are
  **unused outside `internal/sim`**.
- **No random-fault runner for R/F.** `sim/random.go` is a byte source only.
  Mage has `SimHistory` and `SimTransactions` (`mage_sim.go`) but no simtest or
  fault target.
- **CI:** `.github/workflows/ci.yml:6-9` runs `go test ./...` only on
  `workflow_dispatch` and on pushes to `codex/linux-fuse-ci-20261029`. It does
  not run on `main` or `claude/*`.

**Verify status:** "all suites pass" holds for the suites that exist. The
coverage is 10 of 15 families, with no role rotation and no three-primary
world. "CI runs the deterministic set" is true only on that one CI branch.
"Random run documented with seeds" is not done.

### or3: snapshot barrier and restore

**Specs** (substantial, from gz3):

- `docs/Snapshots-and-restore.md`:
  - recovery set: :12-25
  - pin before capture: :27-36
  - release record: :38-45
  - recursive snapshot is "only one component": :50-57
  - restore into gated resources: :67-74
  - stale-replica repair: :76-83
  - rollback as a new generation: :85-92
- `docs/spec/Backup-policy.md`:
  - barrier procedure: :61-81
  - manifest inventory: :108-118
  - allowlist and pin record: :177-197
  - isolated restore: :255-303
- `docs/spec/Checkpoints.md:422-424`: E4 categories `SNAPSHOT`, `BACKUP`,
  `RECOVERY`.
- `docs/spec/Takeover.md:1541-1553`: the L2 `registry-rollback` rule.
- `spec/tla/Coordination.tla:139-143`: `Restore`, with five restore cfgs.

**Code that covers or3 items:**

| or3 item | Where |
|---|---|
| Stale replica catches up | `internal/recovery/rejoin` |
| Whole-volume rollback as a new generation | `internal/recovery/loss` (kind 19, `HoldRegistryRollback`, `machine.go:24`) |
| Snapshot/backup/PITR pins | `retention/types.go:20-22` |
| Closure manifest verify and capture | `internal/checkpoint/closure` |
| Restore baseline offered in evidence | `recovery/evidence`, `admin/evidence_codec.go:211,581` |

**Absent:** a barrier request/release machine, an external hold-ack codec, a
recovery-set (dataset/GUID/snapshot) inventory manifest, the
backup-ownership/release record, a restore-before-serve validator, and any S01
or S02 sim. `docs/spec/Administration.md:3-7` explicitly refuses snapshot
restoration.

### qr3: metrics, health and alerts

There is **no metrics, `/metrics`, histogram or Prometheus code** in `internal/`.
`prometheus/client_golang v1.20.5` is in go.mod only as an indirect dependency
of etcd.

Inputs that already exist:

- `recovery.Status.Readiness()` returns Alive, RecoveryReady and ServingReady
  (`recovery/phase.go:62-100`). This covers the Recovery.md:34-42
  three-condition semantics.
- `retention.Report`, `StreamReport` and `Backpressure`
  (`retention/types.go:127-205`).
- `delivery.Lag` (`replication/delivery/obligations.go:126-141`).
- `recovery.Report`.
- `admin.Status` (`admin/types.go:35-64`).

No request-count counters exist (Preferred-owner.md:16-75 is unimplemented).

### lz3: preferred-owner placement

**Spec:** `docs/spec/Preferred-owner.md` is complete and marked Unimplemented
(:3):

- counting: :16-62
- summaries: :64-75
- decision defaults: :81-89
- eligibility: :106-121
- five-phase handoff: :123-179
- crash rules: :181-197

**Model:** `spec/tla/PreferredOwner.tla` passes 10 safety profiles, 16
negative mutations and 6 witnesses (`PreferredOwner-results.md:121-170`).
Counting, policy and handoff are modelled as three separate components with no
composition claim (:11).

**Go:** there is no counter, policy or handoff code. Two pieces are reusable:

- `replication/memory/release.go:53-87` `Recipient.Transfer`: protected
  M-obligation handoff.
- `recovery/transition`: the intent/complete/resume controller pattern.

Nothing exports or imports the sequencer RAM view, the in-flight frontier, or
claims and results.

### lv3: fencing on isolated test targets

**Policy:** `docs/spec/Takeover.md:3227-3302` approves only
`native-vm-stop-v1`:

- targets `hfs-test0..2`
- ACPI stop
- 120 s total, 10 s per RPC, 3 attempts
- tombstone before the stop
- Ed25519 attestation
- collateral enumeration

Two prerequisites are still open:

- lv3 must pin the mechanism UUID, the codec/verifier version and the allowlist
  digest (Takeover.md:3259-3263).
- Form 2 exists in prose only (`Emergency-format.md:420-453`).

**Go:**

- `internal/recovery/fence` (RC08) is the domain-close machine and
  `ServingGate`. It consumes an `Attestation` through a `Verifier` interface
  (`domain.go:98-122`).
- The journal FENCE record already carries mechanism and attestation
  (`journal/record/payload.go:261-268`).
- **There is no broker, executor, allowlist, request/attestation codec, Ed25519
  verifier, `LaunchEvidence` or `coverage_form` anywhere in Go.**

### 8w3: cross-volume transactions

**Spec:**

- `docs/spec/Transactions.md` (hz3) defines the API (:64-180), shared homes
  (:187-280), records (:349-359) and the state machine (:363-402). Its status
  is Unimplemented (:3), and it has **no byte schema**: ":349 encoding remains
  the journal spec's responsibility".
- `docs/spec/Normal-format.md:200-209` hands the schema back to 8w3 and
  reserves no kind numbers.

**Code:**

- `internal/transactions` (6w3, 35 tests) and `internal/sim/transaction_*`
  (7w3, 18 tests, `mage simTransactions`) are a **legacy fixed-owner/ballot
  engine on v1 record kinds 16–55** (`transactions/README.md:3-7`).
  Transactions.md:597 forbids feeding these records through v1's common-owner
  ledger unchanged.
- `internal/fsapi/transaction*.go` already defines `TransactionService`
  (`transaction_service.go:71-77`), the canonical request (golden test at
  `transaction_test.go:196`) and the outcomes.
- The normal3 grant path rejects transactions and foreign homes on purpose:
  - `journal/record/normal_validate.go:135-139`
  - `normal_closure.go:67-68` rejects "closure decisions before 8w3"
- `internal/normalpublic` (g04) handles single-volume claims only
  (Public-claims.md:39-40).

**Model:** `spec/tla/OriginTransactions.tla` covers one transaction plus one
ordinary request with W outside placement. Joins, splits, retirement, mmap and
disk loss are not explored (`OriginTransactions-results.md:55-94`).

### 9w3: native multi-mount conformance

`internal/behavior` (the vq3 portable runner) is single-target
(`docs/Portable-behavior.md:3-5`). Multi-mount process identity is not
implemented (`docs/spec/FUSE-adapter.md:24-30`). There is no transaction
conformance code.

### ur3: CSI spec

**`docs/spec/CSI.md` does not exist.** The inputs it would draw on do exist:

- the gv3 fixture mapping (`docs/Canary-volumes.md`, P1–P4 mapped to 7 volumes,
  P2 multi-volume at :165)
- K01–K05 (`docs/Deployment-tests.md:52-56`)
- host API authentication (`docs/Security.md:75`)
- ServingReady as the only publish signal (Takeover.md:264)

`docs/Kubernetes-and-migration.md:9,11,15-19` still describes publication as
moving ownership to the destination, which contradicts the all-origin model.

---

## 2. The split

All 27 parts below (`X01`, `SN01`–`SN26`) are pre-zq3 unless marked. The
wiring parts are listed separately as `W5`–`W11`.

### Dependency graph

```mermaid
graph LR
  X01[X01 kind ranges + retention category map]

  subgraph hr3
    SN01[SN01 sim spec R02 R03 R05 F03 F05 + matrix]
    SN02[SN02 simtest roles + 3 closures]
    SN03[SN03 R02/R03 suites]
    SN04[SN04 RC02b PARTNER I6-I10]
    SN05[SN05 R05 suite]
    SN06[SN06 F03 + F05 suites]
    SN07[SN07 random-fault runner + mage + CI]
  end
  SN01-->SN03 & SN05 & SN06
  SN02-->SN03 & SN05 & SN06 & SN07
  SN04-->SN03

  subgraph or3
    SN08[SN08 barrier/hold/restore spec]
    SN09[SN09 codecs + barrier machine]
    SN10[SN10 restore validator + S01 sim]
    SN11[SN11 S02 sim]
  end
  X01-->SN09
  SN08-->SN09-->SN10
  SN08-->SN11

  subgraph qr3
    SN12[SN12 observability spec - Paul decides listener]
    SN13[SN13 collectors + exposition + alert rules]
  end
  SN12-->SN13
  SN15-->SN13

  subgraph lz3
    SN14[SN14 placement wire spec + D9/D10]
    SN15[SN15 counters + summaries + policy]
    SN16[SN16 sequencer view export/import]
    SN17[SN17 handoff controller + sim]
  end
  X01-->SN14
  SN14-->SN15 & SN16
  SN15 & SN16 & SN02-->SN17

  subgraph lv3
    SN18[SN18 fence formats + codec + verifier]
    SN19[SN19 broker machine, fake executor]
  end
  SN18-->SN19

  subgraph 8w3
    SN20[SN20 hz3 byte schemas + engine decision]
    SN21[SN21 normal3 txn codec + graph]
    SN22[SN22 normalpublic cross-volume]
    SN23[SN23 all-origin txn phase machine + sim]
    SN24[SN24 txn closure takeover + pins]
  end
  X01-->SN20-->SN21 & SN22
  SN21 & SN22 & SN02-->SN23-->SN24
  X01-->SN24

  subgraph 9w3
    SN25[SN25 multi-mount conformance suite + oracle + lab plan]
  end
  SN20-->SN25

  subgraph ur3
    SN26[SN26 CSI.md draft + Paul decisions]
  end
  SN18-->SN26
```

### Shared prerequisite

**X01: Reserve normal3 kind ranges and map the retention categories.** Gate: pre-zq3.

- Normal-format.md:86-102 closes kinds 1–13. Kinds 14–19 and 32–33 are in use,
  and nothing is reserved for transactions, placement or snapshots
  (Normal-format.md:200-209).
- Add a kind-registry table that reserves ranges for 8w3, lz3 and or3, so that
  SN14, SN20 and SN08 can allocate in parallel without colliding.
- Add an explicit `retention.Category` to wire-E4 mapping. Today
  `retention/types.go:11-32` (13 values: Transfer, PITR, Inventory, Window)
  differs from E4 (Checkpoints.md:407-427 and
  `record/normal_closure_types.go:20-31`: Checkpoint, Membership, Home=4,
  Transaction=5).

Details:

- **Deps:** none.
- **Touches:** `docs/spec/Normal-format.md` (one new table),
  `internal/retention/category_map.go` (new) plus a test.
- **Verify:** a table test that every E4 tag maps to exactly one category and
  back, with unknown tags refused. `go test ./internal/retention`.

### hr3: simulator suites

**SN01: Simulation.md sections for R02, R03, R05, F03 and F05, the role matrix and the random runner.** Gate: pre-zq3, spec only.

- Simulation.md has no section for R02, R03, R05, F03 or F05.
- Write step lists in the style of :344-475, mapping each row of
  Integration-tests.md:40,41,43,51,53 to faults and oracle claims.
- Define the role-rotation and three-primary matrix required by
  Integration-tests.md:35.
- Define the random runner's seed record and minimised-history artefact
  (Integration-tests.md:90).
- Respect review D5 (`docs/reviews/20261030-multiwriter-review.md:105`):
  rotating primaries does not substitute for concurrent same-volume origins.

Details:

- **Deps:** none.
- **Touches:** `docs/spec/Simulation.md`.
- **Verify:** sub-agent review against Integration-tests.md rows and `simtest/doc.go`.

**SN02: Generalise the simtest world: rotatable roles and several closures on shared nodes.** Gate: pre-zq3.

- `world.go:25-34,78` hard-codes NodeA as sequencer and a single volume.
- Parameterise A, B and C per closure. Let one world host three closures
  (different A, shared `sim.Node`s, shared disks and bus) so that one VM fault
  hits all three.
- Port R01, R04 and R06 to iterate every node in every role. R06 becomes one
  world (closes Simulation.md:639-642).
- Existing tests keep passing unchanged at the default rotation.

Details:

- **Deps:** none.
- **Touches:** `internal/replication/simtest/{world,owner,sequencer,origin,helpers_test}.go`,
  `trace_promotion_test.go`.
- **Verify:** `go test ./internal/replication/simtest` with all 8 seeds × 3
  rotations for R01, R04 and R06, and a single-world R06 passing
  `CheckConcurrentHistory`.

**SN03: R02 and R03 suites.** Gate: pre-zq3.

- **R02:** kill A before O's local sync, after only one of (O durable, M
  accept), and after a lost reply with same-ID retry. Closes the deferred items
  in `simtest/doc.go:49-60` and the PUBLISHED-replay liveness gap at
  `trace_uncertain_test.go:168-173`, using the R19 machine (`internal/recovery`).
- **R03:** restart B with RAM cleared while A is healthy. B rejoins RECOVERING,
  A backfills, and no progress is credited to B's old incarnation.

Details:

- **Deps:** SN01, SN02, SN04 (for R03 backfill-to-ready).
- **Touches:** new `simtest/trace_r02_test.go`, `trace_r03_test.go`, and
  harness glue in `simtest/intent.go`.
- **Verify:** 8 seeds × all rotations pass `CheckConcurrentHistory`, plus a
  negative history (duplicate append or early success) that the oracle refutes.

**SN04: RC02b PARTNER steps `I6`–`I10` in the transition controller.** Gate: pre-zq3.

- Takeover.md's RC02 addendum (README task 305) specifies `I6`–`I10` (codes
  102–106).
- Simulation.md:514-517 says these are unimplemented, PARTNER stays at
  `WAITING(partner-steps)`, and crash coverage is owed.
- No merged recovery-split part implements them.
- Add the actions to `recovery/transition`, withdraw the hold, and extend the
  R10 harness to PARTNER at every new failpoint.

Details:

- **Deps:** none.
- **Touches:** `internal/recovery/transition/*`,
  `simtest/transition.go`, `trace_transition_test.go`.
- **Verify:** a crash at each new controller failpoint resumes the same attempt
  without repeating an effect; R10 PARTNER passes the oracle.

**SN05: R05 suite: async replica disconnected through sustained writes and an owner change.** Gate: pre-zq3.

- Compose `delivery.Sender`, `receiver`, `retention.Calculate` and
  `promotion` in one world.
- Partition C, write continuously, crash A, then promote A' (or perform a
  cooperative handoff once SN17 exists).
- Check that A' re-derives C's obligations from journals plus checkpoints
  (`delivery.Derive`) and that C converges after reconnect or resync (D04
  machinery).

Details:

- **Deps:** SN01, SN02.
- **Touches:** new `simtest/trace_r05_test.go` and `simtest/delivery.go`.
- **Verify:** zero lag at the end, no frame lost (compared against an external
  record), and a negative case where the new owner drops the obligations is
  refuted.

**SN06: F03 and F05 coordination-fault suites.** Gate: pre-zq3.

- **F03:** `MemoryClient.SetPartition` on the old A only (etcd-only
  partition), then bus Drop on replication links only. Authority and data
  readiness must be enforced independently through the `ServingGate`
  (`recovery/fence`) and the promise floor (`authz.SetPromiseFloor`).
- **F05:** race RC10 reservations (`coord` `Reserve`/`Activate`) between a
  promotion, a B replacement (`promotion`), an origin relocation, and a
  fourth-node admission through a new registry generation (`cluster/registry.go`).
  Exactly one configuration may win, and no unauthorised pair may form.

Details:

- **Deps:** SN01, SN02.
- **Touches:** new `simtest/trace_f03_test.go`, `trace_f05_test.go`,
  `simtest/coordfault.go`. Uses `coord/memory.go` as is; a leader-loss state
  is added only if needed (today it is `fence.go:56-70` glue).
- **Verify:** 8 seeds × rotations pass; negatives (activation on etcd alone;
  two winners) are refuted.

**SN07: Bounded random-fault runner, mage targets and CI hook.** Gate: pre-zq3.

- A seeded runner over the SN02 world that draws faults (crash, pause, Drop,
  Hold/delay, Duplicate, lost reply, coord partition or quorum loss, disk loss)
  with `GenerateConcurrentPlan`.
- It records seed, plan and verdict as JSON under a run-owned output
  directory, and shrinks failures with `MinimizeConcurrentTrace`
  (`sim/concurrent_history.go:243`).
- Mage gets two targets: `SimFaults` (bounded random) and `SimSuites`
  (deterministic R/F set).
- CI runs `SimSuites`. Changing the trigger branch is an owner decision; see
  Gap 1.

Details:

- **Deps:** SN02. Each later suite registers with the runner as it lands.
- **Touches:** new `simtest/random.go`, `random_test.go`, `mage_sim.go`, and
  (pending the owner's answer) `.github/workflows/ci.yml`.
- **Verify:** `mage simSuites` passes. `mage simFaults` with a fixed seed
  reproduces byte-identical JSON. A planted bug yields a minimised history no
  longer than the original.

### or3: snapshot barrier and restore

**SN08: Barrier, hold and restore protocol spec.** Gate: pre-zq3, spec only.

- Define:
  - the admin barrier operations (request, status, release) with deadlines
    and restart semantics
  - the external hold-acknowledgement record (dataset, GUID, snapshot, hash)
  - the recovery-set inventory manifest
  - the backup-ownership/release record (Snapshots-and-restore.md:27-45,
    Backup-policy.md:61-118, 177-197)
- Resolve the recursive-parent contradiction (Gap 5).
- Give the dataset allowlist a schema (Gap 6).
- Reserve, but do not admit, the admin ops in Administration.md (:3-7 refuses
  them today).
- Set bounded defaults or mark them as owner decisions (Backup-policy.md:83).

Details:

- **Deps:** X01 (kind range, if a stream record is needed).
- **Touches:** `docs/Snapshots-and-restore.md`, `docs/spec/Backup-policy.md`,
  `docs/spec/Administration.md`, `docs/Journal-storage.md:117-133`.
- **Verify:** sub-agent review. The S01 and S02 step lists are written into
  Simulation.md.

**SN09: Snapshot codecs and the restart-recoverable barrier machine.** Gate: pre-zq3.

- New package `internal/snapshot` with codecs (golden vectors) for the barrier
  record, hold-ack, inventory manifest and release record.
- `snapshot/barrier` steps: gate, then a durable closure cut via
  `checkpoint/closure.Capture`, then pin (`retention.CategorySnapshot`), then
  await hold-acks under a deadline, then verify all components, then seal and
  release.
- A timeout never releases. An interrupted set stays pinned.
- Crash-tested on `vfs.Simulator`.

Details:

- **Deps:** SN08, X01.
- **Touches:** `internal/snapshot/**` (new), `internal/admin/snapshot_codec.go`
  (new, codec only, no server change).
- **Verify:** a crash at every step boundary resumes without a second capture
  or an early release; a missing hold-ack keeps the pins.

**SN10: Restore validator and S01 sim.** Gate: pre-zq3.

- `snapshot/restore` verifies an inventory manifest against restored
  components (closure verify, `segment.InspectOriginSource`, hashes) into new
  gated resources before anything is offered.
- It classifies the result:
  - a stale single replica goes to the `recovery/rejoin` catch-up route
  - an intentional whole-closure rollback goes to the `recovery/loss`
    new-generation route
- A live sibling rolled back beneath the daemon must be refused
  (Journal-storage.md:131).

Details:

- **Deps:** SN09.
- **Touches:** `internal/snapshot/restore/*` (new), new
  `simtest/trace_s01_test.go`.
- **Verify:** S01 sim. The old replica catches up to current; the rollback
  shows no replay of the later suffix (oracle) and the old IDs are refused.
  Negative cases: a missing component, and a mismatched GUID.

**SN11: S02 sim: restoring an etcd snapshot older than the storage epochs.** Gate: pre-zq3.

- Restore the coord memory backend to an older revision while the old members
  remain.
- Check that L2 `registry-rollback` refuses (Takeover.md:1541-1553), that a
  new generation is required, and that stale clients are refused by the
  promise floor and by `authz`.
- Defining "invalidate stale clients" concretely is part of SN08 (Gap 7).

Details:

- **Deps:** SN08.
- **Touches:** `internal/coord/memory.go` (a test-only revision-restore hook),
  new `simtest/trace_s02_test.go`.
- **Verify:** no reuse of old authority across 8 seeds; a negative (reusing
  the old epoch) is refuted.

### qr3: metrics, health and alerts

**SN12: Observability spec (decision gate).** Gate: pre-zq3, spec only.

New `docs/spec/Observability.md` covering:

- metric names, units and labels with a cardinality bound per label
  (volume ≤ configured, host ∈ S)
- the five frontiers (receipt, durable, commit, logical-visible, disk-applied)
  plus origin durable sources (task annotation; Administration.md:132-155
  lacks them)
- Journal-storage.md:113 mapped to alert rules
- liveness, recovery-readiness and serving-readiness mapped to
  `recovery.Status.Readiness`
- original request counts by host and volume (from SN15)
- the D10 thin placement counters

The listener choice (restricted HTTP versus an admin-socket exporter) is the
owner's decision (Gap 10).

Details:

- **Deps:** none (the counter names from SN14 can be folded in later).
- **Touches:** `docs/spec/Observability.md` (new), `docs/Performance.md`
  cross-references.
- **Verify:** sub-agent review; the owner's answer is recorded.

**SN13: Pure metric collectors, exposition and alert rules.** Gate: pre-zq3; nothing is served.

- `internal/metrics` derives samples from `retention.Report`, `delivery.Lag`,
  `recovery.Status`, `admin.Status` and the SN15 summaries.
- Cardinality is bounded, with an overflow counter.
- A text exposition encoder (hand-written, or `client_golang` as a direct
  dependency if SN12 picks it).
- An alert rule file at `docs/ops/alerts/homelabfs.rules.yml`. Installing it
  into f3s Prometheus is not part of this task.

Details:

- **Deps:** SN12, SN15 (for the request counters; the rest can land first).
- **Touches:** `internal/metrics/**` (new), `docs/ops/alerts/` (new), `go.mod`
  if needed.
- **Verify:** unit tests (golden exposition, cardinality cap);
  `promtool check rules` and `promtool test rules` if promtool is available,
  otherwise a YAML schema test.

### lz3: preferred-owner placement and handoff

**SN14: Placement wire spec, with D9/D10 pinned.** Gate: pre-zq3, spec only.

- Give canonical encodings for the authenticated one-minute summary
  (Preferred-owner.md:64-72), the control-root attempt record, and the
  transfer messages (projection, in-flight/unknown slots, claims, results,
  pins: :151-164) in X01's range.
- Pin numeric dedup and credit bounds (:57-62) and the bucket clock tolerance
  (:72).
- Define "verified continuous counters" (:69).
- Name D9 (policy) and D10 (handoff acceptance) in the spec. Today they exist
  only in `docs/reviews/20261030-task-reconciliation.md:50,54,63`.

Details:

- **Deps:** X01.
- **Touches:** `docs/spec/Preferred-owner.md`, `docs/spec/Normal-format.md`
  (its own reserved section only).
- **Verify:** sub-agent review; any TLA model deltas are noted (none are
  expected).

**SN15: Request counters, summaries and the decision policy.** Gate: pre-zq3.

- `internal/placement/count`: identity dedup (domain incarnation, serial),
  1-minute buckets over a 5-minute window, participant vectors with
  union-based closure totals, explicit credits, and an incomplete flag on
  overflow.
- Summary builder and codec, with replay, old-incarnation and future
  rejection.
- `internal/placement/policy`: the pure decision rule with the
  Preferred-owner.md:81-89 defaults, complete-summary requirement (:91-101),
  tie keeps the current owner (:105), eligibility (:106-113), outside-R
  report-only (:115-121), tenure, cooldown and 3 confirming rounds.
- These counters are also qr3's D10 thin placement counters.

Details:

- **Deps:** SN14.
- **Touches:** `internal/placement/{count,policy}/**` (new).
- **Verify:** deterministic tables for a demand shift, a pod-origin change,
  noise, stale or replayed summaries, a reporter restart, ties and an
  ineligible winner. A fuzz test on the summary codec.

**SN16: Export and import of the sequencer RAM view and in-flight frontier.** Gate: pre-zq3.

- `replication/sequencer` gains an export of the committed projection, the
  issued and unknown slots and the claim/result tables.
- It gains an import at A' that verifies against the SN14 transfer schema.
- `memory.Recipient.Transfer` (`release.go:53-87`) gets the protected-transfer
  verifier for these items.

Details:

- **Deps:** SN14.
- **Touches:** `internal/replication/sequencer/transfer*.go` (new),
  `internal/replication/memory/release.go`.
- **Verify:** round-trip tests. An import with a missing claim or result is
  refused. Old A's RAM is released only after owned acceptance.

**SN17: Five-phase handoff controller and sim.** Gate: pre-zq3.

- `internal/placement/handoff` implements Preferred-owner.md:123-179 phases
  1–5, using the `recovery/transition` pattern (intent before effect, same
  attempt ID on retry), with RC10 reservation and the fence domain close.
- A lost transfer blocks reopening and falls back to crash recovery (:181-197).
- Old A becomes an ordinary origin. No VM stop, no revocation of healthy
  origins, no replica-set change.
- simtest suite: A→C handoff with W writing throughout, with crashes at every
  step and an interrupted transfer.

Details:

- **Deps:** SN15, SN16, SN02.
- **Touches:** `internal/placement/handoff/**` (new), new
  `simtest/trace_handoff_test.go`.
- **Verify:** `CheckConcurrentHistory` across 8 seeds × crash points; the
  negatives from `PreferredOwner` Negative* cfgs (interrupted reopen, stale
  frontier) are refuted.

### lv3: fencing restricted to isolated test targets

**SN18: Pin fence artefact formats and implement codec and verifier.** Gate: pre-zq3.

- Spec addendum in Takeover.md appendix (:3259-3263): the
  `native-vm-stop-v1` mechanism UUID, form-1 request and attestation byte
  layouts, the form-2 codec 2.0 layout (Emergency-format.md:420-453), the
  allowlist file format and digest, and the broker's durable store layout.
- Code: `internal/fencebroker/codec` with golden vectors, an Ed25519
  attestation verifier implementing `recovery/fence.Verifier`
  (`domain.go:98-122`), and fail-closed handling of unknown form, version or
  UUID.

Details:

- **Deps:** none.
- **Touches:** `docs/spec/Takeover.md` (appendix only),
  `docs/spec/Emergency-format.md` (form-2 bytes), `internal/fencebroker/codec/**`
  (new).
- **Verify:** golden vectors, fuzz, a wrong key, a wrong target digest, and a
  form-2 attestation offered as form 1 refused.

**SN19: Broker state machine with a fake executor.** Gate: pre-zq3. The real SSH executor is W9.

- `internal/fencebroker`: exact allowlisted identities (`hfs-test0..2` only).
- Production and shared live-canary targets are refused
  (Takeover.md:3287-3288).
- Request binding: plan digest, target digest, authority vectors, nonce.
  An identical request resumes; a conflicting one fails.
- A tombstone is synced before the stop.
- Budgets: 120 s total, 10 s per RPC, 3 attempts on the injected clock.
- Positive completion only; otherwise UNKNOWN, which blocks activation.
- Collateral: every volume and role on the VM is enumerated, or the request is
  refused.
- Rejoin inhibition and an audit record.
- The executor is an interface; tests use a fake.

Details:

- **Deps:** SN18.
- **Touches:** `internal/fencebroker/**` (new).
- **Verify:** fake-executor tests for a wrong target, timeout, lost reply,
  duplicate reply, broker restart at every step, and UNKNOWN gating
  `fence.ServingGate`.

### 8w3: cross-volume transactions

**SN20: hz3 byte schemas and the engine decision.** Gate: pre-zq3, spec only.

- Allocate X01-range kinds and give byte layouts for session, claim, bind,
  result and floor, affinity/home/lifetime, and
  BEGIN/PREPARED/DECISION/INSTALL/VIEW_BARRIER/COMPLETE with exact selected
  slots and O-durable/M-retention phase rules (Transactions.md:309-402,
  591-597).
- Keep the semantic phase names apart from the normal acceptance phases
  (Gap 13).
- Extend the public union for cross-volume claims (Public-claims.md:39-40).
- Reconcile anchor retirement (Gap 14).
- Record whether `internal/transactions` is adapted or replaced by a new
  all-origin package (Gap 12). This is an owner or orchestrator decision.

Details:

- **Deps:** X01.
- **Touches:** `docs/spec/Transactions.md`, `docs/spec/Normal-format.md` (its
  own section), `docs/spec/Public-claims.md`.
- **Verify:** sub-agent review; a mapping table from each record to the
  OriginTransactions.tla actions.

**SN21: normal3 transaction codec and graph rules.** Gate: pre-zq3.

- New `journal/record/normal_txn*.go`: codecs with golden vectors and fuzzing,
  plus `VerifyNormalGraph` extensions (acyclic, exact source refs, canonical
  request/result).
- **The grant rejection at `normal_validate.go:135-139` and the
  `normal_closure.go:67` Decisions rejection stay in force**
  (Transactions.md:591). Only the separate typed graph accepts these records.

Details:

- **Deps:** SN20.
- **Touches:** `internal/journal/record/normal_txn*.go` (new),
  `normal_graph.go`.
- **Verify:** golden vectors, fuzz, graph negatives (a cycle, a missing
  PREPARED, a foreign result). `TestNormalRejectsUnsupportedWorkAndAmbiguousStates`
  still passes unchanged.

**SN22: Cross-volume public claims, bindings and participant vectors in `normalpublic`.** Gate: pre-zq3.

- Extend `HFSPUB01` with a versioned minor for cross-volume claims and
  bindings, a participant vector, and an immutable coordinator binding
  (Transactions.md:122-147).
- Ledger retirement floors and protected gaps stay unchanged
  (Public-claims.md:55-83).

Details:

- **Deps:** SN20.
- **Touches:** `internal/normalpublic/**`.
- **Verify:** the existing tests pass, plus new codec and graph tests and a
  same-ID cross-origin retry that keeps an identical result.

**SN23: All-origin transaction phase machine and sim suite.** Gate: pre-zq3.

- New package (per SN20's decision, for example `internal/transactions/origin`)
  that drives the semantic phases on top of the R03–R08 roles: one A
  reservation per closure, O-durable fragments and M retention per phase,
  committed-view barrier, dedup results.
- simtest suite mirroring the OriginTransactions traces: rename against chmod,
  link against write, rename against barrier, cross-origin retry, with W
  outside R.
- Checked by `CheckConcurrentHistory` transaction atomicity.

Details:

- **Deps:** SN21, SN22, SN02.
- **Touches:** new package, `simtest/trace_txn_test.go`, `simtest/txn.go`.
- **Verify:** 8 seeds × rotations pass; Negative* behaviours from
  OriginTransactions are refuted by the oracle.

**SN24: Transaction closure takeover and retention pins.** Gate: pre-zq3.

- Takeover.md:3379-3417 per-slot DECISION recovery in `recovery/selection`
  and `transition` discovery D1 (:2046).
- `checkpoint/closure` accepts `Decisions` only through the typed graph,
  lifting the rule at `normal_closure.go:67` for typed input only.
- `retention` Home, Transaction and Result pins through the X01 mapping
  (Checkpoints.md:420 "until then none may exist").
- R10-style crash sim with a transaction PREPARED but undecided.

Details:

- **Deps:** SN23, X01.
- **Touches:** `internal/recovery/selection`, `internal/recovery/transition`,
  `internal/checkpoint/closure`, `internal/retention`,
  `simtest/trace_txn_recovery_test.go`.
- **Verify:** a crash at every controller failpoint with an in-flight
  transaction keeps atomic visibility, and an immutable result survives a
  retry.

### 9w3: native multi-mount conformance

**SN25: Multi-mount transaction and alias conformance suite (local half) and lab plan.** Gate: pre-zq3 for the suite, the in-process target and the plan; FUSE and VM runs are W8.

- Case set and external anchored-ID/result oracle in a new
  `internal/txconformance`:
  - cross-volume rename of a file, symlink and directory
  - hard-link shared bytes, metadata, locks and open-unlink
  - negatives and permissions
  - duplicates
  - delayed apply
  - closure recovery
  - cache/mmap coherence across restart
- The runner targets `fsapi.TransactionService`. It runs today against an
  in-process fake, and the ordinary cross-mount EXDEV cases run against the
  existing Linux FUSE CI.
- A FreeBSD lab plan and driver skeleton in `tools/lab/` (not executed). No
  9p.

Details:

- **Deps:** SN20 (result and outcome mapping). It does not wait for SN23,
  because it uses a fake.
- **Touches:** `internal/txconformance/**` (new), `tools/lab/native-txn-plan.*`
  (new), `docs/Portable-behavior.md` (cross-reference).
- **Verify:** the suite passes against the fake and fails against a planted
  non-atomic fake; the EXDEV cases pass on the Linux FUSE matrix.

### ur3: CSI spec

**SN26: `docs/spec/CSI.md` draft with options, then the owner's decisions.** Gate: pre-zq3, spec only. The task's decision gate applies: it is not done until Paul has answered.

- Controller and node roles.
- Access modes, with the multi-host RWX option independent of the preferred
  owner.
- The node plugin learns ServingReady from the colocated host (Takeover.md:264).
- Generation-scoped idempotent publish and unpublish.
- Multi-volume pods using the gv3 P2 mapping (Canary-volumes.md:165).
- The old guest fenced through the SN18/SN19 interface, as eq3 decided (API
  deletion is not fencing).
- Host API mTLS scope (Security.md:75).
- 9p and FUSE restart handling for K01–K05.
- Revise Kubernetes-and-migration.md:9,11,15-19 to fit the all-origin model.
- Options for Paul are drafted with tradeoffs: see Gap 16.

Details:

- **Deps:** SN18 (fence interface names). Drafting can start at once.
- **Touches:** `docs/spec/CSI.md` (new), `docs/Kubernetes-and-migration.md`.
- **Verify:** sub-agent review; Paul's answers are recorded in the spec.

### Post-zq3 wiring (not split further; wait for the owner's GO on zq3)

| ID | Work | Parent | Needs |
|---|---|---|---|
| W5 | Exporter and health endpoints in the daemon; install the rules into f3s Prometheus (with approval) | qr3 | SN13 |
| W6 | Placement counters at frontend admission in fsservice/normalnode; handoff controller in normalnode | lz3 | SN15, SN17, W1 |
| W7 | Transaction Execute, permissions, locks, handles and the cache publication barrier in fsservice; lift the normal3 grant rejection in the serving path | 8w3 | SN24, W1 |
| W8 | 9w3 on real FUSE multi-mount (Linux CI) and on the FreeBSD lab | 9w3 | SN25, W7, multi-mount identity (FUSE-adapter.md:29-30) |
| W9 | Real SSH/ACPI fence executor on f3, enrolment preflight, isolated exercise (separate explicit approval) | lv3 | SN19 |
| W10 | Barrier admin ops in the admin server; Linux temp-dir and lab S01/S02 | or3 | SN09–SN11 |
| W11 | Lab or native runs of the R/F matrix, if wanted (W4 already owns native lab runs, Simulation.md:358-361) | hr3 | SN07 |

---

## 3. Order for parallel work

**Long poles:**

- 8w3: X01 → SN20 → SN21/SN22 → SN23 → SN24. Five deep, and the biggest
  pieces.
- lz3: X01 → SN14 → SN16 → SN17.
- or3: SN08 → SN09 → SN10.
- hr3: SN02, which gates SN03, SN05, SN06, SN07, SN17 and SN23.

Pull X01, SN02, SN20, SN14 and SN08 into the first wave.

| Wave | Tasks running at the same time | Notes |
|---|---|---|
| 0 | X01, SN01, SN02, SN04, SN08, SN12, SN18, SN26 (draft) | X01 is small; finish it first so that SN14, SN20 and SN09 can allocate kinds |
| 1 | SN14, SN20, SN03 (once SN04 is done), SN05, SN06, SN07, SN09, SN11, SN19 | SN03, SN05 and SN06 each write their own `trace_*_test.go`; SN02 owns the `world.go` API |
| 2 | SN15, SN16, SN21, SN22, SN10, SN25, SN13 (non-request metrics) | SN21 (record) and SN22 (normalpublic) do not collide |
| 3 | SN17, SN23, SN13 (request counters) | Both add files to simtest only |
| 4 | SN24 | Touches recovery/selection, transition and retention: run it alone |

**Collision notes:**

- `docs/spec/Normal-format.md` is edited by X01, SN14 and SN20. Each edits only
  its own reserved section.
- `simtest` is shared. After SN02, every task adds new files and changes
  `world.go` only through the SN02 API.
- `recovery/transition` is changed by SN04 and SN24. They are sequential (SN24
  is in wave 4).
- `internal/retention` is changed by X01 and SN24. They are sequential.

---

## 4. Spec gaps and open questions

1. **CI does not run on `main`.** `.github/workflows/ci.yml:6-9` triggers only
   on `codex/linux-fuse-ci-20261029` and on manual dispatch, so hr3's "CI runs
   the deterministic set" cannot hold. Changing the trigger is the owner's
   call: the comment at :3-5 scopes the workflow to zr3.
2. **No Simulation.md section for R02, R03, R05, F03 or F05** (the sections run
   from Simulation.md:344 to :827 without them). This blocks SN03, SN05 and
   SN06; SN01 fills it.
3. **RC02b `I6`–`I10` are specified but no merged part implements them**
   (Simulation.md:514-517). R03 and R10 PARTNER coverage depend on them. The
   recovery split's README entry (task 305) says "unimplemented (RC09, RC13,
   RC14)", but those parts merged without them.
4. **The simtest bus bypasses authz** for REQUEST, BARRIER and DONE, and the
   G-09 request document is undecided (`simtest/doc.go:38-44`). Any hr3 claim
   about authority in F03 rests on this glue.
5. **Recursive parent snapshot contradiction.** `docs/Journal-storage.md:119`
   and the or3 text call for a "recursive snapshot of the volume parent", but
   `docs/spec/Backup-policy.md:74-77` and `docs/Snapshots-and-restore.md:50-57`
   say there is no safe recursive parent and that exact datasets must be
   enumerated.
6. **No schema for the dataset allowlist.** `Backup-policy.md:180` has no
   schema, source or owner, and the staging paths are placeholders (:257-260).
7. **Barrier admin protocol, hold-ack and release record are undefined.**
   `Administration.md:3-7` refuses snapshot operations; `Backup-policy.md:83`
   defers "bounded" to an approved plan. S02's "invalidate stale clients"
   (`Integration-tests.md:71`) has no mechanism beyond generation and serial.
8. **History-generation transitions are deferred.** `Checkpoints.md:880` says
   they "require a future explicit recovery protocol", while
   `Snapshots-and-restore.md:85-92` assumes rollback creates one. The RC17
   loss machine covers accept-loss only; SN08 must state whether intentional
   rollback reuses it.
9. **Retention categories differ from the wire.** `retention/types.go:20-32`
   (Transfer=4, Home=6, Transaction=7, PITR, Inventory, Window) does not match
   E4 (`Checkpoints.md:416-426`, `record/normal_closure_types.go:20-31`:
   Home=4, Transaction=5, Checkpoint, Membership). X01 fixes this.
10. **Metrics listener undecided.** The qr3 text says "restricted listener or
    admin-socket exporter"; `Performance.md:39` says only "restricted"; the
    admin socket is same-UID, 16 connections, 2 s deadlines
    (`Administration.md:14-26,62-63`). No metrics spec exists, and the five
    frontiers have no fields in `Administration.md:132-155`. Pool free space
    and snapshot-held space have no collection source (ZFS is external).
11. **Placement wire and numbers are missing.** D9 and D10 are named only in
    `docs/reviews/20261030-task-reconciliation.md:50,54,63`. Preferred-owner.md
    leaves numbers open: dedup and credit bounds (:57-62), bucket clock
    tolerance (:72), "verified continuous counters" (:69). No summary, attempt
    or transfer codec exists. Late transaction binding and closure join/split
    during an attempt are unmodelled (`PreferredOwner-results.md:19-21,67-68`).
12. **Transaction engine: adapt or replace?** `internal/transactions` is v1
    owner/ballot based (`transactions/README.md:3-7`), and Transactions.md:597
    forbids reusing that ledger unchanged. Nobody has decided whether to adapt
    it or write a new all-origin package. SN20 must get this decided before
    SN23.
13. **Transaction byte schema has no owner.** `Transactions.md:349` hands
    encoding to the journal spec; `Normal-format.md:200-209` hands it back to
    8w3 and reserves no kinds. The PREPARED name is used both as a semantic
    phase (`Transactions.md:319-321`) and as a normal acceptance phase
    (`Normal-format.md:145`).
14. **Anchor retirement conflict.** `Transactions.md:509-525` allows anchor
    retirement with a tombstone; the engine fails closed on it
    (`transactions/README.md:106`); the TLA model assumes no retirement
    (`OriginTransactions-results.md:55`). Separately, g04 limits public
    dependencies to one volume (`Public-claims.md:39-40`).
15. **9w3 has nothing native to run against.** Multi-mount process identity is
    unimplemented (`FUSE-adapter.md:24-30`), alias and mmap coherence is an
    open gate (`Transactions.md:272-280`), and `internal/behavior` is
    single-target. Only the fake-backed half (SN25) is possible pre-zq3.
16. **CSI conflicts with all-origin, and its decisions are open.**
    `Kubernetes-and-migration.md:15-19` ("requests ownership for the
    destination") and `Volumes.md:176-185` ("pending until the whole set can
    serve on one owner") conflict with ur3's "multi-host publication
    independent of preferred owner". Open decisions for Paul:
    - access modes (RWX across hosts versus RWO)
    - host API transport
    - same-owner coupling for dependent sets
    - whether CSI is required for the canary at all
      (`Kubernetes-and-migration.md:67`)

    The isolated guest-plus-host/9p fence profile is blocked
    (`Takeover.md:3288`), so K02 cannot complete on shared f3s hosts.
17. **Fence prerequisites are lv3's own work.** The mechanism UUID, codec and
    verifier version, allowlist digest (`Takeover.md:3259-3263`), the form-2
    codec 2.0 bytes (prose only, `Emergency-format.md:424-429`), and the
    broker store and guard layout are all undefined. G-08 (mounted-domain
    cooperative close) is still open (`recovery/fence/doc.go:29-31`), which
    limits SN17's close phase and SN19's cache-domain coverage to attestation.

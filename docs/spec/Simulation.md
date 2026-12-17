# Deterministic core simulation

> **What:** the deterministic core simulation and its scenario lists:
> controlled execution, network, crash and pause, the concurrent observation
> oracle (iz3), and the takeover, promotion, restart, accept-loss, SN01,
> emergency, placement and snapshot scenarios. **When:** before touching
> internal/sim, internal/compat/simtest or a scenario's step list; load only
> the part that holds the scenario. **Parts:** 5, in the table below; every
> old section link lands in the section map at the end. This summary is not
> normative; the text below decides.

<!-- kept text below, unchanged (task v55) -->

`internal/sim` composes the actual `transport.Endpoint`, static cluster registry,
journal codecs, `fsservice.Service`, and `vfs.Simulator` inside one process. It is
a disposable core fixture, not the distributed replication protocol. The normal
replication/recovery state machines remain future work. The implemented
[external history oracle](History-oracle.md) checks bounded serial workloads
against real local service recovery. The separate concurrent observation oracle
below checks overlapping external histories; distributed acknowledgement/receipt
scenarios still require the pending protocol engine.
Passing this fixture does not grant workload readiness, fencing, native FUSE,
WireGuard, VM, ZFS, deployment or production durability evidence.

<!-- end of kept text -->

## Parts

Split on 2026-12-17 (task v55) from this file at commit `3f20c935`. The parts
hold the rest of the old text unchanged except rebased links; `python3
tools/docs/split_doc.py verify docs/spec/Simulation.md` proves it. Line
numbers cited elsewhere refer to the old single file: find them in the last
column.

| Part | Sections | Old lines |
|---|---|---|
| [1. Engine, observation oracle and faults F01, F02, F04](Simulation/01-engine-oracle-takeover-faults.md) | Controlled execution and replay; Network abstraction; Crash, history and pause; Resource limits and verification; Successor all-origin protocol model; Concurrent all-origin observation oracle (iz3); Takeover fault scenarios F01, F02, F04 (RC01) | 14-476 |
| [2. R10, R01/R04/R06, R07, R09 and R08 scenarios](Simulation/02-r10-promotion-restart-accept-loss.md) | Transition crash scenario R10 (RC13); Promotion scenarios R01, R04, R06 (RC14); Returning former owner scenario R07 (RC15); Full-cluster restart scenario R09 (RC16); Accept-loss scenario R08 (RC17) | 477-889 |
| [3. SN01 scenario definitions: matrix, R02, R03, R05](Simulation/03-sn01-r02-r03-r05.md) | Role rotation and three-primary matrix; R02: kill before local sync, after one branch, after a lost reply; R03: synchronous partner restarts while the owner stays healthy; R05: async replica disconnected through sustained writes and an owner change | 890-1285 |
| [4. F03, F05, the random runner, SN24, M03, E01, E02](Simulation/04-f03-runner-sn24-emergency.md) | Transaction closure takeover (SN24); Mixed-version scenario M03 (EM07); Activation scenario E01 (EM12); Survivor restart scenario E02 (EM14) | 1286-1744 |
| [5. Placement M01/F05 (EM18, EM21) and snapshots S01/S02](Simulation/05-placement-and-snapshots.md) | Placement scenarios M01 and F05 (EM18); Snapshot scenarios S01 and S02 (SN08 step lists) | 1745-2062 |

## Section map

Every heading of the old single file under its old anchor, so links to
`#anchor` of this file keep working; follow the link to the part.

- <a id="controlled-execution-and-replay"></a>[Controlled execution and replay](Simulation/01-engine-oracle-takeover-faults.md#controlled-execution-and-replay)
- <a id="network-abstraction"></a>[Network abstraction](Simulation/01-engine-oracle-takeover-faults.md#network-abstraction)
- <a id="crash-history-and-pause"></a>[Crash, history and pause](Simulation/01-engine-oracle-takeover-faults.md#crash-history-and-pause)
- <a id="resource-limits-and-verification"></a>[Resource limits and verification](Simulation/01-engine-oracle-takeover-faults.md#resource-limits-and-verification)
- <a id="successor-all-origin-protocol-model"></a>[Successor all-origin protocol model](Simulation/01-engine-oracle-takeover-faults.md#successor-all-origin-protocol-model)
- <a id="concurrent-all-origin-observation-oracle-iz3"></a>[Concurrent all-origin observation oracle (iz3)](Simulation/01-engine-oracle-takeover-faults.md#concurrent-all-origin-observation-oracle-iz3)
- <a id="takeover-fault-scenarios-f01-f02-f04-rc01"></a>[Takeover fault scenarios F01, F02, F04 (RC01)](Simulation/01-engine-oracle-takeover-faults.md#takeover-fault-scenarios-f01-f02-f04-rc01)
  - <a id="f01-old-a-partitioned-with-its-process-alive"></a>[F01: old A partitioned with its process alive](Simulation/01-engine-oracle-takeover-faults.md#f01-old-a-partitioned-with-its-process-alive)
  - <a id="f02-pause-then-replay-of-old-messages-and-old-descriptors"></a>[F02: pause, then replay of old messages and old descriptors](Simulation/01-engine-oracle-takeover-faults.md#f02-pause-then-replay-of-old-messages-and-old-descriptors)
  - <a id="f04-coordination-leader-loss-then-quorum-loss"></a>[F04: coordination leader loss, then quorum loss](Simulation/01-engine-oracle-takeover-faults.md#f04-coordination-leader-loss-then-quorum-loss)
  - <a id="row-to-step-mapping"></a>[Row-to-step mapping](Simulation/01-engine-oracle-takeover-faults.md#row-to-step-mapping)
- <a id="transition-crash-scenario-r10-rc13"></a>[Transition crash scenario R10 (RC13)](Simulation/02-r10-promotion-restart-accept-loss.md#transition-crash-scenario-r10-rc13)
- <a id="promotion-scenarios-r01-r04-r06-rc14"></a>[Promotion scenarios R01, R04, R06 (RC14)](Simulation/02-r10-promotion-restart-accept-loss.md#promotion-scenarios-r01-r04-r06-rc14)
- <a id="returning-former-owner-scenario-r07-rc15"></a>[Returning former owner scenario R07 (RC15)](Simulation/02-r10-promotion-restart-accept-loss.md#returning-former-owner-scenario-r07-rc15)
- <a id="full-cluster-restart-scenario-r09-rc16"></a>[Full-cluster restart scenario R09 (RC16)](Simulation/02-r10-promotion-restart-accept-loss.md#full-cluster-restart-scenario-r09-rc16)
- <a id="accept-loss-scenario-r08-rc17"></a>[Accept-loss scenario R08 (RC17)](Simulation/02-r10-promotion-restart-accept-loss.md#accept-loss-scenario-r08-rc17)
- <a id="scenario-definitions-r02-r03-r05-f03-and-the-coverage-matrix-sn01"></a>[Scenario definitions R02, R03, R05, F03 and the coverage matrix (SN01)](Simulation/03-sn01-r02-r03-r05.md#scenario-definitions-r02-r03-r05-f03-and-the-coverage-matrix-sn01)
  - <a id="role-rotation-and-three-primary-matrix"></a>[Role rotation and three-primary matrix](Simulation/03-sn01-r02-r03-r05.md#role-rotation-and-three-primary-matrix)
  - <a id="r02-kill-before-local-sync-after-one-branch-after-a-lost-reply"></a>[R02: kill before local sync, after one branch, after a lost reply](Simulation/03-sn01-r02-r03-r05.md#r02-kill-before-local-sync-after-one-branch-after-a-lost-reply)
  - <a id="r03-synchronous-partner-restarts-while-the-owner-stays-healthy"></a>[R03: synchronous partner restarts while the owner stays healthy](Simulation/03-sn01-r02-r03-r05.md#r03-synchronous-partner-restarts-while-the-owner-stays-healthy)
  - <a id="r05-async-replica-disconnected-through-sustained-writes-and-an-owner-change"></a>[R05: async replica disconnected through sustained writes and an owner change](Simulation/03-sn01-r02-r03-r05.md#r05-async-replica-disconnected-through-sustained-writes-and-an-owner-change)
  - <a id="f03-etcd-only-partition-then-replication-only-partition"></a>[F03: etcd-only partition, then replication-only partition](Simulation/04-f03-runner-sn24-emergency.md#f03-etcd-only-partition-then-replication-only-partition)
  - <a id="f05"></a>[F05](Simulation/04-f03-runner-sn24-emergency.md#f05)
  - <a id="random-fault-runner-seed-record-and-minimised-history"></a>[Random fault runner: seed record and minimised history](Simulation/04-f03-runner-sn24-emergency.md#random-fault-runner-seed-record-and-minimised-history)
  - <a id="row-to-step-mapping-sn01"></a>[Row-to-step mapping (SN01)](Simulation/04-f03-runner-sn24-emergency.md#row-to-step-mapping-sn01)
- <a id="transaction-closure-takeover-sn24"></a>[Transaction closure takeover (SN24)](Simulation/04-f03-runner-sn24-emergency.md#transaction-closure-takeover-sn24)
- <a id="mixed-version-scenario-m03-em07"></a>[Mixed-version scenario M03 (EM07)](Simulation/04-f03-runner-sn24-emergency.md#mixed-version-scenario-m03-em07)
- <a id="activation-scenario-e01-em12"></a>[Activation scenario E01 (EM12)](Simulation/04-f03-runner-sn24-emergency.md#activation-scenario-e01-em12)
- <a id="survivor-restart-scenario-e02-em14"></a>[Survivor restart scenario E02 (EM14)](Simulation/04-f03-runner-sn24-emergency.md#survivor-restart-scenario-e02-em14)
- <a id="placement-scenarios-m01-and-f05-em18"></a>[Placement scenarios M01 and F05 (EM18)](Simulation/05-placement-and-snapshots.md#placement-scenarios-m01-and-f05-em18)
  - <a id="m01-admit-d-move-one-replica-crash-during-catch-up-and-the-switch"></a>[M01: admit D, move one replica, crash during catch-up and the switch](Simulation/05-placement-and-snapshots.md#m01-admit-d-move-one-replica-crash-during-catch-up-and-the-switch)
  - <a id="f05-races-on-the-closure-reservation-with-the-fourth-node"></a>[F05: races on the closure reservation with the fourth node](Simulation/05-placement-and-snapshots.md#f05-races-on-the-closure-reservation-with-the-fourth-node)
  - <a id="em21-implementation-of-m01-and-f05"></a>[EM21 implementation of M01 and F05](Simulation/05-placement-and-snapshots.md#em21-implementation-of-m01-and-f05)
- <a id="snapshot-scenarios-s01-and-s02-sn08-step-lists"></a>[Snapshot scenarios S01 and S02 (SN08 step lists)](Simulation/05-placement-and-snapshots.md#snapshot-scenarios-s01-and-s02-sn08-step-lists)
  - <a id="s01-restore-one-old-replica-versus-intentional-whole-closure-rollback"></a>[S01: restore one old replica versus intentional whole-closure rollback](Simulation/05-placement-and-snapshots.md#s01-restore-one-old-replica-versus-intentional-whole-closure-rollback)
  - <a id="s02-older-coordination-restore-while-the-old-members-remain"></a>[S02: older coordination restore while the old members remain](Simulation/05-placement-and-snapshots.md#s02-older-coordination-restore-while-the-old-members-remain)
- <a id="s01-implementation-notes-sn10"></a>[explicit anchor `s01-implementation-notes-sn10`](Simulation/05-placement-and-snapshots.md#s01-implementation-notes-sn10)

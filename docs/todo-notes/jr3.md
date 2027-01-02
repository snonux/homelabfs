# jr3: notes

Run protocol and recovery gate suites in the FreeBSD lab

Entry with the state and the next step: [TODO.md](../../TODO.md). Below is every note of the
task database until 2026-12-27, oldest first. An older note can be outdated by a newer one.

- Created 2026-10-27, priority M, tags agent, lab, phase3
- Depended on: 205 (open), 5z3, br3 (open), hr3, ir3, iz3

- **2026-10-27** Goal: execute the R and F scenario families on hfs-test0..2 with private etcd via cmd/hfs-lab after approval: protocol gate and recovery gate (docs/Integration-tests.md success criteria 2 and 3), measuring detection, fencing, replay, partner readiness and takeover time separately. Record results and findings; create follow-up tasks for failures. Refs: docs/Integration-tests.md, docs/Test-automation.md, docs/Lab-operations.md, AGENTS.md. Always read first: AGENTS.md, docs/Architecture.md (agreed direction, decisions to make next, suggested development order). HomelabFS is a Go project (module github.com/snonux/homelabfs, Go 1.26.x); tools/poc/ is a separate throwaway PoC module and must not be imported. Specs written by earlier plan tasks live in docs/spec/; read the ones named here before coding and update them if implementation reveals a spec gap.
- **2026-10-27** see C6 in [common notes](common.md)
- **2026-10-29** ir3 adds NativeScenarios/PrepareNativeScenario declarative R/F schedules and capability inspection; it intentionally has no pass-producing native scenario executor and retains known implementation/model/native blockers. When protocol/recovery prerequisites are implemented, integrate actual pinned binaries and external history oracle, replace stale known-open blockers only with reviewed positive gate evidence, and keep F05 fourth-node unsupported on current three-guest profile. Private-etcd process startup/bootstrap/receipts establish infrastructure only, never serving/fence/history readiness.
- **2026-10-30** see C4 in [common notes](common.md)
- **2026-10-30** SUPERSEDING CURRENT SCOPE 2026-10-30, task5z3: Native protocol/recovery matrix consumes real multi-origin implementation and oracle; declarative scenarios/fake executors are not execution evidence. Include ordered RAM tail and all-origin loss/restart cases. Do not assume fourth physical node exists. Read docs/reviews/20261030-multiwriter-review.md and docs/reviews/20261030-task-reconciliation.md; Architecture.md and Cluster-and-ownership.md are authoritative for any-node/any-volume normal writes and periodic demand-based preferred owner. Earlier owner-only annotation/proof is historical scope, not current implementation authority. Preserve all unrelated original requirements, prerequisites, prior evidence and safety limits. New prerequisites: iz3. Feature/lab freeze remains until5z3 completes.
- **2026-12-12** 2026-12-12: split into recovery-split tasks (205=W4 and their dependencies); plan on branch plan-report/20261212-recovery-split REPORT.md. Pre-zq3 parts run now under the owner's 2026-12-12 delegation; this task closes when its parts are done.
- **2026-12-13** [Not a gate since 2026-12-13: Paul's standing approval, no GO or approval needed (AGENTS.md); kept as history; originally added 20261027T163230Z] APPROVAL GATE (AGENTS.md, docs/Test-automation.md): this task executes work in the f3 lab. Do NOT boot/stop VMs, stop Rocky, install packages in guests, or run tests on your own. Prepare the exact run plan (run ID, artifacts and checksums, targets, disruptions incl. Rocky downtime, tests and seeds, limits, cleanup), present it to Paul and wait for his explicit approval of this specific run. Earlier approvals and --approved-run flags are not approval. Inspect live VM state first (never run the three guests alongside the 12 GiB Rocky VM). Pin SSH host keys with docs/lab/f3-known_hosts. Keep I/O in run-owned directories, unmount normally, preserve failed resources. If approval is not given, leave this task pending and do NOT auto-progress past it.
- **2026-12-13** [Not a gate since 2026-12-13: Paul's standing approval, no GO or approval needed (AGENTS.md); kept as history; originally added 20261028T164300Z] Standing permission from Paul (2026-10-28): for this task the agent may start the f3 server (power on the host, e.g. via f3sctl power f3 on / Wake-on-LAN, see IQ topics/infra/f3s/hosts/hardware.md) and start the FreeBSD bhyve lab guests hfs-test0..2 (tools/lab/vms.sh --approved-action start-lab) so the approved protocol and recovery gate suites can run. This covers only bringing f3 and the three lab guests up for testing. Every actual test run still needs its own explicit per-run approval as described in the APPROVAL GATE annotation; all its other rules are unchanged (inspect live VM state first, never run the three guests alongside the 12 GiB Rocky VM or the freebsd development VM, no force-kills, run-owned directories only, unmount normally).
- **2026-12-13** [Not a gate since 2026-12-13: Paul's standing approval, no GO or approval needed (AGENTS.md); kept as history; originally added 20261028T164432Z] Pre-approval update from Paul (2026-10-28, expanding the earlier standing permission): the following lab lifecycle steps are pre-approved for this task and need no further per-run approval by themselves: (1) powering on the f3 host if it is off (f3sctl power f3 on / Wake-on-LAN); (2) stopping the Rocky VM to free memory on the ~16 GiB host — clean ACPI stop only via tools/lab/vms.sh --approved-action stop-rocky, never force-kill; (3) starting the FreeBSD bhyve lab guests hfs-test0..2 via tools/lab/vms.sh --approved-action start-lab. Still inspect live VM state first (confirm Rocky and the freebsd development VM are stopped before starting the three guests) and wait for all three pinned SSH connections. Only the actual test execution of this task keeps requiring its own explicit per-run approval per the APPROVAL GATE annotation; all other APPROVAL GATE rules are unchanged (run-owned directories only, unmount normally, preserve failed resources).
- **2026-12-13** [Not a gate since 2026-12-13: Paul's standing approval, no GO or approval needed (AGENTS.md); kept as history; originally added 20261105T203038Z] PAUSED BY PAUL 2026-11-05: homelab migration to new IP addresses. Do not resume implementation, tests, SSH/lab/infrastructure operations automatically; wait for Paul to explicitly resume after migration. This handoff request authorizes status recording only. Read docs/lab/results/20261105-migration-pause/handoff.json and ALL prior task annotations first. Refresh authoritative IQ host/address/DNS/route/SSH-alias inventory and independently verify pinned host identity before any later access; do not scan/accept-new/erase pins or replay old plans. Old endpoint addresses, PID/birth/boot/config/resource snapshots and plan hashes are historical and require fresh admission. Preserve worktrees, immutable candidates, failed resources, prior evidence, dependencies and acceptance criteria. Routine bounded verification approval remains standing WHEN work is resumed; critical/disruptive VM or SYSTEM operations still need concrete reviewed authority. No production/PV/NFS/sink changes. No additional implementation was performed for this task in the final paused batch. Existing task-specific progress/evidence and all remaining requirements/dependencies stay as recorded in prior annotations; task remains incomplete.
- **2026-12-13** see C2 in [common notes](common.md)
- **2026-12-14** see C3 in [common notes](common.md)
- **2026-12-17** see C5 in [common notes](common.md)
- **2026-12-23** see C1 in [common notes](common.md)
- **2027-01-01** One history of all clients (audit, D5), in VMs: `SharedNames` and `SharedMounts` of `tools/cloud/rows.sh` ([what each shows](../lab/Native-suite.md#8-rows-in-vms)). Two to five clients change the same few names and files at once, with cut wires and a loss of A in the middle of their calls, and `sim.CheckConcurrentHistory` looks for one legal order of each history.
  - The times of a call are taken in the test, before it is given and behind its answer, so no clocks of two machines are compared. A call without an answer may have been done or not, also later.
  - Without VMs: `TestClientsShareNames`, `TestMountsShareNames`, `TestThreeMountsShareNames` (half a minute each).
  - The oracle has a new field, `ObjectUnknown`: a kernel does not say which file it renamed or removed.
  - To see that the oracle would find a fault, each history without a call in doubt is also given to it with its last look at a name made wrong. It refuses 3 to 8 of 11 to 14. In the others another order explains even that, or there are too many orders to try.
  - Seen in VMs: with C cut off in the middle of calls one call of a program at A ended as an error, as the [design](../design/Lab-mount-without-C.md) says, and the history was right with it done or not. No other program got one.
  - Left: A has no calls of its own (by design), so its mount shows only what B or C does for it. Transactions are not in these histories.
- **2027-01-02** Done in VMs only (Paul, 2026-12-31), as one suite: every test that `tools/cloud/rows.sh` and `tools/cloud/takeover.sh` had then, on one commit (`4a942aa50`, the tree of PR 189), one after the other, in 21 hours. Which test shows which row:
  | Row | Tests |
  |---|---|
  | R01, R02 | `LaggingSuccessor`; `TestLabTakeoverThreeVMs`; `TestLabTakeoverTransactionsCutThreeVMs` |
  | R03 | `PartnerStops`, `PartnerRestarts`, `NewPartner`, `NewPartnerTransactions` |
  | R04 | `LaggingSuccessor` |
  | R05 | `SlowReplica`, `ResyncInterrupted`, `OldOwnerReturns` |
  | R06 | `ThreeVolumes` |
  | R07 | `OldOwnerReturns`, `TestLabTakeoverTwiceThreeVMs` |
  | R08 | `LostHistory` |
  | R09 | `AllRestart`, `TestLabTakeoverColdThreeVMs`, `TestLabTakeoverSuccessorColdThreeVMs` |
  | R10 | `PartnerDies`, `TestLabTakeoverControllerDiesThreeVMs`, `TestLabTakeoverCommitThreeVMs`; each step only in one process |
  | F01 | `TestLabTakeoverCutOffThreeVMs` |
  | F02 | `PausedOwner` |
  | F03, F04 | `EtcdAndLinks` |
  | F05 | `TakeoverRace`, `NewPartner`, `NewDisk`, `NewDiskInATakeover`; no fourth node |

  **35 of 39 passed there, and the transaction suite of `aw3`.** Four were red, and passed behind their cures, one after the other on `c258ae601` (as merged with PR 235): `Twice` 22 min, `FullDisk` 19, `SlowPair` 27, `OlderDisk` 16. Two takeovers in a row took 221 s and 475 s there; the first one 389 s before PR 193.
  - `TestLabOlderDiskThreeVMs`: *a fault of `disk-fill`*, since PR 189. It refused an older disk on which C had been started again in the ordinary way. Nothing was lost by it. Cured with PR 235 ([review](../reviews/REVIEW-jr3-ordinary-starts.md)).
  - `TestLabTakeoverTwiceThreeVMs`, `FullDisk`: the test asked in the second in which a session began anew, and took `UNAVAILABLE` for an end. They ask again now (PR 201, PR 213).
  - `SlowPair`: one call of `sha256` over 11,000 files said `Invalid argument` for one that was whole, a fault of FreeBSD 15.1 ([br3](br3.md)). The tests use `openssl` since PR 231.

  Not in this run, as they came later: `ThirdGivenUp`, `ThirdDiesUnderMounts`, `SharedNames`, `SharedMounts`, the upgrades and the rollbacks with transactions. Each passed by itself on a later commit.

  The times of each takeover that ended, by `tools/cloud/takeover_times.py` from those logs, in emulated VMs without KVM. The commit is older than PR 193, which reads a journal once in a takeover and not at each question; with about 540 writes it then took 8 min 30 s and not 18 min 39 s. The loss of A was noticed after 59 to 62 seconds.

  | Test | noticed | reserve, stop the pair | fence | survey and fill | choose the last slot | prepare the successor | install | serve | of the fence, a person | all |
  |---|---|---|---|---|---|---|---|---|---|---|
  | AllRestart | - | 2 s | 87 s | 234 s | 135 s | 253 s | 607 s | 219 s | 28 s | 1537 s |
  | DamagedJournal | - | 3 s | 92 s | 213 s | 115 s | 231 s | 494 s | 154 s | 29 s | 1302 s |
  | LaggingSuccessor | - | 5 s | 43 s | 233 s | 146 s | 291 s | 579 s | 208 s | 21 s | 1505 s |
  | NewDisk | - | 9 s | 67 s | 53 s | 36 s | 74 s | 148 s | 55 s | 36 s | 442 s |
  | NewDisk | - | 5 s | 43 s | 134 s | 105 s | 211 s | 381 s | 161 s | 17 s | 1040 s |
  | NewDiskInATakeover | - | 13 s | 89 s | 73 s | 44 s | 109 s | 236 s | 60 s | 26 s | 624 s |
  | NewPartner | - | 13 s | 99 s | 135 s | 97 s | 199 s | 376 s | 134 s | 49 s | 1053 s |
  | NewPartner | - | 5 s | 45 s | 227 s | 146 s | 325 s | 668 s | 210 s | 18 s | 1626 s |
  | NewPartnerTransactions | - | 6 s | 97 s | 106 s | 54 s | 111 s | 273 s | 83 s | 47 s | 730 s |
  | NewPartnerTransactions | - | 12 s | 41 s | 207 s | 80 s | 163 s | 444 s | 129 s | 20 s | 1076 s |
  | OldOwnerReturns | - | 6 s | 41 s | 104 s | 73 s | 155 s | 302 s | 124 s | 19 s | 805 s |
  | OldOwnerReturns | - | 6 s | 51 s | 252 s | 181 s | 381 s | 685 s | 242 s | 21 s | 1798 s |
  | PartnerRestarts | - | 6 s | 87 s | 426 s | 225 s | 531 s | 1046 s | 386 s | 27 s | 2707 s |
  | PausedOwner | - | 5 s | 318 s | 125 s | 88 s | 191 s | 348 s | 123 s | 271 s | 1198 s |
  | TakeoverRace | - | 0 s | 24 s | 119 s | 87 s | 175 s | 307 s | 107 s | 7 s | 819 s |
  | ThreeVolumes | - | 6 s | 46 s | 187 s | 115 s | 207 s | 476 s | 179 s | 19 s | 1216 s |
  | TakeoverCold | - | 1 s | 33 s | 61 s | 33 s | 61 s | 131 s | 45 s | 27 s | 365 s |
  | TakeoverCommit/I4 | - | 0 s | 57 s | 11 s | 9 s | 16 s | 26 s | 0 s | 10 s | 119 s |
  | TakeoverCommit/V1 | - | 0 s | 53 s | 11 s | 6 s | 16 s | 25 s | 3 s | 9 s | 114 s |
  | TakeoverControllerDies | - | 7 s | 65 s | 68 s | 36 s | 78 s | 150 s | 57 s | 27 s | 461 s |
  | TakeoverCutOff | 61.9 s | 5 s | 79 s | 48 s | 29 s | 64 s | 129 s | 50 s | 26 s | 404 s |
  | TakeoverHostCut | - | 0 s | 32 s | 61 s | 30 s | 63 s | 136 s | 50 s | 24 s | 372 s |
  | TakeoverMount | - | 8 s | 61 s | 23 s | 13 s | 30 s | 58 s | 38 s | 32 s | 231 s |
  | TakeoverMountBack/C | - | 1 s | 109 s | 23 s | 16 s | 27 s | 64 s | 22 s | 44 s | 262 s |
  | TakeoverMountBack/all | - | 0 s | 36 s | 36 s | 11 s | 24 s | 70 s | 40 s | 28 s | 217 s |
  | TakeoverMountDaemonsBack | - | 5 s | 39 s | 46 s | 17 s | 37 s | 84 s | 23 s | 30 s | 251 s |
  | TakeoverMountTransactions | - | 7 s | 61 s | 40 s | 20 s | 40 s | 81 s | 24 s | 30 s | 273 s |
  | OlderPartnerDisk | - | 1 s | 106 s | 65 s | 44 s | 80 s | 173 s | 90 s | 42 s | 559 s |
  | OlderPartnerDisk | - | 7 s | 37 s | 151 s | 99 s | 190 s | 469 s | 165 s | 17 s | 1118 s |
  | PowerCycle | - | 2 s | 96 s | 66 s | 31 s | 52 s | 177 s | 45 s | 16 s | 469 s |
  | Rollback | - | 7 s | 23 s | 12 s | 9 s | 15 s | 25 s | 32 s | 7 s | 123 s |
  | TakeoverSet | - | 5 s | 40 s | 62 s | 36 s | 71 s | 153 s | 52 s | 20 s | 419 s |
  | TakeoverSuccessorCold | - | 5 s | 45 s | 47 s | 30 s | 62 s | 121 s | 50 s | 17 s | 360 s |
  | TakeoverSuccessorCold | - | 2 s | 41 s | 163 s | 89 s | 179 s | 412 s | 130 s | 27 s | 1016 s |
  | TakeoverTransactionsCut | - | 7 s | 59 s | 48 s | 24 s | 43 s | 105 s | 28 s | 28 s | 314 s |
  | TakeoverTwice | 60.0 s | 4 s | 44 s | 55 s | 29 s | 63 s | 146 s | 48 s | 17 s | 389 s |
  | Takeover | 59.4 s | 6 s | 43 s | 56 s | 35 s | 72 s | 137 s | 50 s | 17 s | 399 s |

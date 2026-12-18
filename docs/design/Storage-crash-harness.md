# Storage crash harness (S4 plan 4.4, task a65)

> **What:** the crash harness `internal/storage/storagecrash` of
> [Storage-core-S4-plan](Storage-core-S4-plan.md) 4.4: named crash points,
> SIGKILL of a child process at a named point, reopen and compare with the
> acknowledged model; its hook x outcome table and two findings (F1, F2).
> **When:** before S5 adds the journal mark to the record, when adding a
> crash point, or when touching segment rotation or start.
> **Sections:** how it works; coverage table; findings; gaps.

Task a65, 2026-12-18, cloud container (`uname -n`: `vm`), on main at
`2781a8f6` (S4b complete).

## How it works

- **Named points.** `failpoint.StorageNames()` registers the apply
  boundaries (`apply.` plus the `apply.Boundary` value) and the store's own
  points (`storage.apply-overlay-built`, `payload-written`, `sum-updated`,
  `apply-merged`, `cut`, `commit-pages`, `commit-meta`, `commit-reread`,
  `layer-dropped`, `hard-limit-wait`, `index-reset`, `index-keep`). The store
  hits them on `storage.Config.Failpoints`, which production leaves nil;
  only a `failpoint.NewForTesting` registry can enable one. The segment
  writer's rotation stages come through its existing
  `segment.Options.Failpoint` (`segment.before-rename`, `before-create`,
  `after-create`).
- **Kill.** A child test process (re-exec of the test binary) serves a
  disposable volume through `fsservice.New` on the `os` backend (real
  bbolt, interval 2 KiB so the layer cuts every few commands) and runs a
  seeded workload: create, write, truncate, rename, unlink, and reap
  (unlink while open, then release). The chosen hit of the point blocks;
  a watcher sends SIGKILL to the child. Arming: during the workload
  (`live`), during the replay of a second start (`replay`), or just before
  the release of the first reap (`reap`: hit 1 is the release frame, hit 2
  the reclaim frame).
- **Oracle.** The child reports on fd 3 before and after every mutating
  command. The parent builds the model from the acknowledged commands,
  reopens through the real open path in a fresh workspace, plants the
  crashed workspace's `index.db` in the new data root at `index-reset`, and
  reads every name and byte back: nothing acknowledged lost, nothing never
  sent visible, the in-flight command all or nothing, and applied when its
  frame was durable before the point (the apply boundaries and the store's
  apply points). Every crashed workspace must still be on disk.
- **Coverage rule.** `TestCrashCoverage` fails if a registered point has
  no case and no named delegate, if a case does not reach its point, or if
  an outcome is not allowed for that point.
- **Mutant.** `TestStaleIndexMutantDies` keeps the planted stale index (an
  error at `storage.index-keep` skips the removal at start). It must fail
  at least one case; it fails all six (the format of the fresh replay
  finds the old catalog in the index: `fresh replay destination: INVALID`).
- **Time.** The table (40 cases, parallel) runs in about 3 s without
  `-race`; `TestCrashSeeds` runs 8 seeds (none under `-short`);
  `HFS_CRASH_SEEDS=N` is the soak (60 seeds: about 5 s).

## Coverage table

One run of `go test -run TestCrashCoverage -v`. The committer points run
off the worker, so where their kill lands (and the in-flight column) varies
between runs.

| Point | Cases | killed, nothing in flight | killed, in-flight applied | killed, in-flight absent | Other |
|---|---|---|---|---|---|
| apply.before_apply | 6 | 5 | 1 | 0 |  |
| apply.after_apply | 4 | 3 | 1 | 0 |  |
| apply.effects_durable ... apply.applied_durable (5) | - | - | - | - | delegated: `apply.TestEveryApplyBoundaryCrash` (SuspendRestart; no service path calls it at S4) |
| storage.apply-overlay-built | 2 | 1 | 1 | 0 |  |
| storage.payload-written | 2 | 0 | 2 | 0 |  |
| storage.sum-updated | 2 | 0 | 2 | 0 |  |
| storage.apply-merged | 2 | 1 | 1 | 0 |  |
| storage.cut | 3 | 2 | 1 | 0 |  |
| storage.commit-pages | 2 | 1 | 0 | 0 | F1: 1 |
| storage.commit-meta | 2 | 0 | 1 | 0 | F1: 1 |
| storage.commit-reread | 2 | 0 | 1 | 1 |  |
| storage.layer-dropped | 2 | 0 | 1 | 0 | F1: 1 |
| storage.hard-limit-wait | 1 | 1 | 0 | 0 |  |
| storage.index-reset | 1 | 1 | 0 | 0 |  |
| storage.index-keep | - | - | - | - | delegated: `TestStaleIndexMutantDies` |
| segment.before-rename | 2 | 0 | 0 | 0 | F1: 2 |
| segment.before-create | 2 | 0 | 0 | 0 | F1: 2 |
| segment.after-create | 2 | 0 | 0 | 0 | F2: 2 |

## Findings

Both are pre-existing (not caused by a65) and outside its scope; the
harness pins them as their own outcomes, never as a pass, and allows them
only at a rotation stage or a committer point.

- **F1: the first reopen after a kill inside a segment rotation is
  refused.** The writer seals a full segment, then creates the next one.
  Killed after the SEAL and before the next OPEN, the journal ends in a
  SEAL. The reopen replays that history, then `segment.NewWriter` finishes
  the rotation and appends the next OPEN, and `rebuildTail`
  (`fsservice/commit_tail.go`) refuses it: `verified journal prefix
  changed: frame N differs from the applied history`. The volume fails
  closed; the next reopen replays the OPEN too and serves, and reads back
  equal to the model.
- **F2: a kill between creating the next segment and writing its OPEN
  refuses every reopen.** The empty `NNN-open.hfj` is refused by segment
  recovery as `journal stream corruption: missing/incomplete OPEN`, and
  fsservice admits no `Recovery.Repair`. Plan 4.1 expects "an unnamed new
  segment is tail handling". Every acknowledged frame is in the sealed
  segments, but nothing reads it back without an operator. The
  `segment.after-create` case asserts this exact refusal, so a fix turns it
  red until this table and the case are updated.

Default taken (AGENTS.md, safest and smallest): record, do not fix here.
F1 and F2 need their own task on the journal and start path.

## Gaps

- The 4.1 rows of the journal append itself (`in W2`, `after Flush`, the
  f55 read-back), the create's identity fsync and the payload `pwrite`
  torn by power loss need a simulator crash (`vfs.Simulator.Crash()`),
  which this harness does not drive: SIGKILL keeps the page cache. Way (a)
  and way (c, injected `EIO`/`ENOSPC`) of plan 4.4 are not built; the
  store's points ignore a returned error.
- `apply` and `fsservice` tests do not use the harness yet; it is
  self-contained in its package.
- The seeded soak picks one point per seed, not a random hit of any point.

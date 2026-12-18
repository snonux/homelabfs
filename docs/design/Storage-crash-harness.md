# Storage crash harness (S4 plan 4.4, task a65)

> **What:** the crash harness `internal/storage/storagecrash` of
> [Storage-core-S4-plan](Storage-core-S4-plan.md) 4.4: named crash points,
> SIGKILL of a child process at a named point, reopen and compare with the
> acknowledged model; its hook x outcome table and findings (F1, F2,
> fixed by task b65; d65's F3, fixed by task f65). Since task k55 part 1
> (S5) it also runs cases with storage reuse on (`recover` arm, the S5
> points, a seeded soak of them and the trusted-checkpoint mutant), and
> since part 2 (S6) cases with journal trim on as well.
> **When:** when adding a crash point, or when touching segment rotation,
> start, the checkpoint record, the reuse of the store or the trim.
> **Sections:** how it works; storage step S5 cases; storage step S6
> cases; coverage table; findings; gaps.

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
  the reclaim frame). `restart` (task b65) chains two children: the first
  is killed at `segment.after-create` (hit `cut1` or `cut3`), leaving an
  empty next segment; the second starts the volume again and is killed at
  `segment.before-remove` or `after-remove`, inside its start's first
  journal recovery (the harness passes the segment seam to
  `Segment.Recovery.Failpoint` too). Such a workspace dies before its data
  root is formatted; the preservation check then wants that root empty.
- **Oracle.** The child reports on fd 3 before and after every mutating
  command. The parent builds the model from the acknowledged commands,
  reopens through the real open path in a fresh workspace, plants the
  crashed workspace's `index.db` in the new data root at `index-reset`, and
  reads every name and byte back: nothing acknowledged lost, nothing never
  sent visible, the in-flight command all or nothing, and applied when its
  frame was durable before the point (the apply boundaries and the store's
  apply points). Every crashed workspace must still be on disk.
- **Reclaims (task d65).** At each reopen the committed catalog totals
  count every object the workload created and removed exactly once:
  retired (its reclaim applied once) or still an orphan, never both, never
  twice (`checkReclaims`). After a `reap` kill the reopened service's start
  sweep must apply the reclaim (`waitReclaimed`), and the second reopen
  must show no orphan.
- **Verdict (task d65).** `TestCrashCoverage` and `TestCrashSeeds` judge
  every result by one rule (`verdict`, pinned by `TestVerdict`): a reopen
  refusal fails at every point, inside a rotation or not (the b65 rule;
  a65's F1/F2 and d65's F3 outcomes are unknown outcomes and fail); only
  the seeds may
  miss their point.
- **Coverage rule.** `TestCrashCoverage` fails if a registered point has
  no case and no named delegate, if a case does not reach its point, or if
  an outcome is not allowed for that point.
- **Mutant.** `TestStaleIndexMutantDies` keeps the planted stale index (an
  error at `storage.index-keep` skips the removal at start). It must fail
  at least one case; it fails all six (the format of the fresh replay
  finds the old catalog in the index: `fresh replay destination: INVALID`).
- **Hard-limit wait in flight (task d65).** Besides the case killed at the
  first hit, `hard-limit-wait#0/live/inflight` blocks each hit in turn and
  kills at the first one reached while a client's mutating command is sent
  and not acknowledged (plan 4.2: the waiting command is not acknowledged);
  `verdict` fails it if nothing was in flight.
- **Time.** The table (41 cases, parallel) runs in about 4 s without
  `-race`; `TestCrashSeeds` runs 200 seeds (plan 4.4; none under
  `-short`), 18 to 22 s on the 4-CPU cloud container without `-race`
  (task d65, three runs); `HFS_CRASH_SEEDS=N` changes the count. The seeds
  draw from the reached points and the three rotation stages.

## Storage step S5 cases (task k55 part 1)

Additive (`reuse_test.go`, a `Reuse` flag on the case and the volume):

- **Reuse mode.** Every start reuses the latest workspace with
  `storage.Config.Reuse` on and a new serving generation; a refused reuse
  rebuilds from genesis in the next workspace number. The reopen checks
  every earlier workspace is preserved, then the model comparison and
  `afterReopen` are the table's.
- **Points.** `storage.commit-flushed` (after C1) and
  `storage.commit-tail-covered` (after C2) run live. The recovery points
  `recover.index-opened`, `index-pass`, `anchored`, `through-checked`,
  `authorized`, `suffix-measured`, `redo-write`, `redo-committed` and
  `serving` use the `recover` arm: a first child is killed at
  `apply.before_apply` (hit 13 or 41): that durable frame is not yet
  applied, so a journal suffix always follows its last committed record; a second child reuses the workspace and is killed
  at the point. The parent then reopens (reuse or rebuild) and compares.
- **Mutant.** `recover.trust-index` (an error skips R3 and the reuse's
  index pass) is delegated to `TestTrustedCheckpointMutantsDie`. It must
  fail on a stale checkpoint (the index of another history with the same
  IDs) and on a corrupt one (one catalog record changed under a valid
  record CRC). It does: the stale one serves names the volume never had;
  the corrupt one is still caught by the service's own index check at
  open. `TestReuseRefusesStaleAndCorrupt` shows the correct outcome for
  both: a refusal, the kept `index.db` unchanged, and a rebuild that
  matches the model.
- **Soak.** `TestCrashSeedsReuse` runs `HFS_CRASH_SEEDS` seeds over the
  S5 points with reuse on. `TestCrashSeeds` leaves those points to it.
  60 seeds each: 58 of 60 reached, no failure.

## Storage step S6 cases (task k55 part 2)

Additive (`trim_test.go`, a `Trim` flag on the case and the volume; 16 KiB
segments so floors and trims come within a short workload):

- **Points.** `storage.trim-before-unlink`, `trim-unlinked` and
  `trim-dir-synced` (per segment T2 unlinks) at the 1st and 3rd hit, and
  `storage.commit-floor-chosen` with Trim on, run live. `payload-written`
  and `sum-updated` run after trims (hits 4 and 31, seed 3): a kill between
  a payload write and its sum update. `recover.index-opened`, `anchored`,
  `redo-committed` and `serving` use the `recover` arm after a first start
  that trimmed (cut at apply 97 of 120).
- **Soak.** `TestCrashSeedsReuse` also draws the trim points, and every
  third seed runs with Trim on. 60 seeds: 60 of 60 reached, no failure.
- **Findings.** The first runs refused reopens that S5's fall back had
  hidden: a redo over a payload its killed run already changed (sums
  ahead, file shorter or longer) and over a Reclaim already applied, and,
  10 of 53 kills at `payload-written`, a torn block. All three are fixed
  (Durability.md, "Journal trim"); a sweep of 170 reached kills at the
  apply points with Trim on then had no refusal.
- **Other S6 tests** in the package: `TestTrimUnlinksAndReopens`,
  `TestTrimLostCommitAndStaleIndex` (D4 and R2),
  `TestTrimRefusesControlledPaths` (K9) and
  `TestTrimBoundsJournalAndRestart` (acceptance numbers).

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
| storage.commit-pages | 2 | 2 | 0 | 0 |  |
| storage.commit-meta | 2 | 1 | 1 | 0 |  |
| storage.commit-reread | 2 | 1 | 1 | 0 |  |
| storage.layer-dropped | 2 | 1 | 1 | 0 |  |
| storage.hard-limit-wait | 2 | 1 | 1 | 0 |  |
| storage.index-reset | 1 | 1 | 0 | 0 |  |
| storage.index-keep | - | - | - | - | delegated: `TestStaleIndexMutantDies` |
| storage.reservation-before-remove | - | - | - | - | delegated: `fsservice.TestTornReservationRemovalStages` (task f65) |
| storage.reservation-after-remove | - | - | - | - | delegated: `fsservice.TestTornReservationRemovalStages` (task f65) |
| segment.before-rename | 2 | 2 | 0 | 0 |  |
| segment.before-create | 2 | 2 | 0 | 0 |  |
| segment.after-create | 2 | 2 | 0 | 0 |  |
| segment.before-remove (`restart`) | 2 | 2 | 0 | 0 |  |
| segment.after-remove (`restart`) | 2 | 2 | 0 | 0 |  |
| storage.commit-flushed (reuse) | 2 | 1 | 1 | 0 |  |
| storage.commit-tail-covered (reuse) | 2 | 0 | 2 | 0 |  |
| recover.index-opened (`replay`, `recover`) | 3 | 3 | 0 | 0 |  |
| recover.index-pass ... recover.serving (8, `recover`) | 2 each | 2 each | 0 | 0 |  |
| recover.trust-index | - | - | - | - | delegated: `TestTrustedCheckpointMutantsDie` |
| storage.commit-floor-chosen (reuse, trim) | 4 | 1 | 3 | 0 |  |
| storage.trim-before-unlink, trim-unlinked, trim-dir-synced (trim) | 2 each | 0 | 0 | 2 each |  |

With S6 (task k55 part 2) `payload-written` and `sum-updated` have 4 cases
each (2 with trim) and the four `recover` points run once more with trim;
all reopen.

The S5 rows come from the run of task k55 (2026-12-18, `uname -n`: `vm`);
the table also gained two reuse cases at `storage.commit-pages` and
`storage.apply-merged`.

Since task b65 (2026-12-18) every case also writes once more through the
reopened service, stops it, reopens a second time and reads everything back
(`afterReopen`); any refusal at either reopen is `FAILED`. The F1 and F2
outcomes are gone from the harness.

## Findings

Both were pre-existing (not caused by a65). a65 pinned them as their own
outcomes; task b65 fixed both at journal open, red first through these
cases (see [Durability](../spec/Durability.md#interrupted-segment-rotation-task-b65-2026-12-18)).

- **F1 (handled): the first reopen after a kill inside a segment rotation
  was refused.** Killed after the SEAL and before the next OPEN, the
  journal ends in a SEAL. The reopen replayed that history, then
  `segment.NewWriter` finished the rotation and appended the next OPEN, and
  `rebuildTail` (`fsservice/commit_tail.go`) refused that extra frame:
  `verified journal prefix changed: frame N differs from the applied
  history`. The second reopen worked because its replay included the OPEN.
  Cause fixed: `NewWriter` no longer adds a frame to a stream that ends in
  its SEAL; the first append writes the OPEN. The prefix check is unchanged.
- **F2 (handled): a kill between creating the next segment and writing its
  OPEN refused every reopen** (`missing/incomplete OPEN`). Recovery now
  treats an empty newest segment, or one holding only a torn OPEN for the
  next sequence, after a verified SEAL as an interrupted rotation: it holds
  no record, so recovery removes it and syncs the directory. A record in
  it, a torn frame of another kind, a corrupt SEAL before it, or an empty
  first segment is still refused (mutants in
  `internal/journal/segment/rotation_cut_test.go`).
- **F3 (task d65; handled by task f65): a kill inside `fsservice.reserve`
  refused every reopen** (`INVALID`): the O_EXCL create left an empty or
  short `allocation-*.hfr`. The start now removes exactly that unfinished
  shape when no journal record cites the allocation, with a
  directory-synced unlink between the two `storage.reservation-*` points
  (see [Durability](../spec/Durability.md#unfinished-reservation-files-task-f65-2026-12-18)).
  `TestTornReservationSeed` repeats d65's seed
  `layer-dropped#3/live/seed236` (on main 8 of 20 runs refused before the
  fix); `TestTornReservationReopens` plants an empty and a 50-byte file.
  d65 found it with the 200 seeds (`layer-dropped#3/live/seed236`; also
  `commit-meta#3`, seed 236), reproduced on main at `32866c0`, and first
  accepted exactly that shape as a known failure; with f65 merged that mark
  is gone, and `verdict` fails every refusal again (`TestVerdict` pins the
  old F3 outcome string as not allowed).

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
- S5: pre-image logs, the flusher's own points and C7/C8 do not exist yet
  (S5 plan status), so their points of plan 6.3 have no case. The
  simulator way (a) with an index model that loses its last commit (plan
  3 item 10) is not built either.

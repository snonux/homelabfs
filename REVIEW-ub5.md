# Durability review of ub5 and dc5 (Trim pacing; REUSE before the first trim)

Report only. `origin/ub5-trim-runs` 75069c19, base `origin/2c5-merge`
aa0b8bcf. Mutants and probes ran on a throwaway worktree. Nothing of them is
committed.

**Verdict: PASS.**

- Trim off: the pace code is inert, and the only Trim-off changes are
  dc5's extra syncs and earlier pointer write (section 1).
- Trim on: I found no sequence that ends in NO_SPACE from history alone,
  a deadlock, an unbounded stall or a checkpoint storm.
- Nothing is trimmed or rotated that anything still needs.
- dc5's order is right, and its test goes red without it.
- Every new rule but four is killed by a test when undone. Of the four, one
  is equivalent, and three are untested paths that are safe as written
  (N1-N3).
- The trial merge with gc5 is clean (section 7).

Tests on 75069c19 pass: `go test -count=1` of `fsservice`, `nfsfront`,
`nfsfront/nfsdev`, `storage` and `apply`.

## 1. Trim off: what changes

**The pace (ub5), proven inert.**

- Every entry point returns at once when `Storage.Trim` is false:
  - `startPace` and `grew` return at once;
  - `historyDue` returns `false, nil`;
  - `admitPaced(step=false)` calls `admitJournal(..., sealed=false)`, which
    is byte for byte the old check;
  - `takeStep` and `RequestCut` are reached only through a step;
  - `checkTrimLimits` runs only under `if c.Storage.Trim`;
  - `maybeCut`'s new condition needs `cutWanted`, set only by
    `RequestCut`.
- The guards are layered. With `historyDue`'s own check removed (mutant
  U-off), nothing changes: limits and growth both stay zero. That mutant is
  equivalent.
- With `grew`'s guard removed as well, `TestPaceOffWithoutTrim` fails at
  once ("epoch 1 -> 75, segments 2 -> 75").
- `journalProtected` was split into `appendBatch` and `protectBatch`. I
  compared the order step by step:
  - append;
  - `appended` hit;
  - Flush and the remote proof;
  - `check`;
  - `synced` hit;
  - `local-apply`;
  - `advanceSource`;
  - `advanced` hit.

  The order is the same as before, and every error after the first append
  still blocks.
- `apply.boundSuffix` was refactored into `RedoBound`, with the same values
  and message.
- So with Trim off, ub5 changes nothing a client or the journal can see.

**dc5 changes the Trim-off path on purpose, and only for durability:**

- `nfsdev.Init` now syncs the volume's directory and its parent after
  `volume.json`. This is the default nfsdev path (Reuse off). The cost is
  two directory fsyncs per init. If one fails, `Init` reports an error
  although the files exist. The volume then has to be removed by hand,
  because `Init` refuses an existing directory, which is the fail-closed
  direction.
- With Reuse on and Trim off (`OpenReusing`), REUSE is now written inside
  `New`, before `Serving`, after syncing the workspace's `data`, `journal`,
  `progress` and its own directory. Before, it was written after `New`
  returned. A failed write now closes the writer and abandons the store.
  Before, `open` returned an error and left a running service behind.
  Nothing can fail between `WorkspaceReady` and `Serving`: `openTrim`,
  `go run`, `startPrefixCheck` and `startPass` return no errors.

Both are improvements. The commit message states them. "Trim off is
unchanged" is claimed only for ub5, where it holds.

## 2. ub5 with Trim on

**NO_SPACE from history alone.**

- The bound argument holds. S(k) is covered by C(k), named `next_floor` by
  C(k+1) and becomes the floor at C(k+2), so its trim unlinks it. Its
  receipts go at C(k+3). Each step waits for the previous commit and trim.
  `bounded()` checks `paceHeld` steps after every command of every load.
- With the default sizes, 1,280 one-byte writes held at most two or three
  segments.
- Killed runs: each run's first command steps (a start counts the held
  history as grown). 60 random kills × 3 seeds stay bounded.
- One extreme I could not close by the tests: a crash loop in which every
  run dies before its own cut commits. The start's redo commit (R8) raises
  no floor (I7), so such a loop adds a segment per run and moves no floor.
  It needs hundreds of consecutive kills, each inside the commit window, so
  I record it and do not count it as a finding.
- **Trim-off-filled, then Trim on** (`TestTrimAfterFullWithoutTrim`): it
  recovers through setattrs and removes, because the step is taken by
  freeing commands and the late share (1/256) makes steps come fast. U3
  shows the late share is what makes it work.
- If the volume has nothing left to free, only the 60 s or interval cut
  remains, and it needs applies. This is a lab procedure, not a load, so it
  goes on the list in section 8.

**Deadlock.**

- `historyDue`, which waits for the commit and the trim, runs before
  `journalProtected` takes `sourceCut`. The trim takes `sourceCut`, then
  `tail.mu`, then `trim.mu`; the worker holds none of them while it waits.
- Before `openTrim` a trim is skipped, not blocked (`trimJournal` returns
  when not ready). So the start sweep's steps cannot wait on a trim that
  waits for `Serving`.
- Every journal command runs on the worker (or in `New` before `run`). The
  background pass only reads, so there is no concurrent `s.pace`.

**Stall.**

- A step waits for at most one commit and its trim. A commit that hangs on
  I/O stalls commands for as long as it hangs, as `waitLayer` already did at
  the hard limit. No lock is held meanwhile.
- A failed commit (`l.err`) ends the wait. No later cut starts, and the
  history then ends in NO_SPACE. That is documented ("A failed trim or
  commit ... end in their own errors").

**Checkpoint storm.**

- A step resets the growth, and the next one needs 1/16 of a limit, or 1/256
  while more than half is held. The late share ends once the trims bring
  the held history under half, which the bound guarantees within a few
  steps.
- My probe (`TestZZub5NoCheckpointStorm`, throwaway): 1,280 one-byte writes
  with default sizes gave 9 checkpoints and 7 trims, about one per 142
  writes. That matches the doc's "one per about 128". With U10 (no reset)
  the same probe gave 1,155 checkpoints. No test in the branch notices that
  (N2).

**A stuck snapshot or reader.**

- Snapshots and the controlled paths refuse under Trim (K9).
- The only floor holder is `prepared`, which blocks nothing today (doc:
  "none exists today").
- NFS reads hold no floor. The prefix check reads only verified ranges and
  handles a segment a trim removed (`checkSegment` re-checks
  `ErrNotExist`).

**Trimming or rotating something still needed.** ub5 changes when cuts and
rotations happen, not what a floor or a trim may remove:

- `takeStep` only seals: the SEAL is synced, and its receipts finish in
  `seal`.
- `RequestCut` makes the store cut at the next applied operation. Only
  applied operations are in the layer, and they follow `Flush`.
- Floors still follow C3 and its holders. T2 still unlinks only closed
  segments at or below the floor.
- Receipts are trimmed by the same rule. They now go sooner in wall time,
  but no caller repeats an operation ID (q65: a retry is a new operation),
  and NFS's duplicate cache is separate.
- The redo: steps keep the suffix shorter, never longer.

**2c5's room for removes.**

- Tiers and shares are unchanged. A step's rotation is charged to the
  command that takes it (`sealed`).
- If the rotation does not fit, the command goes on without the step
  (`admitPaced`), so a remove is never refused because a step is due.
- With Trim on the held history stays at most 5/16 of each limit, far below
  the growing share, so this path is reached only on a volume filled with
  Trim off.
- 2c5's remove tests with `trim=true` pass, also under U7 and U8.

## 3. dc5

**The pointer is durable before the first trim.** `New` calls, in order:

1. `startPace`
2. `startSweep`
3. `workspaceReady` (pointer write)
4. `setState(Serving)`
5. `openTrim`

A trim before step 5 is skipped. The cases:

- **Orphans:** the sweep's last commit runs async and its trim is skipped.
  The next trim comes from a later commit, after the pointer.
- **Fallback:** `FreshWorkspace` sets `*base` before the rebuild, so the
  pointer names the new workspace.
- **Rebuild without a pointer:** the same path.

`TestKillBeforeReusePointer` covers all four combinations (no pointer or
refused workspace, with and without 40 orphans).

**The test goes red without the order.** D1 moves `openTrim` before
`workspaceReady`. Both orphan cases fail: four closed segments are gone, and
the next start refuses ("segment gap/overlap at …-open.hfj"), so the volume
is lost. The cases without orphans stay green, as the test comment says
(guards).

**Directory syncs.**

- `writeReusePointer` syncs `data`, `journal`, `progress` and the workspace
  directory. Then it writes the temp file, fsyncs it, renames it and syncs
  `workspaces/`.
- `Init` syncs `dir`, then its parent. `genesis` has already synced the
  source subtree step by step, and `dir` holds the `source`,
  `reservations`, `workspaces` and `volume.json` entries.
- Both orders are pinned (D2, D3).

## 4. Mutants

| # | Rule undone | Result |
| --- | --- | --- |
| D1 | `openTrim` before `WorkspaceReady` | killed (`TestKillBeforeReusePointer`, orphan cases; volume unopenable) |
| D2 | no workspace directory syncs before the pointer | killed (`TestReusePointerSyncOrder`) |
| D3 | `Init` without its directory syncs | killed (`TestInitSyncsDirectory`) |
| D4 | a `WorkspaceReady` error ignored | killed (`TestFailedReusePointerKeepsJournal`) |
| U1 | a step never due | killed (all the NeverFill tests, `TestTrimAfterFullWithoutTrim`) |
| U2 | no wait for the previous commit and trim | killed (`TestSlowCommitterNeverFillsHistory`, `TestSmallWritesNeverFillHistory/segments`, `/operations`) |
| U3 | no late share | killed (`TestTrimAfterFullWithoutTrim`) |
| U4 | `redoDue` never | **survives** the whole of `fsservice` and `nfsdev` (N1) |
| U5 | `checkTrimLimits` accepts all | killed (`TestTrimRefusesLimitsWithoutRoom`) |
| U6 | a start counts nothing as grown | killed (`TestShortRunsNeverFillHistory`, `TestKilledRunsNeverFillHistory`) |
| U7 | no fallback when the step's rotation does not fit | **survives** (N3) |
| U8 | the step's rotation not charged (`sealed` ignored) | **survives** (N3) |
| U9 | the store ignores `RequestCut` | killed (all NeverFill, `TestTrimAfterFullWithoutTrim`) |
| U10 | growth not reset after a step (a step before every command) | **survives**; my probe kills it (N2) |
| U-off | `historyDue` ignores Trim | equivalent (limits and growth stay zero) |
| U-off2 | `historyDue` and `grew` ignore Trim | killed (`TestPaceOffWithoutTrim`) |

## 5. Merge with gc5

On a detached worktree: 75069c19, then `origin/gc5-undo-append`
(2c4bf151, which moved since my gc5 review). The merge is automatic and
conflict-free. Durability part 3, `failpoint/names.go`, `fsservice/reuse.go`
(gc5's fallback J0 and dc5's `workspaceReady`) and `record/wire.go` merged
cleanly.

Semantics fit:

- `takeStep`'s `Seal` goes through gc5's undo, and a failed SEAL write is
  undone and blocks.
- `startPace` runs after gc5's J0 and `NewWriter`.
- dc5's pointer comes after gc5's fallback J0.

Tests on the merged tree (`go test -count=1`):

- `nfsfront`, `nfsfront/nfsdev`, `storage`, `apply`, `journal/emergency`,
  `journal/record` and `journal/segment` pass.
- The first run, in parallel with my mutant runs, hit the 10-minute default
  timeout:
  - `fsservice`, in 2c5's `TestRemoveObjectWithMoreReleasesThanAReclaimCites`,
    all subtests busy (34 s each);
  - `storagecrash`, in `TestRestartBoundedByHistory`, after 4 m 54 s.
- Run again alone with `-timeout 40m`, both pass: `fsservice` 314 s,
  `storagecrash` 357 s, `journal/segment` and `nfsdev` too. The timeouts
  were CPU contention, not a hang.
- Unmerged ub5 alone, with `-timeout 40m`: `fsservice` and `nfsdev` pass.

## 6. NON-BLOCKING

- **N1, U4: `redoDue` has no test.** It matters only when the redo bound
  (ten checkpoint intervals) is small against the limits, for example the
  1 KiB interval the q65 and nfsdev tests use with default limits. There,
  1/16 of 64 MiB of replay bytes is 4 MiB, against a bound of 10 KiB. Without
  `redoDue`, a kill would leave a suffix over R5, and the start would fail
  closed: refused, not lost. With the default 16 MiB interval, the limit
  shares trigger first. Add a test with a small interval, Trim on and kills
  (`paceVolume` with `IntervalBytes` 1 KiB): every restart must open.
- **N2, U10: no test pins the absence of a checkpoint storm.** The code is
  right, and my probe shows about one checkpoint per 142 small writes. But a
  regression to "step every command" passes the whole suite. Add an upper
  bound on checkpoints per command (my `TestZZub5NoCheckpointStorm` is
  enough). This backs the doc's cost line.
- **N3, U7/U8: the near-limit step path has no test.** Both rules are safe
  as written: without the fallback a near-limit command would be refused,
  and without charging the rotation the writer's own limit would block. Both
  are reached only on a volume filled with Trim off. Add one case to
  `TestTrimAfterFullWithoutTrim`: a volume whose segment or frame limit
  leaves room for a remove but not for a remove plus a rotation, so that the
  remove succeeds without the step and a later one takes it.
- **N4, doc scope.** The dc5 bullet sits in the Trim section ("With it off
  nothing below applies"), but nfsdev's pointer change applies with Reuse on
  and Trim off too. One clause would fix it.

## 7. Trial merge, short

Clean and green; see section 5. Note for CI: `fsservice` and `storagecrash`
need more than 5 minutes each, so a loaded runner can reach Go's 10-minute
default timeout.

## 8. Still missing before Trim could go on for the lab

From Durability part 3 ("When Trim may go on outside tests", plan 6/Q15),
the reviews and this one:

1. **o55 (S7):** power cuts on FreeBSD/ZFS during writes, truncates,
   commits, trims and the redo. Now also during a step (SEAL, then cut),
   during gc5's undo and during dc5's pointer write. Plan 6's measurements 1
   and 2 must be repeated on ZFS. Nothing of Trim has run on FreeBSD or ZFS.
2. **gc5 merged.** It has the undo and J0 at every start. With Trim on, a
   refused start cannot fall back to genesis (S6, K3), so a torn tail or a
   record ahead of the journal loses the volume for good, where Trim off
   would rebuild.
3. **9c5:** the torn-tail command for the cases gc5 leaves (kill or power
   cut inside a write, a failed undo). It is more important with Trim than
   without, for the reason in item 2. The design passed. Building waits for
   gc5 and o55, and if o55 shows no torn tails on ZFS, it may stay a design.
4. **A way to switch it on in the lab.** Only `nfsdev.OpenTrimming` exists.
   The daemon has no key ("a daemon key from its own task"), and the NFS
   guest path (`docs/NFS-guest-path.md`) would need to use it. Lab tooling
   in `tools/lab/` has nothing for it either.
5. **Replicated profiles.** `configure` does not refuse Trim with a
   `Protocol` set. That is from S6, not new. q65 says replicas must argue
   ID reuse again, and a partner catching up from trimmed frames is not
   covered. Until that task exists, the lab should run Trim only in the
   disposable local profile, and `configure` should refuse Trim with
   `Protocol`.
6. **A runbook for turning Trim on for an existing volume.** A volume that
   filled with Trim off needs freeing commands before it grows again (N3,
   section 2).
7. **N1 to N3 of this review:** tests for `redoDue`, the storm bound and the
   near-limit step.
8. **ac5 and hc5:** neither ID appears in the repository, its branches or
   its history, so I cannot say what they cover or whether they belong
   here. They must come from the task list.

**PASS**

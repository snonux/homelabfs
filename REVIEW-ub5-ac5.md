# Durability review of ub5-trim-runs and ac5-many-releases

> **What:** independent durability review of two branches, with a verdict for
> each. **When:** before merging either one; drop this file at the merge.
> **Sections:** verdicts, Blocking, Non-blocking, What was run, Not checked.

Report only; no product code was changed. Reviewed on 2026-12-23:

| Branch | Commit | Verdict |
|---|---|---|
| `ub5-trim-runs` | `a6b2b2889f4ac34ccd5c36723a728fae04c2c1e1` | **PASS**, with non-blocking findings N1 to N4 |
| `ac5-many-releases` | `0daf039a4f62877fa0aefd6bf3859ec6c8f25f27` | **BLOCKED** by B1: one of its own tests fails every time. No durability fault found |

No acknowledged write was lost, and no file that a later start needed was
deleted, in any run below. "By reading" marks what was not run.

## Second round of ac5: `43d26304`: **PASS** for the merge into main

It replaces the BLOCKED above. B1, N5, N6, N7 and F1 to F3 are closed. Findings S1 to S5 do not block.

- **Nothing needed is lost.** No code reads the citations of a RECLAIM: apply takes the object and its two revisions, the format checks only their
  stream kind. Every release stays a frame of its own, and the store still refuses a reclaim while a pin is active, so snapshots and pinned readers
  hold the object as before. The trims of gb5 delete sealed parts of origin streams by floors and never follow a citation. (By reading.)
- **Same at replay and on every node.** The writer chooses once and journals the result; replay and replicas take the frame. This round changes no
  product code in apply, journal, index or storage. The tests replay both forms in a fresh workspace. (Two real nodes: not run.)
- **Citations a trim dropped** (run, both forms, every citation at or below the floor): reclaimed, and three more starts serve.
- **`ENOSPC` and crashes.** Between the forms nothing is on disk: the first is refused before its first append. `ENOSPC` inside the reclaim's frame
  (both forms), or the SEAL or OPEN before the long one, at none, half or all of its bytes: the service blocks, never tries the second form, and
  the next start ends without the object. The branch's power cuts and kills pass, but cover the long form only.
- **500 KiB left, worn file removed, then other files until refused:**

  | Pins | Way | Citations | Bytes left | Further removes |
  |---|---|---|---|---|
  | 4,100 | unlink | 1 | 510,187 (was 104,782) | 279 (was 57) |
  | 4,100 | start sweep | 1 | 511,602 | 279 |
  | 4,000 | unlink / start sweep | 4,001 | 114,187 / 115,602 | 62 / 62 |

- **F1 holds.** Followed word for word at 37 limits, the old limit took the volume in all 34 cases where the line's condition was met; at 31 of them
  100 creates followed (not at 16 frames, 6 and 8 segments). With 0 to 29 creates more before the change back, 16 limits, 480 starts: none refused.
- **S1:** at 5 segments and at 10,000 and 20,000 journal bytes use never fell to half (60 starts, 300 creates), so the advice never ends. Safe, as
  the larger limit serves. Say in the line or the spec that such a limit must stay raised.
- **S2:** a list that fits one frame is never shortened. With 4 KiB left (8 KiB segments) the start sweep reclaims an orphan with 100 pins and leaves
  one with 50; 4,000 pins still take the room of about 217 removes. As before ac5; the newest release alone would do there too.
- **S3, mutants.** 14 of 16 are found: tiers of both forms, either form missing, none or the oldest cited, a false "done", each part of the new
  lines. Two survive: going on after a block (also under the `ENOSPC` runs: the failed writer refuses anyway) and the ID not given back. Test or mark as caution.
- **Merge with main `b71b815d`:** no conflict; `go test ./internal/...` passes (99 packages); the tests of this round also pass with `-race`.
- **S4, merge with xc5 (`a4fa17b6`): not automatic.** Conflicts in `journal_budget.go` and `lifetimes.go`, and `reclaim_limit_test.go` does not compile
  (`want`). Use `settle` for both `delete(s.orphans, ...)`, else the reported owed bytes stay too high; call `orphanStays` on both ways out.
- **S5:** resolved so, fsservice, daemoncli, metrics, admin, storage and nfsfront pass but for three tests that need an orphan no frame can hold:
  `TestHistoryUseCountsUnreclaimableOrphans`, `...ForgetsAReclaimedOrphan`, `...ChangesWithoutAFrame`. Build them from missing room, as for B1.
  The metric and its alert then mean "no room", not "opened too often": change their texts.

## Follow-up: `efaa8378` (N1 to N4 on ub5): **PASS**

- **N1 closed.** Both callers of `trimTo` hold `sourceCut`, taken once; the order (`sourceCut`, `tail.mu`, `trim.mu`) is unchanged. The new
  test passes with `-race` and reports the race with the old code put back.
- **`roomFor` is exact:** equal to a full search for commands 1 to 3,000 (both shares) and 7 I/O sizes; above its first value every limit holds.
- **Trim off: nothing changed.** All new code returns at once; `TestPaceOffWithoutTrim` passes. No stuck volume went unlogged, at up to 25 fill levels of 7 limits.
- **F1, non-blocking, fix before Trim is used outside tests: the line's advice can mislead.** "Change something, and start with the old value
  again" is too little. After 1 to 5 changes at 4,096 frames (1 to 10 at 40 segments) the old limit **refuses the start** (`NO_SPACE`,
  "journal segment limit"); a volume that could be read no longer starts until the limit is raised again. 20 changes were enough in every case
  but F2. Say: keep the larger limit until the used value is well below the old one.
- **F2, non-blocking:** with `Apply.MaxBytes` equal to `Segment.Recovery.Limits.Bytes`, as the NFS budget sets them, the line names only the
  first. Raising it alone freed nothing (0 of 40 changes admitted). Name both.
- **F3, non-blocking:** `logFullHistory` can make `New` fail where it served before: a context cancelled after `WorkspaceReady` (run; the next
  start serves), or a sweep commit that fails just then (by reading). Safe, but a log line should not refuse a start: drop the error. No new wait.

## Blocking

### B1 (ac5): `TestSkippedReclaimLeavesACleanEnd` always fails

    go test ./internal/fsservice -run '^TestSkippedReclaimLeavesACleanEnd$' -count=3

- `0daf039`: fails 3 of 3, `blocked_refusal_test.go:68: fixture: 0 orphans,
  want the one whose reclaim is too large`. `a6b2b28`: passes.
- Cause: the fixture (100 pins, 8 KiB segments) needs a reclaim that no frame
  can hold. ac5 shortens that reclaim, so it now succeeds. The test was not
  adapted. It is the only failure in `go test ./internal/...` on `0daf039`.
- The product looks right. A probe made the same skip by a byte limit: one
  orphan, the clean end equals the writer's end, and the next start with the
  normal limit reclaims it. But no test holds this property any more.
- Fix: build the skip from missing room, as `TestShortReclaimNearLimit` does,
  and keep the clean-end check.

## Non-blocking

### N1 (ub5): data race on the anchor at a start with Trim on

- `trimLeftovers` (`internal/fsservice/trim.go:169`) reads `s.anchor` without
  the source lock, after `openTrim`. The start sweep's last commit can run
  `trimJournal` at that moment and write it (`trim.go:110`). New in `a6b2b28`.
- To reproduce: hold the sweep's last commit at `storage.layer-dropped`,
  release it when `WorkspaceReady` returns, and put a 3 ms sleep between
  `openTrim` and `trimLeftovers`. `-race` then reports it. Without the sleep,
  60 held starts did not.
- Effect: none found. With a stale anchor forced in 60 of 60 starts, no trim
  failed and every volume served and restarted. By reading, a torn copy could
  only give a false trim failure, because `TrimClosed` checks the floor
  against the next OPEN before it unlinks.
- Fix before Trim is used outside tests: read the anchor under the source lock.

### N2 (ub5): a volume filled with Trim off can stay full at any limit

- Fill a volume with Trim off by creates until they are refused, then by
  removes until those are refused. Switch Trim on and start five times.
  With `Apply.MaxFrames` 100, 200, 512, 2048 and 4096 every create and remove
  was refused in all five starts; the floor stayed 0. The start logged nothing.
- Filled by creates only, the same volumes recovered in the first or second start.
- Cause: a step needs a SEAL, and removes may use the history to its end.
- Not a regression: the volume was already full. But the spec is not right.
  "Small limits" says "may stay full" only for the smallest limits, and "What
  it does not cover" says a few removes are enough. State the case and the way
  out (a larger limit), and log it at the start.

### N3 (ub5): smaller points about the limits

- The comment at `roomFor` says that its first value is never too large. It
  can be: 53 frames where 51 are enough, 672,568 bytes where 672,565 are. The
  error is on the safe side. `TestTrimNamesSmallLimits` cannot see it: it
  compares the logged value with itself.
- With Trim switched off after it was on, leftovers also count against
  `Apply.MaxBytes`, though a start does not count them there (by reading). The
  volume takes fewer commands than it could; Trim on frees them.

### N4 (ub5): after the harness change, lockstep cases no longer overlap commands and trims

`lockstep` now waits for a pending trim before each client command. That is
right for its purpose (see (e)). The overlap is now left to the tests with a
free committer.

### N5 (ac5): a shortened reclaim can take the room of later removes

- With Trim off, near the byte limit, a file with 4,100 released pins was
  unlinked with 500 KiB of journal left:

  | | Bytes left after the unlink | Further removes |
  |---|---|---|
  | `a6b2b28` | 510,585 | 281 |
  | `0daf039` | 104,782 | 57 |

- The reclaim is not charged to the unlink and leaves what the service owes,
  but not what a user needs to remove files. By reading, the start sweep does
  the same to a volume that already holds such an orphan, so an upgrade alone
  can use this room. The spec should say so, or the reclaim should leave a share.

### N6 (ac5): a surviving mutant

Without `delete(s.orphans, ...)` at the top of `shortReclaim`, the selected
tests still pass. By reading only a reclaim that fitted at the unlink and no
longer fits later needs that line. Add a test, or say that it is extra caution.

### N7 (ac5): a RECLAIM can cite releases that a trim just dropped

By reading: `protectTier` may wait for a trim after the list was copied. No
reader uses the list, and the model with worn files and restarts passed. The
rule in the spec ("gapless tail of the retained releases") should allow it.

## What was run, by question

- **(a) Deleting something still needed.** Real front end and pointer:
  processes killed at the pointer write, before and after each unlink and
  after the directory sync; the next start killed too; then Trim off, then on
  twice. All 8 cases kept the data; the Trim-off start unlinked nothing.
  Simulated power cuts of the journal: 72 volumes of 25 starts, more than
  1,200 cuts, unsynced file data and names kept or dropped at random, trims
  failed at each stage, Trim switched. No name was lost or invented.
- **(b) Acknowledged writes.** Checked by name in the runs above, and by the
  random model (36 volumes, extended by random Trim switches, worn files and a
  comparison of the count with the disk). No difference.
- **(c) The count.** Writer and disk agreed in files and bytes after every
  start and before every stop, also with failed trims. With Trim always on, 48
  volumes with cuts, 24 of them also with failed trims, had no refusal. See N2 for the exception.
- **(d) Small limits.** At exactly the logged value (frames, operations,
  bytes, segments) no create or remove was refused, also with a worn file
  between them. See N2 and N3.
- **(e) The changed harness still finds its faults.** See the last four rows
  below. The unchanged harness passed 10 of 10 runs of
  `TestEntriesAreDeterministic` beside other load.
- **(f) Trim off.** One fixed workload with four restarts, Reuse on and off,
  with and without reclaims: journal, payloads, file names and answers are
  byte for byte the same at `fb170c9`, `30f0b9a`, `a6b2b28` and `0daf039`.
  `index.db` differs between two runs of one binary, so its bytes prove
  nothing. Opens, writes, syncs and renames on the journal are equal from
  `30f0b9a` on; the extra syncs over `fb170c9` are J0 (gc5), not these branches.
- **(g) Many releases.** 100, 4,000 and 12,000 pins: the reclaim cites 102,
  4,002 and 4,096, and the list in memory is gone afterwards. The unlink takes
  0.27 s and allocates 130 MiB in total at both 4,000 and 12,000, so the cost
  stops growing at 4,096. Before the reclaim the list grows with the retained
  history, whose limits bound it, as before.

Mutants, all undone:

| Mutant | Found by |
|---|---|
| leftover files, or their bytes, not counted | `TestWriterCountsLeftovers`, `TestFullVolumeWithLeftoversStarts` |
| `Released` ignores leftovers | `TestWriterCountsLeftovers`, `TestTrimWithSmallLimits` |
| room for a SEAL counts leftovers | `TestWriterCountsLeftovers` |
| no trim at the start; before the pointer; with Trim off | `TestStartUnlinksLeftovers`, each time |
| oldest releases cited (array, segment); one too few | `checkCited` in several tests |
| reclaim admitted as owed; its `NO_SPACE` returned | `TestShortReclaimNearLimit` |
| the orphan stays owed | **nothing** (N6) |
| a redone Truncate keeps the sums above the cut | `TestCrashCoverage`, the T3 case among others |
| clause D recorded as T | `TestT3StateRejectsTheWritesSum`, `TestCrashCoverage` |
| the redo commit raises the floor | `TestCrashCoverage`, a K4 case |
| the wait before each command undone (harness) | `TestEntriesAreDeterministic`, in 10 runs under load |

The first seven rows ran against the tests on limits, leftovers or worn files,
the storage rows against the crash table and four harness tests.

Suites without `-race`: `go test ./internal/...` on `0daf039`, one failure
(B1). On `a6b2b28` the packages apply, fsservice, journal, nfsfront and
storage with their subpackages: no failure.

This file is not in `docs/Index.md`: the index is at its limit of 200 lines, so
`doc_index.py check` fails on this branch with or without a line for it.

## Not checked

- No lab, no FreeBSD, no ZFS and no real power cut. The power cuts were
  simulated for the journal only; index and pointer were on a real file system
  and saw process kills. A pointer torn by a power cut, or synced without its
  directory entry, was only read: the start then ends before any trim.
- `-race` ran only on the two anchor probes, not on the suites.
- Replicas: by reading, trims run only in the service's own stream. No test
  with a replica that lags behind a trim was run.
- Pins held over a trim, and unlinked files that stay open over a restart,
  only as far as the random model makes them.
- Fenced releases together with a shortened reclaim, and more than one worn
  object near a limit.
- The other work that `ub5-trim-runs` merges (candidate-2, the guest gate, the
  undo of a failed write) was not reviewed, only covered by the suites.

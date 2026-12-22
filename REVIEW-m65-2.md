# REVIEW m65, round 2: narrow re-check of K4, T3, the merge and the flakes

- Reviewed: `origin/claude/m65-s6b-harness-gaps-lcgy7t`, code c2ef95af. It
  sits on the merge 0f58ff97 (origin/main 620dc365 into the implementation
  2bc414d9). The report REPORT-m65.md is in f77afc8f.
- Round 1: REVIEW-m65.md on `m65-review-1` (94b1e142). Report only; no code
  changed on the task branch. `uname -n`: `vm`. No lab hosts were used.

## BLOCKING

**B1. Meta `redo-unverified` over-counts: an L0 entry is counted as an
acceptance record (product defect, since 2bc414d).** This is the cause of
the worker's second flake, `Meta redo-unverified: epoch 84 from 83 total 1`.

- `lastRedoValue` (`internal/storage/redo_merge.go:216-236`) computes Total
  and the digest by `Scan(index.Redo, prefix []byte{1}, ...)`. It takes
  every key that starts with `0x01`.
- But the redo bucket also holds the L0 entries, keyed by the raw 16-byte
  allocation (`redo_l0_store.go:114`, `want[string(k[:])]`). Allocations
  come from `crypto/rand` (`fsservice/reservation.go`), so each object in
  the suffix plan has a 1 in 256 chance that its L0 key starts with `0x01`.
- Such an entry is then counted in Total and hashed into the digest of
  "the acceptance records". `loadRedo` (`redo_l0.go:216-223`) tells the
  two kinds apart by length (16 against 25); `lastRedoValue` does not.
- The spec says otherwise: Durability 03, "Acceptance records and the
  residual", and S6b plan 01, "Cleanup", say that P+1 stores the total and
  the digest *of the acceptance records*.
- The wrong value is durable. It is shown on every later start as the last
  redo (`last_redo_unverified=`, `ReuseStatus.LastRedo`), so the operator
  sees a residual that never happened. It is a false report, not data
  loss. The live count (`s.rd.count`, `redo_unverified=`) is right, so the
  two disagree.
- Deterministic reproduction (scratch test in `internal/storage`, not
  committed): `redoFixture` with one acceptance record, plus one extra L0
  entry whose allocation's first byte is `0x00`, then `0x01`.
  `lastRedoValue` gives `Total 1`, then `Total 2, want 1`.
- The existing fixtures never see this, because `uuid(n)` always starts
  with `0x00`.
- Under the harness, `recover.serving#1/redo2/reuse/trim`, 64 `-race` runs,
  16 at a time: 1 failure, `after child 2: Meta redo-unverified: epoch 76
  from 75 total 1`. In that run, instrumentation of both merge paths
  (`blocks.go`, write and truncate) logged **no** acceptance at all.
- With a one-line scratch fix (skip keys with `len(k) != acceptKeyLen` in
  `lastRedoValue`): 256 of 256 `-race` runs pass. The deterministic test
  passes, and `TestRedo*` in `internal/storage` passes.
- It is not timing. `-race` and load only vary the allocations and how
  often the case runs. Any run, raced or not, fails at the same rate.
- Fix:
  - Count and hash only `len(k) == acceptKeyLen && k[0] == 1`, as
    `loadRedo` does.
  - Better, give L0 entries a prefix byte of their own. That is a format
    change, so it needs the plan's say.
  - Add a unit test with an allocation starting `0x01`, for both Total and
    the digest.

## NON-BLOCKING

**N1. K4: resolved.**
- `trim-before-unlink#1` and `trim-unlinked#1` in
  `redo2/.../entry-before_apply#92/serve`. The second child redoes, commits
  P+1, serves the rest and is killed in T2.
- `k4State` proves where. The kept record is P+2: `Epoch ==` Meta
  redo-unverified's epoch + 1, so T2 belongs to P+2 (no P+3 is committed).
  Its floor equals P's next_floor recorded after child 1 (`floorDue` makes
  the entry leave a P with a next floor above its floor, so T2 has a
  segment to unlink).
- It also checks: guard on, redo bucket gone, and the oldest segment kept
  (before-unlink) or gone (unlinked). The usual reopen and model check then
  runs over both children's acknowledged commands (`reports.then`).
- My mutants:
  - MK3, a floored normal commit puts only `s6b-epoch`, not `s6b-open`:
    both K4 cases fail.
  - MK1, T2 trims to `NextFloor` instead of `Floor`: survives K4.
  - MK2, the redo commit also runs T2: survives K4.
  - MK1 and MK2 leave a state reopen accepts at these points. Neither is
    caught by the crash cases, but both are killed by
    `TestTrimRunsAfterTheRereadOnly` (`trims at floors [20 30 40]`; `T2 ran
    for the redo commit`). So the behaviour is guarded, and K4's state check
    does what the plan row asks.
- The worker's own K4 mutants (guard dropped after a redo, leftovers of an
  interrupted trim refused, trim before the record) are plausible, and two
  of them match mine.

**N2. T3: resolved.**
- `recover.redo-write#last/redo2/.../entry-truncate-cut#cut/truncate` kills
  at the redo commit's first cut, after the suffix's last op, the redone
  Truncate.
- `t3State` proves it was redone and finished:
  - the payload is 1000 bytes (the redone write had made it 4096);
  - block 1's sum is zero. That sum survives the entry kill and is cleared
    only by the Truncate's `writeGroups`, its last step, in the same group
    record as block 0;
  - a durable clause D record.
- `TestT3StateRejectsTheWritesSum` shows the former kill point (the write's
  `sum-updated`) fails this check. The former case stays, as F5.
- My mutant MT1, the redone Truncate keeps the cut block's old sum (in the
  redo only), survives T3, and it is equivalent there. The redone write at
  100..150 merges block 0 from the 1000-byte file (zeros above 1000), so
  its sum already equals the cut block's. `TestRedoMergeRule` (E3),
  `TestRedoOverAPayloadAhead` and `TestRedoRefusesMismatchAboveThisPassCut`
  kill MT1.
- The `t3State` comment "the cut block's sum does not match" suggests that
  check discriminates. In this workload it cannot: only the length and
  block 1 do. Say so in the comment.

**N3. Merge 0f58ff97: sound.**
- Conflicts were only in `child_test.go` and `harness_test.go`. The
  `--cc` diff keeps:
  - S6b's arms, labels and child list;
  - l65's `SlowWorker`, `killInTurn` (also for `SlowCommit`) and held
    commit;
  - the child output on not-reached.
- The timed `SlowCommit` sleep goes, as on main. `SlowCommit` is still used
  only by main's own hard-limit cases.
- The renames `hold` to `holdWorker` and `tail(string, int)` to `lastBytes`
  are complete (vet and build are clean).
- With today's origin/main 9b0caf29: `git merge-tree --write-tree`
  gives a clean tree (b00a1a86), with no conflicts.

**N4. Flake `redo entry left a suffix outside the bounds the case needs`:
harness only, fails red only.**
- `entryFits` (`harness_test.go:76`) runs after the entry child and only
  decides whether to retry it (`entryTries = 8`). The product may commit
  as far as its background committer gets, so a short suffix is legal
  state.
- After 8 misses the case fails red with `errEntryShort`. It never passes
  green.
- No product defect: no run of mine showed a wrong state behind it.
- To make it deterministic, have the entry child fix the kept record
  instead of sampling it:
  - block the committer (failpoint `Block` on `storage.commit-flushed`, as
    l65's held arm does) once the record the case needs is durable;
  - then arm the `before_apply` kill at the op that gives the wanted
    suffix: `entryFrames` frames past it, or past the tail's `need` op
    while `avoid` is still in the kept layer;
  - for Serve, also once `floorDue` holds.
- The table would then need no retry loop.

**N5.** The report's "Open" section calls both flakes harness flakes. B1
shows the second is a product defect. Correct it when the report is
dropped.

## Runs (c2ef95af unless noted)

| Command | Result |
|---|---|
| `go test -count=1 -v ./internal/storage/storagecrash` | ok, 370 s. `TestCrashCoverage` 175 cases, the 3 new ones included; `TestT3StateRejectsTheWritesSum` ok |
| The 3 new cases plus the 2 truncate tails, via a scratch runner over `runCase` | 5/5 pass; mutants as in N1 and N2 |
| `go test ./internal/storage ./internal/fsservice`, with MK2 and MT1 | killed as stated |
| `recover.serving#1/redo2/reuse/trim` x64, `-race -parallel 16` | 1 failure, B1 (no acceptance logged) |
| The same x256 with the scratch fix of B1 | 256/256 pass |
| `git merge-tree --write-tree origin/main(9b0caf29) c2ef95af` | clean |

The scratch worktrees under the session's scratchpad are kept and were not
deleted.

## Verdict

**BLOCKED** on B1 (a product defect from 2bc414d, which the K4 and T3 work
did not cause).

K4 and T3, my two blocking items from round 1, are resolved. The merge is
sound and still merges cleanly. The short-entry flake is harness-only and
fails red.

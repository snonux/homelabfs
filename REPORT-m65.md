# REPORT m65: S6b harness gaps K4 and T3

- Branch: `claude/m65-s6b-harness-gaps-lcgy7t`, from
  `claude/m65-s6b-impl` 2bc414d9.
- Commits: 0f58ff9 (merge of origin/main 620dc36), c2ef95a (the fix), then
  this report alone, to be dropped at merge.
- `uname -n`: `vm`
- Product code: unchanged. Neither new case exposed a product defect.

## What changed

- **K4** (`s6b_gaps_test.go`): two new cases,
  `trim-before-unlink#1/redo2/.../serve` and `trim-unlinked#1/redo2/.../serve`.
  - The second child redoes the suffix, commits P+1, serves the rest of the
    script and is killed in T2 of P+2.
  - After the kill, `k4State` checks: the kept record is P+2 (one above
    Meta `redo-unverified`'s epoch), its floor is P's next_floor, the guard
    is on, the redo bucket is gone, and the oldest segment is still there
    (or gone, for `trim-unlinked`). Then the usual reopen and model check,
    over both children's acknowledged commands.
- **T3**: `recover.redo-write#last/redo2/.../truncate`, killed at the redo
  commit's first cut, after the redone Truncate's sums.
  - `t3State` checks: a durable clause D record, a 1000-byte payload, the
    cut block's sum matching it, and no sum for the block above.
  - `TestT3StateRejectsTheWritesSum` shows the former kill point fails this
    check (4096-byte payload: the Truncate had not been redone).
  - The former T3 case stays, relabelled F5.
- Plan 02 section 4 (rows K4, T3), plan 03 section 9 and
  `Storage-crash-harness.md` say the same.
- **Merge**: conflicts only in `child_test.go` and `harness_test.go`, with
  main's l65. Renamed for clashes: `child.hold` to `holdWorker`,
  `tail(string, int)` to `lastBytes`.

## Red first

Each mutant was applied in a throwaway copy. "Old suite" is
`internal/storage` and `storagecrash` without the new cases, the seeds and
the two long measurements.

| Broken behaviour | New case fails with | Old suite |
|---|---|---|
| Guard dropped by the first commit after a redo commit | both K4: `guard not on a floored record: s6b-open false (0), s6b-epoch false (0), record 14 floor 108` | survives (its one failure was the flake below) |
| A start refuses the leftovers of an interrupted trim | K4 before-unlink: `reopen refused: ... the journal starts at 80, after neither the floor 108 nor the next floor 130`; K4 unlinked: the same kind at the second reopen | also dies |
| Trim runs before the record that names the floor commits | both K4: `killed at record 13, want P+2 = 14` | also dies |
| Pass 2 forgets earlier passes' acceptance records | T3: `unverified "D": count 1, records []` | also dies |
| The redone Truncate keeps the sums above the cut | T3: `block 1 still has its sum: the Truncate's sums are not written` | also dies |

A sixth mutant (the redo commit raises the floor) survives K4 and T3: it
leaves the same state here. `TestTrimFloorTrailsByOne` kills it.

## Checks

| Command | Result |
|---|---|
| `go test -v ./internal/storage/storagecrash` | ok, 236 s; `TestCrashCoverage` 175 cases (172 + 3), 200 seeds |
| `HFS_CRASH_SEEDS=60 go test -run TestCrashSeeds` | ok; 49 of 60 reached in each of the two soaks |
| New cases alone, 30 plain and 48 `-race` runs (8 processes at once) | all pass |
| `go test -race` on storage, fsservice, apply, journal/{emergency,record,segment}, index, failpoint | all ok |
| `go test -race ./internal/storage/storagecrash` | **first run FAIL (564 s), second run ok (628 s)**; see below |
| `go build ./...`, `go vet ./internal/...`, doc index, size, README, links | ok |
| `golangci-lint run ./internal/storage/...` | 1 finding, `apply_local_test.go:559`, the same file as on main |

## Open: the crash table is flaky under -race

- The first full race run's log was cut, so its reason is not known.
- Repeats of the race suite without the long measurements: 2 runs passed,
  then 4 failed, each with one `redo2` case at `redo entry left a suffix
  outside the bounds the case needs`. No new case failed in any run whose
  log was kept, and no data race was reported.
- It is not new: at unmodified 2bc414d, 3 of 5 race runs of
  `TestCrashCoverage` failed, two for this reason and one with
  `recover.serving#1/redo2`: `Meta redo-unverified: epoch 84 from 83 total 1`
  (`lastRedoKept` expects 0). Under load both also occur without `-race`.
- Review round 1 lists the first as non-blocking. It was left alone, as the
  assignment is exactly K4 and T3. It fails red, never falsely green, but
  the post-merge run will likely meet it. It needs its own small task.

## Decisions

- K4 kills at P+2 exactly, not at "some later trim". P+1 keeps P's floor
  and next_floor, so P+2 trims only if P's next_floor is above its floor.
  The entry (32 KiB interval, 92nd apply) leaves such a P; `floorDue`
  checks it.
- T3 uses the reviewer's first option (`redo-write#last`), so no new
  failpoint in product code.
- The other non-blocking review items were not touched.

## Next

Narrow re-check of c2ef95a, then merge. Trim stays off by default.

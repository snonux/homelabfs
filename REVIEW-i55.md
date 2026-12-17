# Review round 2 for task i55

Reviewer host: `vm` (`uname -n`), cloud container. Branch reviewed:
`claude/write-scaling-test-counters-34imei` at `48fbd56`, checked only against
the round-1 report (`f42ace7`, kept in git history of this branch). Diff
reviewed: `git diff 91b87a0 48fbd56`.

```text
Review round 2 for task i55
Checks run:
- `ask` CLI and crap-check.sh: not available in the cloud (not blockers).
- go build ./... : ok. go vet on fsservice, journal/..., workstats: ok.
  gofmt -l internal/: clean.
- Non-root run (user `tester`, uid 30033, own GOROOT/GOMODCACHE/GOCACHE/TMPDIR
  copies, GOPROXY=off):
  go test -count=1 -timeout 60m ./internal/{workstats,fsservice,apply,storage}
  ./internal/journal/... : all ok (fsservice 41 s).
  go test -race -count=1 -timeout 60m, same packages, same user: all ok
  (fsservice 263 s, apply 143 s, segment 75 s), exit 0.
- New tests: TestWriteWorkCountersAllCounted, TestPlanPassesCountVisited,
  segment.TestReadBackCountsRecoverAndReader PASS; the four
  TestWriteWorkBounded* still SKIP as known failures, now naming
  "(needs f55 as well)" for file-size, files and data.
- Table regeneration: HFS_I55_MEASURE=1 TestWriteScalingMeasure on 48fbd56.
  Reread column matches the doc at every point checked: history 74/273.5 KiB,
  674/1751 KiB, 4034/10024.6 KiB; file size 34/175 KiB, 34/2095 KiB,
  46/8244.6 KiB; files 40/178.3 KiB, 634/498.3 KiB. The other counters are
  identical to round 1 (deterministic, unaffected by the new hook); times are
  indicative.
- Mutants (separate worktree, restored after each):
  M4 reader.go RecordRead(len(data)) -> RecordRead(0): KILLED
     (TestReadBackCountsRecoverAndReader).
  M5 mutation.go admitPlan Visited(len) -> Visited(0): KILLED
     (TestPlanPassesCountVisited).
  M6 recovery.go new RecordRead hook removed: KILLED
     (TestReadBackCountsRecoverAndReader).
  M7 plan.go Visited drops len(image.Entries): KILLED
     (TestPlanPassesCountVisited).
  M8 recovery.go:274 Hashed(len(data)) -> Hashed(0): SURVIVED (see
     NON-BLOCKING 1).
- No test at the merge base removed or edited (diff vs d55b108 adds four
  test files only). No golden, wire or format change.

Round-1 items:
- BLOCKING (Recover scan not counted): FIXED. recovery.go:193 adds one
  RecordRead per frame after consume succeeds, inside scanFile, which is the
  scan Recover runs (recovery.go:75). Single atomic add, no change to results,
  ordering or error returns. The table's reread column is regenerated (about
  exactly 2x, as the new segment test proves for a full read from the start),
  the column text says "by the Recover scan and by segment.Reader, so each
  frame counts twice", and the History cause names segment.Recover and
  apply.Advance as two full passes ("about four records per earlier commit":
  4034 at 1000 commits). README says the same. Note: Recover is also called
  from cursor.go:90 and checkpoint.go:65, so those scans are counted too; the
  label "Recover scan" covers them, and the i55 measurement path does not use
  them.
- N1: DONE. TestWriteWorkCountersAllCounted asserts all ten counters move for
  one write plus commit; M4 and M5 now killed by the new targeted tests.
- N2: DONE. knownFailures values and the comment above them say
  "needs f55 as well".
- N5: DONE. "6 fsyncs per regular file, 5 per directory, per export" matches
  storage/image.go syncObject (identity.json + payload for Regular, then four
  SyncDir calls).
- N6: DONE. record/frame.go import moved to its own group.
- N7: DONE. README paragraph rewrapped to under 80 columns.

BLOCKING: none

NON-BLOCKING:
1. docs/Performance.md (new sentence after the regression tests paragraph)
   and the commit subject say the three tests "pin every hook, so a lost hook
   cannot make a dimension look bounded". They pin every counter and four of
   the 17 hook sites individually (reader.go:149, recovery.go:193,
   plan.go:32, mutation.go:542). A counter with several sites (Hashed has 8,
   Encoded 4, Visited 3) can lose one site unnoticed: M8 removes the Recover
   scan's Hashed hook and every test passes. In practice the lost site would
   still leave the dimension growing through the other sites, so this is not
   a false pass of the bounded tests today. Suggest rewording to "pin every
   counter, and the read-back and plan hooks individually".
2. The Performance.md bullet for "Number of files" has a short line
   ("per export) and copies the") left from the edit; rewrap.
3. Merge with f55 (unchanged from round 1): README and Performance.md will
   conflict textually; f55's root-cause text and this table now agree on
   Recover + Advance, so keep both. f55 touching segment/reader.go or
   recovery.go would also need the two RecordRead hooks kept, and
   TestReadBackCountsRecoverAndReader will flag it if f55 removes a pass
   (its "want 2x" then needs updating, which is the intended signal).

Verdict: PASS
```

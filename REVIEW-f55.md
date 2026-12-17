# Review round 2 for task f55

Branch `claude/commit-cost-journal-history-r16bgk` at 2c632c1 (merge 3dc6b34
of main ef4ac25, then the round-1 fixes). Host: `vm` (cloud). There is no
`ask` CLI and no crap-check script here, so `ask info` and CRAP were not run.
Neither counts as a blocker. Per the observer's rule, this round checks only
the two round-1 blocking points and their tests.

```text
Review round 2 for task f55
Checks run:
  go build ./... ok; go vet fsservice, apply, segment: clean; gofmt -l internal: clean
  go test -count=1 fsservice, apply, segment, workstats: ok (fsservice ok 3 of 3 as a package)
  go test -count=1 -run TestPrefixCheckUnderSteadyLoad ./internal/fsservice: FAIL 6 of 6 (see B1)
  go test -race -count=1 -timeout 60m on the 21 non-9p importers of fsservice/apply/segment/workstats:
    all ok, exit 0 (simtest 1531 s, fsservice 143 s, apply 114 s, segment 79 s)
  9p packages without -race (controlledruntime, viewcontrol, guestbridge, runtimeprep,
    controlledvalidation): ok
  tools/docs check_doc_size.py, doc_index.py check, check_readme_size.py: ok
  No test deleted (git diff --diff-filter=D origin/main...HEAD -- '*_test.go': empty)
  Mutants (5 run, 3 killed): see below
  ask info / crap-check: not available (cloud)
BLOCKING:
  B1. internal/fsservice/commit_tail_test.go:569-641 (TestPrefixCheckUnderSteadyLoad):
      the "steady load" is not steady. The 16 writers reach the fixture's
      history limit (apply MaxFrames 4096) after about 1630 commits, about 4 s
      in. The service then blocks (WaitReason operation-failed-preserve-state,
      SourcePosition 4097, applied 4095), the writers' Dispatch fails, and
      the load stops. Two consequences:
      (a) /passes fails when run alone: 6 of 6 runs here, at line 619 "a
          healthy journal failed the background check". The state is Blocked
          from the history limit, not from the check (tail.failure is nil).
          It passes inside the whole package only because the package's other
          tests slow the writers. A test whose result depends on what else
          runs is a failing test.
      (b) /damage is a false pass. With the share removed (mutant M1 below)
          it still passes, 3 of 3: "corrupted segment found under load after
          4.2 s". That is when the load died at the frame limit and the check
          ran idle. Its bound cannot catch this: it uses the journal size at
          the END of the load (about 1750 pieces of 1 KiB, so 2 x 35 s + 1 s =
          71 s). The pass itself covered about 205 pieces. /passes uses the
          same end-of-load size (bound about 36 s for a pass that takes about
          4 s). Only its "shared == 0" check and the lucky timing of the stop
          make it red without the share.
      The Durability.md text built on this test is wrong in the same way:
      "keeps sixteen writers running so the queue never empties" (it empties
      at the frame limit) and "the corruption was found only after 7 s, in a
      gap of the load" (it was found after the load had ended).
      Fix: keep the load below the history limit (a larger MaxFrames/MaxBytes
      in this fixture, or writers that stop at a commit budget well under it);
      take n from the journal size at the pass start (or from tail.pieces of
      one pass), not at the end; require that the load is still running when
      the pass ends or the damage is found (for example: the commit count is
      still rising and the WaitReason is journal-prefix-check-failed, not
      operation-failed); then correct the Durability.md sentences.
      How to see it: go test -count=1 -run 'TestPrefixCheckUnderSteadyLoad/passes'
      ./internal/fsservice. Print x.service.Status() at line 619.
NON-BLOCKING:
  - The pass bound undercounts by up to one piece per segment. CheckVerified
    reads each segment in its own pieces (ceil per segment), but `pieces` in
    prefixPass and in Durability.md is ceil(total / PieceBytes). The schedule
    and the bound slip by up to (segments - 1) x max(Pass/pieces,
    BusyInterval): with 16 MiB segments, about 6 s on 27 min at 1 GiB under
    load (0.4 %). The magnitudes ("5 min up to about 190 MiB", "about 27 min")
    still hold, but "at most" is not exact. Count pieces per segment, or state
    the bound as "+ one piece per segment".
  - Mutant M3 survives: removing workstats.Hashed from history.add
    (advance_appended.go:180) fails no test. Storage hashing moves the same
    counter, so TestWriteWorkCountersAllCounted cannot see the loss. The hook
    is present and in the right place, but nothing pins it. A small apply-level test with a workstats snapshot
    around AdvanceAppended would pin it.
  - prefixPass is now 65 lines (47 at the merge base), over the 50-line limit.
    The `before` closure could become a small type or method.
Verdict: BLOCKED
```

## Point 1: guaranteed share (starvation)

- **Bound.** Piece k is read at max(start + k*Pass/pieces, lastRead +
  BusyInterval), and lastRead is set before the read, so the read and hash time
  falls inside the interval. By induction a pass ends by start + pieces x
  max(Pass/pieces, BusyInterval) = max(Pass, pieces x BusyInterval). The
  stated + BusyInterval is slack. Taking one piece per segment into account
  gives the correction above. At 1 GiB with 64 KiB pieces that is 16384
  x 100 ms = 27.3 min. One Pass (5 min) covers 3000 pieces, about 187.5 MiB.
  So the figures "about 190 MiB" and "about 27 min" are correct.
- **Cost.** 10 pieces/s x 64 KiB = 640 KiB/s. At about 55 us per hash that is
  about 0.055 % of a core. 640 KiB / 300 commits is about 2.1 KiB per commit.
  All correct.
- **No commit lock.** The commit path holds `tail.mu` for the whole of
  advanceSource (commit_tail.go:181). The check takes `tail.mu` only to copy
  the verified-segment list (prefixPass:285-295, checkSegment:354-359,
  368-373), never during the read or hash (`segment.CheckVerified` runs
  unlocked). It never takes `s.mu`. A commit can wait for one copy of a few
  structs at most. The claim holds.
- **Does the test fail without the share?** Mutant M1 (the busy loop never
  breaks for the share): TestPrefixCheckIdleAndUnderLoad fails ("read 0
  pieces, want 1..13") and /passes fails ("no second pass completed under
  steady load"). This matches the commit's Red first line. /damage still
  passes (B1b).
- **Durability.md.** It states the bound under load, the share, its cost and
  "cannot be turned off". The test numbers and the "gap of the load" sentence
  are wrong (B1). The idle wording ("within two passes") stays.

## Point 2: i55 counters

- `workstats.RecordRead(len(data))` is in Cursor.scanFrame after consume
  (cursor.go:239). `workstats.Hashed(len(e.Bytes))` is per appended frame in
  history.add (advance_appended.go:180).
- The "history" knownFailures mark is removed. TestWriteWorkBoundedByHistory
  passes: reread=2 records / 4.9 KiB at both small and large history, and
  hashed 233.8 KiB against 245.7 KiB (payload-dominated).
  TestWriteWorkCountersAllCounted passes.
- Mutant M2 (no RecordRead): the test fails, "counter reread-records did not
  move". Killed. Mutant M4 (mark put back): the test fails, "history is now
  within its bound: remove its knownFailures mark". Killed. Mutant M3 (no
  Hashed): survives (non-blocking above).
- Merge 3dc6b34 alone is not green (the hooks come in 2c632c1). That is
  acceptable for a --no-ff merge of the head, as the card says.

## Mutants

| # | Change | Result |
|---|--------|--------|
| M1 | share never taken (busy loop waits as before) | killed by IdleAndUnderLoad and /passes; /damage survives |
| M2 | no RecordRead in scanFrame | killed (CountersAllCounted) |
| M3 | no Hashed in history.add | survives |
| M4 | "history" knownFailures mark restored | killed (BoundedByHistory) |

## Round-1 non-blocking items

All seven were addressed in 2c632c1:
1. M9 prefixShape after a rotation: tested (cursor_tail_test.go).
2. Identity after a rotation: Extend now compares it, and Durability.md says so.
3. M4 redundant failure flag in tailBound: removed.
4. rebuildTail TOCTOU: it now pins only frames equal to the applied history,
   and exactly their count, else ErrPrefixChanged.
5. Restart reads the journal twice: stated in Durability.md.
6. AdvanceAppended and appendHistory are now under 50 lines (but prefixPass
   is now over 50).
7. The commit-message correction about 65536 against 16 KiB is in the 2c632c1
   message.

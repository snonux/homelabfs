```text
Review round 1 for task d65
Reviewer host: vm (uname -n), cloud container, 4 CPUs, go1.26.0.
Branch: claude/worker-card-task-3qofcc (9a10ffc) against origin/main 1185b5d
(merge base 32866c0 + l15 + progress report; the diff is the one commit).
No `ask` CLI and no crap-check script in the cloud: card steps 1 (ask info)
and 6 not run; neither counts as a blocker. Criteria taken from the task
text and REVIEW-a65.md notes 1-6 (origin/a65-review-1).

Checks run:
- Read AGENTS.md, docs/Direction.md "Current direction". Not guest-path
  work; no Takeover.md or takeover code touched, so no Cache domain rule
  check needed.
- go build ./... ok; go vet ./internal/storage/... ok; gofmt -l clean.
  golangci-lint: not run (installed binary built with go1.25, module
  targets go1.26: "can't load config").
- Tests at the merge base vs HEAD under internal/storage: none gone, two
  added (TestVerdict, TestTornReservationReopens).
- go test -count=1 on internal/storage, storagecrash and every package
  importing internal/storage incl. tests (go list -deps -test, 33
  packages; the frozen 9p packages controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation without -race): all ok,
  8m08s.
- go test -race -count=1 on the same set minus the frozen five (28
  packages, default 10m timeout, all in parallel on 4 CPUs): 26 ok, incl.
  storage 209 s and storagecrash 255 s; fsservice
  (TestManyRestartsManyFiles) and replication/simtest hit the 10 min
  package timeout, no DATA RACE anywhere. Rerun as docs/Test-automation.md
  says for race runs (go test -race -count=1 -p 1 -timeout 55m): fsservice
  ok 715 s, simtest ok 604 s. Neither package is touched by d65.
- storagecrash alone without -race: 27-28 s (200 seeds: 187 reached their
  point, all pass); under 2 minutes as required. The commit's 18-22 s is
  plausible for an idle machine. TestTornReservationReopens/0 and /50
  SKIP as known failure d65-F3 (INVALID), as documented.
- Function lengths (go/ast): every function in storagecrash and
  applyWorkAt/prepareWork <= 45 lines. Over 50 in apply_local_test.go
  only the untouched invalidVariants 314, randomOperation 132,
  TestApplyLocalMatchesFull 53 (recorded under Gaps).
- Docs: check_readme_size ok, check_doc_size ok, doc_index.py check ok,
  check_links on both changed docs ok. Storage-crash-harness.md is now 169
  lines with its summary block; it is not on the oversized list.
- F3 claim verified against code: fsservice.reserve (reservation.go:117)
  opens allocation-*.hfr O_CREATE|O_EXCL, then WriteAt 104 bytes, Sync,
  SyncDir; loadReservations (reservation.go:59) returns fsapi.Invalid for
  any file whose size is not 104. A kill between create and write leaves
  a refused volume. Pre-existing; not introduced here.
- Red first: present in the commit (TestVerdict against the seeds' old
  rule; inflight case with arming bypassed; checkReclaims off-by-one).
- Mutants I ran (separate worktree):
  M1 killWhenInFlight kills regardless of in-flight -> killed
     (TestCrashCoverage: "hard-limit-wait#0/live/inflight: killed with no
     client command in flight").
  M2 checkReclaims ignores orphans in the count -> killed
     ("cut#6/live: 0 retired + 1 orphans, want ... counted once").
  M5 verdict drops the InFlight check on outNone -> killed (TestVerdict).
  M6 verdict accepts unknown outcomes (F1/F2 strings) -> killed
     (TestVerdict).
  M3 waitReclaimed returns nil at once -> SURVIVED (see NON-BLOCKING 2).
  M4 tornReservation drops the "one file shorter than 104 bytes" test
     (any INVALID refusal with a create in flight = known F3) -> SURVIVED
     the whole package; it turns 2 of the 6 stale-index mutant kills into
     outTorn ("the stale-index mutant failed 4 of 6 cases"), and nothing
     fails (see NON-BLOCKING 1).
- Scope: test-only plus the goimports regroup in types.go (no semantic
  change); no production wiring, no v1/E2 golden or format touched.
  Direction item 4 not engaged (no new wiring).
- Criteria: notes 1 (200 seeds, timed), 2 (shared verdict, F1/F2 refusal
  fails anywhere, consistent with b65), 3 (hard-limit-wait with a
  mutating command in flight; no hook needed, coverage table shows the
  case ends "in-flight applied"), 4 (checkReclaims/waitReclaimed), 5
  (splits incl. applyWorkAt), 6 (types.go imports): all addressed and
  exercised.

BLOCKING: none

NON-BLOCKING:
1. The F3 escape hatch is not pinned by a negative test.
   internal/storage/storagecrash/harness_test.go:277-293 (tornReservation)
   decides which refusals become the passing outcome outTorn. Nothing
   checks that a refusal outside that exact shape still fails: mutant M4
   (drop the short-file condition) passes every test and silently absorbs
   2 of 6 stale-index mutant kills. A small table test for tornReservation
   (INVALID + create + one 50-byte file -> true; INVALID + create + no
   short file -> false; INVALID + write in flight -> false; non-INVALID ->
   false), or asserting in TestStaleIndexMutantDies that no case ends
   outTorn, would pin it. Worth doing with the F3 fix task at the latest.
2. waitReclaimed (harness_test.go:350-359) is redundant as written: M3
   (return nil at once) survives because afterReopen's second reopen
   already checks reclaimed=true for armReap. Not wrong; either drop it or
   note it as the early (first-reopen) check.
3. Accepting F3 as a known failure is a stated default (fail closed
   elsewhere, test-only task, recorded in the commit and
   Storage-crash-harness.md F3). It needs its own task before the S4 crash
   claims are called complete; the merger should open it (no ask CLI
   here). The mark is self-clearing: TestTornReservationReopens fails once
   the volume reopens.
4. hard-limit-wait#0/live/inflight relies on verdict to prove the
   in-flight shape; setting InFlight:false on that case (mutant M7) still
   passes, because the case then kills at the first hit with nothing in
   flight, an allowed outcome. Fine as built; the coverage table row
   (2 | 1 | 1 | 0) is the evidence it ends applied.
5. Timing claim: doc says the table runs in about 4 s and 200 seeds in
   18-22 s; on this container I saw the package at 27-28 s on its own and
   TestCrashCoverage at about 9-10 s while the -race run was going. Both well inside budget;
   consider "about 20-30 s" if it is re-measured.
6. golangci-lint could not run here (binary go1.25 < module go1.26); the
   merger should run it locally.

Verdict: PASS
```

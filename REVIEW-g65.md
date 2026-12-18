```text
Review round 1 for task g65
Branch: claude/worker-card-task-6dhq8e (f602a438), base origin/main merge base
e0afc074. The card's branch path was a broken placeholder (a scratchpad path),
so I reviewed the branch the header names. Reviewer host: uname -n = vm.

Checks run:
- No `ask` CLI and no crap-check script in the cloud container (neither is a
  blocker). The criteria are from the task text in the card.
- Read AGENTS.md and docs/Direction.md "Current direction". This is not
  guest-path work, and docs/spec/Takeover.md and takeover code are untouched,
  so the Cache domain rule does not apply.
- go build ./... ; go vet ./internal/storage/... ./internal/failpoint/...: OK
- go test -count=1 on the changed packages and every package that imports
  internal/storage or internal/failpoint (go list -deps -test, 29 packages,
  including daemoncli and the frozen 9p packages controlledruntime,
  viewcontrol, guestbridge, runtimeprep and controlledvalidation without
  -race): all ok.
- go test -count=1 -race on the same set minus the frozen 9p packages: all ok.
  fsservice (1012 s) and replication/simtest (970 s) passed only with
  -timeout 60m. With Go's default 10-minute timeout both timed out while two
  race batches ran at once. That is test runtime under load, not a failure
  this change causes.
- HFS_CRASH_SEEDS=60 TestCrashSeeds: PASS (51 of 60 seeds reached their
  point). TestStaleIndexMutantDies: PASS (6 of 6 cases kill the mutant).
  TestProgressPlantReachesOpen: PASS.
- TestCrashCoverage -v: the g65 rows match the doc's coverage table exactly.
- Mutants I made myself:
  1. Removed the hook call at storage.object-identity (format.go): killed.
     Three "the child finished without reaching the point" errors.
  2. Made apply.checkProgress refuse a non-empty progress root that has no
     APPLIED: killed. All four progress.* cases fail with INVALID.
  3. Removed the hook call at storage.format-marker: killed. Both replay
     cases fail as not reached.
  4. (Test-side) plantProgress("applied-tmp-written") plants nothing:
     SURVIVED (see NON-BLOCKING 1).
- No lost tests: comparing test-function names at the merge base and on the
  branch finds none missing. One was added: TestProgressPlantReachesOpen.
- No v1/E2 golden, testdata or format file changed.
- Production change is hooks only. Seven `_ = s.point(...)` calls in
  storage/format.go, blocks.go and catalog.go. s.point is a no-op when
  storage.Config.Failpoints is nil, and nothing in fsservice or daemoncli
  sets it, so the default path is unchanged. Reservation code (f65) is
  untouched.
- Red first: present in the commit message (TestStorageNames and the
  harness build failed before the change).
- Claims checked against the code: reservation size of 104 bytes and the
  scan refusal (fsservice/reservation.go:59). checkProgress reads APPLIED
  and its image (apply/progress.go:42,56). Format hit 1 is data and hit 2 is
  journal (format.go:433). The flock is on volume.json (lifecycle.go:72).
  initVolume writes volume.json last (initialize.go:79). The harness gives
  fresh data, journal and progress roots per start (volume_test.go:178-184).
- Doc checks: check_doc_size, doc_index.py check, check_links (the two
  changed docs), summary_blocks and the tools/docs unittest all pass.
  Storage-crash-harness.md: 199 lines, 15,080 bytes, with a summary block.

BLOCKING: none

NON-BLOCKING:
1. internal/storage/storagecrash/harness_test.go:532 (plantProgress) and
   :518. The four progress.* cases assert only that the reopen succeeds.
   They would still pass if a step planted nothing (mutant 4 survived).
   TestProgressPlantReachesOpen proves that the plant reaches the progress
   root, but only for "applied-garbage". Suggestion: in each progress case,
   stat the planted file after the reopen.
2. docs/design/Storage-crash-harness.md, daemon row. The claim is that a
   kill before volume.json "leaves no volume, and serve refuses". In fact
   the partial volume directory stays (initialize.go:76-78: "An interrupted
   attempt remains preserved and cannot be reinitialized"), so a new
   Initialize on it is refused as well. No case in any package kills
   initVolume between VOLUME_INIT and volume.json; daemoncli/crash_test.go
   kills a serving writer. Recording the refusal as correct rather than as
   F4 is a defensible default: nothing was acknowledged, and AGENTS.md says
   to preserve failed resources. Even so, the row should say that re-init is
   refused too, and the missing case belongs in the Gaps list.
3. The task says "every file ... a crash case in the a65 harness". The
   publication, checkpoint-package, retention, origin-source and daemon
   files have none. The doc justifies each one (no fsservice.New path
   writes them at S4) and lists them under Gaps, so I accept this as a
   scoped default. The merger may want a follow-up task once a service path
   writes them.
4. Function length. These were 50 lines or fewer at the base and are now
   over: tableCases (harness_test.go, 51 lines) and Store.ensureObject
   (format.go, 53 lines, a production function grown only by hook lines;
   the task allows only hook changes there, so splitting it belongs in a
   later task). These were already over 50 and grew: TestCrashCoverage
   (53 to 62 lines) and reopen (67 to 70 lines).
5. Doc wording: "checkProgress ... reads only APPLIED" should say "reads
   APPLIED and the image it names". The "about 8 s" table time is
   load-dependent (about 15-17 s here); harmless.

Verdict: PASS
```

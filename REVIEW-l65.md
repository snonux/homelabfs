```text
Review round 1 for task l65
Reviewed: origin/claude/worker-card-task-0g9tsc (982196a) against origin/main
  (merge base 07c1ea2; main has moved, and the branch merges cleanly into it,
  checked with git merge-tree). Host: uname -n = vm (cloud container, 4 CPUs,
  go1.26.0).
Checks run:
- No `ask` CLI and no crap-check.sh in the cloud: neither was run (not a blocker).
  golangci-lint is installed but built with go1.25 and refuses the go1.26
  module: it was not run.
- go build ./... : ok. go vet ./internal/storage/... : ok. gofmt -l storagecrash: clean.
- Importers: no package imports storagecrash (it holds tests only), so the
  changed and importing set is the package itself.
- go test -count=1 ./internal/storage/storagecrash : ok (68.9 s).
- Under load: GOMAXPROCS=1 + 6 busy-loop CPU hogs on 4 CPUs, 12 runs of
  -run 'TestCrashCoverage$|TestHardLimitUnderLoad$' : 12/12 PASS (about 70 s each).
  Each run includes both hard-limit cases and the S5 recover.redo-write and
  redo-committed cut13 cases.
- HFS_CRASH_SEEDS=60 go test -race -count=1 ./internal/storage/storagecrash : ok (240 s).
- Frozen 9p packages without -race (controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation): all ok.
- Mutants, each run with -run TestHardLimitUnderLoad:
  M1 no release at the end of the workload : killed (the negative case's child
      hangs and fails after its timeout, 186 s)
  M2 no hold (the pre-l65 behaviour without the sleep) : killed, both cases
      "finished without reaching the point" (this confirms the red-first claim)
  M3 kill at every hit : killed (the negative case is killed with nothing in flight)
  M4 no release of the held commit at a passed hit : killed (hangs until the
      5-minute test timeout)
  M5 kill at hit Nth+1 instead of Nth : SURVIVED (see NON-BLOCKING 4)
- Doc checks: check_doc_size.py OK; summary_blocks and links OK. The harness
  doc is 338 lines / 24126 bytes on the branch and 351 / 26301 merged with
  main (limits are 600 lines and 48 KiB).
- Tests: no Test function was removed (killWhenInFlight became killInTurn and
  kept its behaviour for InFlight); TestHardLimitUnderLoad is new. No golden or
  format files were touched. Only storagecrash test files and its design doc
  changed, so no production wiring changed and the default path is unchanged.
- Functions: all under 50 lines (the longest is runCase, 41, which this task
  did not change). The comments match the code.
- Deadlock check: the worker's own index writes (writeGroups, payload sums,
  dropAllSums) use idx.Update, so a hold inside the commit's Update
  (commit-pages) would block the worker on bbolt's writer lock. commit-meta
  comes after Update returns and holds no lock (runCommit takes s.mu only
  after commitIndexAfter). The waits on job.done are waitLayer (the hit),
  flushLayer (Export, VerifyIndex, RecoverDone, Close) and waitCommitted
  (Close). None of these runs during an armLive workload except the
  background pass, which runs off the worker, uses a 24 h default and is
  cancelled at close. Close runs after the end-of-workload Disable. No
  deadlock found on the normal paths.
- Releases: kill (SIGKILL, so nothing is left to release); a passed hit
  releases through holdCommit's re-Enable, which releases the replaced
  activation; at the end of the workload, Disable(commit-meta) runs before
  report D and close. See NON-BLOCKING 1 and 2 for two narrow gaps.

BLOCKING: none

NON-BLOCKING:
1. child_test.go:86-89 and 206-208: nothing orders the end-of-workload
   Disable(StorageCommitMeta) on the main goroutine against killInTurn's
   holdCommit. Suppose an apply reaches the hard-limit hit and is passed (not
   in flight, or not the Nth) at the same moment the workload ends. Then
   killInTurn can re-enable the hold after the Disable, Close's final commit
   blocks at commit-meta, and the child hangs until its timeout. This needs an
   apply that is not covered by the last acknowledged command (for example a
   reclaim frame applied after the Release reply). I did not prove that such an
   apply exists, and none of my runs hung. Suggested fix: a mutex-guarded
   "ended" flag that holdCommit checks, or do the end release through the
   killInTurn goroutine.
2. child_test.go:207: if a pending commit fails before commit-meta (C4/C5
   error, or a before() refusal with Reuse), hold.Triggered() never closes, so
   killInTurn never releases the hard-limit hit. The child then hangs to its
   timeout instead of failing at once with the commit error. This happens only
   on an error path, and the end result is still a failure.
3. The kill now leaves a different crash state. Before l65, the pending commit
   at the kill slept inside its index transaction at commit-pages, so the
   index did not yet hold the closing layer. Now the kill comes after the
   bbolt commit (commit-meta, before reread and drop), so the closing layer is
   already in the index. The task's check is not weakened: the point is still
   reached with a commit pending, and the commit-pages cases still kill with
   the transaction open. But the harness doc's "Held commit" bullet should say
   in one sentence that the hard-limit kill now finds the pending commit's
   index transaction already committed.
4. Mutant M5 (kill at hit Nth+1) survives, because hard-limit-wait#1 gets a
   second hit too. Neither test pins which hit is killed. This could be pinned
   by recording the hit count in the K report or by asserting it in
   TestHardLimitUnderLoad.
5. recover.redo-write and redo-committed cut13: the worker made no code change
   and recorded a gap. That is acceptable: both passed in all 12 of my loaded
   runs, on top of the worker's 200 runs and the delay sweep. The miss is not
   the hard-limit pattern (a timed wait in the harness). It comes from a
   timing-dependent first-child state: the kill at apply 13 races the
   asynchronous committer, which decides which interval is lost and so whether
   the redo refuses the reuse. The doc admits that this dependency still
   exists. If it recurs, the deterministic fix is to pin the first child's
   commit state at the cut kill (for example, wait until no commit is pending
   before killing at ApplyBeforeApply), not to weaken the verdict. The new
   not-reached diagnostic, which quotes the child's output tail with the
   refusal reason, makes that diagnosis possible.
6. golangci-lint could not run (go1.25 binary, go1.26 module). This is an
   environment gap and should be rerun where lint works.
7. Docs: the harness doc is within limits (351 lines / 26301 bytes after
   merging with main), and main's +13 lines in the same doc merge cleanly.

Verdict: PASS
```

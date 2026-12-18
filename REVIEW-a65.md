```text
Review round 1 for task a65
Reviewer host: vm (uname -n); cloud container: no `ask` CLI, no crap-check
script (neither counts as a blocker). Task branch:
origin/claude/worker-card-task-11m1hx (68ae9e3, 5d2c419), base origin/main
merge-base 2781a8f6.

Checks run:
- go build ./... ; go vet ./internal/storage/... ./internal/failpoint/: ok.
- gofmt -l internal/: clean. golangci-lint: not run (installed binary is
  go1.25, module targets 1.26: "can't load config").
- go test -count=1 on the 29 packages that import storage or failpoint,
  tests included (go list deps + test imports), frozen 9p packages
  (controlledruntime, viewcontrol, guestbridge, runtimeprep,
  controlledvalidation) included without -race: all ok (plain=0).
- go test -race -count=1 on the 24 non-frozen ones (-p 4, default 10m
  timeout): 22 ok, no DATA RACE; internal/fsservice
  (TestManyRestartsManyFiles 9m5s) and internal/replication/simtest timed
  out at 10m under load. Rerun -race -p 1 -timeout 55m
  (docs/Test-automation.md: race runs of the slow packages need a larger
  timeout): fsservice ok (686 s), simtest ok (575 s), no DATA RACE.
  So all 24 pass under -race.
- go test -race -run TestCrashCoverage ./internal/storage/storagecrash: ok
  (20 s).
- TestCrashCoverage + TestStaleIndexMutantDies -v: ok in 5.5 s; the table
  prints all 19 registered names plus the 3 segment stages; the mutant
  fails 6 of 6 cases ("fresh replay destination: INVALID").
- My mutants (worktree; storagecrash TestCrashCoverage+TestCrashSeeds),
  all killed:
  M1 committer.go hook(): fp.Hit removed -> cut/commit-*/layer-dropped
     cases "the child finished without reaching the point": FAIL.
  M2 blocks.go applyPayload: pwrite drops the last byte of each write ->
     FAIL in TestCrashCoverage and TestCrashSeeds.
  M3 blocks.go openIndex: keep the stale index always (no rebuild at
     start, production path, not the harness switch) -> FAIL in both.
- Docs: doc_index.py check OK; check_links.py on both docs OK;
  check_readme_size/check_doc_size OK; summary_blocks.py --base
  origin/main OK. S4 plan 592 lines / 42,292 bytes (under 600 / 48 KiB);
  Storage-crash-harness.md 118 lines (no summary block needed, has one).
- Claims checked against code: production never sets
  storage.Config.Failpoints (grep: only the field and the harness);
  failpoint.New registries cannot enable a point; with a nil registry
  hook() returns the same no-op and openIndex removes index.db as before
  (default path unchanged; existing storage tests pass). F2's "fsservice
  admits no Recovery.Repair" is true (service.go:664 refuses a Repair);
  "missing/incomplete OPEN" comes from segment/recovery.go:202. No test at
  the merge base removed (only new test files). No golden/format touched;
  no Takeover.md or takeover code touched.

BLOCKING: none

NON-BLOCKING:
1. Seeds: the plan 4.4 asks for 200 seeds in the normal suite; a65 runs 8
   (recorded in the plan and the harness doc). 60 seeds take ~5 s, so 200
   fit easily inside the task's 2-minute budget. The soak is an env var
   (HFS_CRASH_SEEDS), not a build tag; acceptable but not "tagged".
2. TestCrashSeeds does not apply the rotation() guard that
   TestCrashCoverage applies: an F1/F2 outcome at a non-rotation point
   (e.g. apply.before_apply) counts as "reached" instead of failing
   (harness_test.go:630-637).
3. storage.hard-limit-wait's one case ends "killed, nothing in flight", so
   plan 4.2's row "the waiting command is not acknowledged" is reached but
   not exercised with a mutating command in flight.
4. Reap arm: the release/reclaim that follows the acked unlink is not
   bracketed by S/A, so durable() is moot there; plan 4.1's "reclaim
   applied once / duplicate refused" is checked only through the
   read-back, not as its own assertion.
5. Function length (card: under 50 lines): harness_test.go TestCrashChild
   88, runCase 81, reopen 60, TestCrashCoverage 57, runChild 51;
   workload_test.go node.run 54. Production: applyPayload 66 -> 71 and
   Store.Apply 103 -> 105 lines (already over 50 at the base; a65 adds the
   hook lines).
6. types.go puts the failpoint import inside the standard-library import
   group (goimports style).
7. The plan says the harness is "used by apply, storage and fsservice
   tests"; it is self-contained so far (recorded under Gaps). Ways (a)
   simulator crash and (c) injected EIO/ENOSPC are not built (recorded).
8. F1 and F2 are real refusals on a crash inside a segment rotation: F2
   makes a volume unopenable without an operator after one SIGKILL. They
   predate a65 and are recorded with the default taken; they need their
   own task before the S4 crash claims are called complete.

Verdict: PASS
```

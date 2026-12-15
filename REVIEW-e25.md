```text
Review round 1 for task e25
Reviewed: origin/e25-225-followups (7b625ba) against origin/main; one commit.
Host: uname -n = vm (cloud; no lab access).
Checks run:
- No `ask` CLI and no crap-check.sh in the cloud: `ask info e25` and the
  CRAP check were not run (not counted as blockers).
- go build ./... : ok. go vet internal/controlledvalidation
  internal/controlledruntime : ok. gofmt -l : clean.
- go test -count=1 ./... : all ok except internal/labrunner
  TestFaultSupervisorOwnedSignals ("exited child signalled") under full-suite
  load; it passes alone on the branch (-count=3) and on origin/main. The
  diff does not touch internal/labrunner: load flake, unrelated.
- go test -race -count=1 ./internal/controlledvalidation : ok (55 s).
- go test -race ./internal/controlledruntime : hit the default 10 min
  timeout on this 4-CPU VM (package unchanged by the diff); rerun with
  -timeout 40m: pending at commit time (updated in a follow-up commit).
- tools/lab/retained9p: python3 -m unittest : 576 tests, 1 error
  (test_pod_fixture reads /proc/self/attr/current, EINVAL without SELinux),
  same on origin/main. The new test_release_eagain tests pass.
- tools/lab: python3 -m unittest : 658 tests, 3 failures, 1 error
  (test_native_single_node transport context, test_fill_delta r33->r34,
  test_guest_lock_probe_faults SIGINT cleanup, test_runtime_guard record
  failure). The same four fail identically on an origin/main worktree;
  the diff touches no tools/lab/*.py.
- Mutants (each applied, test run, reverted):
  PM6 inventory stat back to dirs-then-files -> 2 failures (killed);
  payload_entries dirs-first everywhere -> 4 failures (killed);
  release `index < files` -> `index <= files` -> 1 failure (killed);
  pendingHolder back to the full scan (no early return) ->
    TestPendingHolderStopsAtTheFirstHolder fails (killed);
  errHolderFound mapped to found=false -> 2 failures (killed);
  MaxClaimEvidenceBytes 4744 (stale) and 4708 (too small) -> worst-case
    test fails (both killed);
  HSt field re-added and filled -> 2 failures (killed).
  Bound check: the worst-case test passes at 4709 and fails at 4708, so
  the worst case is exactly 4709 as the commit and R34-1 note say;
  TestObserveClaimEvidenceFitsReply still passes.
- Scope: changes only internal/controlledvalidation (reserve_hold.go,
  evidence_claims.go, tests), tools/lab/retained9p/guest.py and its test,
  docs/lab/R34-1-release-eagain.md and README.md. No internal/fsservice,
  normalnode or daemoncli change; no v1/E2 golden or format changed.
- Red first: commit records failing outputs for both index tests and for
  TestPendingHolderStopsAtTheFirstHolder; the mutants above reproduce them.
- pendingHolder callers: checkPendingStage (ledger.go:464) and
  checkReserveHold; both use only the first holder and (found, err); the
  only behaviour change is that a decode error after the holder no longer
  replaces WouldBlock. forEachPendingCandidate returns fn's error unwrapped
  and walks keys sorted, so "first" is deterministic. Nothing relied on
  the full scan.
- HSt consumers: no code or tool parses ClaimEvidence.Holds fields
  (controller.py/guest.py mention Holds only in comments). Remaining HSt
  mentions are in r35/r36 run sheets, the r35 evidence README and the
  zq3-run-plan daemon row, all describing the already-built r35/r36 daemon,
  so they stay true as history.
- Functions: release_steps ~29 lines, inventory ~27, pendingHolder 15.
  Comments match the code.
BLOCKING: none
NON-BLOCKING:
- guest.py: the inventory record's `entries` order changed (files now
  first), so a retention record written by a pre-e25 guest.py cannot be
  released by the e25 guest.py: authenticate() fails closed with
  "retained payload inventory changed" and preserves everything. Within a
  run both steps use the same pinned guest.py, so no current flow breaks;
  a one-line note in R34-1-release-eagain.md (or the next fill's run
  sheet) that releases do not cross the e25 guest.py boundary would save
  a confusing refusal if a z15 resume ever spans a re-pin.
- docs/lab/zq3-run-plan.md daemon row lists `HNo`/`HOp`/`HSt` for the r35
  daemon; correct for those bytes, but the next fill's daemon row should
  drop HSt when the daemon is rebuilt (the commit's "Gaps" already says
  the next fill must re-pin guest.py and the daemon).
- TestPendingHolderReportsAnEarlierDamagedCandidate asserts
  *json.SyntaxError; fine, but it pins the decoder's error type rather
  than "not WouldBlock and not nil". Optional.
Verdict: PASS
```

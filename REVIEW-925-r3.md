```text
Review round 3 for task 925 (PM-7, T10 precondition after T9's block)
Reviewed: origin/925-pm7-t10-precondition (179d4416) against origin/main
Reviewer: Fable 5.2, effort medium (round 3 of a stuck task, docs/Direction.md)
Host: local laptop (the tests need the local toolchain and C exporter fixture)

Scope
- git diff origin/main...179d4416 touches README.md, docs/lab/r35-premortem.md,
  docs/lab/zq3-run-plan.md and internal/controlledruntime/lifecycle_lostreply_test.go
  only. No serving path, no patch, no golden, no docs/lab/results. OK.
- 179d4416 (the round-2 fix) changes only comments in the test file; the test code
  is byte-identical to what round 2 ran its five mutants against (all killed), so
  those mutant results still hold. I did not repeat them.

Checks run
- gofmt -l internal/controlledruntime: clean. go vet ./internal/controlledruntime: OK.
- go test -race -count=1 -v -run 'TestLifecycleT10PreconditionAfterBlockedLostReply|LostReply'
  ./internal/controlledruntime/ under systemd-run MemoryMax=6G MemorySwapMax=0:
  PASS (47.3 s). All three new subtests pass:
  lease-released-before-block-reaches-zero, lease-released-after-block-reaches-zero,
  lease-never-released-stays-nonzero.
- Full package, same cap: go test -race -count=1 -timeout 60m ./internal/controlledruntime/:
  ok, 1948.7 s (the laptop was loaded, load average 11-25), exit 0, no race reported.

1. Mechanism, checked against the patches (line numbers are patch-file lines)
- Exempt list: 0002:2407-2421 hfs_after_block_operation holds VIEW_RELEASE, VIEW_RETIRE,
  DRAIN_WRITE, GAP_RESOLVE, ABANDON. VIEW_WAIT is not on it. Matches the text.
- VIEW_RELEASE goes through hfs_view_exchange, which takes after_block from that
  list (0004:4093) and passes it to hfs_session_poll_halt (0004:4026). So the
  exchange itself is exempt. "unexpected lease release status" is real (0004:4560).
- hfs_mmap_dispose (0004:6725-6736) only moves the lease to the cleanup record and
  queues the work. hfs_mmap_cleanup returns at once when control->error is set
  (0004:6647-6648, "retained in control->cleanup with exact source ownership"), before
  any hfs_lease_release (6663, 6684, 6691) or hfs_view_retire (6709). True as stated.
- control->error is written only by hfs_mmap_fail (0004:5911). The poll worker reaches
  it through hfs_mmap_poll_failed when hfs_mmap_poll_send's hfs_control(VIEW_WAIT)
  fails (0004:6256, 6336-6356). hfs_control derives the exemption from the same list
  (0003:2362-2367), so a blocked session's VIEW_WAIT halts with -EHOSTDOWN
  (0003 hfs_session_poll_halt, 0002:2388-2391 hfs_transport_halt). hfs_mmap_poll_busy
  retries only -EAGAIN on an unblocked session (0004:6219-6224). True as stated.
- The other release callers (0004:6853 pressure, 7436 discovery lease, 8159 re4) need
  new work on m0 or a live control (pressure and retire works check control->error,
  6863, 7519), so they do not empty a parked lease on a blocked m0 either.
- zq3-r26: README:86 says "Leases 1 and Tickets 4 at the failure OBSERVE (seq 5) ...
  its view worker stopped with a lease still held". The quote and the "T1's failure
  OBSERVE, without a quiesce" aside are right; the r26 fill did have --step quiesce
  (20261128-zq3-r26-filled-plan/run-sheet.md:3544) and r26 stopped at T1.
- All four places now say the same thing: zq3-run-plan.md:1427-1489 (mechanism, the
  former "only if" sentence is now "depends on m0 holding no lease when its view
  worker stopped", steps 1-5, r26 aside), README.md:35-43, the test's doc comment
  (lifecycle_lostreply_test.go:182-209) and r35-premortem.md PM-7 (:219-231). None
  still claims that the quiesce releases a blocked m0's leases, and none still
  claims that a blocked session cannot send VIEW_RELEASE. The pre-existing T10 row
  (zq3-run-plan.md:1068) and the r34 sheet text (run-sheet.md:5302-5312) agree.

2. Run rule (zq3-run-plan.md:1463-1489)
- Step 1: correlate.py `quiesced` (correlate.py:748-757) raises Refused on Leases or
  Reservations != 0, Recall not False, Matches not True, and writes no RESTART.
  "No workaround" lists every tempting one (manual restart, repeated quiesce,
  unmount m0, guest reboot, session retirement). T10 and T11 unrun. Right and safe.
- Step 2: keeps t10-post-quiesce.json and points at guest dmesg; T8 only with its
  request, then Phase 11 guard-SIGTERM branch. Matches the filled sheet
  (r34 run-sheet.md:503-504, 604-606, 5302-5305).
- Step 3: a non-zero count is the expected PM-7 outcome, a finding only if dmesg
  shows something else. This follows from the mechanism above. It does not hide a
  product defect: T10 and T11 stay unrun (a partial result never completes zq3,
  zq3-run-plan.md:1045), the counts and the OBSERVE are kept, and the product
  question is carried out of the run in step 5 instead of being decided at run time.
- Step 4 (z15, T9 must repeat) and step 5 (design question for Paul: should
  hfs_mmap_cleanup still release and retire through the exempt exchanges after its
  VIEW_WAIT failed on a blocked session; guest kernel change and rebuild) are
  correct, and the question is named precisely.

3. Tests
- Subtest names match what they model. The comment now says that the
  released-after-block case models a guest that still issues the release and that
  the patched guest's quiesce does not once the worker has failed; the
  never-released case is called the expected one. Both are true to the patches.
- The never-released subtest pins Leases 1, Reservations 0, no Recall, Matches true,
  Fenced 0, before and after peer traffic. That is the host half of the run rule.

BLOCKING:
- None.

NON-BLOCKING:
- zq3-run-plan.md:1474-1481 (step 3): the rule names what "something else" looks
  like, but not the positive sign of the expected case. The guest logs it once per
  session: "9p-hfs: session <uuid> view control worker stopped, error -112, ... at
  VIEW_WAIT ..." (hfs_mmap_fail, 0004:5913-5926; -112, -EHOSTDOWN, is the errno the
  halt path gives, not verified in a run). Suggest one
  sentence: the expected outcome is confirmed by that line for m0's session at step
  VIEW_WAIT; a non-zero count without it is a finding. This makes the
  classification checkable instead of a default.
- docs/lab/r35-premortem.md:236: "covered? No. NEW TASK (small)." is stale now that
  925 is that task. Other PM entries on main are in the same state, so this can go
  with a general pre-mortem status pass.
- docs/lab/r35-premortem.md:232-234: the "guess" (Leases 0 likely) is unchanged and
  is now the whole basis for T10 running in r35. The run plan says honestly that no
  run has shown it. Fine as is; r35's T9 post-CALL OBSERVE will show the count
  before the quiesce and is worth a line in the run record either way.
- lifecycle_lostreply_test.go:283-284: blockAfterLostReply's comment says "session 0
  then sends nothing more", but the released-after-block subtest sends a release
  after it. "the helper sends nothing more for session 0" would be exact. Cosmetic.
- r35-premortem.md:227-228 still has the over-long wrapped sentence round 2 noted.
  Cosmetic.
- Candidate rebuild: not needed (test and docs only). Correct.

Verdict: PASS
```

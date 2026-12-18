```text
Review round 1 for task 865
Host: vm (uname -n). Branch reviewed: claude/worker-card-task-thhl48 (e5dc00b),
one commit on top of origin/main 8156e3f (merge base 48e4d46).
Cloud session: no `ask` CLI (criteria taken from the task text in the review
prompt) and no crap-check.sh; neither is counted as a blocker.

Checks run:
- go build ./... ; go vet ./... ; gofmt -l internal cmd: clean.
- go test -count=1 -race on the changed packages and every package whose
  test deps include them (go list -deps -test): internal/nfsfront ok (216s),
  internal/daemoncli ok, cmd/hfs-nfs1-dev ok, internal/retained9plab ok;
  cmd/homelabfs, cmd/hfs-controlled-runtime, cmd/hfs-retained9p-operator,
  cmd/hfs-runtime-prep have no test files (built). internal/controlledruntime
  and internal/runtimeprep also import them: run without -race below.
- go test -count=1 (no -race), frozen 9p packages + simtest:
  controlledruntime ok, viewcontrol ok, guestbridge ok, runtimeprep ok,
  controlledvalidation ok, compat/simtest ok, replication/simtest ok.
- Default path: TestNFSKeysAbsentChangeNothing, TestW1KeysAbsentChangeNothing,
  TestNFSServeEndToEnd, TestNFSServeFrontEndSeesFinalRefusal: PASS (unchanged).
- No test removed: the diff deletes no Test func; only two test files change,
  both additions.
- Mutants (7 made, 7 killed):
  M1 front-end final-refusal branch disabled -> TestNotServingFinalRefusalAnswersIO FAIL
  M2 failedForGood always true -> TestNotServingTransientStillJukebox FAIL
  M3 SIGUSR1 does not call BlockAdmission -> TestNFSServeFailForGood FAIL
  M4 refusedVolume.FinalRefusal not final -> TestNFSServeRefuseAll FAIL
  M5 SIGUSR2 not in signal.Notify -> TestNFSServeSignalsCaught FAIL
  M6 --refuse-all accepted on other commands -> TestNFSRefuseAllFlagScope FAIL
  M7 SIGUSR2 does not revoke -> TestNFSServeHoldThenFail FAIL
- Own probe tests (not committed), all PASS under -race: WRITE (FILE_SYNC)
  and COMMIT after SIGUSR1 on a serving lifetime answer NFS3ERR_IO;
  SIGUSR2, SIGUSR1, SIGUSR2, SIGUSR1 in a row -> every procedure 1-21 IO,
  authority never serving again, stop returns nil; stop after a hold
  without a fail returns nil.
- Docs: check_readme_size, check_doc_size, doc_index check, check_links on
  the three changed docs: all OK.

Safety / default-path findings:
- Signal handlers: signal.Notify(SIGUSR1, SIGUSR2) only in nfsServeSignals,
  called only from runNFSServe and runNFSRefuseAll. serve, mount, status,
  nfs-status, inspect, volume-init do not reach it (cli.go dispatch), so
  their signal behaviour equals main. Handler installed only after the NFS
  keys are present, so the keys-absent nfs-serve refusal is unchanged.
- Front end: IO replaces JUKEBOX only when the call was not admitted AND the
  service's FinalRefusal reports final. fsservice.FinalRefusal is final only
  in State Blocked, which comes from stopReason (CompareAndSwap, never
  cleared) or the blocked state; only a new service reopens. A transient
  refusal (Recovering, a cut not yet applied, a FinalRefuser with final=false)
  keeps JUKEBOX (TestNotServingTransientStillJukebox, mutant M2). No
  transient state becomes IO. Nothing reaches the service on that path.
- Cache domain rule (NFS-guest-path.md): the not-serving IO answer is an
  error, carries no attributes (checked per procedure by the test), reads no
  volume state and is no successful reply under a revoked authority; the
  rule is not broken. Takeover.md and takeover code are not touched.
- SIGUSR1 is irreversible within the process (no Grant in the loop,
  BlockAdmission is CompareAndSwap) and audited as a Warn log line plus the
  BLOCKED state with reason "watchdog" in admin status. Repeated SIGUSR1 is
  idempotent. SIGUSR2 after SIGUSR1 changes nothing (final wins).
- --refuse-all: no openLocal, no lock, no admin socket (test checks
  workspaces count and socket absence); needs --disposable-validation and
  the NFS keys; refused on every other command. It cannot capture a running
  daemon's port (bind fails). Its harm if started by mistake is limited to
  EIO for a client already pointed at that address, which is its purpose.
- Plan W6 drills map onto the code: W6.2 fail -> IO, stop exit 0
  (TestNFSServeFailForGood); W6.3 hold -> JUKEBOX only, nfs-status shows
  jukebox rising and serving false, SIGUSR1 -> IO (TestNFSServeHoldThenFail);
  W6.4 refuse-all (TestNFSServeRefuseAll). Ready line declares
  fail_for_good, drill_hold, refuse_all as plan section 4 asks.
- No v1/E2 golden or format changed. Scope: nfsfront, daemoncli nfs-serve,
  guard/test/spec docs only.

BLOCKING: none

NON-BLOCKING:
- internal/daemoncli/nfsserve.go:96 runNFSServe is now 56 lines (48 on
  main), over the 50-line rule; runNFSRefuseAll is exactly 50. Suggest
  moving the select loop into an nfsLifetime.wait(ctx, sigs, logger) method.
- internal/daemoncli/nfsserve.go:166 (signal, SIGUSR2): Revoke runs inside
  the select loop, so while it drains (DefaultDrainLimit 5 s, e.g. a call
  stuck in the service) a queued SIGUSR1 or ctx cancel waits up to 5 s.
  Bounded and far below the watchdog's 120 s; worth one comment line.
- docs/NFS-guest-path.md:43: "Answer NFS3ERR_IO, or NFS3ERR_NOSPC for a
  write when space ran out; while not serving too" can be read as NOSPC
  also while not serving; the code (failedReply) answers IO only there, as
  the commit's decision says. Suggest "while not serving too (IO only)".
- The ready line of a refuse-all lifetime has "generation":"" and the
  volume_id is the configured one, not read from disk; fine for the
  watchdog, but nfs7-serve.sh should not compare generations against it.
- TestNFSServeSignalsCaught sends real SIGUSR1/SIGUSR2 to the test
  process; it is safe only while no other test in daemoncli runs in
  parallel without a handler. It does not use t.Parallel today; keep it so.

Verdict: PASS
```

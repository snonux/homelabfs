# Review round 2 for task 455 (NFS1)

Reviewed: the round-1 fixes on `origin/claude/nfsv3-server-daemon-slice-xcr2e8`
at `7590740` (fix commit `8c7efe4` plus a merge of main), against the round-1
report on `origin/455-review-1` (`a6afb73`). Reviewer host: `uname -n` = `vm`
(cloud container, root, no kernel NFS, no lab). There is no `ask` CLI and no
crap-check script in the cloud, so `ask info` and step 6 were not run. Neither
counts as a blocker.

```text
Review round 2 for task 455
Checks run:
- Read AGENTS.md, docs/Direction.md, docs/NFS-guest-path.md (incl. Cache
  domain rule) and the round-1 report from disk.
- go build ./... : ok
- go vet ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- go test -count=1 ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok
- go test -race -count=1 ./internal/nfsfront/... : ok
- go test -v on TestAdmission (4 subtests, incl. the reserved-port positive
  control, which ran because the container is root), TestAuthSysGroupLimit,
  TestOffByDefaultStartsNothing, TestServeAfterCloseReturnsNil : all PASS.
- Mutants (each applied alone, go test ./internal/nfsfront/):
    M4  admit() bypassed                       KILLED (TestAdmission: unreserved, unlisted)
    M10 reserved-port check removed            KILLED (TestAdmission: unreserved)
    M11 maxGroups 16 -> 1000                   KILLED (TestAuthSysGroupLimit)
    M11b maxGroups 16 -> 15                    KILLED (TestAuthSysGroupLimit)
    M13 client list ignored                    KILLED (TestAdmission: unlisted)
    M14 Serve after Close returns ErrClosed    KILLED (TestServeAfterCloseReturnsNil)
    M15 Serve after Close leaves listener open KILLED only by a hang (see NON-BLOCKING)
    M16 port bound 1024 -> 1023                KILLED (TestAdmission: reserved port, root)
    M17 refused conn held open, not closed     KILLED (TestAdmission: timeout, 5 s)
- tools/lab/nfs1-gonogo.sh exit paths, run here as root with test doubles
  (mount -t nfs -> tmpfs named 127.0.0.1:/, mount.nfs stub, umount stub that
  can answer EBUSY) and the real hfs-nfs1-dev:
    variant A + EBUSY: FAIL EXTRA remount-read-back, FAIL EXTRA unmount
      (forced lazy), RESULT GO-CRITERION PASS, RESULT EXTRA STEPS FAILED,
      exit 2, run dir kept: matches the orchestrator's 6th run.
    variant A, no EBUSY: remount gives an empty tmpfs, so the compare fails
      (FAIL EXTRA remount-read-back, exit 2): the extra compare can fail.
    variant B: the remount before the "restart" empties the tmpfs, so
      read-back-after-restart FAILs, RESULT NO-GO, exit 1: the go-criterion
      compare can fail.
    No mount left after any run; rm -rf ran on none of them (exit != 0).
- Scope: git diff --name-status origin/main...HEAD shows only added files
  plus README.md and docs/NFS-guest-path.md; no Test function removed; no
  golden, testdata, Takeover.md or takeover code touched; nothing outside
  internal/nfsfront and cmd/hfs-nfs1-dev imports nfsfront.
- Function length: no production function over 50 lines (create 61 and
  OpenWithLimits 60 were split). Tests still over 50: TestProtocolRoundTrips
  97, TestWriteAnsweredFileSyncOnlyAfterCommit 55, TestAdmission 54; noted in
  NFS1-result.md for NFS2.
BLOCKING: none
NON-BLOCKING:
- Round-1 blocker fixed: TestAdmission sends a complete NULL call (rpcvers 2,
  prog 100003, vers 3, proc 0, AUTH_NONE cred and verifier), checks the reply
  word by word, treats a refusal as EOF/reset within 2 s and fails on a
  timeout, and has both positive controls. M4 and M10 fail it, and M17 shows
  "held open" is not taken for "refused".
- Round-1 non-blocking items done: M11 now killed; TestOffByDefault has a
  config valid except Enabled=false plus the enabled control; result wording
  in the script and the doc; evidence limits (clean SIGTERM, G3, soft mount)
  stated; run 3 explained; 655 notes; CREATE gap and no read deadline noted.
- TestServeAfterCloseReturnsNil (internal/nfsfront/default_path_test.go:126):
  if Serve forgets to close the listener (M15), l.Accept() blocks and the
  test hangs until go test's timeout instead of failing. Set a deadline on
  the listener (l.(*net.TCPListener).SetDeadline) before Accept.
- Script result edge cases (tools/lab/nfs1-gonogo.sh cleanup): after GO_DONE,
  a FAILED set later (INT/TERM during the extra step, "still mounted" after
  the forced lazy unmount, or the server needing SIGKILL at stop) prints
  "RESULT NO-GO" with exit 1, although every go-criterion step passed. Safe
  (dir kept, exit != 0) but misleading; check GO_DONE before STAGE, or print
  a distinct "RESULT GO-CRITERION PASS, CLEANUP FAILED".
- The reserved-port positive control skips when not root; on the
  orchestrator's non-root go test runs M16 would survive. Fine as written,
  say so where the runs are recorded.
- docs/NFS1-result.md section 3 still ends "No kernel-client rerun of the
  round-1 script was made", and README, NFS-guest-path.md and the doc say
  "5 of 5". The orchestrator's runs 6 (variant A: go criterion PASS, FAIL
  EXTRA remount-read-back and unmount, exit 2) and 7 (variant B: RESULT ALL
  STEPS PASS) of 75907405 came after that commit: record them and make it
  "7 of 7 runs, go criterion" in the same change (AGENTS.md: keep README
  current).
- Go/no-go evidence re-checked against the round-2 script: unchanged steps
  (256 KiB urandom payload made before the go steps, write, `sync FILE`,
  iflag=direct read-back, new server process, iflag=direct read-back, cmp -s);
  the test doubles above show both compares can fail. GO stands, within the
  stated limits (clean restart; FILE_SYNC-after-commit from the Go test;
  crash durability is G3).
- Cache domain rule: still untouched by this slice.
Verdict: PASS
```

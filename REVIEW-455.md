# Review round 1 for task 455 (NFS1)

Reviewed: `origin/main...origin/claude/nfsv3-server-daemon-slice-xcr2e8`
(merge base `39f1064`, head `8ab9c6d`; commits `3f7faaf`, `fbd9489` plus two
merges of main). Reviewer host: `uname -n` = `vm` (cloud container, no kernel
NFS, no lab). There is no `ask` CLI and no crap-check script in the cloud, so
`ask info` and step 6 were not run. Neither counts as a blocker.

```text
Review round 1 for task 455
Checks run:
- Read AGENTS.md, docs/Direction.md (Current direction), docs/NFS-guest-path.md
  (incl. Cache domain rule) from disk.
- go build ./... : ok
- go vet ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- golangci-lint: not run (installed binary built with go1.25, module needs 1.26)
- go test -count=1 ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok
- go test -race -count=1 ./internal/nfsfront/... : ok
- Mutants (12 tried, 10 ran):
    killed: M1 no Sync in WRITE; M2 Unavailable->IO (not JUKEBOX);
            M3 handle valid only for one server instance; M5 Enabled ignored;
            M6 foreign-volume handles accepted; M7 Sync error answered OK;
            M8 STALE reported as NOENT; M9 MNT of any path accepted
    SURVIVED: M4 admit() bypassed (every client admitted);
              M10 reserved-port check removed;
              M11 AUTH_SYS group limit raised from 16 to 1000
    build-failed (not counted): first M9 form, M12 constant verifier
- Function length (go/ast): create 61 lines, nfsdev.OpenWithLimits 60 lines;
  tests TestProtocolRoundTrips 97, TestAdmission 57, TestWriteAnswered... 55.
- Scope / default path: git diff --name-status shows only added files plus
  README.md and docs/NFS-guest-path.md; no existing test removed; no golden,
  testdata, Takeover.md or takeover code touched. grep: nothing outside
  internal/nfsfront and cmd/hfs-nfs1-dev imports nfsfront;
  TestNoExistingCommandImportsNFSFront pins it for cmd/... and daemoncli.
- go-nfs v0.1.0 downloaded and read: Apache-2.0; deps go-billy, rasky/go-xdr
  (2017), hashicorp LRU, go-nfs-client, memphis; nfs_onwrite.go answers
  fileSync after file.Close() with no sync; CachingHandler is an LRU of
  path-based handles; nfs4*.go is about 4,080 lines. The doc's table is true.
- tools/lab/nfs1-gonogo.sh read line by line; bash, no kernel mount possible here.
BLOCKING:
- internal/nfsfront/nfsfront_test.go:336-366 (TestAdmission, connection part):
  false pass. The probe sent is `xid, CALL` and nothing else, a truncated
  header. parseCall returns an error, so the server never answers it, admitted
  or not; the read then times out after 5 s and the test counts that as
  "not answered". How to see it: replace `if !s.admit(conn.RemoteAddr()) {`
  with `if false && ...` in server.go (M4), or delete the reserved-port check
  in admit (M10): `go test ./internal/nfsfront/` still passes (each run is
  5 s slower per case). Admission (client list plus reserved source ports) is
  the only thing that stops a local unprivileged process from claiming any
  uid under AUTH_SYS, and NFS1-result.md lists TestAdmission as evidence for
  it. Fix: send a complete NULL call (rpcvers 2, prog 100003, vers 3, proc 0,
  AUTH_NONE cred and verifier); assert that a refused connection is closed
  (read returns EOF/reset well before the deadline, not a timeout); add the
  positive control, the same probe on an admitted config
  (AllowUnreservedPorts, client 127.0.0.1) gets a reply. Both M4 and M10 must
  then fail.
NON-BLOCKING:
- Go/no-go evidence (checked as the observer asked). The script does test the
  go criterion: 256 KiB of /dev/urandom written through the mount, `sync FILE`
  (fsync on the file), read back with iflag=direct (the Linux NFS client sends
  O_DIRECT reads to the server), server stopped and a new process started on
  the same volume, read back again with iflag=direct, each compared with
  `cmp -s` against the local payload (cmp exits 1 on any difference; dd
  failure also fails the step). A fixed file name in a fresh volume, random
  data and a new server process mean it cannot pass from the client cache,
  from a different file, or from server memory. It is safe: mktemp run
  directory, only "$MNT" is ever mounted or unmounted and only after
  is_our_mount (source 127.0.0.1:/), soft,timeo=30,retrans=2 plus `timeout`
  on every touching command, refusal if the port is taken or anything is
  mounted under the run dir, cleanup on EXIT/INT/TERM unmounts before it
  stops the server, rm -rf only of "$RUN" and only on a clean pass when
  nothing is mounted; failed runs keep the directory. The orchestrator's
  local results (go criterion PASS in every run, 5 of 5) support GO. I agree
  with GO.
- Limits of that evidence, to say in NFS1-result.md: the restart is a clean
  SIGTERM, so the read-back after it would also pass if WRITE skipped the
  sync (the clean close flushes). The FILE_SYNC-after-commit property rests on
  the Go test (M1 and M7 killed), not on the kernel run; crash durability is
  G3 (kill -9). The mount is soft, the plan's guest mount is hard (stated in
  the script header).
- Variant A wording. Printing "RESULT NO-GO (or incomplete run)" when every
  go-criterion step passed and only the extra remount-read-back step failed is
  misleading, and it is the default variant. Recommended: keep the go
  criterion and the extra steps apart, e.g.
  `RESULT GO-CRITERION PASS (write, fsync, read-back, restart, read-back)`
  then `EXTRA remount-read-back FAIL: EBUSY umount after restart (known
  finding NFS1-F1)` and exit 2, keeping exit 0 only for all steps passed and
  `RESULT NO-GO` only when a go-criterion step failed. Also, a successful
  forced lazy unmount in cleanup prints only WARN and still allows
  `RESULT GO` and rm -rf; it should set FAILED or a distinct exit code.
- NFS1-result.md section 3 does not record the runs of 8ab9c6d6 (variant A
  NO-GO on EBUSY, variant B GO), and fbd9489 still says "no kernel-client
  rerun of the changed script". Run 3 in the table did the remount before the
  restart, but the script that existed then had no such step and the doc says
  variant B was added after these runs: say how run 3 did it (by hand?), or
  replace it with the 8ab9c6d6 variant B run. Then "3 of 3" in the doc,
  README and plan can become "5 of 5 runs, go criterion".
- NFS1-F1 is plausibly a client-side state (the old superblock or rpc client
  keeps a reference after the reconnect), as the doc says; correct to leave
  it to 655 and G8. Note for 655: try `umount` after a short wait, and compare
  with a stock knfsd restart, before changing UMNT.
- Untested: AUTH_SYS more than 16 groups refused (M11 survived); JUKEBOX only
  through the mapping table, not end to end from a not-serving service (fine
  for this slice; NFS4 `755` owns not-serving answers); no read deadline per
  connection, so 4 stalled admitted connections hold every slot (loopback,
  root-only clients; for NFS3/NFS5).
- TestOffByDefaultStartsNothing does not show that Enabled gates anything:
  both configs it tries have no Service and fail validation anyway (M5 was
  killed only by TestAdmission). Add one config that is valid except
  Enabled=false.
- CREATE: if Release or Forget fails after a successful Create, the reply is
  an error although the file exists. Harmless for UNCHECKED retries; GUARDED
  retries then see EXIST. Worth a note for NFS2.
- Functions over 50 lines: create (61), nfsdev.OpenWithLimits (60), and three
  tests. Split in NFS2.
- Security otherwise fine: the dev entry point refuses non-loopback addresses
  and ports below 1024, admits only its own listen address, AUTH_NONE gets
  TOO_WEAK except for NULL, the only export is "/", handles from another
  volume are BADHANDLE, and LOOKUP ".." is resolved by the service inside the
  volume (a parent outside the mount gives Unsupported). Nothing touches
  production NFS: no f0 address, port 2049 or export is used.
- The measurement table and the three findings are honest against the
  numbers given (NFS/direct 2.9x, 2.8x, 3.3x; direct 64 KiB to 4 MiB about
  8x). README and NFS-guest-path.md status lines match the result doc, apart
  from the run count above.
- Cache domain rule: not touched by this slice (no Takeover.md or takeover
  code changes). Server.Close closes connections, so a reply after a closed
  connection cannot be delivered; the "no successful reply under the old
  authority" part is for 755.
Verdict: BLOCKED
```

The GO decision itself is not in doubt. The block is the TestAdmission false
pass only; round 2 should check M4 and M10 are killed.

# Review round 1 for task 855 (NFS5, 7z4/855)

Branch `claude/nfs5-homelabfs-guest-path-6olv2z` at `637d10b`, one commit on
merge base `ef8d480`. `origin/main` is now `3188b76` (S2/S3 merged since).
Reviewed on host `vm` (cloud), 2026-12-17. There is no `ask` CLI and no
`crap-check.sh` here, so neither was run. That does not block the review.

```text
Review round 1 for task 855
Checks run:
  go build ./... ; go vet (daemoncli, nfsfront, admin, nfsbudget): OK
  go test -count=1 daemoncli nfsfront/... admin nfsbudget: all ok
  go test -count=1 -race daemoncli nfsfront/... admin nfsbudget cmd/homelabfs: all ok
  frozen 9p, no -race: controlledruntime, viewcontrol, guestbridge,
    runtimeprep, controlledvalidation: all ok
  simtest/sim, no -race: compat/simtest, replication/simtest, internal/sim: all ok
  python3 tools/lab/test_nfs_scripts.py: 15 tests OK (nfs5-daemon.sh: bash -n + loop vars)
  tools/docs: check_readme_size, check_doc_size, doc_index check, check_links --live,
    summary_blocks verify ef8d480: all OK
  Default-path body of TestNFSKeysAbsentChangeNothing ported to main (3-arg
    startAdmin, no NFS identifiers):
      on merge base ef8d480: PASS, +2 goroutines, +9 fds, same audit line and
        listing (the commit's claim holds for its base)
      on origin/main 3188b76: FAIL, goroutines 2->6->2, fds 7->18->7
        (S3 adds fsservice startPrefixCheck/runPrefixCheck goroutines and a second
        fd on the owner journal)
  Branch merged onto origin/main 3188b76 (merges cleanly): daemoncli FAILS:
      TestNFSKeysAbsentChangeNothing: "goroutines 2 -> 6 -> 2, files 7 -> 18 -> 7"
      (the same numbers as main itself, so the default path still equals main;
      only the pinned constants are stale). nfsfront, admin, nfsbudget ok.
  Mutants (one at a time, tests re-run): 14 tried, 11 killed, 3 survived
      killed: drop IsPrivate check; drop all_origin exclusion; port floor
        1024->1; serve/mount accept NFS keys; nfs admin op without hook; Revoke
        before server.Close (EndToEnd fails); client==listen check dropped;
        max_connections upper bound dropped; refused/jukebox/dropped counters
        not incremented
      survived: M4 unreservedPorts no longer gated by testNFSLoopback;
        M8 fail-closed branch closes admin+volume anyway; M14 nfs-status
        without keys
  Config probes against nfsSettingsOf: refused 100.64/10, fe80::, ff02::,
    ::ffff:192.168.x, zone ids, padded addresses; accepted 192.168.250.255 and
    192.168.250.0 (subnet broadcast/network) and mixed 10/8 + 192.168/16
  Lost tests vs merge base: none (only TestNoExistingCommandImportsNFSFront
    tightened: direct import vs reach via daemoncli)
  Function length: longest runNFSServe 49 lines, nfsSettingsOf 43
  crap-check.sh / ask: not available in the cloud (not a blocker)
BLOCKING:
  1. internal/daemoncli/nfskeys_test.go:597 (TestNFSKeysAbsentChangeNothing)
     fails once merged with current origin/main 3188b76: it pins main's
     resource counts as constants (+2 goroutines, +9 files) measured on ef8d480,
     and main now gives +4/+11. See it: git merge origin/main && go test
     -run TestNFSKeysAbsentChangeNothing ./internal/daemoncli. The proof
     still holds (main and merged branch give the same 6/18), but the test
     fails. Fix: merge main, re-measure on 3188b76, update the constants and the
     "Measured on main" comment and NFS5-result.md ("+2 goroutines and +9 open
     files"). Better: call settledGoroutines with the measured main count, not
     g0+2. It now waits 5 s for a count that never comes.
  2. internal/daemoncli/nfskeys.go:50,111: nothing tests that a production
     configuration requires reserved source ports. testNFSUnreservedPorts
     defaults to true (fail open). Only `testNFSLoopback &&` keeps
     unreservedPorts false outside tests. Mutant M4
     (`unreservedPorts: testNFSUnreservedPorts`) survives every test, and
     production nfs-serve would then admit client ports >= 1024. That breaks the
     task rule "reserved source ports (< 1024) required". Daemon tests
     only cover reserved ports with testNFSLoopback=true and
     testNFSUnreservedPorts=false. See it: apply M4, go test ./internal/daemoncli: PASS.
     Fix: assert n.unreservedPorts == false in TestNFSKeysAccepted (loopback
     off). Also default testNFSUnreservedPorts to false and have
     withTestLoopback set it, so the default fails closed.
NON-BLOCKING:
  a. The fail-closed branch (nfsserve.go:51-54, mutant M8 survives) is
     unreachable as wired. Server.Close returns only after connWG.Wait. Each
     connection owner calls auth.unbind before connWG.Done (server.go
     endConn), and each admitted call calls auth.done before its connection
     ends. Calls admitted with a nil connection exist only in the fuzz path.
     So after Close, Revoke sees bound=0 and active=0 and returns nil at once.
     The handling is right when it is reached: BlockAdmission, the admin
     socket and the volume stay open, the flock is released only at process
     exit. Real residual risk: a service call that never returns makes
     Server.Close block, so SIGTERM never ends. That also fails closed, and the
     lab script SIGKILLs its own daemon after 15 s. A test with an injected
     Revoke failure (a hook) would pin it. The gap is already stated in
     NFS5-result.md.
  b. OpenControlled (frozen 9p, controlled.go) and authority-install load a
     configuration with nfs_* keys and silently ignore them. On main the
     same file is refused (unknown keys). all_origin is refused in
     OpenControlled. Consider errNFSKeysServe there too for parity. This is not
     on the default path, since the keys are absent there. replication-serve
     refuses (it needs all_origin, which excludes the NFS keys).
  c. "host-only" is not enforced. Any RFC 1918/ULA address passes, including
     a LAN-facing one. NFS5-result.md's "only the host-only link may reach
     the port" is an operator duty, not a check. Subnet broadcast/network
     addresses (192.168.250.255, .0) are accepted although the
     comment/docs say "broadcast refused" (only 255.255.255.255 is refused).
     Neither is exploitable: bind fails or no TCP peer exists. The wording
     should say what is checked.
  d. nfs-status without keys (nfsserve.go:121) is untested (mutant M14
     survives).
  e. tools/lab/nfs5-daemon.sh is safe on review. It deletes only the netns/veth
     it named with $$ (a name clash clears the variable, so it never deletes
     a pre-existing one). It never forces or lazily unmounts, keeps the run
     directory and a stuck mount on failure, and uses only $TMPDIR.
     Hardening: rm -rf --one-file-system -- "$RUN". It deletes the veth/netns
     even when it keeps a mount for inspection, which leaves a soft mount
     whose server is gone. Note that in the report.
  f. Docs: sizes and index pass (NFS-guest-path.md 206 lines/12882 B,
     Configuration.md 336/20801, Administration.md 482/31481,
     NFS5-result.md 151/9352 with summary block). The NFS-guest-path.md
     Status paragraph grew by another sentence. Long status belongs in the
     task or the result doc.
  g. Gap correctly recorded: 165's send-queue test has not run on FreeBSD
     (guest gate b55), and no kernel client ran against nfs-serve yet.
Verdict: BLOCKED
```

## What was checked and holds

- **Default path (Direction item 4).** With every `nfs_*` key absent,
  `loadConfig` returns main's Config and `nfsSettingsOf` gives nil/nil.
  `serve`/`mount` go through `openLocalMode`, refactored onto `openLocalWith`
  with the same closure: the 4 MiB budget, the same fds and goroutines.
  `startAdmin(..., nil)` leaves `nfs` an unknown operation, denied and
  audited with main's audit line (verified on ef8d480 and on 3188b76). The
  control-directory listing is the same. No TCP listener. The JSON key list
  is main's plus the four new keys.
- **serve/mount refuse NFS keys before opening the volume.** `hasNFSKey` is
  checked in `runVolumeCommand` before `serve()`. The test asserts no
  workspace was created. A mutant was killed.
- **Address/client checks.** These are refused: wildcard, loopback (outside
  tests), link-local, multicast, limited broadcast, public, CGNAT,
  IPv4-mapped, zones, host names, port <1024, port 2049, more than one client,
  a prefix, client equal to listen, and the wrong family. The loopback test
  exception sits in unexported package variables; no JSON key reaches them.
  Only daemoncli code can set them, and only `_test.go` files do.
- **Shutdown order.** Server.Close first (calls answered, owner closes each
  connection with a FIN, listener closed), then Revoke. A nil return equals
  Quiesced() by construction (`Revoke` returns nil only on `closed` or
  `Quiesced()`), so it is ONE condition. A mutant that revokes first is killed
  by TestNFSServeEndToEnd.
- **Budget only from nfsbudget.** `nfs_logical_bytes` is required, then
  `nfsbudget.New`, then `nfsServiceConfig`. No implicit budget. NFS keys and
  `all_origin` exclude each other (mutant killed).
- **Admin is read-only.** `nfs` has Read level. It refuses control fields and
  exposes counters and `Authority.Serving/Quiesced` only. No path revokes or
  grants.
- **Cache domain rule / Takeover.md.** Takeover.md and takeover code are not
  touched. `domain_closed` is documented as the front end's domain only, never
  the guest page cache, which agrees with docs/NFS-guest-path.md.
- **No v1/E2 golden or format changed.** No test lost. Red-first evidence is
  in the commit message and NFS5-result.md.

# Review round 2 for task 855

Fixes on `claude/worker-card-task-i7ctnm` (`6ba9074`, `ba9636c`; main
`2a5d6b6` merged as `5380157`). Checked merged with current `origin/main`
`94ede19` (merges cleanly). Host `vm`, as root. Only the round-1 blockers
and the orchestrator's items (a)-(d) were checked.

```text
Review round 2 for task 855
Checks run:
  go build ./...; go vet ./internal/daemoncli: OK
  go test -count=1 daemoncli nfsfront admin nfsbudget (merged with 94ede19):
    nfsfront, admin, nfsbudget ok; daemoncli FAIL only in
    TestBehaviorThreeRootStorageAndReplay ("root 4 not actually used"),
    which fails the same way on origin/main 94ede19 alone (not this task)
  go test -race -run NFS ./internal/daemoncli: ok; all 13 NFS tests pass once
  Mutants:
    R1 unreservedPorts not gated by testNFSLoopback: KILLED
       (TestNFSReservedPortsFailClosed)
    R2 testNFSUnreservedPorts defaults to true: KILLED when the test runs alone
       ("unreserved ports true"); survives under -run NFS because an earlier
       test's withTestLoopback cleanup resets it to false. Harmless alone,
       since R1 is pinned
    R3 nfsFrontConfig hands the front end struct{fsapi.Filesystem}: KILLED
       (TestNFSServeFrontEndSeesFinalRefusal)
    R4 serve path leaks one fd (syscall.Open): KILLED; R5 extra goroutine: KILLED
  Flakiness of TestNFSKeysAbsentChangeNothing, unmodified, merged tree:
    -count=40 alone: 2 of 40 FAIL; -count=40 -run ^TestNFS: 5 of 40 FAIL
    e.g. "goroutines 2 -> 6 (main 6) -> 2, files 7 -> 17 (main 18) -> 7"
         and "files 7 -> 19 (main 18) -> 7"
    The differing descriptors (instrumented): a second open of
    owner/00000000000000000001-open.hfj and the owner/ directory. Both
    belong to main's asynchronous S3 prefix check (fsservice
    startPrefixCheck/runPrefixCheck), which is open on one side and not on
    the other at the moment of measurement. This is timing, not a
    default-path change.
  Docs: tools/docs check_doc_size, doc_index check, check_links --live,
    check_readme_size: all OK
BLOCKING:
  1. internal/daemoncli/nfskeys_test.go:584,603,650
     (TestNFSKeysAbsentChangeNothing) is flaky, about 5% of runs after merging
     main. The reference (fMain) and the subject (f1) are each one openFDs()
     snapshot taken while main's asynchronous prefix check may hold a second
     journal fd and the owner/ directory. stableGoroutines and
     settledGoroutines settle goroutines only, not files. The comparison
     len(f1) != len(fMain) then differs by +-1. See it:
     go test -count=40 -run '^TestNFSKeysAbsentChangeNothing$' ./internal/daemoncli
     Item (a) asks the test to still pass after merging main. It does
     not, reliably. Fix: wait for the prefix check to finish (a service
     observation or hook) before each fd snapshot, or settle the fd list
     the way stableGoroutines settles goroutines. Keep R4 killed.
  Round-1 blocker 2 (reserved ports): FIXED. testNFSUnreservedPorts defaults
  to false and TestNFSReservedPortsFailClosed kills M4/R1. The red first is
  credible: it fails with the old default when run alone.
NON-BLOCKING:
  a. TestNFSReservedPortsFailClosed's at-rest check depends on test order: it
     only sees the package default when it runs before any withTestLoopback
     test. Under -run NFS the R2 mutant survives. Consider asserting the
     default from a fresh process, or snapshotting the values in an init()
     in the test file.
  b. (a)'s reference is "main's path inside this binary". Both sides go
     through the new openLocalWith; only the closure differs. That proves
     the closure. The move of the openLocalMode body into openLocalWith is
     shown by review (moved code), not by the test. This is acceptable as
     stated in the commit's Gaps.
  c. (c) Docs: verified. NFS-guest-path.md, Configuration.md, nfskeys.go and
     NFS5-result.md now say a private RFC 1918/ULA address is checked, only
     255.255.255.255 among broadcasts is refused, and a host-only link (and
     subnet network/broadcast addresses, in nfskeys.go) is the operator's
     duty. These statements match the code.
  d. (d) Verified. runNFSServe builds the front end with nfsFrontConfig, which
     hands over local.service (*fsservice.Service) itself. The test asserts
     the nfsfront.FinalRefuser type through that same function. Over RPC,
     after BlockAdmission, FSSTAT answers NFS3ERR_IO (5) rather than JUKEBOX
     (10008). It tolerates JUKEBOX for at most 2 s first. A wrapper mutant
     (R3) is killed.
Verdict: BLOCKED
```

# Review round 3 for task 855

Fixes on `claude/worker-card-task-i7ctnm` (`aa4db1c`, `dd88f97`; main
`e8786fc` merged as `8122f32`), checked merged with current `origin/main`.
Host `vm`, as root. Only items (1)-(3) of the orchestrator were checked.

```text
Review round 3 for task 855
Checks run:
  go vet ./internal/daemoncli: OK
  go test -race -count=30 -run '^TestNFS' ./internal/daemoncli: ok (all NFS tests, 30 rounds)
  go test -count=60 -run '^TestNFSKeysAbsentChangeNothing$': ok (60/60; round 2 saw 2/40 fail)
  Mutants (serve path = openLocalMode's closure; switches = nfskeys.go):
    S1 leaks an fd at open:                    KILLED "files 7 -> 19 (main 18) -> 8"
    S2 leaks an fd 1 s after open (async):     KILLED "files 7 -> 19 (main 18) -> 8"
    S3 opens/closes an fd every 50 ms forever: KILLED after 18 s total,
       "open files kept changing for 10 s" (bounded)
    W1 testNFSUnreservedPorts = true, -run NFS: KILLED "test admissions as declared"
    W2 testNFSLoopback = true, -run NFS:        KILLED "test admissions as declared"
  bash -n tools/lab/nfs5-daemon.sh: OK
  python3 tools/lab/test_nfs_guard.py: 28 tests OK (1 skipped)
  python3 tools/lab/test_nfs_scripts.py: 26 tests, 2 FAIL, both nfs-cost.sh
    ("ss missing" here). They fail identically on origin/main, so they are not
    this task's. nfs5-daemon.sh passes test_scripts_use_the_guard and
    test_server_starts_are_all_recorded
  Live netns-in-private-mount-ns probe: not run (no iproute2 in this
    container); reasoned below
BLOCKING: none
  (1) Snapshot wait: stableFDs returns once the open-file list has been
      unchanged for 300 ms and fails the test after 10 s of change. A real
      leak stays open, so it is still counted, including one that appears
      1 s after start (S2). An fd that never settles fails the test, bounded
      (S3). Each snapshot has a 10 s bound, and there are 5 snapshots.
  (2) Switch check: nfsSwitchesAtInit is a package-level var initialised
      from both switches. Go's initialisation order evaluates it after any
      initializer of those switches and before any test runs, so it sees
      the declared defaults whatever the test order. W1 and W2 are killed under
      -run NFS (round 2's R2 survived there). A second check catches a test
      that leaves a switch set.
  (3) nfs5-daemon.sh with nfs-guard.sh:
      - Private namespace: nfs_guard_enter "$0" "$@" execs into unshare
        --mount --propagation private (sudo -n then setpriv back to the
        caller's uid for a normal user). exec, so the outer EXIT trap does
        not also print a result. Every mount call site and RUN come after it
        (static test).
      - Run base: RUN=$(nfs_guard_mktemp hfs-nfs5) under HFS_NFS_RUN_BASE,
        default /var/tmp, realpath-checked to /var/tmp or /run. TMPDIR is
        no longer used. Mount point $RUN/mnt.
      - Watchdog: started after the build with match "--config $RUN/". That
        matches only this run's `nfs-serve --config $RUN/config.json`, checked
        against /proc/PID/cmdline before any signal. Default 120 s. The server
        PID is recorded at start and cleared at both stop_server exits. say
        reports progress. cleanup stops it.
      - No environment on argv: the allowlisted variables (HFS_* covers
        HFS_NFS5_*) cross in a mode-0600 file; only its path is on the
        command line.
      - No forced unmount: umount_first_try is a plain umount under
        timeout 20. No -f/-l anywhere. kill -KILL only hits the script's own
        daemon after 15 s (unchanged since round 1). rm -rf is now
        --one-file-system.
      - Network cleanup inside the re-exec: the whole script re-runs in the
        namespace, so trap cleanup, NS and HOSTIF all belong to the inner
        process. The guard unshares only the mount namespace, so ip link
        del acts on the host's veth as before. /run/netns/$NS (the
        bind mount ip netns add makes) and in_ns's nsenter
        --net=/run/netns/$NS both live in the same private mount namespace,
        so ip netns del there unmounts and unlinks it. The
        address-conflict check now runs inside, on the same (host) network
        namespace.
NON-BLOCKING:
  a. If the inner script is SIGKILLed (no cleanup), the netns bind mount
     dies with the private mount namespace. The netns is then freed, which
     also destroys the veth pair, so this is cleaner than before. But the empty
     /run/netns/hfs5-<pid> file that ip netns add creates on the host's /run
     tmpfs (and /run/netns itself, if it was absent) stays behind, and
     `ip netns list` on the host shows it. This is from reasoning about
     iproute2; I did not run it here. Document it, or remove that stale name
     at the next start.
  b. nfs5-daemon.sh still has no hung-server test (it needs ip netns,
     node-init and volume-init). The worker states this gap.
Verdict: PASS
```

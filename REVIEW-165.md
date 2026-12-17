```text
Review round 1 for task 165 (7z4: NFS4 round-4 follow-ups)
Host: vm (uname -n), Linux cloud container, uid 0
Branch: origin/claude/nfs-front-stress-test-m8flbx (1d971fb), base origin/main (merge base 4bb7b54)

Checks run:
- No `ask` CLI and no crap-check script in the cloud: criteria taken from the
  task text and REVIEW-755 round 4 as quoted; CRAP not run (not a blocker).
- go build ./...                                   ok
- go vet ./internal/nfsfront (linux and GOOS=freebsd)   ok
- GOOS=freebsd go test -c ./internal/nfsfront       ok (builds)
- gofmt -l internal/nfsfront                        clean
- golangci-lint: not run (installed binary built with go1.25 < module go1.26)
- go test -count=1 ./internal/nfsfront              ok 52.1 s
- go test -race -count=1 ./internal/nfsfront        ok 104.1 s
- Frozen 9p packages, no -race: controlledruntime ok 246 s, viewcontrol ok
  204 s, guestbridge ok 16.5 s, runtimeprep ok 0.4 s, controlledvalidation ok 57 s
- Tests at merge base vs HEAD (func Test/Fuzz/Benchmark names): none lost;
  6 new (TestOwnerCheckCatchesPlantedCloses, TestSendQueueCountsUnacknowledgedBytes,
  TestSignalBefore{Idle,Record}DeadlineIsSeen, TestSignalBeforeWriteDeadlineDropsReply,
  TestStressCountParses)
- HFS_NFS_STRESS=6 -run TestConnEndPeerResetWithRevoke: 6 subtests pass;
  HFS_NFS_STRESS=x: fails with "want a count from 1 to 1000"
- Docs: doc_index.py check OK; check_links.py docs/NFS4-result.md OK;
  check_doc_size.py and check_readme_size.py exit 0. NFS4-result.md 360 lines,
  26,712 bytes (under 600/48 KiB); summary block updated.
- No golden, testdata or spec file changed; Takeover.md, authority.go and
  conn.go untouched (no Cache-domain-rule check needed).
- Functions under 50 lines in all changed files (awk check).

Mutants (I killed them myself):
  M13  idle-deadline ending check removed      KILLED 10/10 (TestSignalBeforeIdleDeadlineIsSeen, ErrNotClosed)
  REC  record-deadline ending check removed    KILLED (TestSignalBeforeRecordDeadlineIsSeen)
  M4   write-deadline reset check removed      KILLED 30/30 (TestSignalBeforeWriteDeadlineDropsReply, "a reply left under revoked authority")
  HOOK Server.at ignores the hook              KILLED (all three: "the hook never fired")
  ZERO linux sendQueue always 0                KILLED (TestSendQueueCountsUnacknowledgedBytes)
  INQ  SIOCINQ instead of SIOCOUTQ             KILLED ("unsent stayed 0")
  STRP parseStress accepts 0 and negatives     KILLED (TestStressCountParses)
  RAISE repeats returns def (ignores the env)   SURVIVES the default suite (see NON-BLOCKING 3)

Item answers:
(1) Owner check is a go/types check on typed syntax (types.Info.Uses/Types,
    object identity for served.close/endConn/serveConn), not grep. It caught
    the 10 planted cases and, in my own plants, a generic T io.Closer, an
    `any` asserted to io.Closer and a wrapper type's method. It does NOT
    catch: reflect.ValueOf(c.conn).MethodByName("Close").Call(nil);
    os.NewFile(fd, "").Close() inside raw.Control; syscall.Syscall(SYS_CLOSE, fd, ...).
    A helper in another package (taking io.Closer) would also escape, since
    only this package's files are walked; none exists in the repo today.
    Brittleness: the allowed sites are matched by function name only
    ("close"/"drain" in a file named conn.go, "Serve", "serveConn",
    "endConn"), not by receiver; a rename breaks it loudly (Fatalf in
    newOwnerRules / "no go s.serveConn" violation), which is the right failure.
(2) FIONWRITE = _IOR('f', 119, int) = 0x40000000 | 4<<16 | 0x66<<8 | 0x77 =
    0x40046677: correct. The FreeBSD path is unsent -> SyscallConn.Control ->
    unix.IoctlGetInt(fd, 0x40046677); it vets and compiles for GOOS=freebsd.
    The test's bounds (>0 while stalled, <= size+1, then 0) hold for
    FreeBSD's so_snd count, which does not count the FIN. The FreeBSD run is
    recorded as a gap in NFS4-result.md section 4: correct.
(3) HFS_NFS_STRESS: 1..1000, empty = defaults, malformed fails the test
    (t.Fatal, not a silent default), never lowers a default (max), documented
    with the command line in NFS4-result.md section 9 and section 6.
(4) Hook: unexported field, set nowhere outside tests (grep); in production
    one nil-func comparison per hook point, no allocation: zero cost in
    practice and no behaviour change. M4 is pinned (30/30). Safety on every
    path: a Revoke that signals after the reset check and during writeRecord
    still lets a reply already in flight reach the client before Revoke
    returns; that is inherent and within the "closed" rule (the held call
    keeps `active` > 0, the signal's past deadline aborts the write and the
    owner's linger-0 reset discards anything still queued, so no byte leaves
    after Revoke reports closed). Unheld (cached) replies skip the epoch
    check by design (round 4, N1/N7); not changed here. The NFS4-result.md
    wording for M4 ("leaves after Revoke has started, before it reports
    closed, not only a liveness loss") is accurate.
No server behaviour changed: server.go only gained the hook field, type,
constants, Server.at and three s.at calls.

BLOCKING: none

NON-BLOCKING:
1. internal/nfsfront/owner_test.go:112 (ownerRules): three raw-fd/reflective
   bypasses pass the check: reflect MethodByName("Close"), os.NewFile(fd).Close()
   in raw.Control, syscall.Syscall(SYS_CLOSE, ...). Cheap hardening: report any
   SyscallConn/Control use outside conn.go's unsent, any os.NewFile, and any
   reflect import in the package. Reproduce: add these as ownerPlants entries
   with allowed=false; each fails "a close outside the owner was not reported".
2. internal/nfsfront/owner_test.go:203: the allowed sites are matched by the
   enclosing function's name, not its receiver (a (*other).close in conn.go
   would be allowed). Compare the FuncDecl's object with served.close/drain.
3. internal/nfsfront/revoke_race_test.go:29: nothing tests that repeats()
   raises the count (mutant "return def" survives without the env var). The
   cloud stress run and my HFS_NFS_STRESS=6 run show it works; a one-line
   t.Setenv test would pin it.
4. hook_test.go:39: the hook waits for reason == endReset, which signal sets
   before its SetDeadline(now); in theory the signal's deadline can land after
   the owner's and the test then passes without exercising the overwrite.
   Kills were 30/30 and 10/10 here, so it does not weaken the pin in practice;
   comment it, or wait for the deadline instead.
5. golangci-lint could not run (binary built with go1.25, module needs 1.26).
6. Tests ran as root (uid 0) here; the non-root run claimed by the worker was
   not reproduced. All new tests use loopback only and need no privilege.

Verdict: PASS
```

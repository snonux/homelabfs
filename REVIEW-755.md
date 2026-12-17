# Review round 4 for task 755 (NFS4: handles, not-serving, fencing)

Reviewed merge commit `a8105f8` on `claude/nfs4-authority-revocation-xpktv1`
(main work `e928f94`) against `origin/main` (`208c9ae`, merge base
`88d2193`). This round checks the observer's structure (one owner per
connection, one meaning of "closed"), as the task asked. It does not limit
itself to the round-3 probes P1 and P2. Host: `vm` (cloud container). There is
no `ask` CLI and no crap-check script in the cloud, so neither was run (not
a blocker). The reports for rounds 1 and 3 are in this branch's history. The
round-2 report is `ad26e4d` on `claude/task-755-review-round-2-ezvgp0`.

```text
Review round 4 for task 755
Checks run:
- go build ./... : ok; go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/ : ok; gofmt -l : clean
- GOOS=freebsd go vet + go test -c ./internal/nfsfront/ : ok; GOOS=darwin go build : ok
- go test -count=1 ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (62.8 s, 0.01 s)
- go test -race -count=1 -timeout 60m ./internal/nfsfront/... ./cmd/hfs-nfs1-dev/ : ok (146.7 s, 1.0 s)
- Stress, -race -count=10: TestConnEndEveryPathWithRevoke, TestRevokeRacesServerClose,
  TestRevokeReturnsOnlyAfterOwnerClose, TestConnEndPeerResetWithRevoke,
  TestConnEndServerCloseThenClientFIN : ok (256 s, i.e. 40 repeats per end path)
- Frozen 9p packages without -race (controlledruntime, controlledvalidation,
  guestbridge, runtimeprep, viewcontrol) : ok
- Functions under 50 lines in the changed non-test files : yes
- Tests lost (Test/Fuzz names): none against merge base 88d2193, 38126e4 or origin/main
- Docs on the branch as it is: check_doc_size.py OK, check_readme_size.py OK (107 lines),
  doc_index.py check OK
- Docs after merging origin/main (208c9ae, z55 byte limit) in a scratch worktree:
  go build ./... ok, but check_doc_size.py FAILS (see BLOCKING 1)
- Mutants (separate worktree, the targeted tests):
  M1  drain skips the send-queue check (N5)           -> killed (TestConnEndServerCloseThenClientFIN)
  M3  drain loop ignores a reset signalled meanwhile  -> killed (TestConnEndServerCloseThenClientFIN, 2.4 s)
  M5  signal sets no deadline                         -> killed (TestRevokeDropsReplyOfCallInFlight)
  M6  unbind before Close                             -> killed (TestRevokeReturnsOnlyAfterOwnerClose, ServerCloseThenClientFIN)
  M7  Revoke returns nil on timeout                   -> killed (TestRevokeBoundedWhileServiceCallRuns)
  M8  isClosed ignores the registry                   -> killed (RevokeResetsIdleConnection, ReturnsOnlyAfterOwnerClose)
  M9  reset without SetLinger(0)                      -> killed
  M10 duplicate cache keyed without the epoch         -> killed (TestCachedReplyAfterRevokeIsNotSent)
  M11 Server.Close signals reset, not shutdown        -> killed (the three FIN tests)
  M4  reply() without the reset check after SetWriteDeadline -> survived
  M12 endConn closes cleanly without asking Serving()        -> survived (equivalent, see below)
  M13 serveRecord without the ending check before Peek       -> survived
- Owner check (TestOnlyOwnerClosesConnections), five planted files:
  embedded net.Conn in a struct -> caught; method value c.conn.Close -> caught;
  io.Closer variable -> NOT caught; c.close(closeReset) from another file -> NOT caught;
  syscall.Shutdown on the raw fd -> NOT caught
- FIONWRITE checked against FreeBSD source (main): filio.h
  "#define FIONWRITE _IOR('f', 119, int) /* get # bytes (yet) to write */";
  soo_ioctl "case FIONWRITE: *(int *)data = sbavail(&so->so_snd);";
  ioccom.h gives 0x40000000 | 4<<16 | 'f'<<8 | 119 = 0x40046677 = the constant used.
  ioctl(2): "Get the number of bytes in the descriptor's send queue. For TCP
  sockets, these bytes have not yet been acknowledged by the other side."
- crap-check: not available in the cloud (not run).

BLOCKING:
1. docs/spec/Takeover.md:3305 (the reader/cache view domain row). After
   origin/main is merged, z55's byte limit applies, and
   `python3 tools/docs/check_doc_size.py` fails with "docs/spec/Takeover.md:
   grew to 331952 bytes (recorded 331682); oversized docs may only shrink".
   The row adds 270 bytes. On a8105f8 alone the check passes, because that
   commit does not have the byte limit yet. So the observer's question 6 is
   answered no: the next merge of main brings a red docs check.
   How to see it: `git merge origin/main` on a8105f8, then run
   `python3 tools/docs/check_doc_size.py`.
   Fix: shrink the addition and remove at least as many bytes elsewhere in
   Takeover.md, or add the margin line that check_doc_size.py allows for a
   necessary correction ("margin docs/spec/Takeover.md: +0 lines / +300
   bytes, NFS4 closed condition, 2026-12-17"). A shorter row could read:
   "For the NFS front end, `CLOSED` is `Authority.Revoke` returning nil (the
   condition of `Quiesced()`: admission stopped, no admitted call left,
   every bound connection closed by its owner; [NFS4 result](../NFS4-result.md));
   `ErrNotClosed` is not a close." Merge main and rerun the check before you
   push.

NON-BLOCKING:
- The structure itself is right. Only the owner (serveConn -> endConn ->
  served.close) closes a served socket, and it does so once. unbind and the
  delete from s.conns run after Close has returned. Revoke and Server.Close
  only raise the reason and set an immediate deadline. Every deadline the
  owner sets (before Peek, before readRecord, before the reply write) is
  followed by a check of the reason, so a wake cannot be lost. Revoke takes
  its snapshot of the registry under the same mutex that clears serving, and
  admit binds under that mutex, so no bound connection escapes the signal.
  Round-3 P1/P2 are fixed and now pinned (TestRevokeReturnsOnlyAfterOwnerClose,
  TestRevokeRacesServerClose).
- Item 1, can TestOnlyOwnerClosesConnections be fooled: yes, in three ways
  that I tried. (a) A connection held as io.Closer. (b) served.close called
  from another file or goroutine: the test checks the file, not the owner.
  (c) A close or shutdown on the raw fd through SyscallConn/Control. The
  listener is handled correctly: net.Listener does not implement net.Conn.
  The code has none of these today, so this is only about hardening the
  guard. Suggestions: also flag Close on any value whose dynamic source is a
  served.conn (or simply any io.Closer Close outside conn.go that is not a
  net.Listener or a file); allow calls to `(*served).close` only from endConn
  and the three accept refusals in Serve; flag syscall/unix Close and
  Shutdown in the package. Also, the comment says "only the goroutine that
  serves a connection", but no test enforces the goroutine part.
- Item 2, FIONWRITE: it is the right ioctl. It reports the send queue
  (so_snd), not the receive queue (FIONREAD, 127) or the free space
  (FIONSPACE, 118), and the constant is correct (see Checks). FreeBSD keeps
  TCP data in so_snd until it is acknowledged, so 0 means everything has
  been acknowledged. The FIN is not counted (Linux SIOCOUTQ counts it), which
  is harmless: no data can follow a FIN. A FreeBSD test is still advisable,
  because the guest is FreeBSD and the clean close's safety there rests on
  this ioctl. TestConnEndServerCloseThenClientFIN needs SIOCINQ, so it is
  skipped off Linux, and no test runs sendQueue on FreeBSD. A wrong error
  would fail safe (reset). A wrong value (for example always 0) would
  silently allow a normal close with bytes still queued. Suggested test,
  portable to FreeBSD: write about 1 MiB to a peer that does not read and
  assert sendQueue > 0; then let the peer read everything and wait until
  sendQueue == 0. Run it once in a guest (or a FreeBSD CI job) before NFS5
  relies on the clean close.
- Item 3, can an unbound connection carry an old-epoch reply: no. A reply
  under an epoch exists only for an admitted call. admit binds the
  connection in the same critical section that checks serving. A cached
  reply ("hit" or "wait") is reached only after admission on the asking
  connection, which therefore is bound too. handle() passes a nil connection
  for the fuzz tests only. An unbound connection gets NULL, MOUNT (MNT gives
  the fixed root handle and reads no volume state), protocol refusals and
  JUKEBOX. ErrNotClosed can be recovered without a restart: once the call
  in the service returns, done/unbind settle, Quiesced turns true and Grant
  works (TestRevokeBoundedWhileServiceCallRuns). Grant during a drain (round
  3 item d) can no longer happen, because Grant needs isClosed. Revoke now
  only signals its own snapshot, so it never touches connections of the next
  epoch.
- Item 4, 655's items: admission comes before the duplicate cache
  (Server.answer). The cache key carries the admitted epoch (M10 killed).
  Every reply, cached or fresh, passes current(epoch) in Server.reply.
  RecordTimeout is the only write deadline. Both 655 Close tests are present
  and pass (TestCloseFinishesInFlightReplyThenFIN,
  TestCloseEndsIdleConnectionWithFIN, killed by M11). All eight TestConnEnd*
  are present, and so is the M16 test.
- M4 and M13 survive because the windows they open are tiny. Neither is a
  safety hole: a reset is still applied before unbind, so no byte leaves
  after closed. Without the checks, though, a signal that lands just before
  the owner sets its deadline is overwritten, and the owner waits for the
  write deadline (30 s) or the idle deadline (6 min). Revoke then returns
  ErrNotClosed after 5 s. That is fail closed, but a liveness loss. A test
  hook between the SetDeadline call and the check (or a test that signals
  right after the owner set its deadline) would pin both checks. M12 is
  equivalent: a bound connection is always signalled reset by Revoke, and
  drain() checks for a reset after CloseWrite, so the Serving() check is
  defence in depth. Keep it.
- Item 5, are 4 repeats enough: as a regression guard, yes. The races that
  matter (round-3 P2: 1 in 40) need more, though. I ran 10 x 4 = 40 per path
  under -race without a failure (256 s). Suggestion: keep 4 in the default
  run, and add an env-gated stress variant (for example NFSFRONT_STRESS=40),
  run once per review round or nightly, rather than raising the default.
- Item 6, the Takeover.md row: it is correct and readable. It gives one
  condition and points to NFS4-result.md. It is compatible with the
  frontend barrier contract, which needs new I/O gated, nothing old in
  flight, the domain bound to P and then CLOSED(P), and it adds no new proof
  obligation. "No call admitted" reads like "none was ever admitted";
  "admission stopped, no admitted call left" is clearer. Only its size is
  blocking (BLOCKING 1).
- Cache domain rule against Takeover.md: no obligation is broken. CLOSED(P)
  for the NFS front end is now exactly Revoke == nil / Quiesced(). It is
  never reported on a timeout, and a stuck service call keeps it open (fail
  closed, so NFS5 must fence or retry). The guest page cache stays outside,
  as the rule says.
- Off by default: Config.Authority nil keeps NFS1 behaviour (a fixed
  Grant(1)). --authority-signals exists only in cmd/hfs-nfs1-dev. The
  default-path tests pass. No v1/E2 golden or format was changed: the
  handle layout is the same, only decodeHandle now leaves the volume check
  to Server.local (STALE).

Verdict: BLOCKED
```

# Review of task 655 (NFS3: durability and retries)

Round 2 reviewed `origin/claude/nfs3-durability-retries-0n7j0e` at `d16f406`.
It checks only the changes made in answer to round 1: `c0233f2` (the review
fixes) and `636b6fe` (the killed-server variant of the diagnostic script).
Host: `vm` (cloud container, no lab, no NFS kernel client). The cloud has no
`ask` CLI and no `crap-check.sh`; neither counts as a blocker.

## Round 2

```text
Review round 2 for task 655
Checks run:
- go build ./...                                             ok
- go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/            ok
- gofmt -l internal/nfsfront cmd/hfs-nfs1-dev                clean
- go test -count=1 ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/  ok (23.4 s)
- go test -race -count=1 -timeout 60m (same packages)        ok (62.0 s)
- python3 -I tools/lab/test_nfs_scripts.py                   15 tests OK
- tools/docs: check_readme_size.py OK (104 lines, 5245 B); check_doc_size.py
  OK; doc_index.py check OK; the unittest suites in tools/docs OK
- Lost tests: none. Every Test/Fuzz function in internal/nfsfront and every
  test_* in test_nfs_scripts.py at 55cb737 exists at d16f406 (61 -> 71).
- Function length: no function over 50 lines in server.go, durability.go or
  durability_edge_test.go (serveConn is now 23 lines).
- Mutants (rerun, the whole nfsfront package each time):
  M3   RENAME ignores the 2nd commit's error  KILLED (TestRenameSecondCommitFailure)
  M4   JUKEBOX replies cached                 KILLED (TestJukeboxRepliesAreNotCached)
  M5   address dropped from the DRC key       KILLED (TestDuplicateKeySeparatesEachField)
  M12  uid dropped from the key               KILLED (same)
  M12b gid dropped from the key               KILLED (same)
  M12c groups dropped from the key            KILLED (same)
  M11  exclusiveRetry skips its commit        KILLED (TestExclusiveRetryCommitsBeforeOK)
  M13  EXCLUSIVE skips the file's Sync        KILLED (VerifierIsDurable, RetryCommitsBeforeOK)
  M14  file Sync aimed at the directory       KILLED (4 tests incl. the crash test)
  M15  Setattr without attributes -> commit   KILLED (TestExclusiveCreateWithoutAttributesIsIO)
  M10  SETATTR on a dir uses FileDurability   KILLED (SETATTR-dir subtest, directly now)
  M16  commitExclusive ignores the file
       Sync's error (dir Sync still runs)     SURVIVED (see NON-BLOCKING 1)
- Merge check: d16f406 against origin/main ef4ac25 has one textual conflict
  in docs/NFS-guest-path.md line 6 (the status line; t55/y55 reworded
  "real Linux client" to "real Linux kernel client, off the lab on
  loopback"). d16f406 against 755 (38126e4): conflicts in server.go,
  cmd/hfs-nfs1-dev/main.go, docs/Index.md, tools/docs/doc_index.py.
BLOCKING: none
NON-BLOCKING:
1. M16 survives. No test fails only the new file's FileDurability Sync.
   TestExclusiveRetryCommitsBeforeOK sets failSync, which fails both Syncs,
   so a commitExclusive that dropped the file Sync's error still answers IO
   through the directory Sync. The recorder already has failSyncOn: set it to
   the new file's id and expect NFS3ERR_IO on the first execution and on the
   retry.
2. F1 wording (NFS3-result 4.3/4.6, NFS1-result, NFS-guest-path): the
   numbers match the orchestrator's runs exactly. They are 0feacfea 18/20,
   32a253fb 17/20, 0/60 clean at 55cb737f and 5121fae4, and 2/20 killed at
   5121fae4 (3.2 and 3.3 s). The table states the one-variable design
   correctly, and the earlier "clean shutdown removes F1" claim is withdrawn
   in place. Two causal sentences say more than the runs show:
   (a) "the main cause was the client's READDIR loop". The variable between
       32a253fb and 55cb737f is the whole NFS2 merge (37c5950: READDIR,
       READDIRPLUS, SETATTR and the namespace procedures). READDIR is the
       likeliest part, given the READDIR/GETATTR loop seen in 4.2, but it was
       not isolated. Suggest: "the NFS2 merge removed it, most likely its
       READDIR (the loop of 4.2)".
   (b) "the clean shutdown removes the rest: 0 of 60 clean against 2 of 20
       killed". That compares a clean stop with SIGKILL at one build, not the
       new Close with the old conn.Close (control (b) of round 1 was not
       run). SIGKILL is a fair stand-in for the old abortive close, and
       0/60 against 2/20 is unlikely by chance (p ~ 0.002 at a 10 % rate),
       so the reading is plausible. Say "SIGKILL standing in for the old
       close".
   The recorded headline ("not reproduced on 7.3.4 after a clean stop (0 of
   60); after a kill 2 of 20, within G8's 15 s") is correct as written. The
   same sentence is pasted verbatim 3 times in NFS3-result (status, 4.3,
   4.6) and twice in NFS1-result/NFS-guest-path. That is readable but
   repetitive.
3. Merge with main: resolve the NFS-guest-path.md status-line conflict by
   keeping main's "real Linux kernel client, off the lab on loopback" and
   this branch's NFS3/F1 clause.
4. CONFLICT RISK with 755: what the merge must keep (details below).
Verdict: PASS
```

### Round-1 fixes, one by one

- **MKNOD (round-1 BLOCKING): fixed.** NFS3-result's table and text now say
  "MKNOD stays NOTSUPP" and that it answers `NFS3ERR_NOTSUPP` without a
  Sync. The durability.go comment says "MKNOD is not implemented
  (NOTSUPP)". The code is unchanged: `procMknod` appears only in the arity
  table and in the DRC's list of non-idempotent procedures, and `nfs()`
  answers it from its default case. The branch's README carries no NFS3
  paragraph any more (main's lean README), so the false README sentence is
  gone too.
- **Item 2, EXCLUSIVE CREATE order: right, and durable under a kill.** The
  order is Create, then Setattr (the verifier into atime and mtime), then
  `Sync(file, FileDurability)`, then `Sync(parent, DirectoryDurability)`,
  then the reply. The order matters. Once the name is durable, the verifier
  is durable too. A kill before the directory commit can lose the name: the
  client then retransmits and creates the file afresh, which is correct. It
  can never leave a durable name without its verifier through this path.
  The service may make the name durable through someone else's directory
  Sync before this call's Setattr. In that case a retry finds no verifier
  and gets EXIST. That is fail closed and is the documented gap. A retry
  that finds its own verifier runs `commitExclusive` again before
  `NFS3_OK`. That covers a first execution that answered IO after a failed
  commit (M11 and M13 are killed). The order is pinned by
  TestExclusiveCreateVerifierIsDurable: the first Sync is FileDurability on
  a non-root object, the second is DirectoryDurability on the root (M14 is
  killed). The kill -9 test TestCrashBetweenExclusiveCreateCommitAndReply
  passes with the new order. M16 is the only untested branch.
- **Item 6: done.** If Setattr returns no attributes, the reply is
  `NFS3ERR_IO` and nothing is committed. TestExclusiveCreateWithoutAttributesIsIO
  is red first, and M15 is killed. The recorder's strip path completes the
  real Setattr and drops only the attributes, so the test exercises the real
  state.
- **Item 3: done.** M3, M4, M5, M11 and M12 are killed. Address, uid, gid
  and groups each have their own assertion, and the IPv4-mapped address
  equals its IPv4 form. The SETATTR-dir subtest kills M10 directly. The
  JUKEBOX test is not tautological: it requires the retransmission (same xid)
  to dispatch a Create again, not only to answer OK.
- **Item 7: no behaviour change.** serveConn's loop body moved verbatim into
  serveRecord: the idle deadline, the closed check, Peek, the record
  deadline, read, trace, answer, the nil-reply continue (now `return nil`),
  the write deadline and the write. The deferred block moved into endConn
  with the same order: unregister, graceful or plain close, trace, slot,
  WaitGroup. The deferred closure still reads `why` when it runs, so the
  close trace keeps the final error. The shutdown tests pass unchanged.
- **Script (636b6fe), in passing:** the killed variant kills only its own
  server, by PID, after a `/proc/PID/cmdline` check. It has no pkill,
  killall or group kill. Its offline tests pass. G8's verdict now depends on
  the stop mode, as NFS3-result 4.4 says.

### 755 merge: what must be kept

`claude/nfs4-authority-revocation-xpktv1` (38126e4) branches from main 814d794,
which does not yet have 655's server.go. In the textual conflict, 755 replaces
`handle`/`writeRecord` with `answer(conn, msg)` and resets every connection
(linger 0) in serveConn's defer and in Close. 655 has `answer(peer, msg)`
with the DRC, serveRecord/endConn, deadlines, tracing, and a Close that
drains, then FIN, via `closeGracefully`. The merge must keep:

1. **755's authority rule at reply time, for every reply path, including
   DRC hits and waits.** 655's `answer` can return a cached reply ("hit") or
   one it waited for ("wait"). It must not be sent unless the epoch it was
   produced under is still current. Otherwise a revoked authority's success
   goes out from the cache. Key the DRC by 755's admitted epoch instead of
   the constant 0. Run `s.auth.current(epoch)` after `answer` and before
   `writeRecord`, for executed and cached replies alike. Release
   `auth.done()` exactly once per admitted call.
2. **655's DRC, IdleTimeout and RecordTimeout deadlines, trace events,
   and the serveRecord/endConn split.** Use one write-deadline source:
   655's `RecordTimeout` or 755's `writeTimeout`/`replyWriteTimeout`, not
   both. 755's TestConnEndWriteDeadline must still pass.
3. **The close path. This is the real semantic conflict.** 755 makes every
   close abortive, because unsent kernel bytes could leave after Revoke
   reported closed. 655's F1 evidence shows that a clean stop must not be
   abortive. Under the new G8 rule, a clean stop that needs a umount retry
   fails the gate, and SIGKILL, the nearest stand-in for an abortive close,
   gave F1 in 2 of 20 runs. Both can hold:
   - on Revoke, and on any end while the authority is not current: reset
     (linger 0), as 755 does;
   - on Server.Close with the authority still current: `closeGracefully`.
     If its drain ends with the peer's FIN (EOF), every byte the server sent
     before its own FIN has reached the peer, and a plain close is safe. If
     it ends by the `closeLinger` timeout or an error, finish with
     `resetConn` instead of `conn.Close`;
   - keep the connection attached to the authority through the whole
     graceful drain, and detach only after the final close. A Revoke during
     the drain then resets it, as TestConnEndServerClose expects.
4. **Tests from both sides.** Keep 655's TestCloseFinishesInFlightReplyThenFIN
   and TestCloseEndsIdleConnectionWithFIN, and 755's eight TestConnEnd* tests
   (Revoke idle, half close, read error, write deadline, pipelined drop,
   blocked write, server close, peer reset). If a 655 test must change
   because a stalled peer now gets a reset, record it in the merge commit
   (Test-automation.md, "No silently lost tests at merge"). Add a test that a
   DRC hit after Revoke sends no reply.
5. **After the merge,** the orchestrator reruns
   `HFS_NFS3_DIAG_STOP=clean HFS_NFS3_DIAG_REPEAT=20 tools/lab/nfs3-f1-diag.sh`
   on Fedora. Any retry fails G8 after a clean stop, so the merged close path
   needs fresh evidence, not 655's 0/60.
6. Smaller conflicts: cmd/hfs-nfs1-dev/main.go (both add flags) and
   docs/Index.md / tools/docs/doc_index.py (regenerate the index with
   `tools/docs/doc_index.py write` after the merge, then `check`).

The README: main's lean README replaced the NFS3 paragraph. The branch makes
no README change against 814d794. That is fine.

## Round 1 (kept for reference)

Reviewed: `origin/claude/nfs3-durability-retries-0n7j0e` at `55cb737` against
`origin/main` (`0bbb681`, the merge base). Host: `vm` (cloud container, no lab,
no NFS kernel client). There is no `ask` CLI and no `crap-check.sh` in the
cloud; neither counts as a blocker.

```text
Review round 1 for task 655
Checks run:
- go build ./...                                             ok
- go vet ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/            ok
- gofmt -l internal/nfsfront cmd/hfs-nfs1-dev                clean
- go test -count=1 ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/  ok (22.9 s)
- go test -race -count=1 -timeout 60m (same packages)        ok (61.5 s)
  (the only importer of nfsfront outside the package is cmd/hfs-nfs1-dev)
- python3 -I tools/lab/test_nfs_scripts.py                   10 tests OK
- bash -n on nfs1-gonogo.sh, nfs2-namespace.sh, nfs3-f1-diag.sh  ok
  (no shellcheck or staticcheck in the container)
- Lost tests: every Test/Fuzz func in internal/nfsfront at the merge base
  exists at HEAD; main's split TestProtocolRoundTrips/TestAdmission and the
  NFS2 test files are unchanged by the diff.
- Off by default: only cmd/hfs-nfs1-dev imports nfsfront; daemoncli,
  cmd/homelabfs, goldens and testdata untouched.
- Mutants (12, each against the tests named in brackets):
  M1  REMOVE without commitDir                 KILLED (namespace_commit_test.go:86)
  M2  RENAME without the second commit         KILLED (namespace_commit_test.go:108)
  M3  RENAME ignores the second commit's error SURVIVED
  M4  JUKEBOX replies cached                   SURVIVED
  M5  client address dropped from the DRC key  SURVIVED
  M6  exclusiveRetry skips the verifier check  KILLED (durability_test.go:165, crash_test.go:285)
  M7  DRC never evicts                         KILLED (drc_test.go:124)
  M8  EXCLUSIVE ignores a failed commitDir     KILLED (durability_test.go:135)
  M9  Close uses conn.Close, not FIN+drain     KILLED (shutdown_test.go:50, reset by peer)
  M10 SETATTR on a dir uses FileDurability     KILLED (nfs2_attr_test.go:84)
  M11 exclusiveRetry answers OK without commit SURVIVED
  M12 uid dropped from the DRC key             SURVIVED (the test changes uid and gid together)
- Function length: serveConn is 61 lines; TestNamespaceRepliesOnlyAfterCommit 52.
BLOCKING:
- README.md:27 and docs/NFS3-result.md:20 and :34: false claim. Both say
  the MKNOD reply now waits for a DirectoryDurability Sync of the directory.
  MKNOD is not implemented: it falls through nfs()'s default case to
  fail(e, c.proc, nfs3ErrNotSupp) (internal/nfsfront/nfs3.go:107), and
  docs/NFS2-result.md:28 says "MKNOD stays NOTSUPP". No Sync runs, and the
  seven-subtest test has no MKNOD case. See it with
  `grep -n procMknod internal/nfsfront/*.go`: only the arity table and the
  DRC map mention it. Fix: drop MKNOD from the durability claims, or say
  "MKNOD stays NOTSUPP". Keeping it in the DRC list, as drc.go:115-118
  explains, is fine.
NON-BLOCKING:
1. NFS1-F1 A/B is confounded (answer to the orchestrator's question).
   The control build 0feacfe is not "this branch minus the clean shutdown".
   Between 0feacfe and 55cb737 there are two changes: 32a253f (the clean
   shutdown) and 37c5950 (the merge of 555 NFS2, which adds READDIR). Before
   that merge the server answered READDIR with NOTSUPP. NFS3-result
   section 4.2/4.3 itself notes the client's post-restart READDIR/GETATTR loop.
   It names "a process blocked in a call on the mount, perhaps the one behind
   the READDIR loop" as the likeliest holder. So 18/20 -> 0/40 cannot yet be
   credited to the clean shutdown.
   Is it plausible from the code that the shutdown helps? Yes. The old Close
   fully closed each socket and the process exited at once. Any segment the
   client still sent then drew a RST from the orphaned socket, which is an
   abortive path for sunrpc. The new path is CloseWrite (FIN), then read and
   discard until the client's FIN (max 2 s), then close, with the listeners
   last. That never answers with a RST. The F1 run with a new source port
   (971 -> 844) and the extra connect attempts fit an abortive close. But the
   3 s back-off that NFS3-result 4.3 cites (TCP_CLOSE_WAIT) is armed on both
   paths, so the FIN alone does not explain it.
   Verdict: record "F1 not reproduced on Fedora 45 / kernel 7.3.4 at
   55cb737: 0 of 40, umount waits 0.0-0.1 s, no data lost, against 18 of 20
   at 0feacfe". Do not call it fixed by the clean shutdown yet. One-variable
   controls would settle the cause:
   (a) REPEAT=20 at 32a253f (clean shutdown, READDIR still NOTSUPP);
   (b) 55cb737 with closeGracefully replaced by conn.Close (READDIR present).
   G8's 15 s rule and its rocky.lan hard-mount condition stay either way.
   The sentence "That is not expected to remove F1" (README.md:27,
   NFS3-result 4.3) is now contradicted by the local evidence. Update it
   together with the MKNOD fix.
2. EXCLUSIVE CREATE durability rests on the current service, not on the
   fsapi contract. durability.go stores the verifier with a Setattr
   (atime/mtime), then makes only a DirectoryDurability Sync of the parent.
   fsapi/types.go:103 defines that as "prior namespace changes and their
   dependencies". Full file metadata is FileDurability (:101).
   NFS3-result section 1 says the front end must not rely on the service
   flushing everything. The kill -9 test passes because the current service
   does that. The failure mode is fail-closed: EXIST to the creating client,
   no data loss. Either add a FileDurability Sync of the new file, or record
   the reliance.
3. Untested failure cases (surviving mutants):
   - M11: the exclusiveRetry commitDir. A retransmission whose first
     execution got NFS3ERR_IO from a failed commit would get NFS3_OK without
     a commit, and no test catches it.
   - M3: RENAME's error from the second directory's commit. The negative
     test fails the first Sync.
   - M4: "JUKEBOX not cached" is claimed but untested. JUKEBOX is reachable:
     fsapi.Unavailable/Interrupted map to it (status.go:52,54). The recorder
     could return it.
   - M5/M12: the DRC key's address and uid are untested on their own. The
     "another user" case changes uid and gid together. Dropping the address
     lets two clients with equal xid, arguments and credentials share a
     reply, for example REMOVE answered OK instead of NOENT. That is
     unlikely, but it is the cross-client poisoning case the brief asks
     about. A newDRCKey unit test with two addresses would pin it.
   - SETATTR on a directory: the subtest checks only a file. M10 is killed
     only indirectly, through an NFS2 test.
4. 755 interaction. Close finishes in-flight calls and sends their replies
   (shutdown_test). If 755 builds its drain or revocation on Close, a call
   admitted under the old epoch would still get a successful reply. That
   breaks the Cache domain rule ("sends no successful reply under the old
   authority"). 755 must check authority at reply time, not only at
   admission. Keying the DRC by epoch already covers replays. The
   read-deadline wake-up in Close is reusable for 755's drain. The 30 s
   per-record deadline does not bound the time a call spends in the service.
5. drc.go hashes every WRITE's full payload with SHA-256 (up to IOBytes) for
   the key. That is a CPU cost per write; it does not grow with stored data
   (Performance.md). It could be limited to offset, count, stable and a
   prefix, or left as is. Not measured.
6. createExclusive: if Setattr succeeds but returns no Attr, the reply
   carries the pre-Setattr attributes. The old code turned that into
   NFS3ERR_IO. This is harmless with the current service.
7. Size: serveConn is 61 lines, over the 50-line limit. The trace and close
   bookkeeping could go into a helper.
8. Scripts. The guards hold: loopback only, refusal if the port is taken,
   refusal if anything is mounted in the run directory, every path cleaned up.
   The knfsd option refuses if anything is exported, if /etc/exports or
   exports.d is non-empty, or if port 2049 is taken. MOUNT=hard is refused
   unless `uname -n` is exactly rocky.lan: check that this is Rocky's
   uname -n. The on-mount checks (stat -f nfs, findmnt -T) and the
   mountstats counters that must grow mean a wrong directory cannot pass.
   The knfsd and kernel-debug options use sudo beyond mount/umount
   (systemctl, exportfs, rpcdebug). They are opt-in and documented, but
   outside the brief's "sudo only for mount/umount".
9. The 555 merge is clean: one createExclusive, the settle rule kept, the
   split tests unchanged.
   The default-path test fix (listener deadline, errors.Is net.ErrClosed)
   and the gonogo GO_DONE / "RESULT CLEANUP FAILED" change answer 455's
   review 2.
Verdict: BLOCKED
```

The verdict is blocked only by the false MKNOD durability claim, a
documentation fix. The code checks hold: build, vet, tests and `-race` pass,
the red-first evidence is recorded, 8 of 12 mutants are killed, no test was
lost, and the feature is off by default. Round 2 checks only that fix.
Updating the F1 wording (non-blocking item 1) at the same time is
recommended.

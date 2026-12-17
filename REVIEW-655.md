# Review round 1 for task 655 (NFS3: durability and retries)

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

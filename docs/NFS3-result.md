# NFS3 (task 655): durability and retries, result

> **Summary (not normative; the text below decides).** What: the result of
> NFS3: every WRITE and namespace or SETATTR reply waits for its commit,
> durable EXCLUSIVE CREATE, the duplicate request cache, connection
> deadlines, crash tests, the clean server shutdown, and finding NFS1-F1
> with gate G8's umount rule. When: before changing commit-before-reply or
> the cache in `internal/nfsfront`, before G8, or before running the NFS
> kernel-client scripts. Sections: 1 what changed, 2 evidence, 3 limits,
> 4 NFS1-F1 (script bug, local results, analysis, G8 rule, runs, cause).

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront`, `cmd/hfs-nfs1-dev`, `tools/lab/nfs3-f1-diag.sh`

Status, 2026-12-17: implemented and tested in Go in the cloud container
(no NFS kernel client there). NFS1-F1 is not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s (section 4.6):
the main cause was the NFS2 merge, most likely its READDIR, which ended the client's READDIR loop against NOTSUPP after the restart. The rest is consistent with the clean shutdown: 0 of 60 after a clean stop against 2 of 20 after SIGKILL, which stands in for the old abortive close (not a direct old-Close against new-Close comparison). No data was lost in any run. Gate G8 rule: after a clean stop the
umount must work at the first try; the 15 s retry allowance is only for a
killed server, if F1 appears there (section 4.4). Off by default, as in NFS1: no existing command imports
`nfsfront`; `daemoncli` and `cmd/homelabfs` are unchanged.

## 1. What changed

| Part | Before (NFS1) | Now |
|---|---|---|
| WRITE | Write, FileDurability Sync, reply FILE_SYNC | unchanged; now also covered by a crash test |
| CREATE (UNCHECKED, GUARDED) | Create, Release, Forget, reply | Create, **DirectoryDurability Sync of the parent**, Release, Forget, reply. A failed Sync answers `NFS3ERR_IO` |
| CREATE EXCLUSIVE | `NFS3ERR_NOTSUPP` | implemented; the verifier is stored durably (below) |
| MKDIR, SYMLINK, REMOVE, RMDIR, LINK (added by NFS2 `555`; MKNOD stays NOTSUPP) | operation, reply | operation, **DirectoryDurability Sync of the directory**, reply; RENAME syncs both directories; a failed Sync answers `NFS3ERR_IO` |
| SETATTR (NFS2) | Setattr, reply | Setattr, **Sync of the object** (directory durability for a directory, file durability otherwise), reply |
| COMMIT verifier | random per server instance | unchanged; pinned by a test: equal to WRITE's within an instance, new after a restart, absent when the Sync fails |
| Retransmissions | every call ran again | bounded duplicate request cache for non-idempotent calls |
| Stalled connections | held a slot until they closed | idle deadline (default 6 min) and per-record deadline (default 30 s) for reads and replies |
| Server shutdown | listener, then every connection closed at once: an in-flight reply lost, a reset if a call was unread | in-flight replies finished, then FIN on each connection, then the listener |
| Debugging | none | `hfs-nfs1-dev serve --trace FILE`: one JSON line per refused or opened connection, call, reply or missing reply, and close |

Why the CREATE change: `fsapi` says directory durability is explicit
(`DurabilityRequest`: "Neither close nor release adds a barrier; directory
durability is explicit"). The current service happens to flush its journal
on every mutation, but the front end must not rely on that. The rule is in
`internal/nfsfront/durability.go`: every namespace or metadata reply calls
`commitDir` (or, for SETATTR, `commitObject`) before `NFS3_OK`. After NFS2
(`555`) merged, its MKDIR, SYMLINK, REMOVE, RMDIR, RENAME, LINK and
SETATTR follow the rule too; the duplicate request cache already covered
them. MKNOD is not implemented: it answers `NFS3ERR_NOTSUPP` without a
Sync (it stays in the cache's list of non-idempotent procedures).

**Merge with NFS2 (`555`).** Both tasks had written an EXCLUSIVE CREATE. The
merge keeps one: this task's, with the durable verifier and the directory
commit. From NFS2's it keeps the `settle` rule (Release and Forget after
every lookup, and a leaked reference reported instead of hidden), which
replaced this task's `drop` helper. main's split versions of
`TestProtocolRoundTrips` (five tests) and `TestAdmission` are taken
unchanged: this task never edited them, so no assertion moved.

**EXCLUSIVE CREATE.** The 8-byte verifier goes into the new file's atime and
mtime seconds (as knfsd does), by a Setattr in the same call. (**Since task 8m5 by the Create itself**, in
its one journal frame: a kill between the two left a file that its own client could not get.) Then a
**FileDurability Sync of the new file** commits the verifier (file metadata;
fsapi's DirectoryDurability covers only namespace changes, so the verifier
rests on the fsapi contract, not on the current service flushing
everything), and a DirectoryDurability Sync of the parent commits the name,
both before the reply (review 1, item 2). So it survives a restart and a
`kill -9`. If the Setattr returns no attributes the reply is
`NFS3ERR_IO`, as for a Create without attributes; the pre-Setattr
attributes are never answered (review 1, item 6). A retransmission that
finds its own file commits both again before `NFS3_OK`: its first execution
may have answered `NFS3ERR_IO` after a failed commit. A retransmission finds a regular file
whose times hold the same verifier and gets that file again; any other file
of that name gets `NFS3ERR_EXIST`. The client's following SETATTR replaces
both times (SETATTR is NFS2). Gap, fail closed: a crash between Create and
the Setattr leaves a file without the verifier, and the retransmission gets
EXIST.

**Duplicate request cache** (`drc.go`). Key: client address (not port: a
kernel client may reconnect from another port), xid, program, version,
procedure, uid, gid and a SHA-256 of groups and arguments, so an xid reused
by another client on the same address is a new call. Cached procedures:
SETATTR, WRITE, CREATE, MKDIR, SYMLINK, MKNOD, REMOVE, RMDIR, RENAME, LINK.
A retransmission that arrives while the first execution runs waits for its
reply; the service runs the call once. `NFS3ERR_JUKEBOX` replies are not
kept, so the retry runs again. Bound: 1,024 entries by default (configurable
up to 65,536), oldest finished entry first, replies over 4 KiB not kept. The
cache is in memory: after a restart a retransmission runs again. That is the
usual NFSv3 limit; EXCLUSIVE CREATE survives it through its stored verifier.

Cost (review 1, item 5): the key hashes each cached call's arguments with
SHA-256, so every WRITE hashes its whole payload (up to the I/O size, 1 MiB
in the dev server) once more. That is CPU per write, not growing with the
stored data. Not measured; if it shows up in NFS7's numbers, the key can
use offset, count, stable and a prefix of the data instead.

The serving epoch is part of the key (755 review): a reply cached under one
epoch is never resent to a retry under another, and a retry under a new
epoch never waits on a call still running under an old one
(`TestDuplicateCacheKeyedByEpoch`; red first: it did not compile without
the epoch; with the epoch dropped from the key it fails with "retry under
epoch 2 got the reply cached under epoch 1"). Gap: 755's `Authority` is not
on main yet, so every call is keyed under epoch 0 (`servingEpoch`). When
755 merges, `servingEpoch` becomes the epoch the call was admitted under,
plus a server-level test: revoke, grant, retry gets a fresh execution.

## 2. Evidence (Go, cloud container)

Red first (each failed before its change):

- `TestCreateAnsweredOnlyAfterDirectoryCommit`: "CREATE answered without a
  directory commit 0". Now the reply waits while the Sync is held; the
  operations before it are exactly Create, Sync on the parent; a failed Sync
  gives `NFS3ERR_IO` for GUARDED and EXCLUSIVE.
- `TestNamespaceRepliesOnlyAfterCommit` (after the NFS2 merge), one subtest
  each for MKDIR, SYMLINK, REMOVE, RMDIR, RENAME, LINK and SETATTR: with the
  commits taken out, all seven failed with "answered without a commit 0".
  Now each reply waits while the Sync is held, the synced objects are the
  right directories (both for RENAME) or the file (SETATTR), and a failed
  Sync answers `NFS3ERR_IO`.
- `tools/lab/nfs2-namespace.sh` (NFS2's kernel-client script): with a tmpfs
  named `127.0.0.1:/` in place of the NFS mount, it printed
  `RESULT ALL STEPS PASS`. Now it fails `on-mount` before any step, checks
  that the mountstats WRITE count grows after the file write and fsync, and
  at the end that MKDIR, CREATE, LINK, SYMLINK, RENAME, REMOVE, RMDIR and
  SETATTR all grew (`test_namespace_refuses_a_non_nfs_mount`).
- Review 1 of 655 (mutants that survived the first tests, now killed):
  - `TestExclusiveCreateVerifierIsDurable` now requires Create, Setattr, a
    FileDurability Sync of the new file, then the directory's Sync; red
    first with the old code ("the verifier must be stored before the
    commits", one Sync only).
  - `TestExclusiveRetryCommitsBeforeOK` (M11): red first ("retried
    EXCLUSIVE CREATE commits", only the directory Sync); a failed commit on
    the retry path answers `NFS3ERR_IO`.
  - `TestExclusiveCreateWithoutAttributesIsIO` (item 6): red first (it
    answered `NFS3_OK`).
  - `TestRenameSecondCommitFailure` (M3), `TestJukeboxRepliesAreNotCached`
    (M4, the service returns `fsapi.Unavailable`, the client retransmits with
    the same xid and the call runs again), `TestDuplicateKeySeparatesEachField`
    (M5 and M12: address, uid, gid and groups each on their own) and the
    `SETATTR-dir` subtest (M10, DirectoryDurability for a directory) passed
    on the existing code; each fails with its mutant applied.
- `TestExclusiveCreateVerifierIsDurable`: "EXCLUSIVE CREATE 10004"
  (NOTSUPP). Now: Create, Setattr, Sync in that order; the same verifier gets
  the same handle, also after a server restart; another verifier, a GUARDED
  create over it, and EXCLUSIVE over a plain file get EXIST.
- `TestCrashBetweenExclusiveCreateCommitAndReply`: "server replied although
  it was killed before the reply" (EXCLUSIVE answered NOTSUPP at once).
- `TestDuplicateRequestCache`: "retransmitted GUARDED CREATE must get the
  cached reply 17" (EXIST). Negative cases: a new xid, the same xid with other
  arguments, the same xid and arguments from another user, and GETATTR (not
  cached) all run again.
- `TestDuplicateWaitsForCallInProgress` (new with the cache): a duplicate
  sent while the first CREATE is held in its Sync gets no reply until the
  first finishes, then the same handle; the service sees one Create.
- `TestStalledConnectionsReleaseSlots`: "stalled connection not closed by the
  server: i/o timeout". Two slots, one idle connection and one stalled half a
  record in; both are closed, then a new client is answered.
  `TestActiveConnectionKeepsServing` checks that the deadline restarts per
  call.
- `TestTraceLogsEveryCallAndReply`: "trace events map[] 0". Now every call
  has a reply line, and the duplicate is marked `"cache":"hit"`.
- `tools/lab/nfs1-gonogo.sh` cleanup (review 2 of 455): with `umount`
  doubles that always fail, the old script printed "RESULT NO-GO" after the
  go criterion had passed. It now prints `RESULT GO-CRITERION PASS` and
  `RESULT CLEANUP FAILED` with exit 3 (checked with the same doubles: tmpfs
  named `127.0.0.1:/` for the mount).

Crash tests (`crash_test.go`). The server runs in a child process (the test
binary running `TestCrashChild`) and dies of SIGKILL; the parent checks the
exit signal, reopens the volume in process and reads:

- `TestCrashBetweenWriteCommitAndReply`: killed after the WRITE's
  FileDurability Sync completed and before the reply. The 31,000 bytes are
  there after the restart; the client's retransmission (same xid) succeeds.
- `TestCrashBetweenExclusiveCreateCommitAndReply`: killed after the
  EXCLUSIVE CREATE's DirectoryDurability Sync. The file exists, and the
  retransmission gets the same handle instead of EXIST.
- `TestCrashAfterFileSyncReply`: 120,000 bytes answered FILE_SYNC, then
  `kill -9`; all bytes are read back (G3 in process; G3 itself needs the
  kernel client and the real daemon, NFS8).

Also: `TestCommitVerifierMatchesWriteAndChangesPerInstance`,
`TestTimeoutConfigurationBounds`, `TestDuplicateCacheIsBounded`.

Review 2 of 455: `TestServeAfterCloseReturnsNil` now sets a 2 s listener
deadline and requires `net.ErrClosed`. With the mutant "Serve leaves the
listener open" it fails with "listener left open: … i/o timeout" instead of
hanging. Other mutants: dropping the arguments from the cache key fails
`TestDuplicateRequestCache`; turning off duplicate detection fails
`TestDuplicateWaitsForCallInProgress`.

## 3. Limits

- No kernel client in the cloud container. The kernel-client crash test
  (G3) and the restart test with open files (G8) are NFS8's, on the real
  daemon.
- The crash point is "after the Sync completed, before Release and the
  reply". A crash inside the Sync is the service's own crash recovery
  (unchanged, not retested here).
- Each CREATE and each namespace or SETATTR reply now costs one more
  journal barrier (two for a RENAME across directories). Not measured; the
  per-commit cost findings of NFS1 section 4 (`f55`, `g55`, `i55`) apply.
- The idle deadline (6 min) is above the Linux client's own idle disconnect
  (5 min). A client that keeps a call half sent for 30 s is disconnected.
- Duplicate cache and epochs: keyed by epoch, but the epoch is 0 until 755
  lands (section 1).
- For 755 (review 1, item 4): `Close` finishes calls in flight and **sends
  their replies** (`TestCloseFinishesInFlightReplyThenFIN`). A drain or
  revocation built on `Close` would therefore send a successful reply to a
  call admitted under the old epoch, against the cache domain rule ("no
  successful reply under the old authority"). 755 must check its authority
  when the reply is sent, not only at admission. The read-deadline wake-up
  in `Close` can be reused for its drain; the 30 s per-record deadline does
  not bound the time a call spends in the service.

## 4. NFS1-F1: result, clean shutdown and the G8 rule

### 4.1 Script bug found in the first local run (fixed)

The first local run (orchestrator, Fedora 45, kernel 7.3.4, nfs-utils
2.9.2-rc1) found that `nfs3-f1-diag.sh` did not test the mount at all.
`snapshot()` ran `for f in servers volumes` without a `local f`. Bash
locals are dynamically scoped, so this overwrote `sequence()`'s `f`. Every
dd, sync and read after the first snapshot used the relative path
`volumes` in the caller's working directory: mountstats showed WRITE 0,
CREATE 0 and READ 0 on the mount. A tracing wrapper showed that
`nfs1-gonogo.sh` was not affected: its server got CREATE 1, WRITE 4 and
READ 10 calls, so the NFS1 GO evidence stands.

Fixes, in both scripts unless noted:

- every function variable is `local`;
- the script runs from its run directory, so a stray relative path cannot
  reach the caller's directory;
- before writing, the file path must be absolute and its directory must be
  the NFS mount (`stat -f -c %T` is `nfs`, `findmnt -T` names the mount);
- the mount's WRITE count in `/proc/self/mountstats` must grow across the
  write and fsync, and READ must grow across each read. A write that does
  not reach the server fails the run;
- `nfs3-f1-diag.sh` mounts again after a successful umount and compares the
  data with O_DIRECT. Lost data fails the run (exit 1).

`tools/lab/test_nfs_scripts.py` checks this. Red first, against the old
scripts:

- the loop-variable check found `snapshot: f`;
- with a tmpfs double in place of NFS, the old diagnostic wrote `volumes`
  into the caller's directory (the bug, reproduced);
- the old go/no-go script passed its go criterion on the tmpfs.

Now both scripts refuse the double ("is not on the NFS mount") and write
nothing outside their run directory.

### 4.2 Corrected local results (orchestrator, with the fix)

Every run: mountstats READ 10, WRITE 4, CREATE 1.

| Run | F1 | Umount |
|---|---|---|
| default (umount.nfs helper), 2 runs | 1 of 2 | attempts 1-3 EBUSY, attempt 4 OK after 3.2 s |
| `umount -i` (no helper, no UMNT call) | reproduced | busy for 3.2 s, then OK |
| wait 10 s before the umount, 1 run | not reproduced | |
| rpcdebug plus tracepoints, 7 runs | 0 of 7 | the tracing changes the timing |

- The trace shows every call answered (0 calls without a reply).
- In the reproducing run, the client reconnected after the restart from a
  new source port (971 to 844), and its transport connect count went from 2
  to 4. The second server's connection closed with EOF exactly when the
  umount succeeded.
- In the run that did not reproduce, the client reconnected from the same
  port (712), and the connect count stayed at 2.
- Unrelated to F1: after the restart the client loops READDIR (NOTSUPP until
  NFS2) and GETATTR about 25 times.

### 4.3 Analysis (one round, by observer decision; no deeper client hunt)

- **The cause is on the client side.** It is not the UMNT call:
  `umount -i` shows it too. The server answers every call.
- **It clears by itself after about 3 s.** It disappears with a 10 s wait.
  The 3.2 s matches the 3 s reconnect back-off (`RPC_REESTABLISH_TIMEOUT`).
  To our reading of the Linux source (not checked against 7.3), the sunrpc
  TCP transport arms that back-off when the server closes the connection
  first (`xs_tcp_state_change`, `TCP_CLOSE_WAIT`/`TCP_CLOSING`).
- **Likely sequence.** The extra connect attempt and the new source port in
  the reproducing run point to an RPC issued while the old connection was
  still being torn down or the server was down. That RPC then waited out
  the back-off. Something on the client held the mount until it finished.
  The likeliest holder is a process blocked in a call on the mount, perhaps
  the one behind the READDIR loop: the kernel client does not send READDIR
  on its own. It was not identified.
- **Status.** This is an inference that fits all the numbers. It is not
  proven.

**Server side.** Before this round, `Close` closed the listener and then
every connection at once, with Go's default (no `SO_LINGER`):

- an idle connection got a normal FIN;
- a call in progress lost its reply;
- a pipelined call not yet read made the kernel send a **reset**.
  `TestCloseFinishesInFlightReplyThenFIN` failed red with "connection reset
  by peer".

`Close` now shuts down cleanly:

1. it wakes idle connections at once;
2. it lets a call in progress finish and send its reply;
3. it sends FIN (`CloseWrite`), discards anything still arriving until the
   client's FIN (at most 2 s), and only then closes, so it never sends a
   reset;
4. it closes the listeners last.

Unread calls are not run; the client sends them again after it reconnects.
Tests: `TestCloseFinishesInFlightReplyThenFIN` and
`TestCloseEndsIdleConnectionWithFIN`.

When this was written, we did not expect this change to remove F1. The
one-variable runs of section 4.6 settle it: the clean shutdown **alone does
not remove F1** (17 of 20 at 32a253fb). F1 is not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s:
the main cause was the NFS2 merge, most likely its READDIR, which ended the client's READDIR loop against NOTSUPP after the restart. The rest is consistent with the clean shutdown: 0 of 60 after a clean stop against 2 of 20 after SIGKILL, which stands in for the old abortive close (not a direct old-Close against new-Close comparison). An earlier note here (2026-12-17) credited the clean shutdown
alone; it compared builds that differed in both changes (review 1, item 1).

### 4.4 Gate G8 rule (observer decisions, 2026-12-17)

With the local results of section 4.6 the rule is:

- **Clean stop** (SIGTERM, the server's clean shutdown): a normal umount
  must work **at the first try**. A retry fails the gate.
- **Killed server** (SIGKILL, no clean shutdown): if F1 appears there, a
  normal umount may be retried for up to 15 s.
- In both cases a forced or lazy unmount fails the gate, a wait over 15 s
  fails it, and every wait time is recorded.

`nfs3-f1-diag.sh` prints each umount with its G8 verdict for the stop mode
(`HFS_NFS3_DIAG_STOP=clean|killed`; "G8: first try", "G8: FAIL, a clean stop
must unmount at the first try", or within or over 15 s for a killed server).
`nfs1-gonogo.sh` stops the server cleanly; its remount step still retries a
plain umount for up to 15 s and prints the wait, so a wait above 0 there is
a G8 failure under this rule.

The 15 s allowance for the killed case is used only after two conditions
hold:

1. **Hard mount on Rocky.** The same behaviour is seen with a `hard` mount
   on Rocky's 5.14 kernel. This runs on rocky.lan, loopback, disposable,
   with `HFS_NFS3_DIAG_MOUNT=hard`; the script refuses that mode on any
   other host.
2. **No data loss.** No written data is lost in the runs that show EBUSY.
   The script checks this with a fresh mount after each successful umount.

### 4.5 Runs for the orchestrator

Killed-server variant (observer, 2026-12-17): `HFS_NFS3_DIAG_STOP=killed`
makes the restart send SIGKILL to the script's own disposable server only:
by its PID, after checking that `/proc/PID/cmdline` names this run's volume,
never by name. No clean shutdown runs. It works with the repeat mode and
with the rocky.lan hard mode. Offline tests: the PID check refuses another
process and the kill gives exit status 137 against a real `hfs-nfs1-dev`
(`test_kill_server_kills_only_its_own_server`); the script contains no
`pkill`, `killall` or process-group kill.

```sh
HFS_NFS3_DIAG_STOP=killed HFS_NFS3_DIAG_REPEAT=20 tools/lab/nfs3-f1-diag.sh
HFS_NFS3_DIAG_STOP=killed HFS_NFS3_DIAG_MOUNT=hard HFS_NFS3_DIAG_REPEAT=10 tools/lab/nfs3-f1-diag.sh  # rocky.lan only
```

On Fedora: loopback, soft mount. Build first and pass `HFS_NFS1_BIN`. Sudo
is used only for mount and umount.

```sh
go build -o /tmp/hfs-nfs1-dev ./cmd/hfs-nfs1-dev
export HFS_NFS1_BIN=/tmp/hfs-nfs1-dev
HFS_NFS3_DIAG_REPEAT=20 tools/lab/nfs3-f1-diag.sh                          # count F1 and the umount waits
HFS_NFS3_DIAG_REPEAT=10 HFS_NFS3_DIAG_SOCKETS=1 tools/lab/nfs3-f1-diag.sh  # plus ss -tanpi and /proc/net/tcp
tools/lab/nfs1-gonogo.sh                                                   # write proof, 15 s umount allowance
tools/lab/nfs2-namespace.sh                                                # NFS2 steps, now with on-mount and op-count proof
```

The repeat mode runs each pass in its own run directory and prints:

- `REPEAT SUMMARY: N runs: F1 not reproduced …, F1 reproduced …,
  incomplete or data lost …, cleanup failed …`;
- every umount wait and how many were over 15 s.

It refuses `HFS_NFS3_DIAG_KERNEL=1`, because the tracing hides F1. With
`HFS_NFS3_DIAG_SOCKETS=1`, each pass writes `ss -tanpi` and the
`/proc/net/tcp{,6}` rows for the port into its snapshots: after the restart,
after the read, and at the first failed umount.

On rocky.lan only (condition 1 of section 4.4):

```sh
HFS_NFS3_DIAG_MOUNT=hard HFS_NFS3_DIAG_REPEAT=10 tools/lab/nfs3-f1-diag.sh
```

Exit codes of a single pass:

| Exit | Meaning |
|---|---|
| 0 | not reproduced |
| 2 | reproduced; the `RESULT hfs:` line gives the wait and its G8 class |
| 1 | incomplete, or data lost |
| 3 | cleanup failed |

The earlier settings still work: `HFS_NFS3_DIAG_UMOUNT=internal`,
`HFS_NFS3_DIAG_WAIT=N`, `HFS_NFS3_DIAG_KERNEL=1`, `HFS_NFS3_DIAG_KNFSD=1`,
and `HFS_NFS1_REMOUNT_BEFORE_RESTART=1` for variant B.

### 4.6 Local result: what removed F1 (orchestrator, 2026-12-17)

Fedora 45, kernel 7.3.4, soft mount, loopback, no other VM running,
`nfs3-f1-diag.sh` repeat mode. One variable at a time (review 1, item 1:
the first comparison, 0feacfea against 55cb737f, mixed two changes):

| Server | Clean shutdown | NFS2 READDIR | Stop | F1 | Umount waits |
|---|---|---|---|---|---|
| 0feacfea | no | no (NOTSUPP) | clean | 18 of 20 | 2.3-3.4 s |
| 32a253fb | yes | no (NOTSUPP) | clean | 17 of 20 | 2.2-3.3 s |
| 55cb737f and 5121fae4 | yes | yes | clean | **0 of 60** | 0.0-0.1 s (the first 40) |
| 5121fae4 | yes | yes | killed (SIGKILL) | 2 of 20 | 3.2 and 3.3 s, 0 over 15 s |

Conclusion: the main cause was the NFS2 merge, most likely its READDIR, which ended the client's READDIR loop against NOTSUPP after the restart. The rest is consistent with the clean shutdown: 0 of 60 after a clean stop against 2 of 20 after SIGKILL, which stands in for the old abortive close (not a direct old-Close against new-Close comparison). So NFS1-F1 is not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s. No data was
lost in any run (fresh mount and compare after each umount). Each run
proved its I/O reached the server (mountstats counts). `nfs1-gonogo.sh`
variant A now passes all steps. Not yet run: the rocky.lan `hard` mode
(condition 1 of section 4.4).

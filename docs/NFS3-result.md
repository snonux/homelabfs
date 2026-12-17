# NFS3 (task 655): durability and retries, result

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront`, `cmd/hfs-nfs1-dev`, `tools/lab/nfs3-f1-diag.sh`

Status, 2026-12-17: implemented and tested in Go in the cloud container
(no NFS kernel client there). Finding NFS1-F1 is **not yet explained**: the
diagnostic script for it is written and waits for a local Fedora run
(section 4). Off by default, as in NFS1: no existing command imports
`nfsfront`; `daemoncli` and `cmd/homelabfs` are unchanged.

## 1. What changed

| Part | Before (NFS1) | Now |
|---|---|---|
| WRITE | Write, FileDurability Sync, reply FILE_SYNC | unchanged; now also covered by a crash test |
| CREATE (UNCHECKED, GUARDED) | Create, Release, Forget, reply | Create, **DirectoryDurability Sync of the parent**, Release, Forget, reply. A failed Sync answers `NFS3ERR_IO` |
| CREATE EXCLUSIVE | `NFS3ERR_NOTSUPP` | implemented; the verifier is stored durably (below) |
| COMMIT verifier | random per server instance | unchanged; pinned by a test: equal to WRITE's within an instance, new after a restart, absent when the Sync fails |
| Retransmissions | every call ran again | bounded duplicate request cache for non-idempotent calls |
| Stalled connections | held a slot until they closed | idle deadline (default 6 min) and per-record deadline (default 30 s) for reads and replies |
| Debugging | none | `hfs-nfs1-dev serve --trace FILE`: one JSON line per refused or opened connection, call, reply or missing reply, and close |

Why the CREATE change: `fsapi` says directory durability is explicit
(`DurabilityRequest`: "Neither close nor release adds a barrier; directory
durability is explicit"). The current service happens to flush its journal
on every mutation, but the front end must not rely on that. The rule is in
`internal/nfsfront/durability.go`: every namespace or metadata reply calls
`commitDir` (or, for SETATTR, a FileDurability Sync of the object) before `NFS3_OK`. Procedures that NFS2 (`555`)
adds (MKDIR, REMOVE, RENAME, LINK, SYMLINK, SETATTR) must follow it; the
duplicate request cache already covers them.

**EXCLUSIVE CREATE.** The 8-byte verifier goes into the new file's atime and
mtime seconds (as knfsd does), by a Setattr in the same call, before the
DirectoryDurability Sync and the reply. The service journals it, so it
survives a restart and a `kill -9`. A retransmission finds a regular file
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

## 2. Evidence (Go, cloud container)

Red first (each failed before its change):

- `TestCreateAnsweredOnlyAfterDirectoryCommit`: "CREATE answered without a
  directory commit 0". Now the reply waits while the Sync is held; the
  operations before it are exactly Create, Sync on the parent; a failed Sync
  gives `NFS3ERR_IO` for GUARDED and EXCLUSIVE.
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
- Each CREATE now costs one more journal barrier. Not measured; the
  per-commit cost findings of NFS1 section 4 (`f55`, `g55`, `i55`) apply.
- The idle deadline (6 min) is above the Linux client's own idle disconnect
  (5 min). A client that keeps a call half sent for 30 s is disconnected.

## 4. NFS1-F1: status and the local diagnostic run

Not explained yet; nothing in this task changes MOUNT UMNT. What the code
rules out or makes visible:

- (a) The test holding the mount: `nfs1-gonogo.sh` runs nothing in the
  background inside the mount, and the server's files are outside it. The
  diagnostic script now checks this directly at the first failed umount: fd,
  cwd, root, exe and memory maps under the mountpoint, for the caller's
  processes, and for all processes with `HFS_NFS3_DIAG_KERNEL=1`.
- (b) A lost or unanswered reply after the reconnect: the server answers
  every decodable call on its connection in order; the only silent drop is
  a record whose RPC header does not decode, and the trace logs that as
  `noreply`. The trace also logs refused connections, for example a
  reconnect from an unreserved port (the dev server admits reserved ports
  only). The script summarises calls without a reply line.
- Then client state: mountstats and `/proc/fs/nfsfs` at each phase, and
  with `HFS_NFS3_DIAG_KERNEL=1` the RPC task lists in debugfs, rpcdebug
  (rpc: call, xprt, trans; nfs: mount, client, vfs) and sunrpc and nfs
  tracepoints in a private trace instance. A pending RPC task that holds an
  open context would show there and would clear within the soft timeout.
- UMNT: `HFS_NFS3_DIAG_UMOUNT=internal` unmounts with `umount -i` (no
  `umount.nfs`, no UMNT call) to separate the client from the UMNT path.
- Ideas from review: `HFS_NFS3_DIAG_WAIT=N` waits before the first umount;
  the script always retries the plain umount once per second for 30 s and
  records when it first succeeds. `HFS_NFS3_DIAG_KNFSD=1` runs the same
  sequence against the stock knfsd, restarted with `rpc.nfsd 0` and
  `rpc.nfsd 8`, on a run-owned loopback export; it refuses if nfs-server is
  active or anything is exported.

Runs for the orchestrator (Fedora, loopback, soft; build first and pass
`HFS_NFS1_BIN`; sudo is used only for mount and umount unless a `KERNEL` or
`KNFSD` run is chosen):

```sh
go build -o /tmp/hfs-nfs1-dev ./cmd/hfs-nfs1-dev
export HFS_NFS1_BIN=/tmp/hfs-nfs1-dev
tools/lab/nfs3-f1-diag.sh                                   # 1. reproduce, trace, 30 s of retries
HFS_NFS3_DIAG_UMOUNT=internal tools/lab/nfs3-f1-diag.sh     # 2. without umount.nfs and UMNT
HFS_NFS3_DIAG_WAIT=10 tools/lab/nfs3-f1-diag.sh             # 3. wait before the first umount
HFS_NFS3_DIAG_KERNEL=1 tools/lab/nfs3-f1-diag.sh            # 4. rpcdebug, tracepoints, RPC tasks (sudo)
HFS_NFS1_REMOUNT_BEFORE_RESTART=1 tools/lab/nfs3-f1-diag.sh # 5. control: variant B
HFS_NFS3_DIAG_KNFSD=1 tools/lab/nfs3-f1-diag.sh             # 6. optional: knfsd comparison (sudo)
```

Exit 0: not reproduced; 2: reproduced (the `RESULT hfs:` line says whether
it cleared within 30 s); 1: incomplete; 3: cleanup failed. The run
directory is always kept as evidence.

`HFS_NFS3_DIAG_MOUNT=hard` is **for rocky.lan only** (the script refuses it
on any other host) and is not to be run on the laptop. It is the same
sequence with a `hard` mount; in cleanup it restarts the server before it
unmounts, so the hard mount can drain.

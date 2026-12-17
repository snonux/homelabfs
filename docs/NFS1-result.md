# NFS1 (task 455): first NFSv3 slice in the daemon, result

> **What:** The result of NFS1 (task 455), the first NFSv3 slice in the
> daemon: design, evidence, measurement and go/no-go. GO with a real Linux
> client (7 of 7 runs); finding NFS1-F1 (EBUSY on the first umount after a
> restart) is not reproduced after a clean stop (see NFS3). **When:** When
> extending internal/nfsfront, judging the NFS gate or rerunning
> `nfs1-gonogo.sh`. **Sections:** 1. Library or own code: own code; 2. What
> the slice does; 3. Evidence (Go, the kernel client, NFS1-F1); 4.
> Measurement: 4 KiB write plus commit; 5. Go or no-go. This summary is not
> normative; the text below decides.

[NFS guest path](NFS-guest-path.md) · code: `internal/nfsfront`, `cmd/hfs-nfs1-dev`,
`tools/lab/nfs1-gonogo.sh`

Status, 2026-12-17: **GO.** The slice is implemented and tested in Go against
a real `fsapi.Filesystem`. A real Linux kernel NFSv3 client (Fedora 45) then
mounted it, wrote, fsynced, read back, and read back again after a server
restart: **7 of 7 runs, go criterion** (section 3). The limits of that
evidence are in section 3. One open finding (NFS1-F1) goes to NFS3 (task
`655`) and gate G8.

## 1. Library or own code: own code

We read `github.com/willscott/go-nfs` v0.1.0, the only maintained Go NFSv3
server library. Its alternatives are either the same design or kernel
servers. nfsd over FUSE was already rejected in the plan.

| Point | go-nfs | Own code (chosen) |
|---|---|---|
| Licence | Apache-2.0, compatible | ours |
| Dependencies | go-billy, rasky/go-xdr (2017, unmaintained), hashicorp LRU, go-nfs-client, memphis; also about 4,000 lines of NFSv4 we do not want | none beyond the standard library |
| Fit with `fsapi.Filesystem` | Path-based `billy.Filesystem`. We would need a path adapter over an identity-based API, plus open and close per call | Direct: handles are `ObjectID`s, and every call maps to fsapi commands |
| File handles | Built from paths through an in-memory LRU (`CachingHandler`). Handles are lost on restart and on LRU eviction, and break on rename | `"HFS"\x01` + Home + Allocation (36 bytes): stable across restarts and renames |
| FILE_SYNC | `onWrite` answers `FILE_SYNC` after `file.Close()`, with no sync. That is wrong for us | WRITE → fsapi `Write` → `Sync{FileDurability}` → reply `FILE_SYNC` |
| Not serving | Errors map to generic codes | `Unavailable` maps to `NFS3ERR_JUKEBOX` explicitly, in a table covering every `fsapi.Errno` |
| Code we own | Adapter (about 600 lines) plus the library's behaviour | about 1,350 lines (XDR, RPC, MOUNT, 10 procedures), plus 260 for the dev volume; later procedures in NFS2 |

Decision (observer default under Paul's standing rule): own RPC/XDR code.
NFSv3 and MOUNT v3 over TCP are small, fixed protocols. The parts that matter
here (handle stability, FILE_SYNC after commit, the errno map, admission) are
exactly the parts go-nfs gets wrong for us.

## 2. What the slice does

- `internal/nfsfront`: ONC RPC over TCP with record marking, and AUTH_SYS
  with up to 16 groups. Other flavours are refused, except for the NULL
  procedures. MOUNT v3: NULL, MNT (export `/` only), UMNT, UMNTALL, DUMP and
  EXPORT. NFSv3 procedures: NULL, GETATTR, LOOKUP, ACCESS, READ, WRITE,
  CREATE (UNCHECKED and GUARDED), COMMIT and FSINFO, plus FSSTAT and PATHCONF,
  which Linux asks for while mounting. Every other procedure answers
  `NFS3ERR_NOTSUPP` in its own error shape. Version 4 gets PROG_MISMATCH.
- Stateless: each READ or WRITE opens a service handle and releases it
  within the call. LOOKUP and CREATE drop their lookup references. Nothing is
  lost on restart. The write verifier changes per server instance.
- Admission: one list of client addresses, and reserved source ports only
  (in-process tests may opt out). The front end bounds connections and record
  size, and each connection answers one call at a time.
- Off by default: the zero `Config` is refused. No existing package or
  command imports `nfsfront`; only `cmd/hfs-nfs1-dev` does, and that command
  serves loopback only. `daemoncli` and `cmd/homelabfs` are unchanged. The
  daemon configuration key is NFS5.
- `internal/nfsfront/nfsdev`: creates and opens disposable volumes for the
  dev entry point, with today's budget (4 MiB logical, 64 KiB per I/O).

Known gaps for later tasks: EXCLUSIVE create, SETATTR, REMOVE, RENAME, MKDIR,
READDIR(PLUS), LINK, SYMLINK and READLINK (NFS2); ACCESS is advisory, because
the service checks every operation itself; an open handle per call (see
section 4). Also:

- CREATE after a failed Release or Forget (for NFS2): the reply is an error
  although the file exists. An UNCHECKED retry succeeds; a GUARDED retry
  then sees EXIST (noted at `createFile`).
  *Fixed in NFS2 ([result](NFS2-result.md) section 3).*
- No read deadline per connection (for NFS3 or NFS5): four stalled admitted
  connections hold every connection slot until they close. Fixed in NFS3
  (`655`): idle and per-record deadlines. Admitted clients
  are loopback, from reserved ports only, so only root on the host can do
  this today.
- Three test functions are still over 50 lines (`TestProtocolRoundTrips`,
  `TestWriteAnsweredFileSyncOnlyAfterCommit`, `TestAdmission`); split them in
  NFS2. *Split in NFS2.*

## 3. Evidence

Go tests (`go test ./internal/nfsfront/...`), against a real
`fsservice.Service` on a disposable OS-backed volume:

- `TestProtocolRoundTrips`: NULL, MNT, FSINFO, GETATTR, LOOKUP, ACCESS,
  CREATE (GUARDED returns EXIST, UNCHECKED returns the same handle), an
  UNSTABLE WRITE answered `FILE_SYNC`, READ with eof, COMMIT with the same
  verifier, FSSTAT, PATHCONF, the NOTSUPP shape, PROC_UNAVAIL, PROG_MISMATCH,
  AUTH_NONE denied.
- `TestWriteAnsweredFileSyncOnlyAfterCommit`: the reply is withheld while
  the Sync is held; the order is Open, Write, Sync, Release. A failed Sync
  gives `NFS3ERR_IO`, never a stable write. Red first: with the Sync removed
  from WRITE, the test failed with `WRITE answered without a commit {0 7 2}`.
- `TestHandleAndPermissionErrors`: BADHANDLE, STALE, ACCES (both create and
  read by another uid), NAMETOOLONG, and WRITE to a directory refused.
- `TestStatusMappingCoversEveryErrno`: every `fsapi.Errno` is mapped
  (`fsapi.ValidateErrnoCoverage`). Unknown errors give SERVERFAULT.
- `TestReadBackAfterRestart`: 120,000 bytes in several WRITEs, then a full
  service and server restart. The root and file handles are unchanged, the
  bytes are identical and the verifier changed.
- `TestAdmission` sends a complete NULL call (review round 1 found the
  earlier probe was a truncated header that no configuration answers, a
  false pass). An unreserved source port and an unlisted client are each
  closed by the server, with EOF or reset well before the deadline; a
  timeout fails the test. The positive controls are an admitted client, and
  (as root) a reserved source port; both get a well-formed reply. Mutants
  M4 (admission bypassed) and M10 (reserved-port check removed) now fail it.
- `TestAuthSysGroupLimit`: 16 groups are accepted, 17 get AUTH_BADCRED
  (mutant M11, limit raised to 1000, fails it).
- `TestOffByDefaultStartsNothing`: a configuration that is valid except
  `Enabled=false` is refused, while the same configuration enabled is
  accepted (mutant M5 fails it). No goroutine or open file is added.
  `TestNoExistingCommandImportsNFSFront` (`go list -deps` over `cmd/...` and
  `internal/daemoncli`).
- `TestServeAfterCloseReturnsNil`: when `Close` runs before `Serve` (a race
  the new admission probes hit), `Serve` now closes the listener and returns
  nil; it used to return `net.ErrClosed` and leave the listener open.

Real kernel client, in the cloud container (Ubuntu 24.04, kernel
6.18.44-fc-v2771, root, `nfs-common` installed):
`mount -t nfs -o vers=3,proto=tcp,port=20490,mountport=20490,mountproto=tcp,nolock,soft,timeo=50,retrans=2 127.0.0.1:/ …`
failed with `mount.nfs: No such device`. The container kernel has no `nfs` in
`/proc/filesystems` and no `/lib/modules`, so **the container cannot mount
NFS**. `tools/lab/nfs1-gonogo.sh` was run there anyway to check its error
path. It passed preflight, build, volume-init and server-start, then failed
the mount. It stopped the server and left no mount.

Real kernel client, on a Linux machine (orchestrator, 2026-12-17). Fedora 45,
kernel 7.3.4-300.fc45, nfs-utils 2.9.2, passwordless sudo, loopback only, with
the prebuilt `hfs-nfs1-dev` passed via `HFS_NFS1_BIN`. Mount options:
`vers=3,proto=tcp,port=N,mountport=N,mountproto=tcp,nolock,soft,timeo=30,retrans=2`.
Seven runs in three batches:

- Runs 1-3 used the script at `3f7faaf`. Run 3 was done by hand with a local
  debug copy of that script, which added an umount and remount before the
  restart. The script had no such step yet.
- Runs 4 and 5 used the script at `8ab9c6d6`, which has that step as
  variant B (`HFS_NFS1_REMOUNT_BEFORE_RESTART=1`). Run 4 is variant A, the
  default; run 5 is variant B.
- Runs 6 and 7 used the round-1 script at `75907405`: run 6 variant A (go
  criterion PASS, then `FAIL EXTRA remount-read-back` (NFS1-F1) and `FAIL EXTRA
  unmount` (forced lazy), `RESULT GO-CRITERION PASS`, exit 2); run 7 variant B,
  `RESULT ALL STEPS PASS`. No mount was left. The reserved-port control in
  TestAdmission runs only as root; in non-root runs it is skipped.

| Step | Run 1 (A) | Run 2 (A) | Run 3 (B, by hand) | Run 4 (A) | Run 5 (B) |
|---|---|---|---|---|---|
| preflight, build, volume-init, server-start | PASS | PASS | PASS | PASS | PASS |
| mount | PASS | PASS | PASS | PASS | PASS |
| write (256 KiB) | PASS | PASS | PASS | PASS | PASS |
| fsync | PASS | PASS | PASS | PASS | PASS |
| read-back (O_DIRECT) | PASS | PASS | PASS | PASS | PASS |
| umount and remount before the restart | not done | not done | PASS | not done | PASS |
| restart | PASS | PASS | PASS | PASS | PASS |
| read-back-after-restart (O_DIRECT) | PASS | PASS | PASS | PASS | PASS |
| remount-read-back (extra step) | **FAIL** (EBUSY) | **FAIL** (EBUSY) | PASS | **FAIL** (EBUSY) | PASS |

**The go criterion passed in 7 of 7 runs:** mount, write, fsync, read back,
restart, read back. Runs 1, 2 and 4 printed the old script's "RESULT NO-GO"
line only because the extra fresh-mount step failed (NFS1-F1). The script now
reports that case as `RESULT GO-CRITERION PASS` plus `FAIL EXTRA` and exit 2.
`RESULT NO-GO` (exit 1) now means a go-criterion step failed. A forced lazy
unmount in cleanup is also a `FAIL EXTRA` and never a clean pass.

**Limits of this evidence.**

- The restart is a clean SIGTERM. The service drains and closes, so the
  read-back after it would also pass if WRITE skipped the sync. The kernel
  runs do not prove FILE_SYNC-after-commit. That rests on the Go test
  `TestWriteAnsweredFileSyncOnlyAfterCommit` (mutants M1 and M7 killed).
- Crash durability (data answered by `fsync` survives `kill -9`) is not
  shown here. That is gate G3, with NFS3 (`655`).
- The test mount is `soft,timeo=30,retrans=2`, so a hung server cannot
  leave a stuck mount. The plan's guest mount is `hard` (NFS6 and NFS8).
- One host (Fedora 45, loopback), one client, one 256 KiB file.

**Finding NFS1-F1 (for NFS3 task `655` and gate G8; not fixed in 455).**
NFS3 status: not reproduced on 7.3.4 after a clean stop (0 of 60); after a kill 2 of 20, within G8's 15 s. The main cause was the NFS2 merge, most likely its READDIR, which ended the client's READDIR loop against NOTSUPP after the restart. The rest is consistent with the clean shutdown: 0 of 60 after a clean stop against 2 of 20 after SIGKILL, which stands in for the old abortive close (not a direct old-Close against new-Close comparison). G8 requires a
first-try umount after a clean stop and allows 15 s of normal umount
retries only after a kill
([NFS3 result section 4](NFS3-result.md#4-nfs1-f1-result-clean-shutdown-and-the-g8-rule)).

- The client mount survived the server restart and served the read-back
  afterwards. But the first `umount` after that restart failed with "device is
  busy".
- `fuser -vm` showed only the kernel's own mount reference, with no user
  process. dmesg and both server logs were clean, and the forced lazy unmount
  removed the mount.
- With a remount before the restart (runs 3 and 5), every step passed,
  including the remount after the restart. So EBUSY appears only when a mount
  lives across a server restart.

Notes for `655`, before changing UMNT:

1. Try `umount` again after a short wait (seconds), in case the client is
   still tearing down its old transport.
2. Compare with a stock knfsd restart on the same client: if it shows the
   same EBUSY, the cause is in the client.
3. Then look at client state held over the TCP reconnect, and at MOUNT UMNT,
   which this slice answers as a stateless no-op, on the restarted server.

The script runs both variants. The default, variant A, reproduces the
finding; `HFS_NFS1_REMOUNT_BEFORE_RESTART=1` is variant B.

Script fixes after runs 1-3:

- preflight uses `sudo -n true` instead of `sudo -v`, which asks for a
  password even with NOPASSWD rules;
- the optional variant B step was added.

After review round 1, the result lines were changed as described above. Its
exit paths (0, 1 NO-GO, 1 INCOMPLETE, and 2 for EBUSY with a forced unmount)
were checked in the cloud container with test doubles for `mount` and
`umount`: a tmpfs named `127.0.0.1:/` stood in for the NFS mount. The
orchestrator then ran the round-1 script on a real kernel client (runs 6 and 7).

## 4. Measurement: 4 KiB write plus commit

`BenchmarkWrite4KCommit` (light, 20 iterations, 2 counts, cloud container,
4 vCPU). The direct path is fsapi `Write` + `Sync{FileDurability}` on one
handle; the NFS path is one WRITE (FILE_SYNC):

| File | direct (ms/op) | NFS (ms/op) |
|---|---|---|
| 64 KiB | 9.1-10.4 | 28.2-28.7 |
| 1 MiB | 27.9-28.3 | 78.3-86.2 |
| 4 MiB | 74.5-78.2 | 246-255 |

Findings, reported as asked and not tuned in this slice:

1. **The core cost grows with file size.** It rises about 8 times from
   64 KiB to 4 MiB on the direct path. The CPU profile (NFS at 1 MiB) shows
   SHA-256 at 23 %: `storage.(*Store).hashPayload` and `record.marshal`. It
   also shows `storage.(*Store).Export`, the whole-file payload work G45 saw.
   NFS uses this path as well.
2. **The core cost also grows with journal history.** Direct, 64 KiB:
   7.6 ms/op as the mean of 10 operations, 13.5 ms over 40 and 35.9 ms over
   160. `apply.(*Result).Advance` → `apply.readHistory` takes 51 % of CPU, so
   each commit rereads history. This is a core finding, not an NFS one.
3. **NFS adds about 3 times the direct cost.** Each call opens and releases
   a service handle: `newLifetime` → `Service.reader` is 23 % and `drop` is
   24 %. It also makes extra GETATTRs for wcc and post-op attributes. Caching
   open handles per object and credential is the NFS-layer fix, left to NFS3
   or NFS4 together with handle and credential rules.

## 5. Go or no-go

**GO.** A real Linux kernel NFSv3 client wrote, fsynced, read back, and read
back again after a server restart, correctly in 7 of 7 runs (go criterion),
with no correction round needed. The evidence limits in section 3 apply:
FILE_SYNC-after-commit rests on the Go test, and crash durability is G3. NFS2 onward may start. NFS1-F1 (EBUSY on the first
umount of a mount that lived across a server restart) stays open for NFS3
(`655`) and G8, which tests a daemon restart with open files.

The performance findings in section 4 do not block the go. They need
attention before G5 (mmap `MS_SYNC` on a 4 MiB file within a stated time),
and point 2 matters for any long-running volume.

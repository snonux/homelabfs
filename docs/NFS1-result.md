# NFS1 (task 455): first NFSv3 slice in the daemon, result

[NFS guest path](NFS-guest-path.md) · code: `internal/nfsfront`, `cmd/hfs-nfs1-dev`,
`tools/lab/nfs1-gonogo.sh`

Status, 2026-12-17: the slice is implemented and tested in Go against a real
`fsapi.Filesystem`. The **kernel-client go/no-go is not yet decided**. The
cloud container cannot mount NFS, so the real Linux client step waits for
`tools/lab/nfs1-gonogo.sh` to run on a Linux machine.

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
section 4).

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
- `TestAdmission`, `TestOffByDefaultStartsNothing` (goroutines and open
  files unchanged) and `TestNoExistingCommandImportsNFSFront` (`go list -deps`
  over `cmd/...` and `internal/daemoncli`).

Real kernel client, in the cloud container (Ubuntu 24.04, kernel
6.18.44-fc-v2771, root, `nfs-common` installed):
`mount -t nfs -o vers=3,proto=tcp,port=20490,mountport=20490,mountproto=tcp,nolock,soft,timeo=50,retrans=2 127.0.0.1:/ …`
failed with `mount.nfs: No such device`. The container kernel has no `nfs` in
`/proc/filesystems` and no `/lib/modules`, so **the container cannot mount
NFS**. `tools/lab/nfs1-gonogo.sh` was run there anyway to check its error
path. It passed preflight, build, volume-init and server-start, then failed
the mount. It stopped the server and left no mount.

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

**Go for continuing on the Go-level evidence. The kernel-client go/no-go is
pending.** It is decided by `tools/lab/nfs1-gonogo.sh`, run by the
orchestrator on a Linux machine with sudo. It prints `RESULT GO` only if
mount, write, fsync, an O_DIRECT read-back, a server restart, an O_DIRECT
read-back after the restart and a read-back from a fresh mount all pass. If
that fails, one correction round follows. If it still fails, NFS1 reports
no-go, as the plan requires.

The performance findings in section 4 do not block the go. They need
attention before G5 (mmap `MS_SYNC` on a 4 MiB file within a stated time),
and point 2 matters for any long-running volume.

# NFS4 (task 755): handles, not serving, fencing — result

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront` (`authority.go`, `lifetime.go`), `cmd/hfs-nfs1-dev`
(`--authority-signals`), `tools/lab/nfs4-authority.sh`

Status, 2026-12-17: implemented and tested in Go against a real
`fsservice.Service` (cloud container). Off by default, like all of
`internal/nfsfront`. The kernel-client script has not run on a real NFS client
yet: the container cannot mount NFS.

## 1. What was built

**Serving authority (`Authority`), the Cache domain rule.** The NFS front end
is the domain that closes before another authority serves:

- Not serving: every NFSv3 procedure that reads or changes the volume (GETATTR
  up to COMMIT, implemented or not) answers `NFS3ERR_JUKEBOX` in its own error
  shape, with no attributes, before anything reaches the service. NULL, the
  MOUNT procedures and protocol refusals still answer: they carry no volume
  state. MNT returns only the fixed root handle, so a guest mount waits on the
  volume instead of leaving the directory below its mount point exposed.
- `Revoke(ctx)` stops admission at once. A call admitted earlier finishes inside
  the service (the service owns an admitted command), but its reply is dropped
  and its connection closed, so the client retransmits. Revoke returns only
  when no call of the old epoch remains. If its context ends first it returns
  `ErrNotClosed` and admission stays stopped.
- `Grant(epoch)` needs a strictly larger epoch, a closed domain and no serving
  epoch. It fails closed otherwise.
- The only reply that may still be written while Revoke runs is one whose
  authority check passed before Revoke began; Revoke waits for that write.
- `Config.Authority` nil keeps the NFS1 behaviour: the server serves under its
  own fixed authority (single-node dev). Daemon wiring to real takeover
  authority is NFS5 (`855`); nothing in the daemon creates an `Authority` yet.

**Handles.** The NFS1 layout is kept unchanged, so handles issued before this
task stay valid: `"HFS" 0x01`, object home volume (16 bytes), allocation
(16 bytes). fsapi allocations are never reused, so the allocation also names
the object incarnation. Decision (standing default, smallest change): no
separate incarnation field, because fsapi has no other incarnation to carry. No
node, server instance, session, connection or credential is in a handle.

**ESTALE.**

- A well-formed handle of another volume answers `NFS3ERR_STALE` (NFS1
  answered BADHANDLE), and no command addressing a foreign object reaches the
  service (`Server.local` in `do`). A malformed handle stays BADHANDLE.
- A deleted object (link count 0) answers STALE for every procedure. The
  service keeps unlinked objects as orphans until a reap, and NFS1 still served
  their data and attributes through the old handle. Red first: GETATTR and
  READ answered `NFS3_OK` with the deleted file's data.

**Lifetimes without NFS opens.** The front end keeps no lookup or open
reference beyond one call (tested: lookups equal forgets, opens equal
releases). A READ whose open happened before another client's unlink releases
its open and answers STALE, never data of the deleted object. A Linux client
keeps a file it has open across an unlink by renaming it (silly rename), which
needs RENAME (NFS2, `555`, now on main), not server state.

## 2. Evidence (Go tests, `go test ./internal/nfsfront/ ./cmd/hfs-nfs1-dev/`)

| Test | Shows |
|---|---|
| `TestNotServingAnswersJukebox` | Before a grant, each of procedures 1-21 answers JUKEBOX in its error shape with no attributes; no command reaches the service; NULL and MNT answer; grant serves, revoke refuses again |
| `TestAuthorityGrantRules` | Epoch 0, an equal or older epoch, and a grant while serving are refused |
| `TestRevokeDropsReplyOfCallInFlight` | WRITE held in its commit, READ held in its read, GETATTR held in the service: Revoke does not return while the call runs; a new call meanwhile answers JUKEBOX without reaching the service; after release no reply leaves, the connection closes; epoch 2 then serves |
| `TestRevokeTimeoutKeepsDomainOpen` | Revoke with a call still running returns `ErrNotClosed`; Grant is refused with `ErrNotClosed` until that call ended |
| `TestNoSuccessfulReplyAfterRevoke` | Four clients write and read without pause during a revocation; a wrapped server connection finds no successful reply written after Revoke returned, and no call sent after it got `NFS3_OK` |
| `TestHandleNamesVolumeAndObjectOnly` | Exact layout; same bytes over two connections and two credentials, after a rename and after a server restart |
| `TestDeletedObjectAnswersStale` | GETATTR, READ, WRITE, COMMIT, ACCESS, FSINFO, PATHCONF, FSSTAT on a deleted file, and LOOKUP and CREATE in a deleted directory answer STALE; a recreated name gets a new handle; the old one stays STALE |
| `TestForeignHandleAnswersStaleWithoutDispatch` | STALE for GETATTR, WRITE, LOOKUP and CREATE with a foreign handle; no foreign object reaches the service; malformed stays BADHANDLE |
| `TestNoServerReferenceOutlivesACall` | Balanced lookup/forget and open/release over a call sequence |
| `TestUnlinkDuringACallFinishesWithoutData` | Unlink while a READ is in the service: STALE, no data, open released |
| `TestAuthorityLoopRevokesAndGrants` (cmd) | SIGUSR1/SIGUSR2 lines; a grant while serving is reported as refused |

`TestHandleAndPermissionErrors` (NFS1) changed one expectation: a foreign
volume handle is now STALE, not BADHANDLE (this task's behaviour change).

Mutants, each run against the suite, each killed:

| Mutant | Killed by |
|---|---|
| M1: no epoch check before the reply | `TestRevokeDropsReplyOfCallInFlight`: "a reply left under revoked authority, status 0" |
| M2: admission ignores the serving state | `TestNotServingAnswersJukebox` |
| M3: Revoke does not wait for calls in flight | `TestRevokeDropsReplyOfCallInFlight`: "Revoke returned while a call was in flight" |
| M4: no gate at all (NFS1 dispatch) | `TestNotServingAnswersJukebox` ("procedure answered 1 0"), `TestRevokeDropsReplyOfCallInFlight`, `TestRevokeTimeoutKeepsDomainOpen` |

## 3. Kernel client: script for a local run

`tools/lab/nfs4-authority.sh` (same guards as `nfs1-gonogo.sh`: loopback, high
port refused if taken, nothing mounted in its run directory, soft bounded mount,
sudo only for mount and umount, cleanup on every path, run directory removed
only on a pass). Steps: mount, write and fsync, read back (O_DIRECT); revoke
(SIGUSR1) and require `"closed":true`; mount still in place; a direct write and
a direct read each must not succeed within `HFS_NFS4_WAIT` seconds; grant
(SIGUSR2); read back, where each 64 KiB block must equal the old data or the
refused write's data (a client retry under epoch 2 is allowed by the Cache
domain rule); write, fsync and read back new data; clean unmount.

In the cloud container it ran only with test doubles (a tmpfs named
`127.0.0.1:/` for the mount): preflight, build, start, real revoke and grant
lines (`"closed":true`, epoch 2), cleanup and unmount passed, and the two
revoked-access steps reported FAIL as they must on tmpfs. A taken port gave
`RESULT INCOMPLETE`. A real Linux client run is still to do.

## 4. Gaps

- No daemon wiring: nothing connects `Authority` to takeover or fencing yet
  (NFS5 `855` and the distributed core). `docs/spec/Takeover.md` and takeover
  code were not touched.
- A reply already being written when Revoke starts must finish; a stalled
  client can hold Revoke until its context ends (`ErrNotClosed`). There is no
  per-connection write deadline yet (NFS1 gap, NFS3 or NFS5).
- Procedures other than GETATTR, READ and WRITE make one more Getattr call to
  check their first handle (deleted or foreign). The hot paths are unchanged.
- A file deleted while a guest has it open is only kept by the client's silly
  rename (RENAME from `555`); no kernel-client run has shown it with NFS4 yet.
- The handle cache of `h55` (NFS12) must keep these rules: a cached open or
  reference must not keep a deleted object answering, and must be dropped on
  Revoke.

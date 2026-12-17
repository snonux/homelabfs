# NFS4 (task 755): handles, not serving, fencing — result

> **Summary (not normative; the text below decides).** What: the result of
> NFS4 (stable handles, STALE, JUKEBOX while not serving, the Cache domain
> rule on revocation). When: before wiring authority into the daemon (NFS5)
> or changing how `internal/nfsfront` ends connections. Sections: what was
> built, evidence, kernel-client script, gaps, review round 1, every way a
> served connection ends, review round 2.

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront` (`authority.go`, `lifetime.go`), `cmd/hfs-nfs1-dev`
(`--authority-signals`), `tools/lab/nfs4-authority.sh`

Status, 2026-12-17: implemented and tested in Go against a real
`fsservice.Service` (cloud container). Review rounds 1 (bounded drain, wire
test, second handle) and 2 (every connection close is a reset, all ways a
connection ends tested) are applied; see sections 5 to 7. Off by default, like all of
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
  because its epoch check fails, and its connection closes.
- **Bounded drain.** Revoke lets admitted calls and reply writes finish for up
  to the drain limit (`DefaultDrainLimit`, 5 s) or until ctx ends. Then it
  resets every connection still attached to the authority with linger 0, so
  bytes still in a socket's send buffer are discarded instead of sent, and
  reports closed. A client that stops reading cannot keep the domain open.
  Every reply also has a 30 s write deadline. Clients reconnect and get
  JUKEBOX.
- **Every close is a reset.** A served connection that ends by itself (read
  error, half close, write deadline, dropped reply, shutdown) is also closed
  with linger 0, and detaches from the authority only after that reset. Round
  1 closed such connections gracefully, and the kernel kept sending their
  buffered reply bytes after a later "closed" (review round 2). Go's `Close`
  returns only after close(2) has run, so once a reset returns nothing more
  of that socket can leave. Connections refused at accept (admission, slot
  limit, server closed) never carry a reply and are closed normally.
- After "closed", no byte of a reply of the old epoch is written or put on the
  wire; section 6 lists every way a connection ends, each with its test.
- **"Closed" is not "quiesced".** A call still running in the service never
  replies, but its command may still take effect. `Quiesced()` reports that
  none is left; `Grant` waits for that (`ErrNotClosed`). **Rule for NFS5
  (`855`):** a nil `Revoke` closes only the reply domain. It must not be taken
  as the close of the writer domain (Takeover.md CLOSING, "daemon gating
  alone is insufficient"); that needs `Quiesced()` as well.
- `Grant(epoch)` needs a strictly larger epoch, no serving epoch and no call
  of an earlier epoch in the service. It fails closed otherwise.
- The only reply that may still be written while Revoke runs is one whose
  authority check passed before Revoke began. **Reading of the rule:** such a
  reply, if it finishes before Revoke reports closed, was decided under valid
  authority while no other authority served, so "no successful reply under
  the old authority" means "none after the domain is reported closed".
- `Config.Authority` nil keeps the NFS1 behaviour: the server serves under its
  own fixed authority (single-node dev). Daemon wiring to real takeover
  authority is NFS5 (`855`); nothing in the daemon creates an `Authority` yet.

**Handles.** The NFS1 layout is kept unchanged, so handles issued before this
task stay valid: `"HFS" 0x01`, object home volume (16 bytes), allocation
(16 bytes). The service draws each allocation as a random 122-bit (v4) UUID
and checks it only against live allocations, so an ID is not reused in
practice; reuse is improbable, not excluded. The allocation therefore also
names the object incarnation. Decision (standing default, smallest change): no
separate incarnation field, because fsapi has no other incarnation to carry. No
node, server instance, session, connection or credential is in a handle.

**ESTALE.**

- A well-formed handle of another volume answers `NFS3ERR_STALE` (NFS1
  answered BADHANDLE), and no command addressing a foreign object reaches the
  service (`Server.local` in `do`). A malformed handle stays BADHANDLE.
- A deleted object (link count 0) answers STALE for every procedure, also
  when it is the second directory of RENAME or LINK. The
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
| `TestRevokeBoundedWhileServiceCallRuns` (replaces round 0's `TestRevokeTimeoutKeepsDomainOpen`, see section 5) | A call held in the service past the drain limit: Revoke reports closed within the limit; the call's connection ends with no reply; Grant is refused with `ErrNotClosed` until the call has left the service |
| `TestRevokeCutsStalledReader` | A client with a 4 KiB receive buffer stops reading a 64 KiB READ reply. Revoke reports closed within the limit; no chunk is handed to the socket after closed; the client then receives no more than its receive queue already held before Revoke (no byte on the wire after closed), and never the whole reply |
| `TestNoSuccessfulReplyAfterRevoke` | Four clients write and read without pause during a revocation; a wrapped server connection finds no successful reply written after Revoke returned, and no call sent after it got `NFS3_OK` |
| `TestHandleNamesVolumeAndObjectOnly` | Exact layout; same bytes over two connections and two credentials, after a rename and after a server restart |
| `TestSecondHandleOfRenameAndLinkStale` | RENAME and LINK into a deleted directory answer STALE and change nothing (round 0: NOENT) |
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
| M4: no gate at all (NFS1 dispatch) | `TestNotServingAnswersJukebox` ("procedure answered 1 0"), `TestRevokeDropsReplyOfCallInFlight` |
| R1: no reset after the drain (round 0: wait for the write) | `TestRevokeCutsStalledReader`: "Revoke with a stalled reader … a reply write did not return after the reset" |
| R2: graceful close instead of linger 0 | `TestRevokeCutsStalledReader`: "old reply bytes reached the client after closed: 44032 received, 10240 queued before" |
| R3: only the first handle checked (round 0) | `TestSecondHandleOfRenameAndLinkStale`: "RENAME into a deleted directory 2" |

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
- Procedures other than GETATTR, READ and WRITE make one more Getattr call per
  handle they check (deleted or foreign). The hot paths are unchanged.
- Every Revoke resets all connections, also idle ones and those whose last
  reply was complete, and every server-side close of a served connection is
  a reset. A client that half-closes after its last call can lose that
  reply's unsent rest (the Linux NFS client does not half-close). That is deliberate (no buffered old byte may go out after
  closed) and costs one reconnect per client.
- **Rule for `655` (duplicate-request cache):** a dropped reply of a command
  already committed (WRITE, REMOVE, exclusive CREATE) leads to a client retry
  under the new epoch, which for non-idempotent procedures can answer EEXIST or
  ENOENT. A cache must look up and resend only under the current epoch, never
  a reply cached under an earlier one.
- The wire check reads the client's receive queue with `SIOCINQ` and runs on
  Linux only; elsewhere that test is skipped.
- A file deleted while a guest has it open is only kept by the client's silly
  rename (RENAME from `555`); no kernel-client run has shown it with NFS4 yet.
- The handle cache of `h55` (NFS12) must keep these rules: a cached open or
  reference must not keep a deleted object answering, and must be dropped on
  Revoke.

## 5. Review round 1

- BLOCKING 1 (no bounded drain): fixed as described in section 1. Takeover's
  front-end barrier (Takeover.md "Positive exclusion", fact 3) can now be
  reached while a guest stalls: Revoke reports closed after at most the drain
  limit plus the reset.
- BLOCKING 2 (missing wire test): `TestRevokeCutsStalledReader`.
  `TestRevokeTimeoutKeepsDomainOpen` asserted the opposite outcome
  (`ErrNotClosed` while a call runs); it is renamed and changed to
  `TestRevokeBoundedWhileServiceCallRuns`, because a call in the service no
  longer keeps the domain open, only Grant.
- Non-blocking: the reading of the rule (section 1), allocation wording
  (section 1), second handle of RENAME and LINK, four test functions split
  (all functions in the changed files are now at most 50 lines), origin/main
  merged, the `655` rule (section 4).

## 6. Every way a served connection ends (review round 2, observer)

A served connection ends only in `serveConn`, whose deferred close is a
reset, or by a reset from Revoke or `Server.Close`. Each path below is tested
for "no byte of an old reply reaches the client after Revoke reports
closed": a client with a 4 KiB receive buffer sends READs and stops reading,
the path ends the connection, Revoke runs, and the client may then receive no
more than its receive queue held before the path ran (Linux `SIOCINQ`; the
tests skip elsewhere).

| Path | Test |
|---|---|
| No own end: Revoke resets an idle connection with an old reply in its send buffer | `TestConnEndRevokeResetsIdleConnection` |
| Revoke cuts a reply write blocked on a stalled reader | `TestConnEndRevokeCutsBlockedWrite`, `TestRevokeCutsStalledReader` |
| Read error: the client half-closes (EOF) and stops reading (round 2 variant A) | `TestConnEndHalfClose` |
| Read error: a malformed record (fragment over the record limit) | `TestConnEndReadError` |
| Write error: the 30 s reply write deadline passes (300 ms in the test) | `TestConnEndWriteDeadline` |
| Reply dropped: a pipelined call is in the service when Revoke starts (round 2 variant B) | `TestConnEndPipelinedDrop` |
| Server shutdown (`Server.Close`), then Revoke | `TestConnEndServerClose` |
| Peer reset or full close (read or write error on a dead socket): nothing can reach the peer; the test checks the server ends and detaches the connection and Revoke quiesces | `TestConnEndPeerReset` |
| Read deadline | none: `serveConn` sets no read deadline (NFS1 gap, for NFS3 or NFS5) |
| Refused at accept (admission, slot limit, server closed) | no reply is ever written; `TestAdmission` (NFS1) |

The write-deadline and blocked-write cases pipeline 96 READs of 64 KiB
(6 MiB), because Linux grows a loopback send buffer up to `tcp_wmem` max
(4 MiB) and a smaller reply never blocks.

## 7. Review round 2

- BLOCKING (graceful close of connections that end by themselves): fixed,
  section 1 "Every close is a reset"; tests in section 6. The reviewer's probe
  failed 10 of 10 on 3c39743.
- `cutWait` and the `ErrNotClosed` return of Revoke are removed: after a
  returned Go `Close` no byte of that socket can leave, so waiting for reply
  writes added nothing and could not be reached (mutant R5 was equivalent).
  Revoke's error is always nil today; it is kept for the daemon wiring.
- R7: `TestConnEndWriteDeadline` tests the reply write deadline.
- `Quiesced()` and the NFS5 rule: section 1.
- Mutants for this round, each killed:

| Mutant | Killed by |
|---|---|
| G1: `serveConn` closes gracefully (round 2 code) | `TestConnEndHalfClose`, `TestConnEndReadError`, `TestConnEndWriteDeadline` (2,809,856 bytes after closed), `TestConnEndPipelinedDrop` (12,420 received, 4,096 queued), `TestConnEndRevokeCutsBlockedWrite` |
| G2: `Server.Close` closes gracefully | `TestConnEndServerClose` |
| R7: no reply write deadline | `TestConnEndWriteDeadline` ("the server did not end the connection") |

# NFS4 (task 755): handles, not serving, fencing — result

> **Summary (not normative; the text below decides).** What: the result of
> NFS4 (stable handles, STALE, JUKEBOX while not serving, the Cache domain
> rule on revocation). When: before wiring authority into the daemon (NFS5)
> or changing how `internal/nfsfront` ends connections. Sections: what was
> built, evidence, kernel-client script, gaps, review round 1, every way a
> served connection ends, review round 2, review rounds 3 and 4 (one owner
> per connection, one meaning of "closed"), round-4 follow-ups (`7z4`:
> owner check, send-queue test, stress gate, deadline hooks).

[NFS guest path](NFS-guest-path.md) · [NFS1 result](NFS1-result.md) · code:
`internal/nfsfront` (`authority.go`, `conn.go`, `lifetime.go`), `cmd/hfs-nfs1-dev`
(`--authority-signals`), `tools/lab/nfs4-authority.sh`

Status, 2026-12-17: implemented and tested in Go against a real
`fsservice.Service` (cloud container), on top of NFS3 (`655`: duplicate
request cache, deadlines, clean shutdown). Review rounds 1 (bounded drain,
wire test, second handle), 2 (every way a connection ends tested) and 3/4
(one owner per connection, one meaning of "closed") are applied; see
sections 5 to 8. Off by default, like all of `internal/nfsfront`. The
orchestrator ran `tools/lab/nfs4-authority.sh` with a real Linux kernel
client on loopback after rounds 1 and 2: all steps passed (section 3); the
round-4 code is to be run again.

## 1. What was built

**Serving authority (`Authority`), the Cache domain rule.** The NFS front end
is the domain that closes before another authority serves:

- Not serving: every NFSv3 procedure that reads or changes the volume (GETATTR
  up to COMMIT, implemented or not) answers `NFS3ERR_JUKEBOX` in its own error
  shape, with no attributes, before anything reaches the service. NULL, the
  MOUNT procedures and protocol refusals still answer: they carry no volume
  state. MNT returns only the fixed root handle, so a guest mount waits on the
  volume instead of leaving the directory below its mount point exposed.
- **One owner per connection** (`conn.go`). Only the goroutine that serves a
  connection closes its socket, in one function (`served.close`), exactly
  once, and only after that Close has returned does the connection leave the
  registries. Revoke and `Server.Close` only signal: they raise the
  connection's end reason (shutdown < reset) and wake the owner with an
  immediate read and write deadline. The owner sets every deadline before it
  reads the reason, so a wake is never lost. Deadlines, read and write
  errors and peer ends end the owner's loop by themselves.
  `TestOnlyOwnerClosesConnections` (go/types) checks that `Close`,
  `CloseWrite` and `SetLinger` on a connection appear only in `conn.go`.
- **The reason decides the close.** Revoke, a dropped reply, an error, a
  deadline, a peer end, or any end after the authority is lost: a reset
  (linger 0: bytes still unsent are discarded, so nothing of the socket
  leaves after Close returns). `Server.Close` while the authority is still
  current: a clean close (`655`, NFS1-F1): FIN, then drain until the
  client's FIN, then a normal close only if every byte sent has been
  acknowledged (send queue empty: Linux `SIOCOUTQ`, FreeBSD `FIONWRITE`);
  otherwise, after `closeLinger` (2 s), or when a Revoke arrives during the
  drain, a reset. A normal close with bytes still queued would let the
  kernel send them after Close returned. Connections refused at accept
  never carry a reply and are closed normally (through the same function).
- **The domain is a registry.** A connection is *bound* by the first volume
  call admitted on it while serving, and stays bound until its owner has
  closed it. Only a bound connection can carry a reply under the authority.
  A connection that never had a volume call admitted (opened while not
  serving, or only NULL and MOUNT) is not in the domain: it can answer only
  NULL, MOUNT and JUKEBOX. Decision (standing default): connections are still
  accepted while not serving, so clients get JUKEBOX as this task requires;
  "new connections are refused" therefore means refused into the domain.
- **"Closed" has one meaning:** not serving, no admitted call left (in the
  service or replying), and the registry empty. Then every bound socket has
  been closed by its owner, so no byte of an old reply can leave, and every
  admitted call has returned from the service, so no command of the old
  epoch can still take effect. `Revoke(ctx)` stops admission, signals reset
  to every bound connection and waits for exactly that: it returns nil once
  closed, and `ErrNotClosed` when the drain limit (`DefaultDrainLimit`, 5 s)
  or ctx ends first. It never reports closed on a timeout (fail closed); it
  may be called again. `Quiesced()` reports the same condition, never
  earlier. `Grant` needs it too. **Rule for NFS5 (`855`):** the front end's
  domain is closed when `Revoke` returns nil, which is the same as
  `Quiesced()`; one condition, recorded in Takeover.md's reader/cache row.
- A call admitted before Revoke has its reply dropped: every reply, fresh or
  from the duplicate request cache, is written only while its admitted epoch
  is still current, and only if no reset is signalled. A call stuck in the
  service keeps its connection bound (its owner is the goroutine running
  it), so Revoke returns `ErrNotClosed` until it returns.
- **Duplicate request cache (`655`).** Admission comes before the cache, so
  a call refused with JUKEBOX never reaches it, and the cache is keyed by the
  admitted epoch: a reply cached under epoch 1 never answers a retry under
  epoch 2, which runs again.
- `Grant(epoch)` needs a strictly larger epoch, no serving epoch and a closed
  domain. It fails closed otherwise.
- **Reading of the rule:** a reply whose authority check passed before Revoke
  began may be put in the socket; if Revoke then ends the connection, the
  reset discards what is still unsent. After Revoke returns nil nothing more
  of any bound socket leaves, so "no successful reply under the old
  authority" means "none after the domain is reported closed".
- Every reply has one write deadline, `Config.RecordTimeout` (30 s by
  default, `655`), which also bounds receiving one call; `IdleTimeout`
  (6 min) bounds waiting for a call.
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
Since 2026-12-31 the lab mount of the distributed core has a second layout, with the
recovery generation ([Lab mount](design/Lab-mount.md#file-handles)); this one stays for a single node.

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
| `TestAuthorityGrantRules` | Epoch 0, an equal or older epoch, and a grant while serving are refused; Quiesced is false while serving |
| `TestRevokeDropsReplyOfCallInFlight` | WRITE held in its commit, READ held in its read, GETATTR held in the service: Revoke does not return while the call runs; a new call meanwhile answers JUKEBOX without reaching the service; after release no reply leaves, the connection closes; epoch 2 then serves |
| `TestRevokeBoundedWhileServiceCallRuns` (replaces round 0's `TestRevokeTimeoutKeepsDomainOpen`, see sections 5 and 8) | A call held in the service past the drain limit: Revoke returns `ErrNotClosed` within the limit, Quiesced is false and Grant refuses; after the call returns, no reply leaves and a second Revoke reports closed |
| `TestCachedReplyAfterRevokeIsNotSent` | A retransmission waiting in the duplicate cache on a held CREATE: after Revoke neither the original nor the cached reply is sent; after Grant(2) the retry runs again (EXIST) |
| `TestRevokeReturnsOnlyAfterOwnerClose` (round 3 P1, M5) | Revoke racing `Server.Close` over three bound connections, 20 times: each socket is closed exactly once and that Close has returned when Revoke reports closed |
| `TestRevokeRacesServerClose` (round 3 P2) | Revoke racing `Server.Close` with a blocked READ reply write, 10 times: no byte after closed |
| `TestConnEndEveryPathWithRevoke`, `TestConnEndPeerResetWithRevoke` | Every way a connection ends (section 6) at the same moment as a Revoke, 4 times each |
| `TestOnlyOwnerClosesConnections` | go/types check: `Close`, `CloseWrite`, `SetLinger` on a connection only in `conn.go` |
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
`127.0.0.1:/` for the mount). The orchestrator ran it with a real Linux
kernel client on a local Fedora machine (loopback, not a lab run) after
review rounds 1 and 2: `RESULT ALL STEPS PASS` both times. Since round 4 a
Revoke that cannot close prints `"closed":false` with the error, and the
script fails on it.

## 4. Gaps

- No daemon wiring: nothing connects `Authority` to takeover or fencing yet
  (NFS5 `855` and the distributed core). Takeover code was not touched;
  `docs/spec/Takeover.md` got one sentence in its reader/cache row (what
  `CLOSED` means for the NFS front end).
- Procedures other than GETATTR, READ and WRITE make one more Getattr call per
  handle they check (deleted or foreign). The hot paths are unchanged.
- Every Revoke resets every bound connection, also idle ones and those whose
  last reply was complete, and every end of a served connection other than
  a clean `Server.Close` is a reset. A client that half-closes after its last
  call can lose that reply's unsent rest (the Linux NFS client does not
  half-close). That is deliberate (no buffered old byte may go out after
  closed) and costs one reconnect per client.
- A call stuck in the service keeps the domain not closed: Revoke returns
  `ErrNotClosed` until it returns (fail closed). NFS5 must retry or fence.
- The send-queue check exists for Linux and FreeBSD only; elsewhere a clean
  close always resets. `TestSendQueueCountsUnacknowledgedBytes` (section 9)
  has run on Linux only. It must run once on FreeBSD (a lab guest) before
  NFS5 relies on the clean close: a wrong `FIONWRITE` value would silently
  allow a normal close with bytes queued.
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

## 6. Every way a served connection ends (review rounds 2 to 4, observer)

A served connection ends only in its owner, `serveConn`, through `endConn`
and `served.close` (section 1). Each path below is tested for "no byte of an
old reply reaches the client after Revoke reports closed": a client with a
4 KiB receive buffer sends READs and stops reading, the path ends the
connection, Revoke runs, and the client may then receive no more than its
receive queue held before the path ran (Linux `SIOCINQ`; the tests skip
elsewhere). Round 4 adds each path *at the same moment as* a Revoke
(`TestConnEndEveryPathWithRevoke`, subtest names in brackets, 4 repeats each,
more with `-count`; also run under `-race`). For a review round or a
nightly run, `HFS_NFS_STRESS=40` raises every end-path test with Revoke to
40 repeats (section 9); unset, the defaults stay.

| Path | Test, then the combined subtest |
|---|---|
| No own end: Revoke resets an idle connection with an old reply in its send buffer | `TestConnEndRevokeResetsIdleConnection` [revoke idle] |
| Revoke cuts a reply write blocked on a stalled reader | `TestConnEndRevokeCutsBlockedWrite`, `TestRevokeCutsStalledReader` [revoke blocked write] |
| Read error: the client half-closes (EOF) and stops reading (round 2 variant A) | `TestConnEndHalfClose` [half close] |
| Read error: a malformed record (fragment over the record limit) | `TestConnEndReadError` [read error] |
| Idle deadline (`IdleTimeout`; 300 ms in the test) | `TestStalledConnectionsReleaseSlots` (`655`) [idle deadline] |
| Write deadline (`RecordTimeout`; 300 ms in the test) | `TestConnEndWriteDeadline` [write deadline] |
| Reply dropped: a pipelined call is in the service when Revoke starts (round 2 variant B) | `TestConnEndPipelinedDrop` [pipelined drop] |
| Server shutdown (`Server.Close`, clean close), then or at the same time as Revoke | `TestConnEndServerClose`, `TestRevokeRacesServerClose` [server close, server close blocked write] |
| Clean close, and the client sends its FIN with reply bytes unacknowledged | `TestConnEndServerCloseThenClientFIN` |
| Peer reset or full close: nothing can reach the peer; Revoke reports closed and quiesces | `TestConnEndPeerReset`, `TestConnEndPeerResetWithRevoke` |
| Refused at accept (admission, slot limit, server closed) | never bound, no reply; `TestAdmission` (NFS1) |
| A panic in a handler | not a connection end: nothing recovers it, the process dies and the kernel closes every socket normally, flushing buffered replies. Fencing then rests on the lease or a fence attestation (Takeover.md), not on "closed" |
| Revoke with a cancelled ctx | ends only the wait: Revoke returns `ErrNotClosed` unless the domain is already closed; the signals are sent either way |
| Grant during Revoke's wait | refused (`ErrNotClosed`): the registry is not empty while a bound connection remains (round 3 item d no longer arises) |
| The listener closes | ends no served connection (`Server.Close` closes listeners after every connection has ended) |

The write-deadline and blocked-write cases pipeline 96 READs of 64 KiB
(6 MiB), because Linux grows a loopback send buffer up to `tcp_wmem` max
(4 MiB) and a smaller reply never blocks.

## 7. Review round 2

- BLOCKING (graceful close of connections that end by themselves): fixed in
  round 2 by making every close a reset; round 4 keeps the reset for every
  end except a clean `Server.Close`, which closes normally only with an
  empty send queue. The reviewer's probe failed 10 of 10 on 3c39743.
- Round 2 removed `cutWait` and said that after a returned Go `Close` no byte
  of that socket can leave. **Corrected in round 3:** that holds only for
  the first Close of a socket; a concurrent second Close returns at once,
  before close(2). Round 4 removes the second closer instead (section 8).
- R7: `TestConnEndWriteDeadline` tests the reply write deadline.
- Mutants of round 2, each killed:

| Mutant | Killed by |
|---|---|
| G1: `serveConn` closes gracefully (round 2 code) | `TestConnEndHalfClose`, `TestConnEndReadError`, `TestConnEndWriteDeadline` (2,809,856 bytes after closed), `TestConnEndPipelinedDrop` (12,420 received, 4,096 queued), `TestConnEndRevokeCutsBlockedWrite` |
| G2: `Server.Close` closes gracefully | `TestConnEndServerClose` |
| R7: no reply write deadline | `TestConnEndWriteDeadline` ("the server did not end the connection") |

## 8. Review rounds 3 and 4: one owner, one meaning of "closed"

Round 3 (BLOCKED, 38126e4): `serveConn`'s close, `Server.Close` and Revoke's
reset all closed the same socket; a second Close returns before close(2), so
Revoke could report closed while the socket was still open (probe P1: 66 of
200; P2: bytes after closed in about 1 of 40). The observer replaced the
planned `sync.Once` fix with the structure of section 1, built on `655`
after it merged: one owner closes, everybody else signals; "closed" means
one thing and Revoke fails closed on a timeout. `655`'s review asked the
merge to keep its cache, deadlines, trace and `serveRecord`/`endConn` split
(kept), the epoch check on every reply including cached ones (done, keyed by
the admitted epoch) and its M16 test (`TestExclusiveFileSyncFailureAloneIsIO`).

Changed tests: `TestRevokeBoundedWhileServiceCallRuns` now expects
`ErrNotClosed` while a call is in the service (round 1 expected closed).
`655`'s three ordering tests in `durability_test.go` and
`durability_edge_test.go` compare `changes()` (ops without Getattr), because
NFS4's STALE pre-check reads the handle's attributes first; the duplicate
cache tests keep the exact `ops()`.

Mutants of round 4:

| Mutant | Result |
|---|---|
| N2: cache keyed by epoch 0 (`655`'s placeholder) | killed: `TestCachedReplyAfterRevokeIsNotSent` ("got 0", the old reply) |
| N3: Revoke does not wait for the registry | killed: `TestRevokeReturnsOnlyAfterOwnerClose` ("0 Close calls … when Revoke reported closed"), `TestRevokeDropsReplyOfCallInFlight` |
| N4: unbind before Close (round 3 M5) | killed: `TestRevokeReturnsOnlyAfterOwnerClose` ("1 Close calls, returned false") |
| N5: clean close without the send-queue check | killed: `TestConnEndServerCloseThenClientFIN` (1,379,028 received, 4,096 queued) |
| N6: the clean drain ignores a reset signalled meanwhile | killed: `TestConnEndEveryPathWithRevoke` (Revoke `ErrNotClosed`) |
| N8: a stray `Close` outside `conn.go` | killed: `TestOnlyOwnerClosesConnections` |
| M16 (`655`): the file Sync's error ignored | killed: `TestExclusiveFileSyncFailureAloneIsIO` |
| N1: no epoch check before a reply | survives: equivalent except in the instant between Revoke clearing `serving` and signalling; the reset-reason check before every write covers the rest. Kept as defence in depth |
| N7: clean close even when the authority is lost | survives for the same reason: Revoke signals reset to every bound connection right after it stops serving. Kept |

## 9. Round-4 follow-ups (task `7z4`)

The four follow-ups of the round-4 review (`REVIEW-755.md` on `755-review-1`).
No server behaviour changed; `server.go` gained a nil test hook
(`Server.hook`, called at three `hookPoint`s).

1. **Owner check hardened** (`owner_test.go`, `ownerRules`). It now also
   catches a connection held as `io.Closer` (any interface a
   `*net.TCPConn` satisfies), `(*served).close` outside `endConn` and
   `Serve`'s `closeRefused` refusals or used as a value, `endConn` outside
   `serveConn`'s goroutine (a deferred literal is the same goroutine; a
   `go` statement or another literal is not), `serveConn` other than as
   `go s.serveConn` in `Serve`, and `Close`/`Shutdown` from `syscall` or
   `x/sys/unix` anywhere. Connection closes are allowed only in
   `served.close` and `served.drain`. `TestOwnerCheckCatchesPlantedCloses`
   plants the review's files (and listener and file closes, which stay
   allowed). Red first: 7 of 10 planted closes were not reported.
2. **Send-queue test** (`sendqueue_test.go`, build tag `linux || freebsd`).
   A peer with a 4 KiB receive buffer does not read 1 MiB: `unsent` must be
   above 0 and at most the bytes written; once the peer has read everything
   (and the sender's FIN), 0. Mutants killed on Linux: `sendQueue` always 0,
   and the receive queue (`SIOCINQ`) in place of the send queue. Builds with
   `GOOS=freebsd go test -c`; the FreeBSD run is a gap (section 4).
3. **Stress gate** `HFS_NFS_STRESS=N` (1 to 1000; a malformed value fails
   the test). It raises `TestConnEndEveryPathWithRevoke`,
   `TestConnEndPeerResetWithRevoke`, `TestRevokeRacesServerClose`,
   `TestRevokeReturnsOnlyAfterOwnerClose` and
   `TestConnEndServerCloseThenClientFIN` to N repeats (never below their
   defaults). Run it once per review round:
   `HFS_NFS_STRESS=40 go test -race -count=1 -timeout 60m -run 'TestConnEndEveryPathWithRevoke|TestRevokeRacesServerClose|TestRevokeReturnsOnlyAfterOwnerClose|TestConnEndPeerResetWithRevoke|TestConnEndServerCloseThenClientFIN' ./internal/nfsfront/`.
   Cloud run on this change (Linux, `-race`): ok in 217.5 s, i.e. 40
   repeats of each of the nine end paths plus the four other tests.
4. **Deadline hooks** (`hook_test.go`). A Revoke whose signal lands just
   before the owner sets a deadline is overwritten by it; only the
   end-reason check after the deadline catches it. Each test starts Revoke
   at one `hookPoint` and waits until the connection is signalled:

| Mutant | Result |
|---|---|
| M13: no ending check after the idle deadline (before Peek) | killed: `TestSignalBeforeIdleDeadlineIsSeen` (Revoke `ErrNotClosed` after the 2 s drain) |
| no ending check after the record deadline (half a record arrived) | killed: `TestSignalBeforeRecordDeadlineIsSeen` (Revoke `ErrNotClosed`) |
| M4: no reset check after the write deadline | killed: `TestSignalBeforeWriteDeadlineDropsReply` ("a reply left under revoked authority"). Without the check the old epoch's reply still leaves after Revoke has started (before it reports closed), not only a liveness loss |

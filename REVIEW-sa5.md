# Review round 1 for sa5

> **What:** Independent review of the first slice of `sa5`: code `87b02163`, merge
> `9a20ef9f`, compared with main `760f1d8`. **When:** Before merging sa5; drop
> this file at the merge. **Sections:** Checks; BLOCKING; NON-BLOCKING; What
> holds; Verdict.

Report only: no code was changed. My probes ran through `go test -overlay` from a
scratch directory. The worker's report was treated as claims.

## Checks

| Check | Result |
|---|---|
| `go test -race`: csihost, csihostapi, csirecord, coord, secevent, nodemount, nfsfront, `cmd/...` | ok |
| `go test -race` of daemoncli | **1 failure**, `TestNFSServeFailForGood`: an old race, not from sa5 (N8). The CSI tests: 5 more runs, ok |
| `go test -race` of the other importers of coord: emergency, labrunner, normalnode, placement, recovery, replication/authz, runtimeprep | ok |
| controlledruntime and replication/simtest with `-race` | ok with a longer limit (simtest 17 min, controlledruntime in two parts). With Go's default 10 min both timed out here, beside my other runs |
| build and vet, linux and freebsd | clean (freebsd: compiled only) |
| `golangci-lint run` on the six changed packages | 7 `errcheck`, all in nfsfront test files that sa5 does not touch |
| Docs checks: README, doc size, index, links, 62 unit tests | ok at `9a20ef9f`; the index check is red only while `REPORT-sa5.md` is there |
| `go mod tidy -diff` | clean |
| 20,000 random walks, two hosts on one claim store: real `Backend`, `csirecord` and memory claims; lost requests and replies, kills between and inside record writes, claim store down, claim key lost for a while, guest reboots | no violation without late requests; see B1, N1 |
| Real daemon with a real TLS etcd, 25 SIGKILLs during unbroken `Stage` and `Unstage` | no violation; restarts found claiming 5, staged 6, closing 2, releasing 2, none 10 |
| Claim corrupt (three ways) or deleted in etcd, running and after a restart | JUKEBOX each time; serves the same stage once the claim is back |
| API port taken at start | export answers, the API comes up when the port is free |
| Revocation that fails at stop (forced in an overlay) | error, stop file stays `killed`, records' lock and claim kept |
| 8 wrong client certificates against the daemon | all refused in the handshake |
| 52 own mutants | 33 killed, 19 survived (N7) |
| `homelabfs` of main and sa5 without `nfs_csi`, as real processes | same behaviour (What holds, 6) |

**Not run:** `go test ./...` as one run; `crap-check.sh` (not on this machine); a
kernel NFS client; FreeBSD at run time; a power cut on a real disk (only the
simulator); a crash inside `nfs-csi-init` or while the stop file is written (read
only); anything on a lab host.

## BLOCKING

### B1. A late `Unstage` releases the claim while the guest has the mount

`internal/csihost/backend.go:296-337` (`Stage`, `Unstage`).

A repeated `Stage` returns the same `s` under the same authority. An `Unstage(s)`
sent before it carries that same authority, so it still passes every check
afterwards. The host then revokes the export and **frees the claim under the live
mount**. The task's own annotation says that the daemon side must not assume
request order; the code does, and the report does not mention it.

Shown on the real daemon, host API and export:

1. `Stage` answers `s=1`; the guest never sees the answer.
2. The node sends `Unstage(1)`. All of it arrives but the last byte.
3. The node gives up on it and repeats `Stage`: again `s=1`. The guest mounts; the export answers 0.
4. The last byte arrives.

Seen: claim worker `""`, export `NFS3ERR_IO`. Another worker can stage at once,
and what the first guest had not written yet is refused and lost. The first host
no longer serves, so there are never two writers.

The same holds for `Publish` (`:353-371`, shown on the backend): a repeat returns the same `g`, a late
`Unpublish(g)` removes it, and `Unstage` is then no longer refused with
`live-publications`.

This is `va5` B1 from the other side. With va5's coming rule (a node never mounts
an `s` that it has no own record of, or has already tried to end) 4,000 walks with
late requests found nothing; without it 11 of 4,000 did. But no document of this
branch states that rule: `CSI.md` still says that a lost reply is resolved by
repeating the identical request.

Either of these removes the block:

- **In the daemon.** Every `Stage` that answers an existing record moves the
  authority first (revoke, higher epoch, readopt, grant), and so does every end.
  An older `Unstage` is then `stale-authority`. Tried in scratch: the package's
  tests pass and 3,000 walks without the node rule find nothing. The epoch must
  move even if it was never granted. The cost is a connection reset when a live
  stage is staged again. It does not cover `Publish`.
- **In the contract.** State the node rule, for `s` and for `g`, in
  `CSI-host-api.md` and the `Backend` comment as something the claim's safety
  rests on, and merge va5's fix before anything uses the API.

I recommend both: the first keeps the claim safe against a faulty node service.

## NON-BLOCKING

- **N1. One observer error can leave a mounted stage unserved for ever**
  (`settle.go:110-113`). `settle` marks the stage adopted, then asks `Launches`. If
  that fails once, it returns before `serve`, and every later pass only looks at
  the boot. Steps: stage; lose the claim key; repeat `Stage` (withdrawn); bring the
  key back; let `Ended` fail once. After 100 good passes `Status` says Ready, and the
  export still answers JUKEBOX. After a claim of another worker it would be IO. Not
  reachable today, because the daemon sets no `Launches`. **Fix it before slice 1.**
- **N2. A late `Stage` can take the claim after the end of a stage that never served.**
  `ended` moves the epoch only if it was granted, so its comment ("a request from
  before the end is stale") is false there. Steps: `Stage` with a lost claim reply,
  `Unstage`, the same `Stage` again: `s=2` and the claim. Safe, and the spec leaves it
  to the node's second look, but it blocks other workers. The fix in B1 covers it.
- **N3. Provisioning a lost claim key again drops the guest's pages.** While the key is
  missing the export waits, "until an operator acts". The only existing step,
  `ProvisionClaim`, makes a free claim. Within a second that counts as a
  contradiction, and the export answers IO. `CSI-records.md` does say so for a
  contradiction, so the code follows the spec; but a free claim is no other
  worker's either. Let it wait too, or write down that the old value must be restored.
- **N4. `api_port` equal to `nfs_listen`'s port is accepted.** The daemon then runs
  without a host API and only logs it. Refuse it at start.
- **N5. The mode of `api_client_ca`, `etcd_ca` and `api_cert` is not checked.** The daemon
  starts with them world-writable. Whoever can write the client CA can issue
  the worker's identity.
- **N6. `TestCSIKeyAbsentChangesNothing` fails when it runs alone** (goroutines 12, want
  11), every time, and passes after any other `nfs-serve` test. That fits Go's
  signal goroutine, which the first `signal.Notify` starts for good. Start it before
  counting.
- **N7. Surviving mutants.** Gaps in the tests, not faults in the code: a corrupt claim that is
  not withdrawn, or answers IO; the lock given up, or "clean" written, although the
  domain is open; the API not retried; `api_key`'s mode alone; the backend not awaited
  at stop; the views' references not given to reclamation; a failed grant; an
  ignored `endErr`; a boot known to have ended that stages again; more than one
  certificate in `api_client_ca`. Equivalent or doubly guarded: `Revoke` alone in
  `revoke` and in `settle` (two mutants), `mine` in `Unstage`, `ended` without the
  adopted check, the race check in `Status`.
- **N8. `TestNFSServeFailForGood` is flaky**: 9 of 900 runs here, 7 of 900 on main. It
  sends the signal and does not wait until it was handled. Worth a task.
- **N9.** `CSI.md` says that a host which learns that its claim is gone withdraws at once.
  Only `Stage` does; a `ClaimStatus` that sees it changes nothing.
- **N10.** The production package `csihostapi` imports `testing` for one test switch. It is
  guarded and changes no behaviour.

## What holds

1. **Exclusivity.** Without late requests I found no order in which an export serves
   without its claim, two hosts or two generations serve, or a claim is free under a
   mount. A kill at any record step, or a SIGKILL of the process, leaves a state that
   the restart reads correctly.
2. **The double guard.** It is real. With a call held in the service and a context that
   lives on, `Unstage` fails after 5 s and the claim stays, also with `Revoke`'s result
   ignored. With both ignored the claim **is released** under the running call. So
   each half protects, and the surviving single mutant is redundancy, not a hole. The
   worker's test should use a live context; then it proves the release itself.
3. **Panic containment is safe.** After a panic in the health check, the claim store or
   `Drop`, no lock stays held, every later call is refused, the claim is kept, the
   export keeps its state, and a restart recovers. Not covered: a panic while the
   filesystem service holds a lock of its own.
4. **Decision 2 is right by the spec**, with N3 as the doubtful edge: missing or corrupt
   waits, another worker's or a contradicting claim answers IO.
5. **Decision 3 is right by the spec.** A claim never moves away from a running host, so
   an unreachable store says nothing and serving goes on; a denial withdraws. After
   a restart an unreachable store means JUKEBOX.
6. **Off.** Same ready line, answers, open files, listener, goroutines, log, files and exit
   code as main's binary; only the usage line names the new command. Other binaries
   differ in bytes where they link `coord` or `nfsfront`. `hfs-behavior` is identical.
7. **Certificates and files.** Refused: none, self-signed, another worker, another cluster,
   expired, server usage, the etcd identity, the API server's own. A view outside the
   list is refused. The directories are 0700, the records and the stop file 0600, and
   both keys must be the daemon's own.

## Verdict

BLOCKED (B1)

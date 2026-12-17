# Normal replication, commitment and visibility, part 4 of 5: Async delivery wiring (R21) and readiness gating (R22)

> **What:** part 4 of 5 of
> [Normal replication, commitment and visibility](../Replication-protocol.md),
> lines 1339-1638 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the R21 async delivery wiring and the R22
> readiness gating. **Sections:** Async delivery wiring (R21); Readiness
> gating (R22). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
### Async delivery wiring (R21)

Status: task `7z4`, 2026-12-17, off by default. Paul allowed R21 to start
before zq3 completes ([Direction](../../Direction.md) item 3) on three
conditions: everything new is off, the single-node path zq3 tests does not
change, and no lab use. Decisions below are the defaults under Paul's standing
rule (fail closed, smallest scope, feature deferred).

- **Daemon side.** `normalnode.ReplicationConfig.Delivery`
  (`DeliveryOptions`, nil by default) starts the R16 sender
  (`delivery.Sender`) for one volume when `Start` runs, bound to this
  lifetime's launch. It needs `Enabled`; set without it, or with an invalid
  sender configuration, `Start` fails closed and releases the lifetime. The
  loop runs one `Pass` every `Interval` (default 1 s), each under its own
  `PassTimeout` deadline (default the interval), as R16's note asks: a hung
  peer delays only its pass, and `Close` cancels the pass in flight, waits
  for the loop and ends every session. Both hold only for a `Dial` and `Peer`
  that honor their context; R16 also requires them to have their own I/O
  timeouts, because `Close` waits for the pass with no further bound.
  Forward-progress floor (review round 2 default: documented, not
  enforced, since the cost depends on the peers): `PassTimeout` must exceed
  the time to open the sessions plus send one `Batch`; below it every pass
  is cut or ends with replicas disconnected and delivery never advances,
  which shows as BEHIND and never converged. A pass is cut only when it
  failed after its own deadline expired (the pass context's error, not the
  error's text): a held source whose own I/O returns a wrapped
  `DeadlineExceeded` before that is a local failure and stops the loop. A
  pass cut by its deadline is retried on the next tick, never counts as
  converged and is counted (`CutPasses`, `LastPassCut`; its lag entries are
  then those of an earlier pass). Only a local journal read failure, which
  R16 returns, stops the loop; it is not restarted (fail closed), the
  observation reports it as `Stopped` and no longer reads as converged. A
  pass ended by `Close` is neither cut nor a stop.
- **Unready nodes.** The loop starts before the installed authority is
  loaded and runs whether or not the node is READY or has an authority. It
  sends only durable frames of held streams; authority is enforced by the
  normal-role transport authorizer of the sessions `Dial` opens and by each
  R15 receiver (which refuses a forwarder, origin or receiver outside the
  installed authority). Gating the loop on READY is deferred. Obligations are never
  stored by the loop: each pass recomputes them from the held journals and
  the replicas' durable checkpoints.
- **Inputs are supplied by the caller.** `Replicas` (the current lifetimes of
  R(v) other than this node; the sender never delivers to itself), `Held`
  (the durable streams this node sends), `Dial` (one authenticated session
  per replica lifetime) and `Credits` (the `CatchUp` pool). No transport
  `Dialer` over the normal 3.0 socket exists yet, and the R15 receiver is not
  started by the node: its ingest belongs to whoever terminates replica
  sessions. `daemoncli` (including `replication-serve`) sets no `Delivery`,
  so no daemon command runs the loop yet; that is R22/W1 work.
- **Lag observation.** `Node.DeliveryObservation` returns a copy of the last
  finished pass (D6 vector per (replica lifetime, held stream), passes,
  disconnected lifetimes, throttled and released counts, converged, stopped).
  It never waits for peer I/O. `Node.AdminReplicationLag` is the admin hook:
  given to `admin.Config.ReplicationLag` (nil by default) it serves the
  Read-level `replication-lag` operation ([Administration](../Administration.md#replication-lag-r21)).
  Converged (every entry CURRENT, nothing owed) is the only zero lag.
  CURRENT and converged are durable checkpoint facts, not liveness: the
  sender keeps an open session and asks no PROGRESS for a pair that was
  CURRENT at the present owed tail, so a replica that goes away after
  reaching CURRENT keeps reading CURRENT until something new is owed to it.
  `Disconnected` lists only the sessions that failed or could not be opened
  in the last uncut pass.
- **admin1.0 framing, not the normal3 observation.** The plan named the
  normal3 admin observation (`version:3`, one frontier record,
  [Normal format](../Normal-format.md#transport-and-observation-seams)). That
  object carries one complete `NormalFrontier` and no per-(replica, stream)
  vector, and the admin1.0 socket accepts no version-3 request. Default
  (smallest scope): the D6 vector is served as a new admin1.0 Read operation
  with its own JSON object; the normal3 observation stays representation
  only. One reply holds roughly 35-40 (replica, stream) entries before the
  16 KiB admin frame refuses it; paging is deferred until held streams grow
  past that.

Verification (in-process, not on the lab): a node whose replica is offline
while its origin appends reports that replica disconnected and the lag
nonzero; after the replica rejoins, the running loop catches it up and the
lag read through a real admin socket is CURRENT with zero frames and bytes
behind for every pair. Further tests pin the default (no loop, no
observation, lag unavailable) and the start refusals. A held-journal read
that fails with a non-context error stops the loop (passes stop, `Stopped`
set, not converged in the observation and the admin reply). A read blocked
until the pass deadline cuts passes that are retried (not stopped, not
converged, counted) and converge once it unblocks; with `PassTimeout` zero
the cut comes after about one interval. A source error wrapping
`DeadlineExceeded` before the deadline stops the loop. `Close` during a
blocked pass (signalled from inside the read) records no stop. A dial that hangs until its context ends is ended by
the pass deadline as a disconnected replica (the pass itself finishes, so
this is not the cut-pass path) and does not block `Close`. The loop runs
without an installed authority, observations are copies, and every state
and cause has its admin name (an unnamed state reads UNKNOWN).

Race record of the first submission (task 445 rule; superseded by review
round 1's record below): commit `fc068b71a433b6ddd9ca6d542ac1c97399fdcf27`,
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
29 packages (`internal/admin`, `internal/normalnode` and every package that
imports either, including through tests: `cmd/{hfs-controlled-runtime,hfs-lab,
hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`, `recovery/{evidence,fullrestart,loss}`,
`replication/simtest`, `retained9plab`, `runtimeprep`,
`snapshot/{barrier,restore}`), 2026-12-17 04:13:59-04:41:11Z, wall 27 min 12 s,
cloud container (4 CPUs): **all pass** (slowest: `replication/simtest` 1501 s,
`controlledruntime` 875 s).

Race record of review round 1 (task 445 rule): commit
`9a4f6155137d3d9397615fda781ea9e95b98f51a`, the same command and the same 29
packages, 2026-12-17 05:06:10-05:33:15Z, wall 27 min 5 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1522 s, `controlledruntime`
891 s, `normalnode` 4.3 s, `admin` 3.2 s).

Race record of review round 2 (task 445 rule): commit
`81b1d37766518540a69db730100e53752af4fd01`, the same command and the same 29
packages, 2026-12-17 06:06:25-06:33:37Z, wall 27 min 12 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1559 s, `controlledruntime`
942 s, `normalnode` 5.8 s, `admin` 3.2 s). Before it,
`GOMEMLIMIT=3GiB go test -race -count=30 -run 'TestDelivery|TestAdminLag'
./internal/normalnode/` passed 30/30 (also 30/30 with `GOMAXPROCS=1`).

### Readiness gating (R22)

Status: task `8z4`, 2026-12-17, off by default. Paul allowed R22 to start
before zq3 completes ([Direction](../../Direction.md) item 3) on the terms of
R20 and R21: everything new is off, the single-node path zq3 tests does not
change, and no lab use. Decisions below are the defaults under Paul's
standing rule (fail closed, smallest scope, feature deferred).

- **Gate.** `normalnode.ReplicationConfig.Readiness` (`ReadinessOptions`,
  nil by default, needs `Enabled`) attaches a `ReadinessGate` to the
  lifetime's `Replication`. It holds one `recovery.Status` per closure
  ([Takeover R17](../Takeover.md#restart-phases-and-readiness-mapping-g-05)),
  reported by the restart driver (`ReadinessGate.Report`, or `RunRecovery`,
  which steps a `recovery.Machine` and reports every status before the next
  step). With a gate, `Replication.Ready` also requires the installed
  closure to be ServingReady (`ErrNotServingReady`, which wraps
  `ErrNotReady`), so every inbound admission (REQUEST, DATA, DURABLE,
  PUBLISHED), A's gated reads and the new `LocalGate` refuse anything else.
- **Fail closed.** A closure with no reported status is not ServingReady:
  a node that starts with the gate serves nothing until its driver reports
  SERVING (W1 wires the driver). A status outside the defined phases and
  holds is refused and forgets the closure's earlier status, so it reads
  unknown, never stale. `recovery.Status.Readiness` now maps such a status
  (phase 0 or beyond SERVING, hold beyond QUARANTINED) to neither
  RecoveryReady nor ServingReady, `RECOVERING` / `unknown-status`; before
  R22 an undefined hold with phase SERVING read ServingReady (red first in
  `TestReadinessUnknownStatusFailsClosed`). A node with no closure at all
  summarizes `RECOVERING`, never `SERVING`.
- **Local frontend.** `LocalGate` admits this node's own work: the local
  origin's `Submit` and `HandleGrant` and the outgoing reads to A, each only
  while `Ready` holds at the call. It implements `allorigin.Origin` and
  `allorigin.Reads`, so the all-origin adapter takes it in place of the raw
  origin and read path. Admission is checked once per call, as `GatedReads`
  does; work admitted before the gate closes is not recalled (no drain).
- **A does not wait for B.** With a gate, A's READY dependency set is empty:
  remote O+A completions need no B ([Session establishment](01-roles-grants-commit.md#session-establishment-and-reconnect):
  "B can remain unavailable under its old binding"; Cluster-and-ownership.md).
  `Replication.OwnerOriginReady` is the separate owner-origin gate (serving
  admitted and a READY session with B). Owner-origin writes are not wired
  (R20: no O = A loopback), so it is observed only. Without a gate, A still
  needs B exactly as before (`TestWithoutReadinessGateANeedsB`). The origin
  is still built on the first READY session with its memory recipient M (A,
  or B for O = A); R22 split that from the dependency set.
- **fsservice unchanged.** The plan named `internal/fsservice/status.go`.
  fsservice is the single-node service zq3 tests, and the all-origin path
  does not run a `Service` (G-07: the non-owner role is thin), so the gate
  sits in `normalnode` (`Replication.Ready`, `LocalGate`) instead. Default:
  no fsservice change.
- **Per closure, not per volume.** The plan says "per volume"; readiness is
  kept per closure, as R17 defines it (Alive per process, the other two per
  closure). A volume belongs to exactly one closure, so a volume's value is
  its closure's row ([Takeover R17](../Takeover.md#restart-phases-and-readiness-mapping-g-05)).
- **An authority change forgets the status (review round 1, B1).** Any
  `Install` other than the identical authority (a new A or B incarnation, a
  new recovery generation, anything else in it), the first install included,
  forgets the gate's status of the previously installed closure and of the
  new one before the authority changes. The closure then reads unknown and
  admits nothing, even with sessions READY under the new authority, until
  the driver reports again (Takeover.md, R17: all closure gates close when
  the A incarnation change becomes known; resume only through `er3`).
  Default taken: forgetting on change rather than keying statuses by
  authority hash, because it needs no hash in `Report` and fails closed for
  every change. Re-installing the identical authority keeps the status.
  Limit: a report still in flight from a driver of the old authority can
  land after the forget, so the driver must stop before an install (W1).
  **Closed by W1 (`zz4`):** statuses are now keyed to the authority hash and
  `Replication.ReportReadiness` refuses any other hash under Install's lock
  ([W1 wiring](05-w1-wiring.md#w1-wiring-first-slice)).
  Before the fix, the reviewer's scenario (A restarts, a new authority
  naming it is installed, C opens a READY session with the new A) left C
  SERVING and admitted with no new report; red first in
  `TestNewAuthorityForgetsServingStatus` ("C's closure kept
  {... Phase:SERVING ...} under the new authority").
- **Admin observation.** `admin.Config.Readiness` (nil by default; then
  `readiness` is an unrecognized operation, denied and audited as before)
  serves `Node.AdminReadiness` as a Read-level `readiness` operation, in the
  style of R21's lag reply ([Administration](../Administration.md#readiness-r22)).
- **Replica restart.** CATCHING_UP never gates serving. `Node.SetDeliveryReplicas`
  installs a restarted replica's new lifetime on the R21 loop (it fails when
  delivery is off); W1 calls it from the installed authority.
- **Not done (W1 and later).** No daemon command sets `Readiness`, runs a
  restart driver or gives the admin hook. `LocalGate` is not on a mounted
  frontend. When A's incarnation changes, a remote node's own status stays
  SERVING only until the new authority is installed there: while it runs
  under the old authority its session with A is gone and it admits nothing
  (`serving_admitted` false), and the install forgets the status (above).
  Nothing yet tells a node's driver that A changed before that install.
- **First start (default taken under Paul's standing rule, observer,
  2026-12-17).** First-start readiness is undefined with the gate on, and
  it fails closed: a closure with no reported status stays RECOVERING and
  serves nothing. W1 (`zz4`) settles it first: the spec's initial formation
  if one exists, otherwise an explicit, recorded one-time initialisation
  with every configured member present and proven empty, never inferred
  from missing or unreadable state. **W1 (review round 1):** no spec defines
  initial formation; the recorded initialisation is implemented, but
  without authenticated attestations and receipts it never reports
  SERVING, so a gated first start stays fail closed
  ([First-start formation](05-w1-wiring.md#first-start-formation-w1)).

7r3 acceptance in sim (`TestR22ReadinessAcceptance`, 6 seeds, roles rotated
over the machines; `internal/normalnode`): three nodes on the R11 role
wiring (A's real Machine, committed view, memory recipient and read server;
real origins on B and C) with a gate on each and each frontend behind its
`LocalGate`. At every reported phase the test probes `Ready`, the local
`Submit`, `HandleGrant` and reads, and on A a peer's read:

- fresh start: with sessions READY, nothing is admitted on any node before
  its closure is SERVING; then B and C write and read;
- O restart (C, origin-only, a new incarnation continuing its journal):
  A refuses the successor's session before INSTALLING, where it is
  installed (as R19 does); nothing is admitted on C before SERVING while a
  concurrent reader keeps trying (0 early admissions); B writes and reads
  at every phase; afterwards C's old lifetime is not permitted at A and C
  writes and reads again;
- B restart: B ends in `WAITING(partner-transition)` (ScopeOf), A refuses
  its successor (fr3 is not implemented), A stays Ready, `OwnerOriginReady`
  refuses, and C's remote O+A write and read complete; A's admin row is
  `SERVING`, `serving_admitted` true, `owner_origin_ready` false;
- A restart: the new A ends in `WAITING(sequencer-transition)`, C cannot
  negotiate with it, and no node admits a read or a write;
- new authority (standing in for `er3`'s install, which is not
  implemented): a new authority naming the new A and B is installed on
  every node; no status survives, so with every session READY under it
  nothing is admitted until each node reports SERVING again, and then B
  and C write and read through the new A (whose committed view starts at
  an empty baseline, so only new names are read).

`TestR22ReplicaRestartCatchesUpWithoutGatingServing` restarts a replica on
its crashed disk as a new incarnation: it is ServingReady (admin reason
`catch-up`) while the R21 loop still owes it frames; after
`SetDeliveryReplicas` the loop catches it up and admin lag returns to zero
for the new lifetime. The R19 restart machine itself is covered by
`internal/recovery` (`TestRestartBetweenEveryPhase`); the acceptance drives
the R17 phase order through `RunRecovery` with nothing in flight at the
restart. Mutants killed: no ServingReady check, `LocalGate` reads unchecked
(also by the concurrent reader alone, whose reads go to a counter behind
its own `LocalGate`), A keeping B as a dependency, `OwnerOriginReady`
without B; after review round 1 also no forget on an authority change
(the B1 test, the acceptance's new-authority step and
`TestReinstallKeepsStatusOnlyForIdenticalAuthority`) and a forget on an
identical re-install; after review round 2 also M4, no forget of the
previously installed closure (`TestNewClosureForgetsPreviousClosureStatus`:
an install with a different closure leaves the old closure unknown and
neither `Statuses()` nor the admin reply lists it or anything as SERVING;
with M4 applied it fails with "role 0 kept the previous closure's status
{... Phase:SERVING ...}").

The race record below is of the first submission (superseded by review
round 1's record after it).

Race record (task 445 rule): commit
`3c2d14f5573eac4d4e13b4d3d7f778dbe6df9f80`,
`GOMEMLIMIT=3GiB GOMAXPROCS=4 go test -race -count=1 -p 2 -timeout 55m` over
32 packages (`internal/admin`, `internal/normalnode`, `internal/recovery`
and every package that imports any of them, including through tests:
`cmd/{hfs-controlled-runtime,hfs-lab,hfs-retained9p-operator,hfs-runtime-prep,hfs-smoke-driver,homelabfs}`,
`internal/admin/emergencyadmin`, `checkpoint/closure`, `controlledruntime`,
`daemoncli`, `emergency/{activation,admit,exit,gate,local,registry}`,
`journal/emergency`, `labrunner`, `metrics`,
`recovery/{evidence,fullrestart,loss,rejoin,selection}`,
`replication/simtest`, `retained9plab`, `runtimeprep`,
`snapshot/{barrier,restore}`), 2026-12-17 06:54:16-07:25:59Z, wall 31 min
43 s, cloud container (4 CPUs): **all pass** (`replication/simtest` 1745 s,
`controlledruntime` 1002 s, `normalnode` 18.8 s, `admin` 3.2 s, `recovery`
2.4 s). Lint: `go vet ./...` and staticcheck 2026.1 on the changed packages
clean; golangci-lint not run (the installed binary is built with go1.25 and
refuses this go1.26 module).

Race record of review round 1 (task 445 rule): commit
`f66401071a587f5b0d21619213903169b7fd8020`, the same command and the same 32
packages, 2026-12-17 07:51:11-08:22:19Z, wall 31 min 8 s, cloud container
(4 CPUs): **all pass** (`replication/simtest` 1764 s, `controlledruntime`
1033 s, `normalnode` 19.8 s, `admin` 3.2 s, `recovery` 2.5 s). Staticcheck
2026.1 on the changed packages clean.

Race record of review round 2 (test-only change, as the review asked):
commit `7ef6a1f5affcf428a0b4d56c318da88e4155c93b`,
`GOMEMLIMIT=3GiB go test -race -count=1 -timeout 30m ./internal/normalnode/
./internal/admin/`, 2026-12-17 08:32:36-08:32:56Z, cloud container `vm`
(4 CPUs): **all pass** (`normalnode` 18.0 s, `admin` 3.2 s).


# W6 placement wiring (task q15)

> **What:** how the placement counters, the exchange of their summaries and the
> policy (proposal only) are wired into `internal/normalnode`, off by default, and what of W6 is not
> wired; part of [Preferred owner](Preferred-owner.md). **When:** before
> changing `internal/normalnode/placement*.go`, wrapping a frontend of the replicated
> path, or taking the next W6 slice. **Sections:** what runs, exchange, policy,
> operator view, what counts, when a window is incomplete, decisions, cost of the lock, default path,
> tests, not done.

2026-12-22: the counters, the summary exchange and the policy as a proposal. Unit tests and in-process
daemons only; no lab run.

## What runs

`ReplicationConfig.Placement` (nil by default; the daemon sets it only from
`all_origin_placement`) needs the all-origin wiring. Then:

- `Node.PlacementFrontend(volume, view, fs)` wraps the `fsapi.Filesystem` a
  frontend calls. It hands every request on unchanged, returns the
  filesystem's own error, and counts what the filesystem admitted.
- `Node.PlacementSummary(session)` builds this node's canonical
  `PlacementSummary` (control kind 20) for the last five whole minutes, once
  per window, addressed to the installed sequencer.
- With a `SessionCarrier` (as in the daemon) one goroutine, the exchange, looks
  at the clock once a second (below). Without one there is no goroutine.

It keeps no file and no listener. The counting rules are those of
`internal/placement/count`.

`replication-serve` serves no filesystem, so with the key set the daemon has
counters but no request reaches them. The mounted frontend of the replicated
path has to go through `PlacementFrontend` when it is wired.

## Exchange

`internal/normalnode/placement_exchange.go`. Nothing acts on a
round; the operator reads them (below).

- **Reporter** (every host of S but A): once per window, as soon as the minute
  ended, it sends its summary on its READY session with A, in class Live. It
  uses a session only after it saw it READY on four ticks (about 3 s): its own
  READY travels on another connection, and an A that has not handled it yet
  closes the session on a summary. That makes this race unlikely, not
  impossible. A failed send is not repeated: that round is incomplete.
- **Collector** (A): a round per window, opened when the minute ended, by A's
  timer or by the first summary that arrives; A's own summary is added in
  process; it closes 90 s later on the monotonic clock. A minute that the loop
  or the clock skipped gets no round.
- **What never counts:** a summary of another authority, closure, launch or
  session than the current one, a repeated or reordered one (serial), a late
  one, one for a minute not yet over. The Authorizer refuses the first four and
  the session closes (also with the key off); the collector checks all of them again and only counts a
  rejection. A summary taken on the then current session stays when that
  session ends, because an idle session expires every 30 s; a new launch of the
  host drops it. A session change drops one that is still held for a round not
  yet open.
- **Install:** every install, the same authority included, drops the collector,
  its rounds and the reporter's state. The first round after it is incomplete.
- **Acknowledgement:** A answers each summary it takes from a session, counted
  or not, with a `PlacementAck` (control kind 23: the summary's SHA-256; class
  Live), outside the carrier's worker and at most one per host at a time. It
  says that this A exchanges summaries, nothing about the round. Only the one
  for the newest summary counts, and it holds until the next install. A
  session that survives proves nothing: the summary may still wait in a buffer.
- **A that does not answer:** one with the key off drops the summary and keeps
  the session; older software closes the session. After two summaries without
  an answer (A has at least 30 s from the end of the send) the reporter stops,
  then tries one an hour, until A answers. So an older A costs two sessions,
  then one an hour, per reporter and install.
- **Rollout:** first bring every node to a version that knows these messages.
  With this key alone, set it on A's node first, so that no reporter stops.
  With `all_origin_snapshot_holder` in the same round, restart A **last**: that
  key needs it, and here it costs nothing. Until then A only drops the
  summaries, and its restart brings a new install, which resets every reporter.
- **A slow A:** a summary waits in the session's send queue as long as the
  transport lets any message wait (30 s write timeout in the daemon). It has no
  deadline of its own, because ending a queued send closes the session with
  everything queued on it. It takes one place in that queue; the reporter's
  next summary waits for it, nothing else does.
- **Shutdown:** `Node.Close` closes the endpoint first, and with it every
  session, which ends a send in progress. Then the services stop, the last
  attached first: the snapshot service, if there is one, then the exchange. Its
  `Close` cancels what is still being sent and waits for it. No send holds a
  lock.

## Policy

`internal/normalnode/placement_policy.go`. A evaluates each round once, when it
closes, with `placement/policy` and its defaults, and stores the outcome with
the round. **Nobody reads a proposal but the operator:** there is no handoff
controller, no message and no record. Unanswered, it comes again every three
rounds.

- **Time** is the monotonic time of this lifetime. Tenure counts from when this
  lifetime first saw the install. So a restart of A and every install, the same
  authority included, wait for the full 15 minutes, and nothing is written. An
  attempt that ended before the restart is unknown; its 10-minute cooldown is
  shorter than that wait. A step of the wall clock changes neither.
- **Eligibility:** only membership in every member's R and the admission of the
  current launch are known. Source readiness, platform barriers,
  compatibility, reserve and partner have no source yet and are false. **So in
  the daemon no host is eligible and no proposal can appear**; with
  enough demand the reason is `no-eligible`, and the first missing fact is
  shown per host. Tests supply the facts.
- **Blocked** while a readiness gate is attached and the closure is not
  ServingReady under it.
- Confirmation is dropped with every install and never stored.

## Operator view

The admin operation `placement` ([Administration](Administration.md#replication-serve-socket-155),
`Node.AdminPlacement`; nil hook: an unrecognized operation) is a Read-level
observation on the terms of `readiness` and replies with `placement`: `enabled`, `role` (`none`,
`reporter`, `collector`), `closure`, `sent_window`, `accepted` (A
acknowledged a summary of this install), `refusals` (those left unanswered,
before the first it did), `refused` (stopped; one try an hour),
`rejected`, `last_error`, `open` (rounds before their deadline, with the hosts
heard so far) and `rounds` (the newest three closed ones: `round`, `last`,
`complete`, per host `requests` and `causes`, and `decision`: `action` (`hold`
or `propose`), `reason`, `target`, `streak`, `constrained`, `ineligible`;
`null` if the round could not be evaluated). `requests` is `null`, never
0, for a host that did not report. Causes: `missing`, `incomplete`,
`chain-gap`, `clock`, `duplicate`. A window is named by its last minute (Unix
time / 60). A reply above one admin frame (16 KiB, a large S) leaves out the
oldest rounds, then all hosts, and says `truncated`.

## What counts

A command counts when `Dispatch` returned nil and it names the frontend's
volume and serving generation: every operation from `Lookup` to `Sync`, and
`TryLock`, `GetLock`, `Unlock` and `WaitLock`. A denial counts. Not counted:
a dispatch error, another volume or generation, a cross-mount rename or link,
and the adapter's bookkeeping (`Release`, `Forget`, `CancelLock`,
`ProcessExit`, `SessionExit`, `DescriptorClose`, `Reap`).

Each command is a request of its own unless its context carries
`OriginalPlacementRequest`. An adapter that issues several commands for one
client request must set that mark, or it overstates its demand. The identity
belongs to the first node that counts it; a second volume of the closure is
charged as a late binding.

## When a window is incomplete

Counting never refuses a request. What it cannot count exactly gives an
INCOMPLETE summary or none, so the policy cannot act on it:

- until five whole minutes passed since the node first saw its authority, in
  every lifetime (a crash or stop loses the counters: `RESTART`);
- after a change of the closure or its volumes, or after a time without an
  authority. A new authority over the same members keeps the counters;
- a late binding, an exhausted credit or a saturated cell, as in the SN14
  addendum;
- while the wall clock is behind a bucket it already named: requests go to
  that newest bucket, flagged `CLOCK`, and no summary is built;
- after the wall clock stepped, forward or back, by more than 5 s against the
  monotonic clock: the minute it left, those it skipped and the one it landed
  in are flagged `CLOCK`. The step is seen at the next request or summary.
  Smaller steps and drift are taken up once per minute and never leave a
  minute empty.

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **One frontend domain per lifetime**, fresh and random, shared by all
  frontends of the node, with one serial. So nothing is reused and the limit of
  16 domains is never met.
- **Count after admission.** `fsapi` defines a nil `Dispatch` as admission. The
  bucket is that of the moment after it, under the counters' lock.
- **No counter checkpoint.** A graceful restart also starts incomplete;
  CONTINUED is not produced.
- **Kind 20 is opaque in `record`.** `placement/count` keeps its only codec; a
  body it refuses is a rejected summary, not a broken session. `record` bounds
  the body at 16 KiB; the largest valid one has 6,956 bytes.
- **No resend.** A lost summary costs one round and, by its chain gap, the next.
- **An acknowledgement, not a count of quick losses.** Idle sessions expire
  every 30 s in the daemon, often right after a summary, so such losses do not
  tell an A that refuses from one that takes summaries.

## Cost of the counters' lock

Requests wait while a summary is built. At the limit of 262,144 identities
(`BenchmarkAtTheIdentityLimit`, one 2.3 GHz Xeon core, 2026-12-22) the lock was
held for 65-94 ms per summary, which sorted and hashed every identity, and for
12 ms by the first request of the minute that expired them. Now each identity
is hashed when it is charged, because serials arrive in order, and a minute's
identities expire as one map: about 9 us and 3 us. A charge costs about as
much as before (0.12-0.4 us).

## Default path

With `Placement` nil, `PlacementFrontend` returns the given filesystem itself
and nothing is built. Default-visible code is two nil checks at start. Without
the key a node sends neither kind 20 nor 23 (the Authorizer denies both on the
way out) and refuses kind 23. One thing differs from software before W6, and
only when a peer has the key: an incoming kind 20 that keeps every session rule
is dropped instead of closing the session. No other message takes a new path.

## Tests

`internal/normalnode/placement_test.go` (`TestPlacement*`, a fake clock and the
real collector), `placement_exchange_test.go` and `placement_policy_test.go`
there (three nodes over the carrier, one fake clock), `placement_socket_test.go`
(real sockets, an A that stops reading), `internal/daemoncli/placement_test.go` (the key, and
three daemons over sockets), `internal/replication/authz/placement_test.go`, and
`TestFlagMakesTheBucketsWindowsIncomplete` in `internal/placement/count`.

## Not done

In this order; each is a slice of its own:

1. **Transfer path.** Codecs and carrier for the transfer messages (control
   21 and 22) and the frames of record kinds 20 and 21, the image from real
   role state, and `ImportTransfer` at the target.
2. **Handoff controller.** `placement/handoff` with real phase actions: the
   etcd reservation, the gate on frontend admission, the cooperative close,
   install and reopen; resume after a crash at each of its 20 failpoints; the
   fall-through to crash recovery. It needs the replacement of an installed
   authority (R17/R19), which the node still refuses, and view barriers for
   mounted domains (G-08).
3. **Counter checkpoint** (`HFSNPCC`) for CONTINUED after a graceful stop.

Open points:

- **Eligibility sources** for the five unknown facts: source readiness and
  reserve need a report from each host, the partner needs B' capacity, the
  barriers need G-08. The handoff controller also has to end attempts, so that
  the cooldown is measured.
- **A clock that jumped far ahead and was set back** gives no summary until it
  catches up or the node restarts.
- `fuseadapter.Config.Service` takes a `*fsservice.Service`, not the interface,
  so the FUSE adapter cannot be wrapped as it is; `nfsfront` can.

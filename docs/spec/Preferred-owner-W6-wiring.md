# W6 placement wiring (task q15)

> **What:** how the placement counters are wired into `internal/normalnode`,
> off by default, and what of W6 is not wired; part of
> [Preferred owner](Preferred-owner.md). **When:** before changing
> `internal/normalnode/placement.go`, wrapping a frontend of the replicated
> path, or taking the next W6 slice. **Sections:** what runs, what counts,
> when a window is incomplete, decisions, default path, tests, not done.

2026-12-22, slice 1: the counters. Unit tests only; no lab run.

## What runs

`ReplicationConfig.Placement` (nil by default; the daemon sets it only from
`all_origin_placement`) needs the all-origin wiring. Then:

- `Node.PlacementFrontend(volume, view, fs)` wraps the `fsapi.Filesystem` a
  frontend calls. It hands every request on unchanged, returns the
  filesystem's own error, and counts what the filesystem admitted.
- `Node.PlacementSummary(session)` builds this node's canonical
  `PlacementSummary` (control kind 20) for the last five whole minutes, once
  per window, addressed to the installed sequencer. Nothing calls it on a
  timer and nothing sends it yet.

It keeps no file, listener or goroutine. The counting rules are those of
`internal/placement/count`.

`replication-serve` serves no filesystem, so with the key set the daemon has
counters but no request reaches them. The mounted frontend of the replicated
path has to go through `PlacementFrontend` when it is wired.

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
  that newest bucket, flagged `CLOCK`, and no summary is built.

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **One frontend domain per lifetime**, fresh and random, shared by all
  frontends of the node, with one serial. So nothing is reused and the limit of
  16 domains is never met.
- **Count after admission.** `fsapi` defines a nil `Dispatch` as admission. The
  bucket is that of the moment after it, under the counters' lock.
- **No counter checkpoint.** A graceful restart also starts incomplete;
  CONTINUED is not produced.
- **No timer** until there is somebody to send to.

## Default path

With `Placement` nil, `PlacementFrontend` returns the given filesystem itself
and nothing is built. Default-visible code is one nil check at start.

## Tests

`internal/normalnode/placement_test.go` (`TestPlacement*`, a fake clock and the
real collector), `internal/daemoncli/placement_test.go` (the key), and
`TestFlagMakesTheBucketsWindowsIncomplete` in `internal/placement/count`.

## Not done

In this order; each is a slice of its own:

1. **Summary exchange and collector.** Carry control kind 20 on the session
   (record codec, transport class, authorizer, `SessionCarrier`), without
   closing the session of a peer that does not know it; a minute loop with a
   bounded shutdown; A's collector per install, with current launches; rounds
   visible to the operator. No decision is taken.
2. **Policy.** Feed complete rounds to `placement/policy`; eligibility from
   real readiness and capacity; tenure and cooldown that survive a restart, or
   a full wait after one. Reports a proposal only.
3. **Transfer path.** Codecs and carrier for the transfer messages (control
   21 and 22) and the frames of record kinds 20 and 21, the image from real
   role state, and `ImportTransfer` at the target.
4. **Handoff controller.** `placement/handoff` with real phase actions: the
   etcd reservation, the gate on frontend admission, the cooperative close,
   install and reopen; resume after a crash at each of its 20 failpoints; the
   fall-through to crash recovery. It needs the replacement of an installed
   authority (R17/R19), which the node still refuses, and view barriers for
   mounted domains (G-08).
5. **Counter checkpoint** (`HFSNPCC`) for CONTINUED after a graceful stop.

Open points of slice 1:

- **Cost.** A summary sorts and hashes every identity of its window while
  requests wait for the counters' lock, and the first request of a minute
  drops old identities. Not measured near the 262,144 limit; measure or
  shorten the lock before slice 1 of the list starts its timer.
- **A wall clock that steps forward** leaves empty buckets that look like no
  demand. The collector sees it only while the clock is still wrong. A clock
  that jumped far ahead and was set back gives no summary until it catches up
  or the node restarts.
- `fuseadapter.Config.Service` takes a `*fsservice.Service`, not the interface,
  so the FUSE adapter cannot be wrapped as it is; `nfsfront` can.

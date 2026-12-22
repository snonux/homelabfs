# W3 daemon retention GC (task 105)

> **Summary (not normative; the text below decides).** What: the loop in
> `internal/normalnode` that trims a node's own origin stream, off by default
> and not reachable from any configuration key; part of
> [Checkpoints](Checkpoints.md) (retention, E4, E5). When: before changing
> `internal/normalnode/retention.go`, `retention.GrantFor`,
> `delivery.Sender.Maintain`, `segment.PublishOriginFile` or
> `segment.OriginSource.Reopen`, or before wiring the loop into the daemon.
> Sections: one pass, files a trim writes, what retains, decisions,
> failures, default path, tests, not done.

2026-12-22. First slice of W3 (recovery split), changed after durability review
round 1 (`REVIEW-105.md`, B1-B4). It has only run in unit tests with fake
evidence: no lab run, and no daemon command starts it.

## One pass

`ReplicationConfig.Retention` (nil by default) needs `Enabled` and
`Delivery`, and the delivery loop must hold the same stream. The loop shares
that `OriginSource`; nobody may open a second one. Every `Interval` (default
one minute) it:

1. reads the installed authority and its install generation, and takes a fresh
   all-category lease (`RetentionLeaser`). The lease carries the evidence
   gathered under it;
2. verifies the exact closure checkpoint object with `closure.VerifyObject`
   (RC22) against that authority;
3. enters `Sender.Maintain`, which excludes delivery passes, and gets the
   `delivery.Input` that the passes themselves derive from;
4. requires a current launch of every other node of R(v), and that the
   checkpoint names the frame really held at its cut;
5. runs `retention.Calculate`, and `retention.GrantFor` turns the report into
   the eleven E4 floors and the highest sequence that may go: never beyond a
   floor, the safety window, the checkpoint cut or its contiguous archive;
6. has the lease holder verify the archived bytes (`VerifyArchive`);
7. inside `Exclusive` (no other append) runs `retention.Trim` (RC20), then
   `OriginSource.Reopen` if the trim changed anything; the sender rescans from
   the new base.

Trim appends a `SourceRelease` frame and unlinks only once every replica's
durable checkpoint reaches that frame. So the first pass that finds a
releasable prefix normally ends `ErrNotDischarged` and a later one unlinks.
The generation is checked again after the release frame and before the anchor
and the first unlink: a reinstalled authority refuses the pass.

## Files a trim writes

A trim never writes a file in place in the stream directory. The release
frame, the seal of an instance that this frame rolls, and the anchor are each
written to `<Spool>/tmp-<lease uuid>-release` or `-anchor`, synced, renamed into
the stream directory under their usual name without replacing, and made durable
by syncing the stream directory and then the spool
(`segment.PublishOriginFile`, the RC21 install's order). `Spool` is an existing
private directory on the stream's backend, outside every stream directory. This
replaces the RC20 decision "Anchor writes" (written in place).

- **Names and opener acceptance do not change** in the stream directory. The
  opener still refuses `tmp-*` there, and an empty, short or damaged anchor,
  seal or frame is still `ErrCorrupt`: nothing repairs or ignores one.
- Before the rename a failure (full disk, short write, failed sync) leaves the
  stream directory unchanged (`segment.ErrNotPublished`): the source stays
  usable, the spool file is removed when possible and the pass is retried.
- From the rename on, the name holds its complete bytes. A failure there
  poisons the source for the release frame, or is settled by the reopen for
  the anchor. Before unlinking under an anchor it did not write, a trim syncs
  the spool again.
- A crash leaves at most one spool file per publication; nothing reads it.
- The rename must be one atomic step that later synced changes of the stream
  directory cannot overtake. ZFS orders them so; the simulator models it.
- The creator's own appends still write in place, so a crash there can leave a
  torn tail, which R17 releases. That is unchanged.

## What retains

Each of these keeps every byte, is reported and is retried: no installed
authority; no lease; a checkpoint that does not verify; a stream it does not
list; another frame at its cut; a replica of R(v) without a known launch; an
offline or lagging replica; any `PinCategories` category, or Checkpoint,
Membership or Replica (removed replicas), not surveyed; a pin or recovery hold;
an unresolved grant or an open transaction in the checkpoint; an archive that
starts after the first retained frame, or does not verify; a stream that
already holds 4096 anchors (`retention.ErrAnchors`, before the release frame).

"Current launch" means the launch the delivery loop was given. If a replica
relaunches before `SetDeliveryReplicas`, the old launch's evidence still
counts; the old launch must have discharged the release frame. A relaunch
after that check and before the unlink is not noticed: such a replica needs
the archive or a resync, as it would a moment later.

An offline replica therefore holds the journal without bound. That is the
INCREMENTAL rule; the escape (BASELINE_REQUIRED) comes with resync.

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **No configuration key.** `replication-serve` has no delivery loop, rolling
  origin journal, checkpoint producer or lease holder yet, so a key could only
  refuse. R21 delivery set the same precedent.
- **Every replica is INCREMENTAL**, also under a BASELINE_REQUIRED policy.
- **Any unresolved grant or open transaction blocks the whole stream**, until
  the frames each one needs are derived.
- **No age window.** Instance files carry no time; only `WindowFrames` applies.
- **Own current stream only.** Copy trims are refused, and so is a stream of
  another origin journal than `RetentionOptions.Journal`, which must match
  `RoleConfig.Journal` when role state is on. Without role state the node has
  no second source for that ID and relies on the caller's value.
- **Deviation from E1.** E1 wants the baseline to archive frames 1..N. The loop
  checks the manifest's archive from the first retained frame only (lower ones
  went under an earlier release) and leaves the rest of the chain to
  `VerifyArchive`. The frames left of a partly unlinked instance lie below that
  first frame, so only `VerifyArchive` covers them.
- **A lease must not expire while held.** `RetentionLease` has no expiry or
  loss signal, and the lease is taken before `Maintain` waits for a delivery
  pass. A holder whose lease can lapse must not implement it as it is.
- **`Exclusive` is mandatory.** The release frame takes the next sequence of
  the stream, which an unaware appender would also take.
- **The archive check sits with the lease holder**, which knows where the
  archives are; the loop never assumes that a listed archive is readable.

## Failures

- `Close` stops a trim between two steps, never inside a write. A trim cut by
  `Close`, a failed step or a crash is finished by a later pass or the next
  lifetime, under a fresh lease and all floors (`OriginSource.Remnant` names
  the partly unlinked instance).
- The seal of a partly unlinked instance counts against the instance bound, so
  an append can be refused with `ErrLimit` until the trim is finished, but it
  never pushes the stream past what the opener accepts.
- `Reopen` verifies every retained byte and requires an unchanged tail. If it
  fails (one failed sync is enough), or the release frame's write is
  uncertain, the source refuses all further appends and the loop stops
  (`RetentionObservation.Stopped`). The files still open: a restart goes on.
- `Close` waits for a reopen in progress. A canceled one would poison a sound
  source.
- Delivery waits during a trim; a pass may hit its deadline once and is
  retried. This replaces the RC20 note that a trim needs a new sender: with
  `Maintain`, sessions and reported checkpoints stay.

## Default path

With `Retention` nil nothing is built, `Node.RetentionObservation` reports
false and no goroutine starts. `Retention` without `Enabled`, or without a
delivery loop holding the stream, refuses the start. `internal/daemoncli` is
unchanged. Default-visible code: a boolean and the anchor bound set when an
`OriginSource` is opened, `Append` calling the same write through a parameter,
the remnant's seal counted before a roll, and `Sender.derive` split in two
(`input`, then `Derive`).

## Tests

- `internal/normalnode/retention_test.go`: `TestRetention*`, with real
  journals, senders and receivers and a fake lease holder.
- `internal/normalnode/retention_fault_test.go`: one failed step and one `Close`
  at every step of a trim and its reopen, live and with a crash; the anchor and
  instance bounds; each guard on its own.
- `internal/retention/trim_fault_test.go`: the same for `Trim` alone, for three
  data-loss modes. `TestTrimCrashAtEveryBoundary` crashes at every step.
- `internal/retention/grant_test.go`: `TestGrantFor*`.
- `internal/journal/segment/origin_source_reopen_test.go`:
  `TestOriginSourceReopen`.

## Not done

1. Checkpoint producer in the daemon: publish closure checkpoints with
   archives, survey the categories and hold the E4 lease. The generation check
   is before the first unlink only, so `Replication.Install` and transitions
   must take that lease too; today an `Install` during the unlinks succeeds.
2. `replication-serve` wiring: rolling origin journals, the delivery loop, the
   append exclusion, earlier-lifetime streams and copy trims, an off-by-default
   key and an admin observation.
3. Resync: the R15 receiver in the daemon, a StageRequest/StageChunk transport,
   the `AdvanceResync` driver and the `ReplicaPolicy` chain with its floors.
4. `fsservice` bootstrap from an installed baseline plus suffix.
5. A replica floor in the v1 local trim (`internal/fsservice/trim.go`).
6. Retiring old reclaim intents, superseded stages and spool files.
7. Anchor compaction: after 4096 releases a stream is never trimmed again.
   `InstallResync` does not check that bound, nor the instance bound for its
   short seal, before it writes.
8. Room for the release frame. A stream with every instance in use and the last
   one full cannot take it, so it is never trimmed (`ErrLimit` every pass).
9. A `Receiver` on the same own stream keeps an `OriginCursor`
   (`receiver/own.go`) that a trim can leave below the new base; its `Flush`
   would then fail (from reading, not run).
10. No category names this node's latest receiver checkpoints and
    `ReplicaPolicy` frames; whether they may go with a released prefix is open.

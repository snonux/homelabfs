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
rounds 1 and 2 (`REVIEW-105.md`, B1-B4; `REVIEW-105-2.md`, B5, M1-M5). It has only run in unit tests with fake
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
written to `origin-spool-v3/tmp-<lease uuid>-release` or `-anchor`, synced and
renamed into the stream directory under their usual name without replacing.
Then the stream directory and the spool are both synced
(`segment.PublishOriginFile`). This replaces the RC20 decision "Anchor writes"
(written in place).

- **One fixed spool.** `segment.OriginSpool` (`origin-spool-v3/`) lies beside
  `origin-v3/` and `replica-v3/`, is created by the first publication and is
  not configurable, so it cannot lie inside a stream. Its own name is synced
  before each publication.
- **Every open syncs both.** A rename across directories is durable only once
  both parents are synced; until then a crash may undo it, also after a process
  restart that shows the file. So `OpenRollingOriginSource`, and with it every
  reopen, syncs the stream directory and the spool before it exposes a frame,
  seal or anchor. It fails if either sync fails; a missing spool means that
  nothing was ever renamed. This holds in every lifetime, with `Retention` nil
  too, and before delivery starts, since delivery gets an opened source. No
  ordering property of ZFS is relied on.
- **RC21 amended.** The install-time seal and anchor of a resync
  (`InstallResync`) use this spool instead of the stage directory, which an
  opener cannot know. They had the same gap. A replica copy opens by the same
  code and shares the node's spool; temp names are fresh UUIDs.
- **Names and opener acceptance do not change** in the stream directory. The
  opener still refuses `tmp-*` there, and an empty, short or damaged anchor,
  seal or frame is still `ErrCorrupt`: nothing repairs or ignores one.
- Before the rename a failure (full disk, short write, failed sync) leaves that
  name absent (`segment.ErrNotPublished`): the source stays usable, the spool
  file is removed when possible and the pass is retried. If only the release
  frame failed, the instance it rolled may already be sealed.
- From the rename on, the name holds its complete bytes. A failure there, also
  a rename whose outcome is unknown, poisons the source for the release frame,
  or is settled by the reopen for the anchor. An existing file that differs is
  `ErrCorrupt` and never replaced.
- A crash leaves at most one spool file per publication; nothing reads it, and
  the loop removes a trim's ([W3 cleanup](Checkpoints-W3-cleanup.md)).
- `InspectOriginSource` stays read-only and syncs nothing. What it reports is
  not yet durable evidence, for in-place appends as before.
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
  (`RetentionObservation.Stopped`). The files still open: a restart goes on
  once it has synced the stream directory and the spool. Until then a frame
  seen in the directory may still vanish in a crash, so nothing delivers it
  earlier; if that sync fails, the source does not open.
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
`OriginSource` is opened, one attempt to sync `origin-spool-v3/` per open (it
does not exist unless something was published), `Append` calling the same write through a parameter,
the remnant's seal counted before a roll, and `Sender.derive` split in two
(`input`, then `Derive`).

## Tests

- `internal/normalnode/retention_test.go`: `TestRetention*`, with real
  journals, senders and receivers and a fake lease holder.
- `internal/normalnode/retention_fault_test.go`: one failed step and one `Close`
  at every step of a trim and its reopen, live and with a crash; the anchor and
  instance bounds; each guard on its own.
- `internal/retention/trim_fault_test.go`: the same for `Trim` alone, for three
  data-loss modes; `TestTrimExposedFilesSurviveCrash` (a restart at every step,
  then a crash) and `TestTrimRenameWithUnknownOutcome`. `TestTrimCrashAtEveryBoundary` crashes at every step.
- `TestRetentionDeliveredReleaseSurvivesCrash` (normalnode): B5 end to end, the
  second lifetime without retention.
  `TestInstallResyncExposedFilesSurviveCrash` and
  `origin_source_publish_test.go` (segment): resync, spool and refusals.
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
6. Retiring superseded stages and the spool files of resync installs. Old
   reclaim intents and a trim's own spool files are done:
   [W3 cleanup](Checkpoints-W3-cleanup.md).
7. Anchor compaction: done in task ib5 ([rules](Checkpoints-W3-cleanup.md#anchor-compaction)).
   `InstallResync` now checks its bounds before it writes (W3 cleanup).
8. Room for receiver checkpoints when several own streams are full at once.
   Room for the release frame is done (W3 cleanup).
9. Done: a `Receiver` on a trimmed own stream (W3 cleanup).
10. No category names this node's latest receiver checkpoints and
    `ReplicaPolicy` frames; whether they may go with a released prefix is open.

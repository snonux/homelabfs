# W3 daemon retention GC (task 105)

> **Summary (not normative; the text below decides).** What: the loop in
> `internal/normalnode` that trims a node's own origin stream, off by default
> and not reachable from any configuration key; part of
> [Checkpoints](Checkpoints.md) (retention, E4, E5). When: before changing
> `internal/normalnode/retention.go`, `retention.GrantFor`,
> `delivery.Sender.Maintain` or `segment.OriginSource.Reopen`, or before wiring
> the loop into the daemon. Sections: one pass, what retains, decisions,
> failures, default path, tests, not done.

2026-12-22. First slice of W3 (recovery split). It has only run in unit tests
with fake evidence: no lab run, no daemon command starts it, and it needs an
independent durability review before anything does.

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
   `OriginSource.Reopen`; the sender rescans from the new base.

Trim appends a `SourceRelease` frame and unlinks only once every replica's
durable checkpoint reaches that frame. So the first pass that finds a
releasable prefix normally ends `ErrNotDischarged` and a later one unlinks.
The generation is checked again after the release frame and before the anchor
and the first unlink: a reinstalled authority refuses the pass.

## What retains

Each of these keeps every byte, is reported and is retried: no installed
authority; no lease; a checkpoint that does not verify; a stream it does not
list; another frame at its cut; a replica of R(v) without a known launch; an
offline or lagging replica; any `PinCategories` category, or Checkpoint,
Membership or Replica (removed replicas), not surveyed; a pin or recovery hold;
an unresolved grant or an open transaction in the checkpoint; an archive that
starts after the first retained frame, or does not verify.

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
- **Own stream only.** Copy trims and earlier-lifetime streams are refused.
- **`Exclusive` is mandatory.** The release frame takes the next sequence of
  the stream, which an unaware appender would also take.
- **The archive check sits with the lease holder**, which knows where the
  archives are; the loop never assumes that a listed archive is readable.

## Failures

- A trim cut by a crash or by `Close` is finished by a later pass or the next
  lifetime, under a fresh lease and all floors (`OriginSource.Remnant` names
  the partly unlinked instance).
- `Reopen` verifies every retained byte and requires an unchanged tail. If it
  fails, the source refuses all further appends and the loop stops
  (`RetentionObservation.Stopped`). A restart decides from the files.
- `Close` waits for a reopen in progress. A canceled one would poison a sound
  source.
- Delivery waits during a trim; a pass may hit its deadline once and is
  retried. This replaces the RC20 note that a trim needs a new sender: with
  `Maintain`, sessions and reported checkpoints stay.

## Default path

With `Retention` nil nothing is built, `Node.RetentionObservation` reports
false and no goroutine starts. `Retention` without `Enabled`, or without a
delivery loop holding the stream, refuses the start. `internal/daemoncli` is
unchanged. Default-visible code is one boolean set when an `OriginSource` is
opened, and `Sender.derive` split in two (`input`, then `Derive`).

## Tests

- `internal/normalnode/retention_test.go`: `TestRetention*`, with real
  journals, senders and receivers and a fake lease holder.
- `internal/retention/grant_test.go`: `TestGrantFor*`.
- `internal/journal/segment/origin_source_reopen_test.go`:
  `TestOriginSourceReopen`.

## Not done

1. Checkpoint producer in the daemon: publish closure checkpoints with
   archives, survey the categories and hold the E4 lease.
2. `replication-serve` wiring: rolling origin journals, the delivery loop, the
   append exclusion, earlier-lifetime streams and copy trims, an off-by-default
   key and an admin observation.
3. Resync: the R15 receiver in the daemon, a StageRequest/StageChunk transport,
   the `AdvanceResync` driver and the `ReplicaPolicy` chain with its floors.
4. `fsservice` bootstrap from an installed baseline plus suffix.
5. A replica floor in the v1 local trim (`internal/fsservice/trim.go`).
6. Retiring old reclaim intents, superseded stages and temporary files.

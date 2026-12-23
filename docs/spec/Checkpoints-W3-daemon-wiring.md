# W3 retention wiring in replication-serve (task gb5)

> **Summary (not normative; the text below decides).** What: the key
> `all_origin_retention` (off by default): rolling journals, delivery between
> all nodes, copies, trims of every stream a node holds, and what the admin
> socket shows. **The key delivers and keeps copies; it deletes nothing**,
> because no daemon has a lease holder. When: before changing
> `internal/normalnode/catchup*.go`, `shared_journals.go`, `earlier_streams.go`,
> `retention_streams.go` or `internal/daemoncli/retentionserve.go`, or before
> giving the daemon a lease holder. Sections: what the key does, one writer,
> earlier streams, transport, a round, trims, observation, refused until,
> limits, operation, default path, tests, not done.

2026-12-23. Slice 3 of W3, after the
[retention GC](Checkpoints-W3-daemon-retention.md), its
[cleanup](Checkpoints-W3-cleanup.md) and the
[producer](Checkpoints-W3-producer.md). Unit and loopback tests only: no lab
run. Plan: [gb5 plan](../design/Retention-wiring-gb5-plan.md).

## What the key does

`all_origin_retention` needs `all_origin_promises` and `all_origin_admin`. The
node then

- writes its own stream as a rolling journal (`SharedJournals`);
- opens sessions with every admitted node, not only with those it depends on;
- sends its own streams, those of earlier lifetimes included, to every replica;
- on a node of R(v), holds a copy of every other node's stream and writes
  receiver checkpoints into its own stream;
- answers `replication-lag` on the admin socket.

## One writer of the own stream

`SharedJournals` keeps one open source per own stream and lifetime. Roles,
receiver checkpoints, snapshot records and release frames all append under
`SharedJournal.Exclusive`, and each reads its next position inside it. A source
that failed stays refused until the daemon restarts, also after a re-install.
Nobody else may open one of these streams for writing.

## Earlier streams

Each lifetime writes a new journal, so after a restart the last one is an
earlier stream. They are found by directory and then **opened**: the open syncs
the stream directory and the spool, and only then may anyone act on what they
show (review 105-3, P2). A stream that does not open, a foreign name or more
than 64 nonempty earlier journals is reported. Those that open are delivered;
**nothing is trimmed** while one is unknown, since it may hold what forbids it.

## Transport

- **Frames** go on one bulk connection per direction, dialed by the creator on
  the live session. Only the creator sends its stream; a copy is not forwarded.
  A frame of another session, launch or creator ends the connection.
- **PROGRESS** goes on control: the exact checkpoint frame from the replica's
  own stream, once durable, to every READY session. The trim of a copy needs
  every replica's, not only the creator's.
- **No frame is acknowledged alone.** A gap ends the bulk connection and the
  creator starts again behind the last checkpoint it knows. Without one it
  starts at frame 1, so frames can arrive twice.
- **A frame below the base of a trimmed copy** cannot be compared any more. The
  receiver refuses it by name (`receiver.ErrReleased`), nothing changes, and the
  connection goes on to the frames the copy needs.
- **A copy that takes nothing more** (conflict, limit, failed disk) does not hold
  up the creator's other streams. Its frames stay owed.
- Bulk reads never run on the carrier's worker. A PROGRESS does, and only updates
  a table.

## A round

The catch-up service runs one round per install: the receiver, the delivery loop
and the trims. An install ends the round before it builds the next, so no two
receivers have one copy open. A replica whose lifetime is not known yet is not
guessed: nothing is sent to it, and every trim waits.

A checkpoint is written only for frames that are synced. A failed sync in a copy
ends that copy until the next install.

## Trims

With `CatchUpOptions.Retention`, which only tests set, one goroutine makes a
pass over each stream, each under a lease of its own: earlier streams, copies,
then the current own stream. The rules of the
[retention GC](Checkpoints-W3-daemon-retention.md) hold for all of them. The
release frame always goes into the current own stream.

- **An earlier own stream** is trimmed like the current one, own-stream evidence
  included.
- **A copy** also keeps the frame that this node's own durable checkpoint of it
  names, and all after it: without that frame the next lifetime reads the copy
  as LOST. It needs a checkpoint of this lifetime, and one from every other
  replica. The archive may end behind the copy's tail: a copy can lag, and
  nobody owes it trailing checkpoint frames.
- **Order of locks:** the sender (`Maintain`), the own stream (`Exclusive`), the
  receiver. A trim holds them until its reopen has ended.
- **A failed reopen** of a copy ends that copy only. A failed own stream stops
  every trim until the restart.
- **A cut trim of an earlier lifetime** is finished by the next one. When the
  last instance has lost its frames, the anchor's release is read from the
  earlier own stream (`TrimConfig.OtherRelease`). It must name exactly that
  stream and end, otherwise nothing is unlinked.
- **An earlier journal that is not known** refuses all trims.
- `ReserveRelease` starts with the trims, never without them: room that no trim
  frees would only stop the stream earlier.

## Observation

`replication-lag` carries `retention` with the key:

| Field | Meaning |
|---|---|
| `refused` | why no stream at all is trimmed: no lease holder, limits too small for the reserve, an unknown earlier journal, a failed own stream |
| `checkpoints_blocked` | copies whose checkpoint waits for the own stream to roll ("Limits") |
| `streams` | per stream: passes, trims, `through`, and of the last pass what blocked it, which replicas lack the release frame, and the error |
| `omitted` | streams left out |

To fit one 16 KiB frame a reply has at most 20 lag entries and 6 streams. Those
that need attention come first and `omitted` counts the rest.

## Refused until

A daemon must not get a lease holder before all of these are done:

1. **The survey and a real `RetentionLeaser`** (producer, "Not done" 1). It must
   read `snapshotServe.Pins`.
2. **The producer** (producer, "Not done" 2, 3, 7 and 10): no daemon publishes a
   checkpoint, and none reaches the other creators.
3. **hc5**: limits with many journals.
4. **qb5**: own-stream evidence that never moves
   ([retention GC](Checkpoints-W3-daemon-retention.md#own-stream-evidence)).
5. **Denials of A that reach the origin**, and refused messages sent again (ib5
   slice 2, W3 cleanup).
6. **The checkpoint budget**, next section.

## Limits

1. **A node that mostly receives stops writing checkpoints.** Checkpoints may
   take 1/8 of an own instance (R15). At the default limits these are 512, at up
   to one per second and stream: under steady writes elsewhere they last less
   than nine minutes. The own stream then rolls only by the node's own writes. If
   there are none, its copies go on but no checkpoint covers the new frames
   until the next lifetime, so the creators never converge and could trim
   nothing. No data is lost; the reply shows `checkpoints_blocked`.
2. **64 earlier journals.** An earlier journal goes only when it is trimmed, so
   without a lease holder the 65th restart leaves one unknown. The order is by
   UUID, not by age. That journal is then not delivered, and trims are refused
   (hc5).
3. An earlier stream keeps its own-stream evidence for good, since nothing
   appends to it any more (qb5).
4. **Snapshot records stay.** From the first record of kind 24 to 26 on, the own
   stream keeps everything: the record book may have failed to save what only
   the stream holds.
5. A trim holds the own stream, and for a copy the receiver, until the reopen
   has read every retained byte. Writes wait meanwhile.
6. A peer that takes nothing can hold up a delivery pass or a PROGRESS for 10 s.
7. Streams of earlier epochs or configurations are not delivered. A torn earlier
   journal waits for the restart driver.
8. One volume per authority; more are refused.
9. A copy that lost frames, where this node's checkpoint of it is gone too, opens
   as short and not as LOST.

## Operation

Set the key on every node or on none, and restart them together. A node without
it neither takes frames nor sends PROGRESS, so the others stay BEHIND. A restart
needs a new authority, as before. Copies and rolling journals need disk space
that nothing gives back yet. Turning the key off leaves all files. The copies
are then not used; a daemon that goes back to no key was not tested.

## Default path

Without the key: `SegmentJournals`, 16 connections, no service, no goroutine, no
bulk connection, no `origin-reclaim-v3/` and `replication-lag` denied, as before.
Default-visible code: roles append through a handle that takes a lock when the
source is shared; the receiver's named refusal below an anchor; two optional JSON
fields that are absent.

## Tests

- `normalnode/shared_journals_test.go`, `earlier_streams_test.go`,
  `catchup_transport_test.go`: slices 1 to 3 of the plan.
- `normalnode/catchup_test.go`: three nodes; one failed step at every point of a
  checkpoint, with a crash.
- `normalnode/retention_streams_test.go`: `TestTrimEachKind`;
  `TestTrimFailedStepEachKind`, one failed step at every point of a trim of each
  kind, live and with a crash, then the next lifetime; the service's own loop;
  the refusals.
- `retention/trim_other_test.go`, `receiver/trim_test.go`: the parts alone.
- `daemoncli/retentionserve_test.go`: three daemons over loopback converge,
  restart and catch up; the key alone keeps every file.

## Not done

The list under "Refused until" and the limits above; then a lab run.

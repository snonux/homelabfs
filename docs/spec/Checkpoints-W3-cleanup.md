# W3 bounds and cleanup (task ib5)

Part of [W3 daemon retention](Checkpoints-W3-daemon-retention.md), first slice,
2026-12-22: what keeps a trimmed stream inside its bounds, and what is removed
after a trim. Off by default with the rest of retention. Unit tests only: no
lab run, no daemon command starts it.

## Room for the release frame

A trim must append a `SourceRelease` before it frees anything. A stream with
every instance full could not take it and was never trimmed again.

- `OriginSource.ReserveRelease` makes ordinary appends (`Append`) refuse with
  `ErrLimit` once the last instance would have no room left for 16 release
  frames of 1024 bytes. If an instance holds fewer frames than that, the whole
  last instance is kept. Only `AppendSpooled`, the trim's own writer, may use
  the room. `ErrLimit` does not poison the source; appends go on after the next
  trim that frees an instance.
- `startRetention` turns it on for the trimmed stream. It lasts for that
  lifetime, across `Reopen`. A source of one instance refuses the start.
- **At most one undischarged release.** Trim appends no release frame while
  the newest one of the stream, whatever prefix or checkpoint it names, is
  undischarged; it reports `ErrNotDischarged` for that frame. A replica that
  misses it would miss a later one too, so nothing is delayed. Without this a
  replica that is away would cost one frame per new checkpoint.

What this does not cover:

- A stream that was already completely full when retention was turned on. It
  needs a higher instance bound, up to the hard maximum of 1024.
- A lease holder that names a new checkpoint in every pass: each release is
  discharged and then not reused, so nothing is trimmed and, in a full stream,
  the 16 frames run out. The holder must keep a checkpoint for two passes
  (stated at `RetentionLease`; task fb5).
- Receiver checkpoints are ordinary appends. If the own streams of several
  nodes reach the reserve at once, none can write the checkpoint that would
  discharge another's release, and all stay full. Before the reserve they did
  too. A second, bounded reserve for checkpoints is open.

## Resync install at the bounds

`InstallResync` returns `ErrLimit` before it writes when the copy already holds
the maximum number of anchors, or when its short seal would be one seal more
than the opener accepts. The copy stays usable and opens as before. Until
anchors can be compacted, such a copy cannot be resynced in place.

## Receiver on a trimmed own stream

A cursor below the base of its source returns `segment.ErrReleased`; it no
longer reads a missing file or a lower run. `Receiver` then goes on from the new
base. The frames it skips are other writers' frames. Its own checkpoints are
scanned right after they are appended, and one that was not is still pending,
so nothing is overstated. A `Flush` that reads while a trim is unlinking can still
fail once, unless `Exclusive` also excludes the receiver, which it must for the
receiver's appends anyway.

## What is removed, and when

The loop cleans up at the start of a pass, before any trim of that pass: once
per lifetime, after each pass that called `Trim`, and after a failed cleanup.

| Files | Removed when | Kept |
|---|---|---|
| `reclaim-<lease>` intents | nothing is left below the authoritative RELEASE anchor, and the intent's release frame is older than that anchor's | the intents of the current anchor's release; torn, renamed or foreign files; intents of another stream or origin journal |
| `origin-spool-v3/tmp-<lease>-release` and `-anchor` | always: every earlier trim is settled, because the source was opened or reopened after it | every other name, so also the files of a resync install, which may be running |

- An intent is evidence and never permission, and nothing reads one to decide.
  Removing one changes no trim.
- An intent that could not be written whole is removed at once, best effort:
  its trim stopped before the anchor. So a full disk does not pile them up. A
  crash can leave a torn one, which stays.
- A cleanup failure is reported in `RetentionObservation.Cleanup.Err`, never in
  `Err`, and does not hold up the trim. A file that cannot be read stays and
  does not hold up the others.
- `RetentionOptions.Intents` must be able to list the directory
  (`segment.Backend`). Otherwise every intent is kept and `Cleanup.Err` says so.
- One trimmer per backend: a second loop on the same spool could lose a file
  in use. `RetentionOptions` states it. Copy trims, when added, must run on the
  same goroutine.

## Default path

With `Retention` nil nothing calls `ReserveRelease` or the cleanup. Every append
then checks one boolean more, and a cursor compares its position with the base,
which is 1 without an anchor.

## Not done

1. Superseded resync stages (`replica-gated-v3/.../<D>/`) and the spool files
   of crashed resync installs.
2. Anchor compaction: a stream still stops being trimmed after 4096 anchors.
3. A replica floor in the v1 local trim: one more `storage.FloorHolder`. It
   needs a mapping from v1 journal frames to replicated v3 frames, which does
   not exist yet.
4. The reserve for receiver checkpoints (above).

# Runbook: a volume that is full of its own history, and the trim key

> **What:** operator page (task rc5) for the key `trim`. **When:** a volume
> answers `No space left on device` although its dataset and its own budget have
> room; before you set or remove `trim`; when a trimmed volume does not start.
> **Sections:** Is trim allowed here; How to recognise a full history; Look first;
> Switch it on; If it stays full; No room in the dataset; Switch it off again; What
> not to do; Refusals. This summary is not normative; the text below decides.

Without `trim` a volume keeps every change it ever made in its journal. The
journal has limits, and nothing makes room again: deleting files adds to it. A
volume served over NFS took 14,333 one-byte writes, or creates and removes of 2,867
empty files ([where that comes from](NFS11-result.md)). With `trim` the journal
drops what a checkpoint holds.

In the messages below `N` stands for a number, `UUID` for an ID, `DIR` for your
directory and `SEGMENT` for a journal file.

## Is trim allowed here

Only on disposable lab and canary volumes, and only when every gate in
[When Trim may go on](spec/Durability/03-reuse-trim-performance.md#redo-of-a-torn-block-storage-step-s6b-task-m65-2026-12-19)
is met. **On 2026-12-26 not every gate is met, so do not set the key yet.** The power-cut window
with this key through the daemon has passed on the lab, and the undo of half a frame on a full
dataset in a VM; open are the other conditions of that window's review
([section 9 of the run sheet](lab/Power-cut-trim-window.md#9-result-r6-of-2026-12-25)).
Know these three things first:

- **The disk must honour flushes.** bhyve's NVMe disk does not; `virtio-blk` does
  ([Power-cut.md](lab/Power-cut.md), section 5.1). On a disk that leaves out a sync, a local
  test twice served wrong content after a power cut without an error, and a trimmed volume has
  no full journal to be rebuilt from.
- **Half a frame** after a kill or a power cut is repaired as on any other volume,
  with `volume-repair-tail`. Read
  [A trimmed volume](NFS-guest-path.md#a-trimmed-volume) there.
- **No way back.** After the first trim only this version or a later one opens the
  volume, and only with the workspace that `volume_dir/workspaces/REUSE` names.

## How to recognise a full history

- Programs get `No space left on device` when they create or write. Reading works.
  Deleting works for a while longer, then it is refused too.
- `zfs list` shows room in the dataset, and the files are smaller than the
  volume's budget (`nfs_logical_bytes`).
- With `"metrics": true` in the configuration, `homelabfs status --config FILE`
  has a `history`. `first_limit` names the limit that ends first, here
  `"first_limit":"frames"`; over NFS it is usually `operations`. Its line:

```text
{"name":"frames","use":N,"growth_limit":N,"limit":N}
```

| `use` of that line | Meaning |
|---|---|
| well below `growth_limit` | The history is not full. Look at the dataset and the budget instead |
| close to `growth_limit` | Full for creates and writes. Deleting still works. **Act now**, before anybody deletes much |
| above `growth_limit` | Deletes have used the reserve as well. It may stay full, see [below](#if-it-stays-full) |

Without `metrics` nothing shows it before the first refusal. A start gives back what
open files had reserved, so `use` can be a little lower after one.

## Look first

This changes no file's contents and drops nothing.

1. Stop deleting and writing on the volume.
2. If `metrics` is off: stop the service, set `"metrics": true`, leave `trim` out,
   start it.
3. Read the `history` line as above and write the numbers down.
4. Look at `zfs list -o name,used,avail DATASET` and `zpool status`. The first start
   with `trim` builds a new workspace: a copy of all files and an index. The dataset
   needs that much room. The pool must have no errors.
5. Stop the service cleanly and take a snapshot of the dataset while it is stopped.
   In the lab read [Lab replication](Lab-replication.md) first: other jobs own
   snapshots there. Know what it is worth before you need it:

**Going back to that snapshot discards every write acknowledged since it was taken,
perhaps weeks of them. `zfs rollback -r` also destroys every newer snapshot, those of
other jobs too.** The way that keeps the writes:

- Keep the volume directory as it is. A trimmed volume that does not start has most
  often lost nothing: look its message up under [Refusals](#refusals).
- Half a frame at the end is cut with
  [`volume-repair-tail`](NFS-guest-path.md#half-a-frame-at-the-end-of-the-journal),
  which loses nothing acknowledged.
- To look at the old state, clone the snapshot (`zfs clone SNAPSHOT NEW-DATASET`) and
  never roll back. The clone is the same volume at an older time: use the whole volume
  directory of it, mix nothing with the current one, and never serve both.

## Switch it on

1. The service is stopped. Set `"trim": true`. `all_origin` must be off.
2. Start it. The ready line has `"trim":true`, and the log says how full it is:

```text
fsservice: start: history used: Apply.MaxFrames N, journal bytes N, Storage.Limits.Operations N, Segment.Recovery.Limits.Segments N
```

3. If the log also has a line with `a trim may never come`, go to
   [If it stays full](#if-it-stays-full).
4. Try to create a file. Over NFS it often works at once, because the start itself
   gave room back. If it is refused, make up to 100 changes that need no new room: set
   the mode of the mount's top directory to the mode it already has, again and again.
   Each one counts, and the checkpoints they cause make the room.
5. Try to create a file. If it works, the volume is free again and stays so while
   `trim` is on. `use` in the status falls.
6. If the changes are refused as well, stop and go on with the next section.

## If it stays full

This is a case of `serve` and `mount`, whose limits are smaller. A volume with the
limits of `nfs-serve` that removes had filled did not log the line below, and was free
again within 100 changes (step 4 above). The start says:

```text
fsservice: start: Storage.Trim: Apply.MaxFrames is N; N are used: the history is full or nearly so, and a trim may never come. To free it, start with N or more and keep that until a start logs at most N of them used; with the old value before that the volume may not start
```

Another limit can stand in the place of `Apply.MaxFrames`. Deletes have used the
room that the first checkpoint needs, so no change is admitted and no trim comes.
More starts do not help.

**No configuration key sets such a limit today**, not even the number of
operations. So:

1. Everything can still be read. Make a new volume, copy the files over, and check
   the copy.
2. Give the new volume `trim` from its first day, if it is allowed there.
3. Keep the full volume as it is and report it, with the line above.

## No room in the dataset

The dataset, not the history, is full. Then the first start with `trim` can fail
with `no space left on device`. Or it starts, and the volume blocks at its first
checkpoint: every change fails, and the status says `BLOCKED`. In both cases nothing
was dropped and no acknowledged write is lost.

1. Stop the service.
2. Make room outside the volume: raise the quota or the reservation, add a vdev, or
   let the owner of a snapshot release it. Delete nothing inside `volume_dir`.
3. Start again, with `trim` or without. Both work.

A stop on a full or suspended pool can log this:

```text
undo of a failed write in SEGMENT: the file system has not answered for 5s; the stop goes on without it
```

Then wait for the pool (`zpool status -x`, bring the device back, `zpool clear
POOL`). Do not remove the lock file: it is `volume_dir/volume.json`, the identity of
the volume. The lock ends by itself when the pool answers, and until then a start is
refused, which is right.

## Switch it off again

Stop cleanly, remove `trim`, start. If nothing was dropped yet, the volume is as if
`trim` had never been on. If something was, the volume still starts from its kept
workspace and logs `trim is off, and an earlier trim dropped the beginning of the journal: the start went on from the kept workspace, and nothing more is dropped`.
From then on the history fills up again.

## What not to do

- Do not remove, edit or copy `volume_dir/workspaces/REUSE`, or anything under
  `workspaces/`. Without it a trimmed volume cannot start.
- Do not start a trimmed volume with an older version.
- Do not delete files to make room in the history. It uses the history up.
- Do not turn replication on for a volume that ran with `trim`.

## Refusals

No refusal changes the journal. The first four rows are a trimmed volume that does
not start. Except where a row says otherwise **its journal is whole: do not repair,
cut or complete it.**

| It says | What to do |
|---|---|
| `journal stream corruption: segment gap/overlap at SEGMENT`, and SEGMENT is the first file of the journal | The start did not find the kept workspace and looked for the journal's beginning, which a trim dropped. `workspaces/REUSE` is missing, or the `data/index.db` of the workspace it names is damaged. If both are fine, that index is older than the first trim, as in the next row. Remove nothing in `workspaces/`. If somebody moved one of them, put that same file back; do not write a new one. Else keep the volume and ask. If SEGMENT is a later file, the journal itself has a gap: keep the volume and ask |
| `the journal starts at N, after neither the floor N nor the next floor N of the kept checkpoint: stale index` | The kept index is older than the journal: an old copy was put back, or the storage lost a checkpoint that it had confirmed. Check `zpool status`. If somebody put an old `index.db` or workspace there, put the newer one back. Else keep the volume and ask |
| `redo source sequence N: IO: payload block checksum mismatch: block N` | A block of a file does not fit its checksum, and this start may not decide which one is right. On a trimmed volume the storage lost the checkpoint of the first trim, which it had confirmed, and a file was changed after the checkpoint before it. One ordinary write to a part of a block is enough, such as a line added to a log; no kill and no power cut is needed. Or a block is damaged. Check `zpool status -v`. The journal and the index were not changed, but what was written last cannot be reached: keep the volume and ask. Do not try the other setting of `trim` |
| `DIR/volume/workspaces/REUSE: reuse pointer is a link to nothing; keep the volume and do not remove or edit the file: without the workspace it names a trimmed volume cannot start (docs/Trim-runbook.md)` | `REUSE` is a link, and what it points to is not there, perhaps a dataset that is not mounted. Bring that back. Other texts before `; keep the volume`: the file is damaged or its workspace is missing. Keep the volume and ask |
| `all_origin is set, and the journal of DIR/volume starts at frame N, not at its beginning: a trim dropped frames that a partner needs. Leave all_origin out, and remove nothing in the volume` | As it says. `REUSE` is missing too, so the volume does not start either: see the first row |
| `all_origin is set, and the journal of DIR/volume cannot be shown to go back to its beginning, which a partner needs`, and a reason | Put right what the reason names. If the volume is being served just now, stop that first |
| `trim and all_origin exclude each other: a partner that catches up needs the journal that a trim drops` | Leave one of them out |
| `trim is set, and DIR/control/normal-journal holds the data of a replication (all_origin is off now): a partner that catches up needs the journal that a trim drops. Leave trim out, or use a node that never replicated; do not remove the data` | As it says. Also with `incarnations`. An empty `normal-journal` that a refused replication left does not count: the next start with `trim` removes it itself. It can come from the first start with `trim`, if a replication started meanwhile: then nothing was dropped, and one start with neither key removes `REUSE` again |
| `all_origin is set, and DIR/volume/workspaces/REUSE says that this volume ran with trim: its journal may lack the frames a partner needs. Leave all_origin out; do not remove the file` | As it says. If nothing was dropped yet, one start with neither key removes `REUSE`, and then `all_origin` is accepted |
| `trim is set, and a replication may be starting on this node`, and a reason | `replication-serve` runs or starts. Stop it, or leave `trim` out |
| `trim is set: the controlled runtime needs the complete journal, which a trim shortens; refusing to serve` | Use `serve`, `mount` or `nfs-serve` |
| `the journal was trimmed, so there is no rebuild from genesis. No file was changed and nothing is lost: keep the whole volume directory, do not remove the workspace or the pointer, and do not try other settings (docs/Trim-runbook.md)` | More was written after the last checkpoint than a start may repeat. This version makes its writes wait before it gets that far. If the version changed since the last stop, start the old one and stop it cleanly. Else keep the volume and ask: the end of the message names the value that starts it, and only a changed build can set it |
| Any other message | Change nothing, remove nothing and try no other setting. Keep the whole volume directory, write the message down and ask |

# Durability and read freshness, part 6: old workspaces (fl5)

> **What:** part 6 of [Durability and read freshness](../Durability.md), task fl5 (2026-12-25): when
> `nfs-serve` without `trim` removes what earlier starts left. **Off by default**: only the key
> [`remove_old_workspaces`](../Configuration.md#remove-old-workspaces) removes anything, because that
> deletes and cannot be undone. **When:** before turning the key on, before changing the markers or
> `LAST`, and when old workspaces fill a dataset. **Sections:** What a volume opens from, and what a start does not sync; The marker;
> The rule, with the gap of question 6; How a removal begins, also on a full dataset; After a kill,
> a panic or a hang, with how to copy evidence; When, and how; Tests; Run on ZFS; An older build after
> this one; Before you set the key; How long a start takes, with a formula; Not done. This summary is not normative; the text below decides.

Nothing else removes a workspace: not `serve`, `mount`, the controlled runtime, or a start with `trim`.

Without the key each start leaves its workspace, as before, and a full dataset
[opens once more](05-full-dataset.md#the-start). The markers and `LAST` below are written all the
same, so that the key finds them when it is turned on, and the log names what would go. For that
the journal is not read, so question 6 below is not asked.

## What a volume opens from

Without `trim` a start reads no workspace. It builds its own from the whole journal, and
nothing makes that one durable as a whole: the index is written without syncs. So **the
journal alone is what a volume opens from**, and no start ever needs an old workspace. With
`trim` it is the other way round: only the workspace that `REUSE` names opens the volume. The key
and `trim` exclude each other.

An old workspace is of use to a person, after a fault. So the rule keeps more than a start needs:
the last workspace from which a start could serve, what a failure or a kill left, and all that
knows more than the journal.

### What a start does not sync

Since 2026-12-26 (task 6m5, point 4). **The replay with which a start without `Reuse` builds its workspace syncs no object**: not its directories,
not `identity.json`, not the payload. Nothing relies on them before the workspace is given up: the journal, synced before it
was read (J0), has every frame that made them. Before, that were 7 syncs for each file, the largest single part of
[a start](#how-long-a-start-takes): on FreeBSD with ZFS 3500 small files took 16.5 s, and take 3.8 s now. All else is synced:

- J0, the format markers, the root's own directory, the marker of the workspace before anything is in it, `LAST`, and what a command does after the replay.
- **The index, once, before `LAST` names the workspace**, with the key or without it, as the key can be set later. It has committed the whole replay by
  then, and [question 6](#the-rule) asks it. If the disk refuses that sync, the volume serves, `LAST` stays as it was, and the
  workspace loses its marker, so it is not removed.
- `Export` syncs each object that its image names, **the retired ones too**, because `Open` asks for their descriptors. Of the product only the controlled
  runtime suspends, not `nfs-serve`.
- A start with `Reuse`, so each one with `trim`, syncs every object, also when it builds a new workspace: the next start opens it.

**A half-written workspace is never taken for a whole one.** This is decided in three places, and none of them asks what was synced:

| Where the power goes | What the next start finds | Where it is decided |
| --- | --- | --- |
| In the replay, or before `LAST` | `STARTING`; any part of the objects | `chooseStart` (`trim.go`): without `REUSE` there is no kept workspace. `openLocalWith` (`lifecycle.go`) then takes a fresh ID, and `Format` refuses a directory that is not empty |
| After `LAST`, before or after `WORKSPACE` | The same, named by `LAST`, with its whole index | The same. `LAST` is read only to say what may be **removed**, never to open anything |
| With `trim` | `REUSE` names a whole one, or none | `keepWorkspace` (`trim.go`) writes `REUSE` only for a store with `Reuse`, and only once the start can serve |

What it costs:

- *Evidence.* After a power cut soon after a start, files of the workspace can be empty or missing that were there before this change. The bytes of
  payloads could be missing before too, so such a workspace was never a copy to count on. After a kill without a power cut nothing is different.
- *A cut before `LAST`* leaves a `STARTING` workspace whose index may be old or missing, and whose objects may be missing. **Question 6 may then
  know nothing of what it had, and the next removal takes it.** Before, its directories spoke for it. A loss needs that cut and a journal that lost
  frames which were synced before.
- *A failed sync.* A disk that refuses these syncs ended the start. Now it is seen later: by a read, which checks each block, by the background pass, or by
  the next sync of the journal. No acknowledgement hangs on it: each command syncs its frame first.

## The marker

A start writes one file into its workspace, durably, before anything else is in there: the
volume, the workspace's own name, and a number that is higher at each start. The file's **name** says
how far the workspace came. It changes by a rename, so there is always exactly one.

| Name | Meaning |
| --- | --- |
| `STARTING` | Its start has not served yet. If no daemon runs, it was killed, or told to stop. |
| `WORKSPACE` | It serves. If no daemon runs, it ended without a clean stop: a kill, a panic, a hang, a power cut. |
| `STOPPED` | It stopped cleanly. Written only when nothing ever blocked the service, the journal ends where the service knows it ends, the last commit succeeded, and the index is synced. |
| `REMOVING` | All questions below were answered, and [its removal began](#how-a-removal-begins-also-on-a-full-dataset). |
| none | A start that failed, or a volume that stopped for a failure of its own (a failed write or sync, a damaged journal or store), took it away. So have workspaces of older programs, of `serve` and `mount`, and of starts with `trim`. |

`workspaces/LAST` names the last workspace that could serve: its index and its directories are synced, then the
new `LAST` and its name. Then the marker becomes `WORKSPACE`. If `LAST` cannot be written the volume
serves all the same, and nothing goes.

**No start is refused for a marker.** If the disk refuses to write or rename it, the start takes it away, says so
in the log, and serves; without one the workspace stays until a person removes it. Only a clean stop marks such a workspace
again, as `STOPPED`. If the marker cannot even be taken away, the daemon tries again each second and at its stop, with
an error in the log. A kill before that leaves a workspace that served under `STARTING`: its evidence may go early,
but not without question 6.

## The rule

A workspace is removed only if the key is on and all of this holds:

1. The daemon holds the volume's lock, has neither `trim` nor `all_origin`, and **read the whole
   journal** before it made anything, from its first frame to a clean end.
2. There is no `workspaces/REUSE`, not even a damaged one.
3. `LAST` names **another** workspace that is there: the daemon's own beside the commands. Before a
   start, if one that served is newer than the one `LAST` names, it is not known which served
   last, and nothing goes.
4. Its marker has exactly this volume and this directory's name in it, and is the only one.
5. It is **free**: `STARTING`, `STOPPED` or `REMOVING`. For `WORKSPACE` see below.
6. **The journal has all that it knows**: the last operation that its index committed, and each object
   that has a directory in it. If not, the journal lost its end, and the workspace may have the only
   copy of acknowledged files: it stays, with an error in the log. So does one whose index is damaged, in whatever way: the
   index is read page by page and not mapped, so that no damage can end the daemon. Only a `STARTING` one may
   have no index yet. What this question does not see is [below](#the-gap-of-question-6).
7. In it is nothing but what a start makes: at the top `data`, `journal`, `progress`, below only
   files and directories, all on the mount of `workspaces`. This is looked through before the first
   name goes.

The removal then goes from one open directory to the next and uses no path a second time. Before each single name it asks
which mount the open directory is on (Linux: the mount's number; FreeBSD: identity and mount
point, so also `nullfs` and a child dataset). A mount or link that somebody makes in the middle
ends it, and nothing behind it goes.

### The gap of question 6

The index of a daemon that serves is committed after a minute, or after 8 MiB or 16,384 keys **of index**, and data does
not count. So of a daemon that was **killed**, question 6 can miss **about a minute of acknowledged writes to files that were
there before, of any size**: 400 writes of 32 KiB to one file, 12 MiB, were unknown to its index
(`TestReviewFl5bHowLongAWriteIsNotSeen`). New files are seen. A loss needs three things together: a kill, a journal that lost just
that minute, and then a clean stop, a second kill or a start without room before anybody looks.

A second gap is damage that looks whole. After a power cut on a file system that **reorders writes** an index can
have its newest meta page and have lost others, and where they belong an older page lies, whose number and CRC are good. With a
quarter of the last commit's pages lost, about 1 of 100 such indexes (10 and 23 of 2,810) read as whole ones that know less
(`TestKnownGapFL5_ALostPageIsReadAsAnOlderIndex`). For a loss the journal must have lost its end as well. It cannot happen on ZFS, which keeps
the order, nor by a kill alone. Since
the index is synced before `LAST`, only commits after the start can be hit so. There such a cut **can still take the
evidence**: a start does not sync the objects' directories any more, and before that these spoke for the workspace. It is not cured: to refuse pages that the index's own list calls free left 4 of 2,810, and to
find all of them a start would have to read the whole index.

## How a removal begins, also on a full dataset

ZFS at its quota refuses each rename and each new file, and allows an unlink. So the name `REMOVING` cannot
always be had, and a removal that needs it could not begin where it is needed most. What can be had is a name less. Each start makes
an empty directory `progress` in its workspace and never puts anything in there. So:

1. All questions are answered, and the whole workspace is looked through, before anything changes.
2. **The removal begins with one step, which happens or does not**: the marker is renamed to `REMOVING`. Only if
   the disk refuses that for want of space (`EDQUOT`, `ENOSPC`), the empty `progress` is removed instead. If something is in it,
   no start made that, and all stays. Any other error ends it, and all stays.
3. That step is durable (the directory is synced) before the next name goes.
4. Then go `progress`, `data/objects`, `journal`, the rest of `data` with the index, and last, when all that is durably gone, the marker,
   whatever its name is.

So **a workspace whose removal has begun is one with the marker `REMOVING`, or one with any marker and without
`progress`**. Both mean the same to every start: it is never taken for a whole one, it is not the evidence of a kill any more,
and it says nothing about which daemon served last. Before step 2 is durable, nothing of the workspace is gone but, at
most, that empty directory. After it a death at any point leaves one that the next removal goes on with; that one tries
the rename again first, so that the name says it once there is space.

Question 6 is **asked again** each time a removal goes on, of what is left. The objects go before the index, so the
last operation that the workspace knew can be compared until nearly the end. If the journal lost its end in between, the rest stays, and
the error in the log says that a part of it was removed already. Without an index there is nothing left to ask.

A start that was killed before it had made `progress` looks the same. It never served, so it was free anyway. If a person removes `progress`
from a workspace that has a marker, that frees it: question 6 is still asked. The mount is asked before each single name, as above, `progress` included.

If the disk refuses the unlinks too, as a snapshot can make it do, the removal ends there and the start is refused.

## After a kill, a panic or a hang

Such a workspace (`WORKSPACE`, and not in use) stays as evidence until the first of these:

- **A later daemon stopped cleanly.** The start after that removes it.
- **A later daemon was killed too.** Beside a daemon that serves only the newest one stays. So a node
  that is killed again and again has two workspaces on its disk, and only the evidence of the last kill.
- **A start has no room**, the files of the free ones that it removed are smaller than what is missing, and 7 s
  brought no more, in which ZFS has given back what was on its way. If they are large enough, their space only comes late,
  or a snapshot holds it: then the start waits its full time and is refused, and the evidence stays. The next start finds
  nothing free any more and takes the evidence after its 7 s, under a snapshot for nothing. The one that `LAST` names stays always.
- A person removes it.

Until then it takes room: on a full dataset a volume that was killed starts again, and growing commands may get
`NO_SPACE` until the start after the next clean stop. A start that was killed before it served
leaves no evidence for longer than to the next start that serves, or that has no room.

What has no marker stays until a person removes it, and nothing bounds that: each failure
leaves one, and when they fill the dataset the start is refused and says so.

**Copy evidence out of the volume, and leave the copy there.** While no daemon runs, or once that workspace is no longer in use:

1. Copy the whole directory to a place outside `workspaces`, with its empty directories: `cp -a`, `tar` or `rsync -a`. A copy
   by `rsync --prune-empty-dirs`, or through git or an object store, leaves the always empty `progress` out.
2. Compare the names, directories included, before the original goes.
3. If it must lie in `workspaces` again, delete the marker (`STARTING`, `WORKSPACE`, `STOPPED` or `REMOVING`) from the copy first. Without one
   no start ever removes it.

A copy that is put back with its marker is a workspace like any other and may go. If it lost `progress` as well it counts as one whose
[removal began](#how-a-removal-begins-also-on-a-full-dataset), and with the key it goes beside the next daemon, although it may be the whole evidence of the last kill
(`TestKnownGapFL5_EvidencePutBackWithoutItsEmptyDirectory`).

## When, and how

- **After the start**, beside the commands: 64 names at a time, then a pause as long as the work took,
  at least 5 ms. The stop waits for the one file system call that runs. The next start goes on.
- **Before a start that has no room**: first the free ones, then a wait for their space, then, as said above, the killed
  ones, and a wait for theirs, for which 3 s are left: on ZFS it may be the next start that gets it. ZFS gives it back some seconds after the removal, so a start also waits
  when it found nothing to remove: the daemon before may have removed something just before its stop.
  Removal and wait together take **10 s at most**, for `READY_S=15` in `tools/lab/nfs7-serve.sh`; the start itself
  must fit into the rest, and `nfs_ready_timeout_ms` must not be shorter than both. If the space
  did not come, the refusal says how many were removed, and that a start a minute later can succeed. If the
  time ended a removal after its first step it says that too, and that the next start goes on with what still has its marker.
- The marker goes last, after all else is durably gone. A cut before that leaves a workspace that the next start
  goes on with, if the key is still on. A cut after it leaves an empty directory, which stays.

The log has a line for each workspace that was removed, with files and bytes, and one for each
that stays, with the reason. `nfs-status` has `old_workspaces_removed` (by this daemon) and
`old_workspaces_kept` (beside its own), both absent with `trim` and until the first look has ended.

## Tests

`internal/oldspace`:

- `TestPowerCutAtEachStep`: the power goes at each change of the pointer, the markers and the
  removal, and what was not synced is lost, kept, or mixed at random (14 ways).
  All of it also on a disk that refuses the rename, as `TestRemovalWithoutTheRename` does.
- `TestHowTheyEnded`: what may go for each order of stops and kills. `TestWhatStays`.
- `TestReviewFl5F1_*`, `TestReviewFl5ASymlinkAfterTheLook`, `TestMountInAWorkspaceStays`: mounts and
  links, before and after the look. Linux only.

`internal/daemoncli`, with the key on:

- `TestDeathAtEachChangeOfTheRemoval`: the daemon ends at each of 234 changes, also of a removal before
  the start; the next start has every acknowledged byte.
- `TestReallyFullDisk`, `TestReviewFl5cH1_*`: a disk without a free block that refuses the rename.
- `TestFullVolumeKilledAtAnyMoment`: 30 times SIGKILL in a start or just after it, on a full disk.
- `TestReviewEl5F2_*`: a full volume opens again and again, and takes writes when emptied.
- `TestAStartWithoutItsMarker`, `TestADamagedIndexStays`, `TestReviewFl5b*`; in `internal/index` `TestFile*`.
- `TestEvidence*`, `TestOnlyACleanStopIsWrittenDown`, `TestAJournalWithoutTheLastWrite`,
  `TestNoRemovalBeforeAJournalThatDoesNotRead`, `TestStartWaits*`, `TestReviewFl5F2_*`, `TestReviewFl5F3_*`.

With it off: `TestNothingGoesWithoutTheKey` and `TestKnownGapFL5_*`.

What a start does not sync:

- `TestPowerCutAtEachChangeOfAReplay`, `TestPowerCutAtEachChangeOfASuspend` (`internal/apply`) and `TestPowerCutAtEachChangeOfAStart` (`internal/fsservice`): the
  power goes after each change and each sync of a replay, a suspend, and a start with the commands after it; what was not synced is lost, kept, torn or mixed. Each
  acknowledged byte is there, a workspace that `APPLIED` names opens again, and one that was cut is refused.
- `TestAPowerCutAfterLASTLeavesTheIndex` (`internal/daemoncli`): the same at each change of the marker and `LAST`, with no object left, each unsynced byte of the index
  lost and a journal without its end. After `LAST` the workspace stays; before the sync of the index it goes. `TestAStartWhoseIndexIsNotDurable`: a disk that
  refuses that sync. `TestReviewQuestionSixNeedsTheSyncsOfTheReplay` has the disk that must not come about after `LAST`.
- `TestNoStartTakesAHalfWrittenWorkspace` (`internal/daemoncli`): old workspaces whose files are empty, half, of other bytes or gone, under each marker, with and without
  `LAST` and the key.
- `TestAStartWithReuseSyncsEachObject`, `TestAStartWithoutReuseSyncsNoObject` (`internal/fsservice`): the exact syncs.

These run in a simulator or on hand-built disks. `internal/storage/storagecrash` ends processes and not the power, so it says nothing about these syncs.
Real power cuts in a VM came after it: the [run sheet](../../lab/Power-cut-starts.md) of `internal/powercut` for a start, a stop and a removal.

## Run on ZFS

FreeBSD 15.1, pools with sectors of 512 bytes and of 4 KiB,
[`TestZFSFullDatasets`](../../Test-automation.md#small-files-on-a-full-zfs-dataset-task-el5), both `last-block` cases passed on both:

| At 0 bytes free | ZFS answers |
| --- | --- |
| a rename, a new file | `EDQUOT` |
| an unlink, an `rmdir` | allowed |

So there a removal begins with the `rmdir` of `progress`, and the volume opened. With a snapshot that holds the old workspaces the start
was refused and said why, and the volume opened with a larger quota. The mount check passed with `nullfs`, `tmpfs` and a child
dataset (63 of 63 cases).

## An older build after this one

A build from before the sign (b61413ca, the first with the key) loses no data on such a volume, but it takes a
workspace without `progress` for a whole one, and that misleads in two ways:

- A half-removed workspace of a killed daemon is shown as evidence ("it did not stop cleanly: evidence until ..."), though its
  objects are gone. **Files that are missing there are not a result of the kill.** Look whether `progress` is there.
- One that has lost its index or `data` already stays as long as that build runs, with an error that it cannot be compared with the
  journal. It takes little space, and this build removes it later.

A build from before the key refuses a configuration that has it: take the key out before going back.

## Before you set the key

- **Snapshots.** A snapshot keeps the space of what was removed. On a full dataset the second start after any snapshot is refused,
  and the export answers errors, until the snapshot goes or the quota grows. After a kill **and** a snapshot already the first start is
  refused, and it may take the evidence for nothing. So: no snapshot job over the dataset, or room for one more workspace for each start
  while a snapshot is kept.
- **`control_dir` on another dataset than `volume_dir`.** The daemon binds its admin socket only after `LAST` and the beginning of the removal. If the dataset is full by then and holds the
  `control_dir` too, the start is refused, the removal that would have made room stops, and the new workspace loses its marker, so it stays until a person removes it. No data is lost
  (seen with a quota that fell during a start, [run r5](../../lab/Power-cut-starts.md#6-result); task 7m5). A quota that is lowered during a start can also refuse it in the replay, and leaves one such workspace.
- **Time.** A start [grows with the journal](#how-long-a-start-takes), and overwritten data stays in the journal, since the key excludes `trim`. The key adds a wait of
  up to 10 s. Set `nfs_ready_timeout_ms` to at least twice a start that was measured with the longest journal, and 10 s more: after that time
  the supervisor ends the daemon, and the export answers errors.
- **History.** The key excludes `trim`, so [the history](04-reads-of-a-full-history.md) of the volume only grows: a start after which all files are read costs 2 operations for each file, for good, and at 14,336 the
  volume answers `NO_SPACE` to each change. With [`nfs_unpinned_reads`](../Configuration.md) reads take none.
- **Evidence.** After a kill copy the workspace out before the next clean restart, [with its empty directories](#after-a-kill-a-panic-or-a-hang).
- **Watch** `old_workspaces_removed` and `old_workspaces_kept` in `nfs-status`. After an ERROR "the journal has lost its end" restart nothing
  before that workspace is copied.

## How long a start takes

**An estimate, not a promise.** For a start of `nfs-serve` without `trim`, from its launch until it serves:

> **T = 13 ms × J + 0.17 ms × F + I**, and up to 10 s more if the key is on and the start must wait for space

- **J**, MB of journal, and **F**, its frames: `homelabfs_history_use` with `limit="bytes"` and `limit="frames"`. It counts what is still owed too, so it is a little high.
- **I**, the syncs that are left: one of the whole index before `LAST`, and 11 of the new workspace, however many files there are. Measured for 3500 files: 19 ms for the index and 29 ms for the 11.

Until 2026-12-26 a start also made 7 syncs for each of the **N** files and directories that were ever made in the volume. An older build still does: **T = 16 ms × J +
0.165 ms × F + 7 × N × s**, with **s** the mean time of one sync on the dataset.

What was measured: FreeBSD 15.1 with ZFS, 2 CPUs, a VM on a quiet laptop, task 6m5.

| Files | Journal | Frames | Before: whole start | Of it the syncs | Now, at `46aa78bf` | The formula for now |
| --- | --- | --- | --- | --- | --- | --- |
| 289, the mix of the run sheet | 75 MB | 3832 | 3.7 and 4.3 s (`a835754e`), 3.2 s (`85972d37`) | 2.5 s, 2034 of 1.2 ms (in the run of 4.3 s) | **1.65 s** | 1.7 s |
| 578, the same mix | 149 MB | 7630 | 5.7 and 6.0 s (`a835754e`) | 2.3 s, 4057 of 0.6 ms | **3.1 s** | 3.3 s |
| 3500 of 1 byte | 10.5 MB | 21,020 | 16.5 s (`335990ad`) | 12.2 s, 24,511 of 0.5 ms | **3.8 s** | 3.8 s |
| 13 of 4 MiB, written 4 KiB at a time | 68 MB | 26,808 | 5.5 and 5.8 s (`335990ad`) | 0.2 s, 102 of 1.8 ms | not measured | 5.5 s |

The frames of the third row were counted on Linux, for the same files.

**How sure is it?**

- *The two factors* come from **two starts, one run each**: the 289 and the 3500 files. Two numbers for two unknowns, so that they fit says nothing. There are two tests. The 578 files were measured after
  the formula was written: it said 3.3 s, they took 3.09 s, so it is 7 % too high there. And the last row, whose old start had next to no syncs, took 5.3 to 5.6 s without
  them, and the formula says 5.5 s.
- *The factors of before*, 16 and 0.165 ms, say 1.9 s for the first row and 3.7 s for the third: 14 % too much and 3 % too little. Leaving out a sync saves a little more than the time that the sync itself took. Of the third row's
  workspace 1.8 s were no sync before, and 1.4 s are left.
- *From run to run* the old starts differed by up to a third, mostly by their syncs. How much the new ones differ is not known.
- *Another disk* now matters little for the number of files. At 10 ms a sync the 12 syncs of I take 0.12 s, where the 3500 files took about 250 s before. How long the one sync of a large index takes there is not known. J0 also syncs each segment
  of the journal, about one for each MB; they are normally clean, and here they are in the two factors.
- Above 149 MB nothing was measured on FreeBSD. On Linux the time per MB stayed the same up to 512 MB, the largest journal of the largest budget (13 s for 120 files, before).
- The CPU is now nearly all of it: one that hashes SHA-256 at half of the 1.1 to 1.2 GB/s measured here takes up to twice as long. So does a busy host.

**What fits into 15 s**, on that laptop, by the formula:

| Volume | Start now | Before |
| --- | --- | --- |
| The mix above (0.26 MB of journal for each file) | 11 s for 512 MB, about 1970 files: the largest budget fits. With a margin of two: 1300 files, 345 MB | 15 s were reached at 1000 to 1500 files, 265 to 400 MB |
| The same, with the key's wait of 10 s | 880 files, 230 MB, without a margin | 340 files, 90 MB |
| 3500 files of 1 byte, a journal of only 10.5 MB | 3.8 s, **measured** | 16.5 s, **measured** |
| 13 files of 4 MiB, written 4 KiB at a time | 5.5 s | 5.5 and 5.8 s, **measured** |

**The longest history, against the 120 s of [a restart after a kill](../CSI-supervisor.md#one-restart-after-a-kill)** (2026-12-29, 8m5, K3).
A start reads the whole history again, so without `trim` each is slower than the one before. That ends: the volume takes 14,336 to 16,384 operations and 512 MB of journal
at most, then it is full. Starts of such volumes on Linux, tmpfs, 4 cloud CPUs of 2.6 GHz:

| Volume at a limit | Journal | Frames | Start |
| --- | --- | --- | --- |
| 3500 files of 1 byte | 10.5 MB | 21,020 | 5.7 s |
| 13 of 4 MiB, written 4 KiB at a time | 68 MB | 26,808 | 7.6 s |
| 120 of 4 MiB | 512 MB | 16,864 | 15.8 s, with 2.2 GB of memory |

So the slowest is an eighth of the limit. No start from a full volume was measured on FreeBSD, on a real disk or on the target host: there the supervisor's `start_ms` says it for each start, and with the key
it warns from 30 s on. The memory must be free as well: a host that swaps has no such times.

**A small journal is no short start**: the frames count, and the 10.5 MB of the many small files take more than twice as long as the 75 MB of the mix.

**Which limit.** 15 s is `READY_S` in the lab's `nfs7-serve.sh`, not a limit of the product. For an operator `nfs_ready_timeout_ms` counts, 120 s by default. With an older build,
on a disk with 10 ms for a sync, a volume that had 3500 files needs about 250 s, more than that. So use the formula to see whether a start comes near a limit, and **set the limit by a start that was measured on
that host**, with the rule [above](#before-you-set-the-key): twice that, and 10 s more. `TestStartTime` measures one on a scratch dataset
(its comment says how) and prints the syncs with their time, the one of the index by itself; those of the new workspace and this one are I.

## Not done

- **The key stays off by default.** The window that D6 of fl5's review asked for has passed: run r4 of the
  [run sheet](../../lab/Old-workspaces-pair.md) on a local pair of VMs with ZFS, for a journal of 75 MB. It also shows the second start under
  a snapshot, which is refused; it does not show a removal at the dataset's own quota. Two kills in a row on a full
  volume and a kill while a client writes have passed in it as well; a start that is refused after two kills did not come up
  ([review](../../reviews/20261226-fl5-pair-r4.md)). Before the key is on by default: the time on f3's disk, on a pool that others use and under a snapshot job
  ([review](../../reviews/20261226-fl5-pair.md), E6). Real power cuts on ZFS at a start, a stop and a removal (task 6m5, D2) passed
  in VMs on 2026-12-27 and 29 ([result](../../lab/Power-cut-starts.md#6-result)); they say nothing about f3's disk.
- [The gap of question 6](#the-gap-of-question-6). The evidence of a kill stays through the next daemon's life for that too.
- On a file system that reorders writes a power cut can leave an index that does not read. Such a
  workspace stays until a person removes it. ZFS keeps the order.
- **Workspaces from before this change stay**, because nothing says what they are. A volume that is
  full of them still needs more quota.
- The pause is counted in names, not in time: one large file on ZFS can take longer than its share.

# Durability and read freshness, part 6: old workspaces (fl5)

Part 6 of [Durability and read freshness](../Durability.md), task fl5 (2026-12-25): when
`nfs-serve` without `trim` removes what earlier starts left. **Off by default**: only the key
[`remove_old_workspaces`](../Configuration.md#remove-old-workspaces) removes anything, because that
deletes and cannot be undone. Nothing else removes a workspace: not `serve`, `mount`, the controlled
runtime, or a start with `trim`.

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

## The marker

A start writes one file into its workspace, durably, before anything else is in there: the
volume, the workspace's own name, and a number that is higher at each start. The file's **name** says
how far the workspace came. It changes by a rename, so there is always exactly one.

| Name | Meaning |
| --- | --- |
| `STARTING` | Its start has not served yet. If no daemon runs, it was killed, or told to stop. |
| `WORKSPACE` | It serves. If no daemon runs, it ended without a clean stop: a kill, a panic, a hang, a power cut. |
| `STOPPED` | It stopped cleanly. Written only when nothing ever blocked the service, the journal ends where the service knows it ends, the last commit succeeded, and the index is synced. |
| `REMOVING` | All questions below were answered, and its removal began. |
| none | A start that failed, or a volume that stopped for a failure of its own (a failed write or sync, a damaged journal or store), took it away. So have workspaces of older programs, of `serve` and `mount`, and of starts with `trim`. |

`workspaces/LAST` names the last workspace that could serve: its directories are synced, then the
new `LAST` and its name. Then the marker becomes `WORKSPACE`. If `LAST` cannot be written the volume
serves all the same, and nothing goes; if the marker cannot be renamed the start fails.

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
   copy of acknowledged files: it stays, with an error in the log. So does one that served and whose
   index does not read.
7. In it is nothing but what a start makes: at the top `data`, `journal`, `progress`, below only
   files and directories, all on the mount of `workspaces`. This is looked through before the first
   name goes.

The removal then goes from one open directory to the next and uses no path a second time. Before each single name it asks
which mount the open directory is on (Linux: the mount's number; FreeBSD: identity and mount
point, so also `nullfs` and a child dataset). A mount or link that somebody makes in the middle
ends it, and nothing behind it goes.

## After a kill, a panic or a hang

Such a workspace (`WORKSPACE`, and not in use) stays as evidence until the first of these:

- **A later daemon stopped cleanly.** The start after that removes it.
- **A later daemon was killed too.** Beside a daemon that serves only the newest one stays. So a node
  that is killed again and again has two workspaces on its disk, and only the evidence of the last kill.
- **A start has no room** and did not get it from the free ones within 2 s. The one that `LAST` names
  stays then too.
- A person removes it.

Until then it takes room: on a full dataset a volume that was killed starts again, and growing commands may get
`NO_SPACE` until the start after the next clean stop. A start that was killed before it served
leaves no evidence for longer than to the next start that serves, or that has no room.

What has no marker stays until a person removes it, and nothing bounds that: each failure
leaves one, and when they fill the dataset the start is refused and says so. **Copy evidence out of the volume.**
A copy that is put back under its own name with its marker is a workspace like any other and may go.

## When, and how

- **After the start**, beside the commands: 64 names at a time, then a pause as long as the work took,
  at least 5 ms. The stop waits for the one file system call that runs. The next start goes on.
- **Before a start that has no room**: first the free ones, then the killed ones, then the start waits
  for the space. ZFS gives it back some seconds after the removal, so a start also waits
  when it found nothing to remove: the daemon before may have removed something just before its stop.
  Removal and wait together take **10 s at most**, for `READY_S=15` in `tools/lab/nfs7-serve.sh`; the start itself
  must fit into the rest, and `nfs_ready_timeout_ms` must not be shorter than both. If the space
  did not come, the refusal says how many were removed, and that a start a minute later can succeed.
- `REMOVING` is durable before the first name goes, and that marker goes last, after all else is durably
  gone. A cut before that leaves a workspace that the next start goes on with, if the key is
  still on. A cut after it leaves an empty directory, which stays.

The log has a line for each workspace that was removed, with files and bytes, and one for each
that stays, with the reason. `nfs-status` has `old_workspaces_removed` (by this daemon) and
`old_workspaces_kept` (beside its own), both absent with `trim` and until the first look has ended.

## Tests

`internal/oldspace`:

- `TestPowerCutAtEachStep`: the power goes at each change of the pointer, the markers and the
  removal, and what was not synced is lost, kept, or mixed at random (14 ways).
- `TestHowTheyEnded`: what may go for each order of stops and kills. `TestWhatStays`.
- `TestReviewFl5F1_*`, `TestReviewFl5ASymlinkAfterTheLook`, `TestMountInAWorkspaceStays`: mounts and
  links, before and after the look. Linux only.

`internal/daemoncli`, with the key on:

- `TestDeathAtEachChangeOfTheRemoval`: the daemon ends at each of 108 changes, also of a removal before
  the start; the next start has every acknowledged byte.
- `TestFullVolumeKilledAtAnyMoment`: 30 times SIGKILL in a start or just after it, on a full disk.
- `TestReviewEl5F2_*`: a full volume opens again and again, and takes writes when emptied.
- `TestEvidence*`, `TestOnlyACleanStopIsWrittenDown`, `TestAJournalWithoutTheLastWrite`,
  `TestNoRemovalBeforeAJournalThatDoesNotRead`, `TestStartWaits*`, `TestReviewFl5F2_*`, `TestReviewFl5F3_*`.

With it off: `TestNothingGoesWithoutTheKey` and `TestKnownGapFL5_*`.

## Not done

- **Before the key is on by default**: ZFS with a snapshot, and one lab window (review of fl5, C7).
  `TestZFSFullDatasets` has two more starts with the key on each full dataset
  ([how](../../Test-automation.md#small-files-on-a-full-zfs-dataset-task-el5)). The first version ran on
  FreeBSD 15.1 with 512-byte sectors; 12 of 13 cases passed, and one start did not wait
  for the space that the daemon before had freed. It waits now; that has not run on ZFS.
- The mount check on FreeBSD is built and not run: `nullfs` and a child dataset are to be tried.
- Rule 6 does not see a write to an older file that a killed daemon applied after the last
  commit of its index. The evidence of a kill stays through the next daemon's life for that too.
- On a file system that reorders writes a power cut can leave an index that does not read. Such a
  workspace stays until a person removes it. ZFS keeps the order.
- **Workspaces from before this change stay**, because nothing says what they are. A volume that is
  full of them still needs more quota.
- The pause is counted in names, not in time: one large file on ZFS can take longer than its share.

# Durability and read freshness, part 6: old workspaces (fl5)

Part 6 of [Durability and read freshness](../Durability.md), task fl5 (2026-12-25): when
`nfs-serve` without `trim` removes what earlier starts left. It is on without a key, because
the tests below end it at every change it makes and nothing is lost. Nothing else removes a
workspace: not `serve`, `mount`, the controlled runtime, or a start with `trim`.

## What a volume opens from

Without `trim` a start reads no workspace. It builds its own from the whole journal, and
nothing makes that one durable as a whole: the index is written without syncs. So **the
journal alone is what a volume opens from**, and no start ever needs an old workspace. With
`trim` it is the other way round: only the workspace that `REUSE` names opens the volume. Trim
itself never removed a workspace, so there was no path to use again.

The rule asks for more than that needs: beside the journal, the last workspace from which a
start could serve always stays.

## The rule

A workspace is removed only if all of this holds, asked again just before each one:

1. The daemon holds the volume's lock, has neither `trim` nor `all_origin`, and the journal
   still has its first frame.
2. There is no `workspaces/REUSE`, not even a damaged one.
3. `workspaces/LAST` names **another** workspace that is there. A start writes `LAST` when it has
   rebuilt everything from the journal and can serve: it syncs the directories of its workspace,
   then the new `LAST` and its name. Beside the commands, `LAST` must name the daemon's own.
4. The workspace has its marker, the file `WORKSPACE`, with exactly this volume and this
   directory's name in it. A start writes it durably before anything else is in there.
5. In it is nothing but what a start makes: at the top `data`, `journal`, `progress`, below only
   files and directories, all of one file system. This is looked through before the first name goes.

So the marker is the permission. What has none stays for good:

- **What a failure left.** A start that fails takes the marker away, and so does a volume that
  stops serving for a failure of its own (a failed write or sync, a damaged journal or store).
  To be told to stop, or `SIGUSR1`, is no failure.
- The workspaces of older programs, of `serve` and `mount`, and of starts with `trim`.
- A copy or a renamed one: the name in the marker is another.

A start that was **killed** could not take its marker away, so its part of a workspace may go. The
same is true of a failure that is followed by a kill, or by a power cut, before the marker is
durably gone; and if the disk refuses to remove the marker, the log says so.

## When, and how

- **After the start**, beside the commands: 64 names at a time, then a pause as long as the work took,
  at least 5 ms. The stop waits for the one file system call that runs. The next start goes on.
- **Before a start that has no room**: what a cut removal and killed starts left. The
  start then waits up to 20 s for the space, which ZFS gives back later. If that is not enough,
  the refusal says how many were removed.
- The marker goes last, after all else is durably gone. A cut before that leaves a workspace
  with its marker, which the next start removes. A cut after it leaves an empty directory, which stays.
- If `LAST` or a removal fails, the volume serves all the same; the log says it, and more stays.

The log has a line for each workspace that was removed, with files and bytes, and one for each
that stays, with the reason. `nfs-status` has `old_workspaces_removed` (by this daemon) and
`old_workspaces_kept` (beside its own), both absent with `trim` and until the first look has ended.

## Tests

- `TestPowerCutAtEachStep` (`internal/oldspace`): the power goes at each change of the pointer
  and the removal, and what was not synced is lost, kept, or mixed at random (14 ways).
- `TestDeathAtEachChangeOfTheRemoval` (`internal/daemoncli`): the daemon ends at each of 94
  changes, also of a removal before the start; the next start has every acknowledged byte.
- `TestFullVolumeKilledAtAnyMoment`: 30 times SIGKILL in a start or just after it, on a full disk.
- `TestReviewEl5F2_*`: a full volume opens again and again, and takes writes when emptied.
- `TestWhatStays`, `TestMountInAWorkspaceStays`, `TestEvidenceOfAFailureStays`,
  `TestNoRemovalWithTrimOrForMount`, `TestStartWaitsForTheRemovedSpace`.

## Not done

- Not run on ZFS or on the lab. The tests ran on tmpfs, ext4 or a model. `TestZFSFullDatasets` has it
  now: two more starts on each full dataset ([how](../../Test-automation.md#small-files-on-a-full-zfs-dataset-task-el5)).
- **Workspaces from before this change stay**, because nothing says what they are. A volume that is
  full of them still needs more quota.
- One workspace of a failure takes the room of the next start on a full volume, as before.
- There is no key to turn the removal off.

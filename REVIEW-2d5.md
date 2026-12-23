# Durability review of 2d5-parent-sync

Reviewed: branch `2d5-parent-sync` at 3b10bc8a (fix 266f8e31, `main` merged).
No lab host was used. The author's runs were not repeated.

## Verdict: PASS with conditions

The fix is right, and complete for every path an ordinary confirmed copy depends
on. I found no history that loses a confirmed frame. Conditions:

1. Before `AdvanceResync` is wired into a daemon: `installRoot`
   (`internal/replication/receiver/resync.go`) must sync the install root also when
   an artifact is already there. This gap has a failing history (below). Today only
   tests call `AdvanceResync`, so it does not block this merge.
2. Point 16 of `docs/spec/Checkpoints-W3-daemon-wiring.md` is wrong about
   `preserve`: it goes through `publishVerified`, which syncs the directory of an
   existing file, and its `mkdirAll` is the fixed one. Corrected on
   `2d5-parent-sync-2`.

Separately, the same pattern loses acknowledged data in the **default single-node
daemon** (`volume.json`). It is older than this branch. Fix and tests: commit
917d5db5 on `2d5-parent-sync-2`. **It needs another reader; I wrote it.**

## 1. Is the fix right and complete?

Order for a copy, from the code:

1. `load`: for each level, make the directory if missing, then always sync its parent.
2. Open of the stream: frames of the open instance, seals and anchors found on
   disk are synced again, then the stream directory and the spool.
3. Append: write, sync the file, sync the directory; only then the confirmation.
4. The checkpoint goes to the node's own stream, whose directories always sync
   their parents.

`mkdirAll` runs at `load`, at resync staging and install, and in `preserve`. It
does not run per frame.

Attack: a probe on `vfs.Simulator` with one or two process kills at every changing
call, three amounts of torn write, instances small enough to seal, then a power
cut that drops everything unsynced.

| Code | Result |
| --- | --- |
| With the fix | 11,905 histories, no confirmed frame lost |
| Fix reverted at all levels | fails in the first part: 5 confirmed, 0 after the cut |

In 1,442 of the histories with the fix, a file torn by the kill stopped the copy
or the own stream from reopening. In 1,244 of these, frames had been confirmed;
all of them were still on disk with their bytes. That is availability, not loss,
and it is outside this fix.

Resync, killed at the first sync after a rename:

| Kill after the rename of | Result |
| --- | --- |
| the `ROOT` pointer | fine: phase INSTALLING after the cut, every copy returns to its confirmed end without a holder |
| the last artifact in `root-<D>` | **fails**: the next lifetime finds the artifact, skips the sync and publishes `ROOT`. After the cut `ROOT` names D, `baseline` is gone, and a repeated `AdvanceResync` returns REPLAYING without restoring it |

The baseline stands for all frames at or below the anchor. The stage's chunks are
still there, but no code rebuilds from them. Fix: one `SyncDir(ctx, dir)` after the
artifact loop.

To reproduce, in `internal/replication/simtest`: wrap the fixture's simulator so
that `SyncDir(root-<D>)` fails once a rename into that directory has happened;
call `AdvanceResync`; reopen on the bare simulator; `AdvanceResync`, replay,
crash; then stat `root-<D>/baseline`.

## 2. The same pattern elsewhere

"Reachable" means: in the default single-node daemon (`mount`, `serve`,
`nfs-serve`). Only the rows marked "test" were shown by a run; the others are from
reading.

| Place | Reachable | Lost after kill, restart, power cut | Fix |
| --- | --- | --- | --- |
| `daemoncli` `volume.json` (test) | **yes** | the only identities that open the journal: all acknowledged writes unreachable | done, 917d5db5: sync the directory at every start |
| `daemoncli` `node.json` (test) | **yes** | the start is refused; volume bytes stay | done, same commit |
| `receiver/resync.go` `installRoot` (test) | no | baseline of an installed checkpoint | sync the root after the loop |
| `segment/origin_source_torn.go` `mkdirPrivate` | no | evidence of torn and quarantined tails | always sync the parent |
| `emergency/admit/suffix.go` `mkdirAll` | no | staged suffix copies counted as coverage | always sync the parent; `OpenSuffix` also syncs the directory of a frame it finds |
| `recovery/transition/store.go` `ensureDir` | no | transition log | always sync the parent |
| `placement/handoff/store.go` `ensureDir` | no | handoff log and evidence | always sync the parent; `putEvidence` also when the file exists |
| `emergency/registry/vfsstore.go` `ensureObjectsDir` | no | objects that a pointer names | always sync `.` |
| `recovery/loss/preserve.go` `DirPreserver` | no | a preserved tree that was already moved | run the sync loop also when the target exists |
| `normalnode/formation_store.go` `mkdirs` | no | prepared or committed formation record | always sync the parent |
| `csicommand/files.go` `prepareState` | no, `homelabfs-csi` | records of stage claims, no file data | always sync the directory |
| `nfsfront/nfsdev` Init and Open | no, `hfs-nfs1-dev` | the development volume | sync directory and parent at open |
| `powercut/write.go` | no, lab tool | job directory of a test run | sync the parent |

For formation I did not trace whether recovery can meet an unsynced cluster
directory; check that before relying on `committed.json` to refuse a recovery.

Checked and fine, because they always sync or refuse an existing directory:
`createPrivate` (node, volume and workspace directories), `storage` (snapshots,
checkpoints, objects, restore), the v1 journal, `closurestore`, `promise`, spool
and reclaim intents, `fencebroker`, `emergency/local`, cluster identity and
incarnation. `openJournalRoot` syncs nothing, but `cluster.Start` syncs the control
directory before the first frame. `csirecord` syncs its file at each open; losing
`boots` in `csihost` is harmless by design.

### The fix on 2d5-parent-sync-2

`openLocalWith` syncs the control and the volume directory after it holds the volume
lock and before it makes or acknowledges anything; a failed sync refuses the start.
Two directory syncs per start, none per write.
`TestIdentitySurvivesKilledInitAndPowerCut` and `TestFailedIdentitySyncRefusesTheStart`
fail with the old `lifecycle.go` and pass with the new one. The first test models
the cut by removing the name when its directory was never synced; it is not a real
power cut. All tests of `internal/daemoncli` pass; `tools/quickset.py` passes (246 s).

## 3. Cost

Counted on the simulator, not timed. File syncs / directory syncs:

| Step | Before | After |
| --- | --- | --- |
| First frame, which makes the copy | 1 / 11 | 1 / 11 |
| Each further frame | 1 / 1 | 1 / 1 |
| Duplicate frame | 0 / 0 | 0 / 0 |
| Checkpoint | 2 / 2 | 2 / 2 |
| Reopen with one copy of 101 frames | 103 / 4 | 103 / 12 |

No hot path pays. The price is 8 directory syncs per copy per start: at the limit of
4096 streams about 32,768 more. If a start with many copies becomes slow, sync each
shared ancestor once per start.

## 4. Do the tests fail without the fix?

Yes. `TestConfirmedCopySurvivesKillBeforeDirectorySync`:

- reverted at all levels: all 8 levels fail;
- reverted at level k only, for each k from 1 to 8: exactly level k fails.

## Not examined

Trims of copies in depth, real disks, and the full suite.

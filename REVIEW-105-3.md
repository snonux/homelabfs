# Review of task 105, first slice, round 3

```text
Review round 3 for 105 (fix commit 5b84419b on merge 9021f503)
Checks run: see "Checks"
BLOCKING: none
NON-BLOCKING: P1 to P4
Verdict: APPROVED
```

B5 is resolved, for the resync install too, and M1 to M5 are fixed.

## B5, the four steps repeated

The process dies at a directory sync after the rename: every later create,
rename and sync of that lifetime fails too. Then a restart without a machine
crash, delivery to both replicas, a crash, a reopen, and new frames.

| File | Dies at | Second lifetime | Result |
|---|---|---|---|
| release frame, rolled seal, anchor | stream sync; spool sync | `Retention` nil; set | 12 of 12 cases: nothing exposed is lost, no `CONFLICT`, delivery converges |
| resync seal and anchor, own tree and `replica-v3/` mapping | each of 10 steps | reopen | 20 of 20: the same instances and anchors before and after the crash; a retry finishes |

With the spool sync removed from the opener, the same probes fail: the first
release case loses frame 9 and ends in `CONFLICT`, and the resync loses files
in 4 of 10 steps in each tree.

**Delivery before retention** is safe by construction: delivery is given an
opened source, and the open has already done both syncs. `Retention` plays no
part in it.

## Can the sync at open fail, be skipped, or come too late?

- **Another way to open.** `OpenOriginSource`, `Reopen`, the torn-tail release,
  the suffix quarantine, `SegmentJournals` and the receiver's copies all go
  through `OpenRollingOriginSource`. `InspectOriginSource` does not sync, and
  so neither does `recovery.ScanStream`. That is not new: an in-place append
  whose directory sync failed disappears after an inspection in the same way
  (tested, 3 frames before the crash and 2 after, for both writers).
- **Order.** Both syncs come after the files are read and before the source is
  returned.
- **A failed sync, then continued use.** Either sync failing makes the open
  fail. In the lifetime that published, the source is poisoned: append and
  `Reopen` fail, and the unsynced frame is not in its view.
- **Missing spool, old directory.** The open succeeds; nothing was renamed. The
  spool's name is synced before each rename, so a crash cannot take the spool
  and leave its renames undecided.
- **Foreign spool** (real file system). A plain file, a symlink or a dangling
  symlink refuses the open. A foreign directory is used as it is.
- **The barrier removed before the unlinks** is not needed: a trim takes its
  anchors from the opened view and returns `ErrStale` if the directory holds
  another number of them.

## Tests against their part of the fix

| Part removed | Failing tests |
|---|---|
| spool sync at open | `TestRetentionDeliveredReleaseSurvivesCrash`, `TestTrimExposedFilesSurviveCrash`, `TestInstallResyncExposedFilesSurviveCrash`, `TestOpenOriginSourceNeedsSpoolSync`, each run alone |
| sync of the spool's own name | `TestPublishOriginFileAfterUnsyncedSpool`, `TestTrimExactOperationOrder` |
| a missing spool is no error | `TestTrimFailedOrCanceledStepStaysOpenable` |
| syncs after the rename | `TestTrimExactOperationOrder` |
| check of the temp name; spool outside the streams | `TestPublishOriginFileSpoolOutsideStreams` |
| unknown rename is not `ErrNotPublished` (M1) | `TestTrimRenameWithUnknownOutcome` |
| no replacing; compare; short write; foreign spool file (M2) | `TestPublishOriginFileKeepsExisting` (first two), `TestPublishOriginFileShortWrite`, `TestTrimKeepsForeignSpoolFile` |

13 mutants applied, 12 killed; the survivor is P1.

## Default path

`cmd` and `internal/daemoncli` are unchanged and `Retention` stays nil. The one
difference is the stated one: each open tries to sync `origin-spool-v3/`, finds
nothing and goes on. Plain appends do not create it.

## M1 to M5

M1 and M2 have tests (above). M3 and M4: the comments and the doc now say what
the code does. M5: the spool is fixed and outside both stream trees.

The round 1 probes still hold: `Close` and `ENOSPC` in the anchor and the
release publication, 12 unknown renames, the remnant at the instance bound and
at the anchor bound.

## NON-BLOCKING

- **P1.** No test fails when `matchExisting` skips its two syncs. Today every
  caller reopens after a failed publication, so nothing depends on it alone.
- **P2.** `ScanStream` results are not durable evidence. The doc says so for
  `InspectOriginSource`. When the restart driver is wired, it must open the
  stream, or sync both directories, before anyone acts on a scan.
- **P3.** Files renamed by an earlier build from a configured spool or from the
  resync stage directory are not covered by the new sync. No daemon command
  starts either, so I expect none; do not reuse a test directory from 42a8b053.
- **P4.** The commit message reports one lint issue. I get 10 over the whole
  repository with tests included, none in a changed package.

## Checks

- `-race -count=1 -timeout 40m` on the 6 changed packages and everything that
  depends on them, 55 packages: exit 0. 49 ok, 6 have no tests. Changed:
  `journal/segment` 73s, `normalnode` 50s, `retention` 21s, `emergency/retain`
  13s, `replication/delivery` 2s, `replication/receiver` 1s. The longest:
  `controlledruntime` 2246s, `replication/simtest` 1361s, `viewcontrol` 1072s,
  with three packages at a time on 4 cores and my probes beside them.
- linux and freebsd builds, `gofmt -l`, docs index, links and sizes: ok.
- `golangci-lint`: 0 issues in the changed packages, 10 elsewhere (P4).
- Not run: `crap-check.sh`, which is not available here, and nothing on the lab.

Host (`uname -n`): `vm`

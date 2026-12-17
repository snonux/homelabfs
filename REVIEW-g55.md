# Review round 1 for task g55

Task g55 (7z4), storage step S3. The focus is durability. Branch
`claude/s3-storage-step-bwbvhv` at `7350c2a`, merge base `0be4d13`
(`origin/main` has moved on since then; see the merge notes). Host
`uname -n`: `vm` (cloud container). The `ask` CLI and the CRAP script are
not available here. Neither counts as a blocker.

## Checks run

| Command | Result |
|---|---|
| `go build ./...`, `go vet` (index, storage, fsservice, compat/..., vfs, workstats) | ok |
| `go test -count=1 ./...` (79 packages; this includes the frozen 9p packages without `-race`: controlledruntime 326 s, viewcontrol 251 s, guestbridge 19 s, runtimeprep, controlledvalidation 73 s) | all ok |
| `go test -race -count=1 -timeout 60m` on the changed packages and the importers of `storage`/`index` outside 9p (apply, checkpoint, compat/inventory, daemoncli, fsservice, fuseadapter, index, logicalview, normalnode, replication/delivery, replication/sequencer, replication/simtest, storage, vfs, workstats, ...) | all ok except `normalnode` `TestR22ReplicaRestartCatchesUpWithoutGatingServing`. That is the known flake x55: a test-fixture map race in `delivery_test.go:236` / `r22_replica_sim_test.go:34`, not touched by this change. It is reported and not fixed. The result for replication/simtest is in the addendum. |
| Non-root: compiled test binaries for storage, index, fsservice, compat/inventory and vfs run as `nobody` (uid 65534) | all PASS |
| Red first: base `0be4d13` with the branch's `write_scaling_test.go` and `workstats.go` | FAIL `payload-hashed 196608 -> 12582912; read 8752702 -> 21025366`, as the commit says. On the branch: PASS |
| `HFS_I55_MEASURE=1 ... TestWriteScalingMeasure` | payload hashed per unit 4.0 KiB at 64 KiB, 1 MiB and 4 MiB; index 2 records. This agrees with Performance.md (times are not comparable: the CPU was shared with the race run) |
| Lost tests: `^func Test/Fuzz/Benchmark/Example` names at the merge base compared with HEAD | none lost, 24 new |
| Trial merge with `origin/main` (208c9ae), then `tools/docs/check_doc_size.py` and `check_links.py --live` | conflicts in README.md and docs/design/Storage-core.md; doc size check FAILS (BLOCKING 2); links ok |
| 15 mutants (below) | 10 killed, 5 survived |

### Mutants

| Mutant | Result |
|---|---|
| `verifyBlocks` does not compare the hash (verify on read is a no-op) | killed (TestVerifyOnReadRefusesDamage) |
| Partly covered block merged without verifying it | killed ("partial write over damage") |
| Rebuild stores no records (`scanPayload` batch dropped) | killed (TestDamagedIndexAtStartIsRebuilt, Restore) |
| `openIndex` keeps an existing `index.db` (no unlink) | killed (panic in reopen, not a data assertion) |
| Index CRC never checked (`unseal`) | killed (index tests) |
| `payloadDigest` ignores the size | killed (TestPayloadDigestIsContentOnly) |
| Digest cache not updated by `writeGroups` | killed (5 tests, including existing projection tests) |
| `blockStore` does not close the store | killed |
| `guard.begin` returns early (the sequence stays odd) | killed, but only because every group is then skipped |
| `guard.look` returns `(0, false)`: the sequence lock and the open-group table do nothing | **survived** (3/3 runs) |
| `guard.look` ignores open groups and `openFrom` | **survived** |
| Second look does not compare the sequence | **survived** |
| Second look does not compare the record | **survived** |
| No confirming second read (block on the first mismatch) | **survived** |
| Sequence lock **and** record recheck both removed | killed in 1 of 3 runs |

## BLOCKING

1. **`internal/storage/blocks_test.go:533` `TestPassRacesWithWorker`
   (design 8.6a, R3-B2 "read between `pwrite` and note") does not test the
   sequence lock.** Card point 4: the test passes when the lock does
   nothing. Replace `guard.look` (`blocks.go:199`) with `return 0, false`
   and the test stays green in 3 of 3 runs. It also stays green when only
   open groups are ignored. With the sequence check and the record recheck
   both removed it still passes 2 runs in 3.
   - **Why:** the hook only sleeps 50 µs after `pwrite`. Nothing makes the
     pass read inside that window, and when it does, the record recheck
     after the note hides the missing lock. That recheck works because
     `Apply` holds `s.mu` and `look` takes `s.mu`.
   - **Second-read half of 8.6 not pinned:** the design also requires "a
     real corruption must [raise a mismatch], after its second read". The
     tests cover the first half (`TestPassBlocksOnConfirmedMismatch`).
     Nothing shows that a mismatch seen only once does *not* block: the
     mutant without the confirming read (`pass.go:306-309`) survives.
   - **Fix:** add deterministic tests. `REVIEW-g55-probe_test.go.txt`, on
     this review branch, holds two:
     - `TestProbeReadBetweenPwriteAndNote` runs `readGroupOnce` from inside
       the `afterWrite` hook. It must skip the group without waiting for
       the worker.
     - `TestProbeTransientMismatchDoesNotBlock` damages a byte and repairs
       it between the looks.

     Both pass on the branch. The first kills the "look does nothing"
     mutant (the pass blocks on the worker and then reads unchecked). The
     second kills the "no confirming read" mutant.
   - **Scope:** the code is correct as far as I can see. The sequence lock,
     the size and record rechecks and the second read are redundant at S3,
     so no false mismatch is possible. The test the step owes is missing,
     and S5 (F3) relies on this lock.

2. **`docs/design/Storage-core.md` breaks the doc-size rule at merge
   (AGENTS.md: oversized docs "may only shrink", with a stated margin).**
   - **The numbers:** `tools/docs/oversized-docs.txt` on main records
     1415 lines / 104,617 bytes. The branch makes it 1431 / 105,731, and
     the trial merge 1433 / 105,895. `check_doc_size.py` fails on both
     lines and bytes. The allowed margin is +10 lines / +2 KiB with a
     `margin` line; the branch adds +16 lines and has no margin line.
   - **Brief:** asked for "the design doc's **status line**". The status is
     a 16-line paragraph that repeats Performance.md, Backing-store.md and
     the commit message.
   - **To see it:** `git merge origin/main`, resolve the conflicts, then run
     `python3 tools/docs/check_doc_size.py`.
   - **Fix:** cut the status to 2–3 lines with links. Or offset the growth
     inside the doc, or add one stated margin line within +10 lines.

## NON-BLOCKING

Answers to the focus questions:

- **Format change and the readers of the payload hash.** No reader accepts
  the new meaning under an old version without noticing. Every consumer of
  `storage.Payload.SHA256` is in the same binary:
  - `storage` itself: `ValidateSnapshot`, `copyPayload`, `loadImage`,
    `matchesImage`, `projection`.
  - `apply` baseline (`verifyBaseline`, `baseline.go:226-231`), `apply`
    progress and restart, `logicalview`, and `fsservice/controlled_view.go`
    (`captureState`).

  All of them now use `PayloadDigest`. Emergency checkpoint and archive
  files (`journal/emergency`, `emergency/retain`) hash their own file
  bytes. They never read the catalog payload digest, and none of their
  vectors changed (no testdata in the diff). An old binary refuses a 3.0
  store at the marker, before it reads any payload.

  The one gap is mixed versions on the wire. `apply.Baseline` version 1,
  and the catalog 1.0 bytes inside it, now carry the block-tree digest
  under an unchanged version. An old peer refuses such a baseline with
  `IO: immutable payload hash`, not with a version error. That fails
  closed, and the distributed core is off by default. Suggestion: one
  sentence in Versioning.md S16 (catalog) saying that the payload hash in a
  catalog written by a store-3.0 node is the block-tree digest. Today only
  S14 and Backing-store say so.

- **Refusing marker 1.0 is safe.** On every start, the daemon
  (`daemoncli/lifecycle.go:68-93`) and nfsdev (`nfsfront/nfsdev/volume.go:215-227`)
  replay the source journal into a *fresh* workspace with `storage.Format`.
  So an existing lab volume starts normally as a 3.0 store. Its old 1.0
  workspaces stay in place, unread, and `compat/inventory` still
  classifies them as v1. Only `storage.Open` refuses 1.0. That is the
  controlled 9p `Reopen` inside one process, where the same binary wrote
  the store.

- **The specs agree with the code:** Versioning S14, Backing-store
  (layout, marker, `HFSIDX` 1.0, CRC32C over bucket, key length, key and
  value), Durability ("never fsynced and never read across a start":
  `NoSync`/`NoGrowSync`, unlink before open) and Storage-implementation.

- **The five tests that switched to `PayloadDigest` lost no strength.**
  They are fixtures that build valid baselines and use the same function
  as `ValidateSnapshot`. The function itself is pinned:
  - `TestPayloadDigestIsContentOnly` and `TestBlockChecksumsMatchModel`
    compare it with an independent model;
  - `TestRestoreRebuildsChecksums` refuses a flipped byte;
  - the mutants on size and cache are killed.

- **Index damage rule.** It holds. `openIndex` unlinks `index.db`
  unread, and the store is not `ready` until `loadImage` has rebuilt every
  record and compared the digest with the image. A crash during the
  rebuild leaves an index the next start deletes, and nothing is served
  from it. The four damage cases compare reads and the image digest with
  an independent model.

  Because the file is never read, those four cases would pass with any
  damage. The no-unlink mutant is killed by a panic, not by a data
  assertion. That is acceptable at S3, but S5 needs real stale-index
  tests.

- **Torn write between `pwrite` and the sum update.**
  - In process: `Apply` sets `ready=false` before the first physical
    change (`catalog.go:108`), so a failed note leaves the store not
    serving. Any read of such a block would also refuse it, because the
    stale checksum no longer matches the new bytes.
  - At the next start: the daemon replays into a fresh workspace, and the
    torn store is never opened. `Open` (9p) rebuilds the checksums from
    the payload and refuses when the rebuilt digest differs from the
    image (`image.go:395-402`).

  Also, `Export` now takes its digest from the cache of *intended*
  content, so it no longer blesses bytes that were damaged on disk. The
  old full-file hash did.

- **Verify on read** returns `IO` and leaves `p` untouched (tested). A
  partly covered block is read, verified and merged (`blocks.go:401-415`,
  tested). A block whose checksum is zero is taken as zeros without a
  read. If disk bytes there are not zero, the next read refuses them;
  "bytes in a hole" is tested.

- **Background pass.**
  - It works as described:
    - slices of at most 256 records, read in one short read
      transaction under `pass.mu`;
    - two looks around the read (sequence, open group, size, record);
    - it blocks only after a second read;
    - it pauses under writes (`BusyWindow`, `MaxBusyWait`);
    - it raises an overdue alert past `Target` (24 h);
    - the daemon does not start it (`RunPass` is not called outside
      tests).
  - The comment's figures are correct: 64 MiB per slice at 10 ms gives
    about 164 s of pauses per TiB.
  - The race test exists, but see BLOCKING 1.
  - 8.6a also asks that "a file written in every interval still has its
    old groups verified". The test only checks a total of `verified >= 21`.
    It should assert that the hot file's groups 1 and 2 are verified.

- **The test change (equal 4 MiB of history) is fair for bytes, not for
  frames.** The 64 KiB point journals the history in about 64 commands,
  the 4 MiB point in 4. On the base, the small point rereads 286 records
  against 46 and takes longer than the large one (75 ms vs 55 ms).
  - Counters driven by the number of frames (`reread-records`, `visited`,
    `encoded`) are therefore lenient: a large point is compared with an
    inflated small one.
  - The file-size counters this step owns are unaffected: payload hashed
    and payload read are tested and were red first.
  - Suggestion: equal frame counts as well, or a payload-only bound.
  - The numbers in Performance.md agree with the commit and with my run:
    192 KiB → 4 KiB at 64 KiB, 3 MiB → 4 KiB at 1 MiB.

- **Functions over 50 lines:** `applyPayload` (66 lines, `blocks.go:370`)
  and `scanPayload` (66 lines, `blocks.go:535`).

- **Store handles not closed on error paths.** The bbolt fd, its flock and
  the 1 GiB `InitialMmapSize` reservation stay open after a failed
  `apply/restart.go:102-118` (`Reopen` after `storage.Open`) and after
  `fsservice.New` failures following Replay or Reopen. No data impact,
  because the next workspace uses a new file.

- **`openIndex` opens bbolt by host path** (`blocks.go:222`), outside the
  `os.Root` confinement, and checks `checkPrivate` only after the open.
  The data root is private, so the risk is low. A note for S5, when the
  index becomes trusted.

- **README.** The branch edits three README passages. Main's README has
  since been rewritten (lean, 105 lines), so these edits conflict. Take
  main's README, but its status sentence ("steps S2 and S3 are in
  progress, nothing of it is implemented yet", README:28-29) and the
  `doc_index.py`/`docs/Index.md` description of Storage-core.md
  ("decided, not implemented") become false once S3 merges. Replace them
  at merge.

- **Overlap with the parallel branches** (f55 merges first, then S2, then
  S3). Each file is listed under its first branch; files after the first
  branch also overlap with that one:
  - **f55** (`claude/commit-cost-journal-history-r16bgk`, 2c632c1):
    `docs/Performance.md`, `docs/spec/Durability.md`,
    `internal/fsservice/service.go`,
    `internal/fsservice/write_scaling_test.go` (the knownFailures map and
    the file-size setup).
  - **l55 / S2** (`claude/homelabfs-storage-lazy-plan-si3g44`, 1f21417):
    `docs/Performance.md`, `internal/fsservice/service.go`,
    `internal/storage/catalog.go`, `internal/storage/format.go`,
    `internal/storage/image.go` (Export: S2 takes Export off the planning
    paths, S3 changes its payload part), `internal/storage/projection.go`,
    `internal/storage/types.go`.
  - **main:** README.md and `docs/design/Storage-core.md` conflict
    textually today.

  As the brief required, S3 does not touch `plan.go`, `execute.go`,
  `Advance` or `segment.Recover`.

- **Direction item 4.** The background pass is off: the daemon never
  starts it. Block checksums and verify on read are always on. That is
  the step's purpose and the design's (a format change, marker 3.0), not
  new wiring behind a switch. The default write and read path does change,
  and the full suite, 9p included, is green.

Verdict: BLOCKED

### Addendum: `replication/simtest` under `-race`

`replication/simtest` passed under `-race` in 1,509 s. The whole `-race` run exited 1 only because of the x55 flake in `normalnode`. `storage`, `vfs`, `workstats` and `index` were also rerun on their own under `-race`: all ok.

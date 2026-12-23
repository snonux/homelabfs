# Durability review of gc5 (undo a failed append; J0 at every start)

Report only. `origin/gc5-undo-append` ab72351f, base `cd4acf33` (core
stack, in main). Probes and mutants ran on a throwaway worktree. Nothing in
them is committed.

**Verdict: PASS.** I found no state in which the undo cuts a byte that
anything rests on. J0 now runs before every read and every index commit of
every start path. Every new rule but one fails a test when it is mutated. The
survivor (N1) is a narrow path that a second J0 covers in most cases. The
trial merges with `2c5-merge` and `bb5-merge` are clean and green. The
findings below are NON-BLOCKING.

Tests on ab72351f: `segment`, `fsservice`, `storage` and `storagecrash` all
pass (`go test -count=1`).

## (1) Can the undo cut a byte that something rests on?

The undo is `Writer.undo`: `Truncate(state.offset)`, `Sync`, then
`errors.Join(cause, undoErr)`. `fail` then makes the error sticky. It runs
only from `Writer.write`, under `w.mu`, before `fail`.

| Case | Finding |
| --- | --- |
| Group mode, several unsynced frames | `state.offset` advances only after a complete `WriteAt`, so it is the end of the last complete frame. Complete pending frames are kept. The undo's sync makes them durable, while their receipts fail with the writer (`TestUndoKeepsPendingFrames`). In `fsservice` all pending frames belong to the current command: `journalProtected` runs under `sourceCut` and flushes before it answers. So no answered command is involved. |
| Frames of the same command | A MUTATION before a failed COMMIT stays, unselected. After restart the command is absent. It was answered with an error, so either outcome is allowed. |
| A write after a failed sync | Impossible. `Flush` failing calls `fail`, and `usable` refuses every later `Append`, `Flush` or `Seal`. |
| Rotation | SEAL write fails: the open file is cut back to its last record. The receipts were not finished (`finish(nil)` comes after the SEAL sync). OPEN write fails: `create` reset `state` to offset 0 first, so the new file is cut to 0 bytes. After a verified SEAL, recovery removes that empty file as an abandoned rotation (`abandonedOpen`, b65). |
| Sealed or renamed segment | Never touched. The undo uses `w.file`, the open file of this writer. A sealed file was closed in `seal` before any later write. |
| Offset that does not match the file | At `NewWriter`, `recoverStream` verified the whole open file, and any trailing byte would refuse as a torn tail. So size equals `state.offset`, and the flock keeps other writers out. If the file were shortened from outside, `Truncate` would extend it with zeros. But the failed `WriteAt` at that offset had already made the same hole, so the result is no worse (damage, refused). |
| Concurrent readers of the owner stream | The tail cursor (`advanceSource`, `Extend`) and the journal index read only after `Flush`, under `journalProtected`. The prefix check reads `cursor.Verified` ranges only, which lie at or below `state.offset`. Transactions and replay read at start only. No reader goes past the receipted end. |
| `WriteAt` returning an error with n == len | `os.File.WriteAt` returns an error only with n < len. A context canceled before the write gives n = 0, and the cut is then a no-op (`TestUndoRunsWithACanceledContext`). |

2c5's `unused` (forget the IDs of a refused effect) runs only while the
service is `Serving`. An append failure calls `s.block` before it returns, so
the IDs of an undone frame are never forgotten in a serving service.

## (2) The truncate works but its sync fails, or the process dies in between

- **Sync fails:** both errors are reported, the writer stays failed, and the
  service blocks. The file is short in the page cache. The next start's J0
  syncs every segment before it reads, so after a restart without a power
  cut the short file becomes durable and the volume opens
  (`TestFailedUndo/sync`, `TestFailedUndoReopen/undo-truncated`).
- **Killed between truncate and sync:** same state. The kernel writes the
  short size back, and J0 makes it durable at the next start. 24 storagecrash
  cases kill at `segment.undo-truncated` and `segment.undo-synced`, and all
  reopen.
- **Power cut in that window:** the disk can hold the old size with the half
  frame (on ZFS, if a transaction group committed between the write and the
  truncate), or a clean end. The first refuses with a torn tail, as before
  gc5 (that is 9c5's case), and the second opens. `TestUndoPowerCut` shows
  both.
- **Killed before the truncate:** half a frame, refused with the torn tail
  and the guard kept (`TestKilledBeforeUndoRefuses`).

The order of J0 and the undo is a quiet strength: J0 closes the
"truncated, not yet synced, then killed" window without a power cut.

## (3) A full pool on a copy-on-write file system

Truncating to an offset inside a record makes ZFS rewrite the head of that
block (copy-on-write), so the truncate does allocate. OpenZFS assigns
truncate and free transactions with `dmu_tx_mark_netfree`. Such transactions
may use the slop reserve and ignore quotas, so a truncate normally succeeds
where the write failed with ENOSPC or EDQUOT. Often the block is still dirty
in the open transaction group, which allocates nothing new. It can fail only
when the pool is full past its slop. Then the half frame stays, both errors
are reported, and every start refuses, exactly as before gc5
(`TestFailedUndo/truncate`, `TestFailedUndoReopen/truncate`).

That comes from OpenZFS behaviour, not from a run. The commit says so ("not
run on ZFS or FreeBSD"). The quota test in a disposable guest that the 9c5
design plans would confirm it (N4).

## (4) The sticky error

- Every path that writes goes through `usable`: `Append` (which also calls
  `create` and `seal`), `Flush` and `Seal`. `create` runs otherwise only in
  `NewWriter`.
- `Close` writes nothing. It fails pending receipts and closes the file.
- The undo runs before `fail` but under `w.mu`, so no other call can slip in
  between.
- 0c5's guard: `End` is not ok while `w.err` is set, so a blocked stop keeps
  the guard. The next start takes the crash path over a clean tail, and the
  next clean stop drops the guard (`TestUndoneWriteReopens` in all stop
  modes; `TestBlockedCloseKeepsGuard` and its siblings still pass).

## (5) Origin streams and the emergency journal

They do not use this writer:

- origin streams are written by `origin_source.go` / `origin_source_publish.go`
  (one HFSNREC file per frame), unchanged;
- the emergency stores (`internal/emergency/local`, `registry`) and
  `internal/recovery/*` have their own writers, unchanged.

G-04's rules for a torn origin frame are untouched.

`segment.Writer` users: `fsservice` (owner stream, group commit),
`transactions` (owner stream, no group commit), the volume initializers in
`daemoncli` and `nfsdev`, and tests. `transactions.Engine` blocks on an
append error (`uncertain journal append`) and protects or sends a frame only
after its receipt waited. A frame it never sent cannot be held by a partner,
so the undo is right there too. `Append` takes only newly authored records,
and replica import has its own path, so no frame from a partner is ever cut.

## (6) J0

**Order in `fsservice.New`:**

1. `checkRoots`
2. `scanReservations` (workspace directory only, no frames)
3. `startAnchor`, which runs J0 on every branch
4. `discover`, `removeTorn`, the first reader
5. `replayOrReuse`, or `Reopen` for an in-process restart
6. `NewWriter`

`startAnchor` branches:

| Branch | J0 |
| --- | --- |
| Reuse off | every segment |
| No store | every segment |
| Record unreadable | every segment |
| No floor | after the record's mark |
| Floor | from the floor (as m65) |

The fallback to genesis runs J0 again over every segment before its reader.
No index commit precedes J0 on any path.

- **Refusal:** a failed sync refuses the start
  (`TestFailedJ0RefusesTheStart`). `NewWriter` would have failed on the same
  disk anyway.
- **Cost:** one open, `fsync` and close per segment, plus one directory sync.
  Measured on Linux: 2 ms for 64 segments, 34 ms for 1,024, against 138 and
  183 ms for the read every start does. On ZFS, an `fsync` of a file with no
  dirty data finds no log records and returns quickly. Not measured there.
- **FreeBSD:** `syncExisting` opens segments `O_RDWR` (the files are 0600,
  and nothing chmods them), so no sync on a read-only descriptor occurs.
  `syncDirectory` (directory `fsync`) is the call `NewWriter` already makes
  at every start, so the NFS gates on the FreeBSD guests have run it.
- **New dependency:** with Reuse off a start now needs write access to every
  closed segment, not only the open one. A read-only copy of a journal can no
  longer be started for inspection. That is acceptable for the daemon, but
  the docs should say it (N3).

## (7) The first OPEN of a volume cut short

The rotation case is handled (the empty file is removed). The first OPEN, in
`initializeSource` or `nfsdev`, is not: gc5 cuts the file to 0 bytes, and
every start refuses with `TestEmptyFirstSegmentStillRefused`'s corruption.
Before gc5 the half OPEN refused as well.

**Likelihood:** low. It needs the pool to fill between the `mkdir`/`SyncDir`
steps and a write of a few hundred bytes. **Cost:** none in data. The init
command reports the error at once, and the volume never held anything.

**Not needed now.** A small later improvement: on a failed first OPEN, the
initializer removes the file it just made with `O_EXCL` and syncs the
directory, so init can be re-run. Or the refusal names the case: "volume
never initialized: OPEN incomplete; re-run init". (N2)

## (8) Mutants and my own cases

Each was applied alone, with the matching tests run.

| # | Mutant | Result |
| --- | --- | --- |
| M1 | the undo does not truncate | killed (`TestFailedWriteIsUndone`, `TestShortWritePoisonsAndIsUndone`, fsservice) |
| M2 | the undo does not sync | killed (`TestUndoKeepsPendingFrames`, `TestFailedUndo/sync`) |
| M3 | truncate to `offset+1` | killed |
| M3b | truncate to `offset-1` | killed |
| M4 | the write's error is dropped, only the undo's is reported | killed (`TestFailedUndo`) |
| M5 | the undo uses the caller's canceled context | killed (`TestUndoRunsWithACanceledContext`) |
| M6 | a short count without an error is not undone | killed (8 arms of `TestFailedWriteIsUndone`) |
| M7 | no J0 with Reuse off | killed (`TestStartSyncsBeforeItCommits/reuse-off`, `TestDefaultStartOnlyAddsJ0`, `TestFailedJ0RefusesTheStart`) |
| M8 | no J0 without a store | killed (`.../empty`, `TestRedoAfterUnsyncedTailDropped/trim-off/fresh`) |
| M9 | no J0 when the record is unreadable | **survives** the J0 tests (N1) |
| M10 | no J0 over a record without a floor | killed (`TestRedoAfterUnsyncedTailDropped/trim-off/after-j0`, `after-p1`) |
| M11 | no second J0 before the fallback rebuild | killed (`TestFallbackSyncsTheWholeJournal`) |

**Own case `TestZZgc5UndoThenPowerCut`** (segment package, throwaway):

- **What it does:** a completed undo of a record, SEAL or OPEN write cut in
  half with ENOSPC, then a simulator power cut in Lose, Keep and Tear modes,
  60 seeds each.
- **Result:** every seed opens with every earlier frame.
- **With M2 applied:** it also passes. The simulator never brings a half
  frame back once the truncate is in its cache, so it cannot model the risk
  the undo's sync guards against: writeback of the half page while the size
  change is lost. The sync is therefore pinned only through the pending-frame
  and failed-sync tests, not by a power-cut test (N5).

## (9) Trial merge

On a detached worktree: ab72351f, then `origin/2c5-merge` (ac731bbe), then
`origin/bb5-merge` (d9c8b82a). Both merges are automatic and conflict-free;
`docs/spec/Durability/03-reuse-trim-performance.md`, `Configuration.md`,
`Index.md` and `record/wire.go` merged without conflicts.

Results on the merged tree:

- `go vet ./internal/...`: clean.
- `go test -count=1` passes for:
  - `journal/...`, `fsservice`, `storage`;
  - `transactions`, `daemoncli`, `nfsfront/...`;
  - `storage/storagecrash`: STORAGECRASH_RESULT.

2c5 adds the journal reserves (`admitJournal` refuses before the first
append), which make the undo rarer, and `unused`, which does not overlap with
the undo (see (1)). bb5 touches `origin_source_*` and the snapshot code,
neither of which uses `segment.Writer`.

## NON-BLOCKING

- **N1, M9 survives.** `startAnchor`'s J0 for "store but no readable record"
  is killed by no test. Usually the fallback J0 covers it: `Recover` refuses
  a store without a record, and the rebuild syncs everything first. It is not
  equivalent, though. `KeptRecord` also answers "not found" when bolt fails
  to open (a lock timeout), and always when the data filesystem has no
  `HostPath`. In both cases `Recover` can still open the store and reuse it,
  and only this J0 then covers the redo commit. A test is needed: a data
  filesystem without `HostPath`, or a `KeptRecord` forced to not-found, with
  Reuse on, Trim off, and the P16 power cut. Without J0 it must fail.
- **N2, first OPEN.** See (7): remove the new empty file on a failed init,
  or name the case in the refusal. This can wait.
- **N3, write access.** With Reuse off every start opens every closed segment
  `O_RDWR`. Say so in Durability part 3 (J0, "The default path"), so that
  nobody starts a read-only copy expecting the old behaviour.
- **N4, ZFS.** The truncate on a full pool or at quota, and J0's cost, are
  argued from OpenZFS behaviour, not run. A quota test in a disposable guest
  (fill to EDQUOT inside a frame, then stop, raise the quota and start)
  should come before the canary. The commit lists this gap honestly.
- **N5, the undo's sync and power cuts.** The simulator cannot show what the
  sync protects. Either note that in `TestUndoPowerCut`'s comment, or add a
  simulator mode in which a write is durable and a later truncate is not. The
  sync itself is correct, and two tests kill its removal.
- **N6, docs.** The Journal-format and Durability text matches the code. One
  phrase overstates: "If the cut itself fails, or a kill or a power cut comes
  before it is durable, half a frame can be left". After a kill, J0 at the
  next start makes the cut durable. Only a power cut before writeback can
  bring the half frame back.

**PASS**

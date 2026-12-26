# HomelabFS concurrency and performance

> **What:** The concurrency and performance design: write cost, scheduling,
> fairness, measurement and the admission component. **When:** Before
> performance work or a change to the write path's cost. **Sections:** Write
> cost must not grow with stored data (Paul, 2026-12-17; per-dimension
> numbers, f55 journal history, S2 lazy plan, S4a, user-visible cost before
> and after over NFS, task 065, after S4, and after S6 journal trim, 2026-12-18; the S6b redo bound, 2026-12-19; path walks, oc5); Work scheduling
> and connections; Shared Go core; Disk and fairness; Measurement and tests;
> Implemented admission component; Initial transport measurements; Canary
> acceptance profiles. This summary is not normative; the text below decides.

[Architecture overview](Architecture.md)

Design for parallel independent workloads from the start, with bounded resources and configurable connection counts. Add concurrency when measured bottlenecks justify it; do not weaken ordering, durability, or fencing to improve throughput. No distributed HomelabFS performance measurements have been made yet; transport-only PoC measurements are listed below.

## Write cost must not grow with stored data (Paul, 2026-12-17)

Paul: "writes should not be slower the more data is stored".

The work for a write of a given size, including its commit, must not grow with
journal history, the size of the file, the number of files or the total data on
the volume. Lookup costs that grow logarithmically (trees, indexes) are
acceptable, as is bounded background work such as checkpoints, if it does not
hold up writes. ZFS itself may slow down on a nearly full pool; that is outside
this rule.

**Met for the counted write work since storage step S4a** (below): all
four dimensions are flat, and since S4a A3/A4 so are the in-memory catalog
work per apply and the reap; since S4b rmdir, rename and reclaim seek
instead of scanning, and the catalog lives in `index.db`. History: task `455` measured, directly on the service, 9.7 ms per 4 KiB
write in a 64 KiB file and 76 ms in a 4 MiB file, and an average of 7.6 ms over
10 writes against 35.9 ms over 160. Task `i55` measured all four dimensions
(below; all four grow) and keeps regression tests; `f55` fixes history, `g55`
fixed file size (storage step S3, below), S2 (`7z4`, below) took the
whole-catalog work out of planning, S2 and S3 together bound total data, and
S4a A2 (`m55`) bound files. Durability
and recovery checks may not be weakened for this. The NFS guest gate waits for it.

### Measured per dimension (task i55, 2026-12-17)

Cloud container, `os` backend, local validation service, directly on
`fsservice` (no NFS). One unit is a 4 KiB overwrite plus a `FileDurability`
sync (the unit of task 455), averaged over 5 units. Counters per unit:
SHA-256 input (of it, stored file payload), encoded bytes (journal records and
catalog images), journal records and bytes read back (by the `Recover` scan
and by `segment.Reader`, so each frame counts twice), catalog items visited by
whole-catalog passes, physical bytes read and written and fsyncs over all
roots. Time is indicative only; the bounds are on the counters. Files (c)
are empty, created one command each, so their history grows too; stored data
(d) sits in other files of up to 4 MiB beside a 64 KiB target.

| Dimension | Point | Hashed (payload) | Encoded | Reread records / bytes | Visited | Read | Written | fsyncs | Time |
|---|---|---|---|---|---|---|---|---|---|
| (a) history | 10 commits | 1.0 MiB (192 KiB) | 450 KiB | 74 / 274 KiB | 17 | 466 KiB | 14 KiB | 38 | 9 ms |
| | 160 commits | 5.4 MiB (192 KiB) | 2.7 MiB | 674 / 1.7 MiB | 17 | 1.9 MiB | 34 KiB | 38 | 59 ms |
| | 1000 commits | 30.2 MiB (192 KiB) | 15.4 MiB | 4034 / 9.8 MiB | 17 | 10.0 MiB | 147 KiB | 38 | 260 ms |
| (b) file size | 64 KiB | 740 KiB (192 KiB) | 295 KiB | 34 / 175 KiB | 17 | 367 KiB | 13 KiB | 38 | 5 ms |
| | 1 MiB | 9.2 MiB (3 MiB) | 3.1 MiB | 34 / 2.0 MiB | 17 | 5.0 MiB | 13 KiB | 38 | 20 ms |
| | 4 MiB | 36.2 MiB (12 MiB) | 12.1 MiB | 46 / 8.1 MiB | 17 | 20.1 MiB | 13 KiB | 38 | 50 ms |
| (c) files | 1 | 753 KiB (192 KiB) | 304 KiB | 40 / 178 KiB | 28 | 370 KiB | 15 KiB | 56 | 6 ms |
| | 100 | 1.9 MiB (192 KiB) | 1.2 MiB | 634 / 498 KiB | 1117 | 690 KiB | 194 KiB | 1838 | 87 ms |
| | 1000 | 12.7 MiB (192 KiB) | 9.3 MiB | 6034 / 3.3 MiB | 11017 | 3.5 MiB | 1.8 MiB | 18038 | 932 ms |
| (d) stored data | 64 KiB | 1.3 MiB (384 KiB) | 500 KiB | 44 / 308 KiB | 28 | 692 KiB | 15 KiB | 56 | 10 ms |
| | 4 MiB | 36.8 MiB (12.2 MiB) | 12.3 MiB | 56 / 8.2 MiB | 28 | 20.4 MiB | 15 KiB | 56 | 62 ms |
| | 32 MiB | 289 MiB (96 MiB) | 96.5 MiB | 218 / 64.3 MiB | 105 | 160 MiB | 32 KiB | 182 | 369 ms |

Every dimension grows. Causes, from the counters and the code:

- **History (f55, fixed: see below).** Before f55, after each commit the service opened a fresh reader
  from sequence 1 (`Service.reader`). Opening it runs `segment.Recover` over
  the whole stream, then `apply.Advance` reads the whole stream again through
  `segment.Reader`: two full passes. Each pass hashes every frame (segment
  digest) and re-encodes and hashes it (`record.ReferenceTo`); `Advance`
  adds the history digest, and `effectIdentity` re-encodes and hashes every
  earlier effect. One unit rereads about four records per earlier commit
  (two frames per commit, each read by both passes).
- **File size (g55).** Write data travels in journal records, so a large
  file is also a large history (above). In addition `storage.Export`, which
  runs three times per unit (planning the write, planning the sync, and in
  `Advance` after the commit), hashes the full payload of every regular file:
  3 x 4 MiB for a 4 MiB file.
- **Number of files (new task).** Every `Export` fsyncs each object's two
  files and four directories (6 fsyncs per regular file, 5 per directory,
  per export) and copies the
  whole catalog; `newPlan` (plan.go:31, :34) and `admitPlan` visit every
  object and entry; each commit encodes and writes a whole catalog image to
  the progress root. These images are never removed and count against
  `apply.Config.MaxProgressBytes` (256 MiB, cumulative per service), so a
  volume with a few hundred files stops with NO_SPACE: creating files one
  by one failed at the 378th file. The measurement raises that budget.
- **Total stored data (new task).** `Export` hashes the payload of every
  file on the volume three times per unit, and the data's journal records
  are reread as history.

Regression tests (`internal/fsservice/write_scaling_test.go`, counters in
`internal/workstats`): `TestWriteWorkBoundedByHistory` (10 vs 100 commits),
`...ByFileSize` (64 KiB vs 4 MiB), `...ByFiles` (1 vs 50 files) and
`...ByStoredData` (64 KiB vs 16 MiB) allow every counter at most twice the
small point plus a small constant. History is bounded since f55, file size
since g55 and stored data since S2 and S3 together (below); files is marked a
known failure (it skips, naming "new task needed"). A marked test that comes
within its bound fails until its mark is removed, so the bound turns on.
`TestWriteWorkCountersAllCounted`, `TestPlanPassesCountVisited` and
`segment.TestReadBackCountsRecoverAndReader` pin every hook, so a lost hook
cannot make a dimension look bounded.
`HFS_I55_MEASURE=1 go test ./internal/fsservice -run TestWriteScalingMeasure -v`
prints this table.

**History: journal reread fixed (task `f55`, 2026-12-17).** Before, every
protected mutation (`fsservice.journalProtected`) opened a fresh
`segment.Reader`, which ran `segment.Recover` over the whole owner stream.
`apply.Advance` then decoded every frame again and compared it with the history
already in memory. A CPU profile at 1000 commits put 96 % of the time there
(35 % `Recover`, 60 % `Advance`). Now each commit reads back only the frames it
appended (verified journal tail). The complete verification moved to open,
errors, an unexpected tail, takeover and checkpoints, and a paced background
check rereads old bytes (default one pass per 5 minutes). Under a load that
never pauses it still reads one 64 KiB piece per 100 ms, a fixed cost of at
most 640 KiB/s read and hashed off the commit path, about 2 KiB per commit at
300 commits per second, whatever the journal size; a full pass then takes up
to about 27 minutes at the 1 GiB journal ceiling (`TestPrefixCheckUnderSteadyLoad`).
What this weakens is
in [Durability](spec/Durability.md#journal-prefix-verification-task-f55-2026-12-17).

Counted by `TestCommitRereadBoundedByHistory` (simulator source, one Write plus
a FileDurability Sync, largest of the ten commits ending at each point). Times
before are one sample; times after are the mean of those ten commits:

| Earlier commits | Bytes reread before | Bytes reread after | Time before | Time after |
| --- | --- | --- | --- | --- |
| 10 | 26,054 | 1,466-1,752 | 5.0 ms | 1.2-1.4 ms |
| 160 | 347,302 | 1,466 | 64 ms | 1.4 ms |
| 1000 | 2,141,794 | 1,466 | 312 ms | 3.8 ms |

**Before S4a, still growing with history, not part of f55:** the remaining time at 1000
commits was `apply.applyNew`. It exported and encodes the whole catalog image
twice per applied effect, and writes it to the progress root. The image keeps
one receipt per applied slot forever (`storage` catalog `Receipts`), so its size,
the per-commit encode time and the cumulative progress budget
(`MaxProgressBytes`, 256 MiB) all grow with history. Fixing that changes the
image or progress format and needs its own design. Also growing without a trim:
the verified history kept in memory (every frame's bytes) and the restart time.
A restart reads the whole journal three or four times
([Readings of a start](spec/Durability/02-journal-verification-and-limits.md#readings-of-a-start-task-6m5-2026-12-26)).
On the test VM 289 files with 75 MB of journal start in 2.8 s, 3.0 s of CPU (task 6m5).

### Step S2 of the storage design: lazy plan (task `7z4`, `l55` part 1)

No format change. Every command used to export the whole store (copy every
object and name, fsync two files and four directories per object, hash every
regular file) and build its plan over that copy; the budget check then summed
every object. Now:

- The plan reads only the objects and names the command names, from the applied
  store at its installed position (`storage.ObjectAt`, `EntryAt`, `NamesAt`). A
  read after the store moved is refused `Stale`; a store failure during a plan
  blocks serving, as a failed export did.
- Budgets use running totals the store keeps in memory (objects, retired
  objects, names, receipts, an exact 128-bit byte sum) plus the plan's own
  changes. The store changes them with every apply; it rebuilds them by a full
  count when it loads a catalog wholesale (format, open, snapshot, projection).
- READDIR pages and the emptiness check of RMDIR and RENAME seek in a secondary
  in-memory order of the live names (a B-tree keyed by parent and raw name)
  instead of scanning and sorting every name in the volume.
- `Export` has left the planning paths of every command executed by the
  service (writes, syncs and reads). The export after each commit
  (`apply/advance.go`) stays until S3/S4, and so does the full export in
  `reap` (`fsservice/lifetimes.go`) after every UNLINK, RMDIR and RENAME when
  a reclamation policy is configured (none is by default). The controlled and
  logical paths, frozen and off by default, still plan over images.

Every check that ran per command, and where it runs now:

| Check | Before | Now |
|---|---|---|
| Object, name and operation budgets | per command, counts of a full image | per command, running totals plus the plan's changes; same result (test against the former formula at budgets set to the exact current counts) |
| Logical bytes budget | per command, sum over every object | per command, running byte total plus the plan's size changes; same result (same test; the D45 budget tests pass unchanged) |
| Totals are right | implied by the full sum | at open: full recount against the running totals and name order (`VerifyIndex`) and against the open-time export's count; any mismatch refuses to open (`IO`). After a journal replay this checks the per-apply updates of the whole replay. A store opened from an image (the frozen 9p restart) has just rebuilt its index from that image, so there the check covers only the comparison with the export. The random-sequence property test checks the totals after every command. |
| Budgets of the whole catalog at open | full image | unchanged (the open-time export and full-count check stay) |
| Store readable | per command (export) | per command (`Totals`, and every lazy read) |
| Plan reads one cut | implied by the copy | per lazy read: position must not move (new) |
| Per-object file checks of the export (private files, payload size equals the catalog size) and fsync of every object | before every command, after every commit, at open | after every commit and at open, unchanged; no longer before a read or a sync that commits nothing. No command changes the store between two commits, so each plan works on the state the last commit's export checked. A change made outside the service to the data root between two commits is found at the next commit, at the next read of that payload (`Store.Read` checks the payload file), or at restart, not by an unrelated read-only command. The sync's export fsynced payloads the previous commit's export had already synced. |
| Payload SHA-256 of the export | before every command, after every commit | after every commit and at open; on the planning path its result was never compared (Storage-core design, section 1) |

Counted work, i55's counters per 4 KiB write plus file sync, small point ->
large point. "Before" is main before S2 (with i55, before f55); "after" is this
change merged with main (f55 and i55 in), `TestWriteWorkBoundedBy*`:

| Dimension | Visited before | Visited after | Payload hashed before | after | Syncs before | after | Test |
|---|---|---|---|---|---|---|---|
| history (10 -> 100 commits) | 17 -> 17 | 6 -> 6 | 192 -> 192 KiB | 64 -> 64 KiB | 38 -> 38 | 16 -> 16 | passes (bounded since f55) |
| file size (64 KiB -> 4 MiB) | 17 -> 17 | 6 -> 6 | 192 KiB -> 12 MiB | 64 KiB -> 4 MiB | 38 -> 38 | 16 -> 16 | skips (g55): hashed, read |
| files (1 -> 50 others) | 28 -> 567 | 8 -> 106 | 192 -> 192 KiB | 64 -> 64 KiB | 56 -> 938 | 22 -> 316 | skips: encoded, visited, written, syncs, opens |
| stored data (64 KiB -> 16 MiB) | 28 -> 61 | 8 -> 14 | 384 KiB -> 48.2 MiB | 128 KiB -> 16.1 MiB | 56 -> 110 | 22 -> 40 | skips: hashed, read |

The plan's own part of Visited is constant (2 for a 4 KiB write, 1 for its
sync; `TestPlanWorkBoundedByCatalogSize` checks the planning step of every
command kind with 2 and 64 other files). What still grows is the export after
each commit in `apply.applyNew` and the catalog image it encodes and writes:
its Visited (every object and name), its fsyncs and opens (every object), its
payload hash (every regular file, once instead of three times) and the image
bytes. S3/S4 remove it. A READDIR page of 2 names visits 3 index entries
whatever the directory size (before: every name in the volume).

Every planning hook counts in `workstats.Visited`: 1 per object or name the
store plan reads, 1 plus the names returned for a name list, the image plan
and `countImage` per item, `admitPlan` per object the plan holds, the index's
full count at load and in `VerifyIndex`, and `Store.ReadDir` per index entry
passed. `TestPlanPassesCountVisited` pins each of them.

### File size after storage step S3 (task g55, 2026-12-17)

Store 3.0 keeps one SHA-256 per 4 KiB block in `data/index.db` (bbolt, 64 per
2 KiB record). A write hashes only the blocks it writes and one record per
256 KiB group it touches; `Export` takes the payload digest from the cached
group digests and reads no payload; every read verifies its blocks
([design](design/Storage-core.md) step S3, [layout](spec/Backing-store.md)).
Measured before f55 and S2 were merged (merged numbers below). Same cloud
container, same unit, 20 units averaged, run alternately against
`main` (before) and the S3 branch (after), the i55 setup (file written in
1 MiB commands, so the history grows with the file):

| File | | Hashed (payload) | Encoded | Reread bytes | Read | Index records | Time |
|---|---|---|---|---|---|---|---|
| 64 KiB | before | 967 KiB (192 KiB) | 411 KiB | 249 KiB | 441 KiB | - | 9.5-11.3 ms |
| | after | 781 KiB (**4 KiB**) | 411 KiB | 249 KiB | 249 KiB | 2 | 10.0-11.1 ms |
| 1 MiB | before | 9.4 MiB (3 MiB) | 3.2 MiB | 2.1 MiB | 5.1 MiB | - | 26.6-28.1 ms |
| | after | 6.4 MiB (**4 KiB**) | 3.2 MiB | 2.1 MiB | 2.1 MiB | 2 | 22.8-24.8 ms |
| 4 MiB | before | 36.4 MiB (12 MiB) | 12.2 MiB | 8.1 MiB | 20.1 MiB | - | 63.3-65.9 ms |
| | after | 24.4 MiB (**4 KiB**) | 12.2 MiB | 8.1 MiB | 8.1 MiB | 2 | 51.4-58.2 ms |

The file-size part is gone: payload hashed per unit is 4 KiB at every size
(it was three full files), payload read is zero (it was three full files),
and the index work is one record read and one written. **What still grows is
history**: writing a 4 MiB file put 4 MiB into the journal, and each unit
rereads, re-encodes and rehashes the whole journal (dimension (a), task
`f55`). So the user-visible time of task 455 (9.7 ms at 64 KiB against 76 ms
at 4 MiB) is now about 10 ms against 51-58 ms here, and needs `f55` to become
flat.

`TestWriteWorkBoundedByFileSize` therefore runs **without skip** from S3 on,
with two changes to separate the dimensions: every point journals the same
4 MiB of payload history (a smaller target is overwritten until it has), and
the bound covers payload bytes hashed and index records as their own
counters. Before the change it failed (red first): payload-hashed 192 KiB ->
12 MiB, read 8.5 MiB -> 20.1 MiB per unit. After: payload-hashed 4 KiB at
both points; hashed 24.5 MiB at 64 KiB against 24.2 MiB at 4 MiB (the history
of both). The other three dimensions stay marked known failures (history:
`f55`; files and stored data: the S4 work). Stored data (d) lost its payload
part too (full table rerun after S3): at 32 MiB in other files, payload
hashed per unit 96 MiB before, 4 KiB after; hashed 289 -> 193 MiB, read 160 ->
64 MiB, the rest being the history that wrote the data. History (a) and
files (c) are unchanged apart from the payload hashing (192 KiB -> 4 KiB).

**Merged with f55 and S2 (2026-12-17).** With the verified journal tail and
the lazy plan, `HFS_I55_MEASURE=1` gives, per 4 KiB write plus commit (one
run each, same container):

| Point | Hashed (payload) | Encoded | Read | Visited | Syncs | Time |
|---|---|---|---|---|---|---|
| file 64 KiB / 1 MiB / 4 MiB | 55 / 47 / 47 KiB (4 KiB) | 56 / 40 / 40 KiB | 4.9 KiB | 6 | 16 | 2.3 / 2.8 / 1.7 ms |
| stored data 64 KiB / 4 MiB / 32 MiB | 49 / 49 / 70 KiB (4 KiB) | 43 / 44 / 77 KiB | 4.9 KiB | 8 / 8 / 22 | 22 / 22 / 64 | 2.1 / 2.0 / 3.6 ms |
| files 1 / 100 / 1000 | 48 / 231 / 1888 KiB (4 KiB) | 43 / 402 / 3668 KiB | 4.9 KiB | 8 / 206 / 2006 | 22 / 616 / 6016 | 2.8 / 13 / 116 ms |

File size is flat (task 455's 9.7 against 76 ms is now about 2 ms at both
sizes). Stored data came within its bound (64 KiB -> 16 MiB: visited 8 -> 14,
syncs 22 -> 40, hashed 49 -> 58 KiB), so `TestWriteWorkBoundedByStoredData`
lost its known-failure mark and runs; what still grows there is the number of
files the data sits in (32 MiB is in more files than 4 MiB), which is the
files dimension. Before S4a, files (c) still grew with the export after
each commit (fixed by S4a A2, below).

**Storage step S4a, commit A2 (task m55, 2026-12-17).** Applying an effect
no longer exports the store and publishes a catalog image (only a frozen 9p
controlled suspend does, once per cut). `HFS_I55_MEASURE=1`, per 4 KiB
write plus commit, before (A1, `8f92647`) and after A2, same container, one
run each:

| Point | | Hashed (payload) | Encoded | Visited | Written | Syncs | Opens | Time |
|---|---|---|---|---|---|---|---|---|
| history 10 / 160 / 1000 | before | 48 / 68 / 180 KiB (4 KiB) | 42 / 82 / 307 KiB | 6 | 14 / 34 / 147 KiB | 16 | 7 | 2.9 / 4.3 / 5.6 ms |
| | after | 42.7 KiB (4 KiB) | 31.8 KiB | 3 | 8.9 KiB | **1** | 2 | 1.4 / 1.0 / 1.2 ms |
| file 64 KiB / 1 MiB / 4 MiB | before | 55 / 47 / 47 KiB (4 KiB) | 56 / 40 / 40 KiB | 6 | 21 / 13 / 13 KiB | 16 | 7 | 3.2 / 2.7 / 2.8 ms |
| | after | 42.7 KiB (4 KiB) | 31.8 KiB | 3 | 8.9 KiB | **1** | 2 | 1.2 / 1.1 / 1.4 ms |
| files 1 / 100 / 1000 | before | 48 / 231 / 1888 KiB (4 KiB) | 43 / 402 / 3668 KiB | 8 / 206 / 2006 | 15 / 194 / 1827 KiB | 22 / 616 / 6016 | 9 / 207 / 2007 | 2.5 / 17 / 127 ms |
| | after | 42.7 KiB (4 KiB) | 31.8 KiB | 3 | 8.9 KiB | **1** | 2 | 1.0 / 1.6 / 3.8 ms |
| stored data 64 KiB / 4 MiB / 32 MiB | before | 49 / 49 / 70 KiB (4 KiB) | 43 / 44 / 77 KiB | 8 / 8 / 22 | 15 / 15 / 32 KiB | 22 / 22 / 64 | 9 / 9 / 23 | 2.2 / 3.9 / 3.7 ms |
| | after | 42.7 KiB (4 KiB) | 31.8 KiB | 3 | 8.9 KiB | **1** | 2 | 1.3 / 1.1 / 1.9 ms |

Every counter is now the same at every point of every dimension; the one
fsync per unit is the journal's. `TestWriteWorkBoundedByFiles` lost its
known-failure mark, so all four write bounds run without a mark, and the
whole measurement takes 9.8 s instead of 150 s. Before A3, what still grew
was not counted here: the time at 1000 files (3.8 against 1.0 ms) was the
in-memory copy and check of the whole catalog in every `Store.Apply`.

**Storage step S4a, commits A3 to A6 (task m55, 2026-12-17).** A3 applies
each effect to a small overlay, checks only the keys it touches and merges
it once; the count rules are admission only. A4 reaps and releases without
a whole-catalog or whole-journal scan (`Store.Orphans`, `PinsOf`, release
frames kept from discovery). A5 adds the journal reserves, A6 the
background checksum pass. Same container, one run each, 16 against 2048
other files (the last row 1 against 1000):

| Measure | Before (A2) | After (A6) |
|---|---|---|
| write Apply, `TestApplyLocalMatchesFull` | 31 KiB -> 1.2 MiB allocated, 49 µs -> 1.5 ms | 21.4 -> 21.4 KiB, 28 -> 45 µs |
| reap, `TestReapWorkBoundedByCatalog` | visited 70 -> 8198, journal records 118 -> 12,310, encoded 96 KiB -> 9.7 MiB | visited 0 -> 0, records 2 -> 2, encoded 6.0 -> 6.0 KiB |
| rmdir Apply, `TestApplyWorkBoundedByCatalog` | grows | 7.8 KiB allocated, 34 -> 457 µs at A6; S4b B4: 13.0 -> 13.0 KiB, 35 -> 57 µs, unmarked |
| rename Apply | grows | 8.2 KiB, 32 -> 386 µs at A6; S4b: 12.5 -> 12.5 KiB, 36 -> 43 µs |
| reclaim Apply | grows | 3.6 KiB, 15 -> 155 µs at A6; S4b: 6.0 -> 5.4 KiB, 22 -> 77 µs |
| 4 KiB write plus commit, `HFS_I55_MEASURE=1`, files | 1.0 -> 3.8 ms | 0.95 -> 1.3 ms |

All `HFS_I55_MEASURE` counters are still the same at every point of every
dimension; encoded bytes per unit rose from 31.8 to 36.7 KiB because the
journal reserve (A5) encodes each frame once to size it before admission.
At A6 the rmdir, rename and reclaim rows grew in time only (emptiness and
pin lookups scanned the names and pins); S4b B4 replaced the scans with
seeks (`ent` range of one parent, `pinobj`), and the rows are no longer
marked. `TestManyRestartsManyFiles`
(800 files, 5 restarts by default; `HFS_MANY_RESTARTS=files,restarts`)
takes 26 s at 500 x 5 and 202 s at 1500 x 6 on the sim backend.

Reads (new, `TestReadWorkBoundedByStoredData`): one 4 MiB read (four 1 MiB
READs) of a 4 MiB file costs 4.85 ms with 4 MiB stored and 5.05 ms with
64 MiB stored, 4 visited, 16 index records, 4 MiB read, nothing hashed or
written. Before S2 the e55 review measured 64 READs of 64 KiB (not 4 MiB)
of a 4 MiB file over nfsfront: 10.2 s with 4 MiB stored and 28.8 s with
63 MiB stored, about 160 and 450 ms per READ (after: task 065, below).

NFS11-F1 over NFS (`TestNFS11F1Evidence`, nfsbudget default 64 MiB): before
A2, NOSPC at write 500 and the reopen failed with NO_SPACE; after A2 all
2,000 one-byte FILE_SYNC writes are acknowledged (14.3 s), the progress
roots hold 0 images, and the reopen succeeds in 7.0 s (replay of 8,010
frames; the per-apply catalog copy is most of it). After A3 the same reopen
takes 2.6 s (whole run 12.8 s).

### User-visible cost on main (task 065, 2026-12-17)

`main` at `8238c97` (f55, S2, S3, S4a A1+A2), Fedora 45 laptop, idle (load
0.4-1.2 on all runs). Direct: `HFS_I55_MEASURE=1` (one run). NFS: Linux
NFSv3 client, soft `timeo=600`, through the guard (task 665), cmd/hfs-nfs1-dev
with `--logical-bytes 134217728`; `tools/lab/nfs-cost.sh`, three runs (range);
nfs11: the orchestrator's guarded `nfs11-budget.sh` run. "Before": task 455,
the i55 table and the e55 review (nfsfront, and its nfs11 run), all above.

| Measurement | Before | After (065) |
|---|---|---|
| 4 KiB write+commit, direct, file 64 KiB / 1 MiB / 4 MiB (455 unit) | 9.7 / - / 76 ms | 1.6 / 1.6 / 1.5 ms |
| same, history 10 / 1000; files 1 / 1000; stored 64 KiB / 32 MiB | 9 / 260; 6 / 932; 10 / 369 ms | 1.5 / 1.6; 1.6 / 2.3; 1.6 / 4.0 ms |
| same over NFS, file 64 KiB / 1 MiB / 4 MiB (mean of 20) | - | 5.4-9.0 / 5.4-15.5 / 8.4-12.1 ms |
| same over NFS, 4 MiB / 60 MiB stored | - | 9.9-10.1 / 8.3-16.9 ms |
| 64 READs of 64 KiB of a 4 MiB file, 4 MiB / 60 MiB stored (O_DIRECT, remounted) | 10.2 / 28.8 s | 0.30-0.34 / 0.35-0.69 s |
| 4 MiB rewrite with fsync, 4 MiB / 60 MiB stored | 21.5 / 45.7 s (UNSTABLE + COMMIT) | 0.72-0.74 / 0.61-1.40 s |
| one 4 MiB read, direct, 4 / 64 MiB stored | 4.85 / 5.05 ms | 2.6 / 2.4 ms |
| nfs11: write-4mib / read-back / mmap MS_SYNC | 7.3 / 28.3 / 44.5 s | 0.4 / 0.2 / 0.5 s |

The direct counters are equal at every point (42.7 KiB hashed, 1 fsync); the
NFS spread is between runs, not a trend with size or stored data, and the
largest values came with the highest load. What still grows: the direct
time at 1000 files (2.3 against 1.6 ms) and at 32 MiB stored (4.0 ms, data in
many files) is the whole-catalog copy and check per `Store.Apply`, and the
reopen replays it per effect (7.0 s after 2,000 writes, above): both go with
S4a part 2 (A3 local apply; A4 bounded reap; A5 start without `Export`).
Rmdir, rename and reclaim scanned every name or pin, and the catalog stayed
in memory for the life of the volume, until S4b
([plan](design/Storage-core-S4-plan.md)).

### After storage step S4 (2026-12-18)

`main` at `44fd90a3` (S4a and S4b complete: the HFSIDX 2 index is the
catalog), same laptop and method as task 065 above, idle (load 0.6-0.9).
NFS: `tools/lab/nfs-cost.sh`, three runs (range), guarded (task 665).
Direct: `HFS_I55_MEASURE=1`, three runs. "065" is the table above.

| Measurement | 065 | After S4 |
|---|---|---|
| 4 KiB write+commit, direct, history 10 / 1000 commits | 1.5 / 1.6 ms | 1.6 / 1.6-1.7 ms (one run 3.8 / 3.8 ms, noise) |
| same, files 1 / 1000 | 1.6 / 2.3 ms | 1.6-1.7 / 1.7-1.9 ms |
| same, stored 64 KiB / 4 MiB / 32 MiB, btrfs | 1.6 / - / 4.0 ms | 1.5-1.6 / 1.6-1.7 / 3.8-4.6 ms |
| same, stored 64 KiB / 4 MiB / 32 MiB, tmpfs | - | 0.47-0.51 / 0.49-0.53 / 0.48-0.49 ms |
| 4 KiB write+commit over NFS, 4 MiB file | 8.4-12.1 ms | 1.7-2.7 ms |
| same over NFS, 4 MiB / 60 MiB stored | 9.9-10.1 / 8.3-16.9 ms | 1.7-2.6 / 1.8-4.2 ms |
| 64 READs of 64 KiB, 4 MiB / 60 MiB stored (O_DIRECT, remounted) | 0.30-0.34 / 0.35-0.69 s | 0.01-0.02 / 0.01 s |
| 4 MiB rewrite with fsync, 4 MiB / 60 MiB stored | 0.72-0.74 / 0.61-1.40 s | 0.18-0.29 / 0.19-0.47 s |
| rmdir / rename / reclaim Apply, 16 vs 2048 files | grew (scans) | 35 -> 57 / 36 -> 43 / 22 -> 77 µs, allocations flat (S4b rows above) |
| reopen after 2,000 one-byte writes (`TestNFS11F1Evidence`) | 2.6 s (after A3) | 1.5 s (two runs) |
| nfs11 soft-default (4 MiB with fsync, `timeo=30`) | FAIL KNOWN (EIO) | PASS in 0.2 s; required since 44fd90a3 |

**Flat:** every write and read row, against history, file size, number of
files and stored data. Every work counter is equal at every point (42.7 KiB
hashed, 8 index records, 1 fsync per 4 KiB write plus commit). The only
time that rises is the direct 32 MiB stored-data point on btrfs. That point
measures 5 writes right after writing 32 MiB without a sync, and the journal
fsync waits for the page cache to flush that fill. The same point on tmpfs
is flat (0.48-0.49 ms), and so is the NFS 60 MiB point in run 3 (1.8 ms), so
the rise comes from the disk, not from HomelabFS work. NFS write times vary
between runs (one 60 MiB run at 4.2 ms), not with size.

**Still grows:** the reopen. The index is a cache rebuilt from the journal
at every start, so start time grows with journal history (1.5 s for 4,008
frames). That is known until the journal is trimmed: S5 lets a restart
reuse a verified checkpoint, and S6 trims the journal behind it, which is
what bounds restart time (task k55). Rmdir, rename and reclaim times move within tens of
microseconds and their allocations are flat; they are no longer marked as
known failures.

### After storage step S6 (2026-12-18, task k55 part 2)

`TestTrimBoundsJournalAndRestart` (`internal/storage/storagecrash`), cloud
container (`uname -n`: `vm`), branch `claude/worker-card-task-hoikec`: 12
rounds of 100 harness commands, each round ending with a clean stop and a
reuse restart; 64 KiB segments, 2 KiB checkpoint interval. Wall time is
reported, not asserted (K16).

| After round | S5 (Reuse) journal | S5 frames read, restart | S6 (Reuse+Trim) journal | S6 frames read, restart |
|---|---|---|---|---|
| 1 | 6 files, 287 KB | 398, 170 ms | 1 file, 11 KB | 12, 6 ms |
| 5 | 23 files, 1.41 MB | 1,964, 833 ms | 1 file, 9 KB | 12, 13 ms |
| 9 | 41 files, 2.58 MB | 3,539, 1.36 s | 1 file, 11 KB | 13, 15 ms |
| 10-12 | writes refused (journal history limit, `NO_SPACE`) | - | 1-2 files, 9-19 KB | 6-18, 17-19 ms |

**Bounded with S6:** the journal on disk, the frames a start reads and
verifies, and the in-memory history follow the retained window, not the
history. **Still grows slowly:** the S6 restart (6 -> 19 ms) with the
catalog itself (the index pass at reuse recounts every catalog record);
retired allocations are not trimmed at S6 (reservation files are removed since
task vb5).

### After storage step S6b (2026-12-19, task m65 commit 8)

`TestRestartBoundedByHistory` and `TestRepeatedRedoBounded`
(`internal/storage/storagecrash/s6b_bound_test.go`; S6b plan section 6),
cloud container, branch `claude/m65-s6b-impl`: N one-byte writes over 4
files with Reuse and Trim on, a 32 KiB checkpoint interval, SIGKILLed at
`storage.payload-written` of the last write; then a redo pass cut right
after its L0 commit, then a pass that opens. Wall time is reported, not
asserted.

| N | L0 entries, syncs (pass 1) | frames redone | frames read | J0 files synced | pass 1, pass 2 |
|---|---|---|---|---|---|
| 4,000 | 3, 1 | 7 | 38 | 1 of 1 | 23 ms, 43 ms |
| 64,000 | 2, 1 | 6 | 64 | 1 of 2 | 233 ms, 465 ms |

A redo cut k = 1, 2 and 5 times (600 writes, 256 KiB interval) redid 63
frames in the open pass each time, wrote L0 once and reused it k times.
**On ZFS, in a VM, not on f3** (2026-12-24, rc5: measurements 1 and 2 of
plan 6 repeated on FreeBSD 15.1 under qemu on a workstation;
[logs and sums](lab/results/20261224-power-cut-r91-vm/about.txt)):

| N | L0 entries, syncs (pass 1) | frames redone | frames read | J0 files synced | pass 1, pass 2 |
|---|---|---|---|---|---|
| 4,000 | 4, 1 | 16 | 75 | 1 of 3 | 24 ms, 60 ms |
| 64,000 | 4, 1 | 13 | 44 | 1 of 1 | 165 ms, 409 ms |

With k = 1, 2 and 5 a cut pass redid at most 5 frames and the open pass 94
each time; L0 was committed once and reused k times. The times on f3's disk are not known.
**Bounded is the work, not the time:** the frames redone and read, the L0
entries and the J0 syncs follow the suffix, not N. **Still grows:** the wall
time of both passes (10x for 16x N here, 7x in the VM), with the receipts of
the catalog, as after S6.
**Finding (an S6 gap, not of the redo), fixed by q65:** with Trim on, the
service's set of operation IDs (`newUUID`) kept the pin and segment IDs
that no window drops, so a long trimmed run reached `NO_SPACE` at its ID
budget (about 13,000 one-byte writes with the default limits). The set now
follows the retained journal
([Operation IDs under Trim](spec/Durability/03-reuse-trim-performance.md#operation-ids-under-trim-task-q65-2026-12-22)).
The test still raises `Limits.Handles` and the operation limit.

### Path walks of a small write (2026-12-23, task oc5)

The walks of `vfs.OS` are 13-14% of a direct durable 4 KiB write on Linux (110
opens, about 0.16 of 1.15 ms). No directory handle is kept for it:
[measurement and reasons](spec/Local-io.md#cost-of-the-path-walk).

## Work scheduling and connections

Goroutines and network connections solve different problems. Goroutines overlap independent work and waits; adding them does not create network bandwidth, disk throughput, or independent TCP streams. Multiple logical volume streams can share one framed connection, but a congested stream can delay traffic behind it.

Recommended initial organization per active peer pair:

| Traffic | Initial handling |
|---|---|
| Authority/session control and replication acknowledgements | Small persistent control connection with bounded priority queues |
| Current synchronous and asynchronous replication | Persistent live-data connection, multiplexed fairly across volumes |
| Historical catch-up and snapshots | Separate bounded bulk connection opened when needed |

This is a starting design to benchmark, not a fixed optimal count. Extra connections use the same WireGuard tunnel; separate tunnels are not required. Give every connection the same membership/session validation, deadlines, revocation behavior, and recovery generation checks. An ACK may arrive on another connection only after the corresponding data has actually been accepted under the protocol.

Allow a capped pool of additional live-data connections when independent volumes queue behind one busy connection. Prefer assigning volumes to stable connections over striping every operation across all sockets. Move a volume only with a defined handoff/barrier or sequence-aware reconnect. Even with ordered TCP, multiple sockets and retries require explicit stream sequence checks. Parallel arrival never permits acknowledging past a missing required prefix.

## Shared Go core

Use bounded per-volume queues and ordered state machines, with shared workers for independent encoding, transfer, persistence, and replay tasks. Multiple independent dependency closures may run concurrently. The current [normal contract](spec/Replication-protocol.md#serial-grants-and-conflict-resolution) permits **one outstanding mutating grant per closure**, including its transactions. Queuing origins fairly does not permit speculative or pipelined grants within that closure. Do not require one global lock for all workload data.

Assign one framing writer per socket, or otherwise serialize complete messages, so concurrent goroutines cannot interleave message headers and bodies. Go permits concurrent calls on a net.Conn, but does not provide application message framing. Readers dispatch by volume/session/operation identity. Source: [Go net.Conn contract](https://pkg.go.dev/net#Conn).

Reserve credits in bytes and operations before admitting work. Bound global, per-peer, and per-volume queued and in-flight data, worker counts, and open connections. Retained partner data remains owned until safely persisted/transferred; buffer reuse must not invalidate a memory ACK. Slow disk or network applies backpressure rather than unbounded goroutine creation. Cancellation after operation acceptance does not imply rollback.

Increasing workers should respond to sustained queuing and available CPU/I/O/memory headroom. Shrink after an idle period, with hysteresis to avoid oscillation. Start with configurable limits and observability; automatic tuning is optional and must be justified by tests. Scaling down drains work; it must not abandon accepted operations or a required connection handshake.

## Disk and fairness

Run origin-local journal persistence and designated memory-recipient transmission in parallel as required by the write contract. Overlap independent closures while retaining the one-grant rule within each closure. Group commit may combine independent closures' journal appends, but each client waits for its covering durable boundary, protected result and publication conditions. Bound batching delay and preserve fsync barriers. Do not set ZFS sync=disabled or acknowledge unsynced journal data as a performance shortcut.

Prioritize live write latency and control traffic while guaranteeing background catch-up forward progress. Reserve a configurable bandwidth/I/O share for lagging replicas; starving them increases failover time and journal retention. Chunk snapshot transfers so one large transfer cannot monopolize resources. If continuing writes consume all catch-up capacity, throttle admission rather than promise eventual convergence without spare capacity.

Separate datasets do not isolate physical I/O on the same pool. Measure ZFS sync latency, pool saturation, guest NFS overhead, CPU use, allocations/GC, and lock contention before blaming the network. Use Go profiling/tracing and runtime metrics; keep profiling endpoints restricted (local, explicitly enabled debug builds only; metric exposition goes through the admin socket, see [Observability](spec/Observability.md#exposition-and-listener-gap-10-decision)). Sources: [Go diagnostics](https://go.dev/doc/diagnostics), [Go GC guide](https://go.dev/doc/gc-guide).

## Measurement and tests

Measure p50/p95/p99 latency, throughput, queue wait, local sync time, partner receipt time, commit/apply wait, in-flight bytes, memory/GC, connection utilization, and async lag. Break down the entire pod → NFS → journal/replication path. The metric names, labels, cardinality bounds, frontier gauges and alert rules are in [Observability](spec/Observability.md); latency histograms wait for measured bucket boundaries. A rough write lower bound is max(local durable append, synchronous delivery/receipt) plus dispatch and any required commit/visibility work; it is not a latency promise.

Benchmark one and many volumes; small sync writes, metadata operations, sequential transfers, and database workloads; healthy and slow peers; and live traffic during snapshot catch-up. Compare baseline versus extra connections while holding durability, cache settings, workloads, and resource budgets constant. A throughput gain that makes tail latency or catch-up unacceptable is not automatically an improvement.

Additional integration scenarios: change pool size under load; kill one data connection while its control connection survives; deliver ACKs before local processing sees the matching data; reconnect with duplicate frames; pause one volume while others progress; overload the receiver; and scale down with accepted work in flight. Require bounded resources, preserved ordering, fair progress, and no loss of acknowledged operations outside the established durability gap.

## Implemented admission component

Task `6r3` supplies [bounded admission and ownership](spec/Admission.md) in
`internal/admission`. Reservations charge bytes, operations, owner RAM, durable
origin-source space, dependency RAM, workers and connections globally and by
origin/volume. Isolated live, catch-up, recovery, control, dirty-drain and memory
pools have checked summed aggregate caps. A full live pool cannot consume
reserved control/drain/recovery/catch-up capacity. These are capacity and
dispatch guarantees; actual disk/network bandwidth shares require the consuming
I/O scheduler and remain an integration obligation.

Callers reserve the complete lifetime package before copying payloads, issuing
grants or allowing writable PTEs. The owner must include baseline, candidate,
every pinned logical version, source/claim/result dependencies, temporary copies
and separate recovery capacity. An arena retains its reservation through all
those lifetimes. Cancellation, fencing, reconnect and receipt timeouts do not
release an accepted obligation. Finishing a published grant returns its worker
and serial slot while retaining its owned bytes and source-space credits;
accepted release or protected transfer requires external protocol authority.
Raw receipt or RAM acceptance is never durable garbage-collection permission.

The component creates no waiting goroutines. Round-robin dispatch scans past
stalled closures and parked final operations, with separate reserved drain
workers so the final waiter cannot consume the resources required by its drains.
Its bounded component simulation uses owned payloads and synced replacement
files under overload and cancellation. It does not implement or verify normal
replication, physical cache revocation, distributed acknowledgements, source GC
or any live lab profile. The daemon's normal publication remains closed.

## Initial transport measurements

The [f3 / Rocky fio comparison](PoC-fuse-and-benchmarks.md) measures direct host ZFS, host Go FUSE, 9p, and 9p plus Go FUSE using identical buffered jobs. These results establish a preliminary transport baseline; they contain no replication or journal overhead and are not production targets.

## Canary acceptance profiles

The [numeric calibration profiles](spec/Acceptance-profiles.md) define bounded
synthetic latency, throughput, lag and recovery criteria with resource and
evidence requirements. Paul approved these calibration criteria on 2026-10-28;
no profile is calibrated, admitted or measured by that document.

Before canary acceptance, establish Paul-approved numeric profiles following
[deployment readiness](Deployment-readiness.md#release-acceptance-and-independent-recovery):
healthy/degraded p95/p99 latency, throughput, lag, catch-up progress, recovery
stages, and host RAM/CPU/I/O ceilings at a recorded workload size and backlog.
Calibration requires separately approved bounded runs. Record RPO by failure
mode, including the accepted volatile-partner loss window without inventing a
finite bound. Missing targets or measurements block acceptance; a test timeout
does not establish a production SLO. Use the same canary profile in runner assertions and test alert thresholds ([alert rules](spec/Observability.md#alert-rules)). Production RPO/RTO and full-workload sizing belong to the future project.

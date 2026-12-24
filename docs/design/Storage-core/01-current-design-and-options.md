# Storage core: one design for file size, files, catalog copies and journal trim, part 1 of 5: Current design, options and recommendation

> **What:** part 1 of 5 of
> [Storage core: one design for file size, files, catalog copies and journal trim](../Storage-core.md),
> lines 20-233 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the design this one replaced, options A to D with
> their comparison, what ZFS checksums cover, and why option C was chosen.
> **Sections:** 1. The current design in brief; 2. Options; 3. Recommendation.
> This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 1. The current design in brief

The journal is the only durable truth. Everything else is rebuilt from it.

| Part | What it does per command today | Where |
|---|---|---|
| `fsservice` | Every command, reads included, calls `Store.Export` and builds a plan over the whole image. | `execute.go:68`, `:72`; `plan.go:29` (`:31`, `:34` copy every object and entry) |
| | `admitPlan` sums the size of every object. | `mutation.go:526` (`:541`) |
| | A mutation appends MUTATION and COMMIT, flushes once, opens a fresh reader and calls `Advance`. It clones the whole selection (all effects since genesis) twice. | `service.go:387`, `:393`, `:400`, `:420`, `:438`, `:443`, `:390`, `:451` |
| | Start: read the whole journal (`discover`), `Replay` from genesis, `Export`, `admitPlan`. | `service.go:22`, `:290`, `:60`, `:71`, `:75` |
| `segment` | `Append` writes one frame; `Flush` is one file sync. A new reader or writer runs `recoverStream` over every segment. | `writer.go:77`, `:167`, `:315`, `:26`; `recovery.go:48` |
| | A retained suffix can be anchored by the previous SEAL. Nothing uses it in the service. | `recovery.go:54`, `types.go:64`; refused at `fsservice/service.go:564` |
| `record` | 144-byte header, CRC32C per frame, SHA-256 frame references. Not changed by this design. | `frame.go` |
| `apply` | `Advance` rereads the whole history, compares it byte for byte, rehashes every earlier effect, then per new effect: `Store.Apply`, `Store.Export`, `EncodeImage`, `publish`. | `advance.go:43`, `:50`, `:67`, `:98`, `:108`, `:115`, `:123` |
| | `publish` writes a full catalog image file, syncs it and the directory, writes and renames `APPLIED`, syncs again. Images are never deleted and count against `MaxProgressBytes` (256 MiB). | `progress.go:71`, `:78`, `:81`, `:94`, `:100`; `replay.go:152` |
| | `Replay` formats **new empty roots** and applies every effect from genesis, with one `Export` and one image per effect. A dirty store is never reused. | `replay.go:108`, `:147`, `:178`, `:191`, `:207` |
| `storage` | `Export` copies the whole catalog, fsyncs 2 files and 4 directories per object and hashes every regular file completely. | `image.go:98`, `:426` (`:428`, `:449`), `:456` |
| | `Apply` scans all receipts, copies the whole catalog, validates the whole catalog (for each directory, a scan of all entries), then writes the payload in place **without fsync**. | `catalog.go:23`, `:76`, `:84`, `:91`, `:512` (`:557`), `:715` |
| | `Read` returns payload bytes without any check. `ReadDir` scans all entries. | `catalog.go:199`, `:185` |
| | The catalog lives in Go maps. Defaults: 4096 objects, 16384 entries, 16384 operations for the life of the volume. | `types.go` (`Store`), `format.go:110` |
| `checkpoint` | `Publish`, `Recover`, `Trim`: a baseline is a full copy of every payload byte plus **every journal frame since genesis**, as one JSON file (192 MiB at most). `Trim` unlinks covered closed segments in ascending order with a directory sync after each. | `checkpoint.go:109`, `:174`, `:208`, `:273`; `apply/baseline.go:55`, `:59` |
| | Not wired: no code outside its tests imports the package. `fsservice` must never be trimmed today. | `checkpoint.go:95`; `docs/spec/Checkpoints.md` "Scoped v1" |
| `checkpoint/closure` | Verifies and captures the distributed closure manifest (E6). Pure functions, no service integration. | `closure/doc.go` |
| `retention` | `Calculate`: pure floors per stream over eleven categories; unknown blocks. `Trim` (RC20): ordered unlink for normal3 origin streams with anchors. Neither touches the v1 stream that `fsservice` writes. | `calculate.go:31`, `trim.go:154` |

Three `Export` calls per 4 KiB write plus sync: planning the write
(`execute.go:68`), after the commit (`advance.go:108`), planning the sync
(`execute.go:68`).

What the existing packages give `k55`:

- reusable: the anchored suffix in `segment` (`PreviousSeal`); the trim order
  of `checkpoint.Trim` (durable boundary first, ascending unlink, directory
  sync after each); the "every category known, unknown blocks" shape of
  `checkpoint.Grant` and `retention.Calculate`;
- not reusable: the v1 baseline. It copies all data on every checkpoint and
  keeps every frame for ever, so it bounds nothing.

A fact that shapes the design: the per-command hashing in `Export` checks
nothing. The hash goes into the image and is compared only by `storage.Open`
(`image.go:394`), which the service uses only on the frozen 9p restart path.
Today's real integrity argument is: the journal is verified on every commit, and
the payload is never trusted across a restart because it is rebuilt.

## 2. Options

Common to B, C and D: the store becomes a durable, reusable state. The journal
stays the write-ahead log. A checkpoint binds the store to one journal position.
Restart is "open the store, redo the journal suffix", not "rebuild from
genesis". Without that, restart time and journal size cannot be bounded.

- **A. Patch each cause.** Cache a hash per file, skip unchanged objects in
  `Export`, delete old images. Keeps the catalog in RAM and one image per
  commit.
- **B. Own format.** Catalog in RAM in an ordered tree. Delta log is the
  journal. Checkpoint is a full catalog snapshot file (chunked, checksummed),
  written in the background from a copy-on-write clone of the tree. Block
  checksums in a sidecar file per payload.
- **C. bbolt index, payload in block files (recommended).** One bbolt file
  holds catalog records, block checksums and the checkpoint record. The worker
  keeps the changes of the current interval in memory. A background committer
  writes one interval at a time into bbolt; that commit is the checkpoint.
  Payload stays in one file per object, updated in place in 4 KiB blocks.
- **C1. As C, but commit bbolt on every command, on the worker.**
- **D. Everything in bbolt**, payload blocks too.

`go.mod` already has `go.etcd.io/bbolt v1.4.3` as a direct dependency, used in
production code (then in the 9p bridge, removed by `d55`; now
`internal/index/bolt.go`). `github.com/google/btree`
(in-memory only) is an indirect dependency. There is no other storage engine.

### Comparison

One unit is a 4 KiB block-aligned overwrite plus a `FileDurability` sync, as in
`i55`. Bytes are logical bytes handed to the file system; see "ZFS record size"
below for what ZFS makes of them.

| | Today | A | B own | C bbolt | C1 | D |
|---|---|---|---|---|---|---|
| Bytes written per unit | 13 KiB (1 file) to 1.8 MiB (1000 files) | 5 KiB + one image (7 KiB to 1.8 MiB) | 9 KiB, plus up to 5 KiB amortised snapshot | 9 KiB, plus 0.05 to 2 KiB amortised | about 30 KiB | about 40 KiB |
| fsyncs per unit, on the command path | 38 (2 objects) to 18,038 | about 6 | 1 | 1 | 4 | 3 |
| fsyncs in the background | - | - | a few per snapshot | one per dirty file, 2 per checkpoint | - | - |
| Grows with | history, file size, files, data | files; file size on every change | nothing per unit; checkpoint and RAM grow with the catalog | log of the index size; each checkpoint also writes 8 bytes per free index page | log | log |
| Crash safety | rebuild from genesis | as today | our own snapshot and sidecar formats, tested in the VFS simulator | bbolt commit is atomic (two meta pages, copy-on-write pages); our ordering around it | as C | simplest: one atomic file |
| Code (rough) | - | 600 lines | 5,500 lines, 3 new formats | 4,500 lines, 2 new formats | 4,000 lines | 3,000 lines |
| Recovery time | all history, all data rewritten | as today | load snapshot (about 1 s per million records) + redo of one interval | open (milliseconds, plus the freelist) + redo of at most three intervals (five after a lost redo commit); after an unclean stop also the index check of D11 | open only | open only |
| RAM | whole catalog | whole catalog | whole catalog | page cache, plus the changes of at most two intervals (32 MiB; during recovery at most five, 80 MiB) | page cache | page cache |
| Replication fit | baseline = full copy | same | snapshot file is a ready transfer unit | checkpoint = position + digests; transfer by a copy of the index | as C | poor: one growing file |

How the numbers were estimated:

- Journal: `i55` row (a) rereads 137 KiB in 37 records at 10 commits, so a
  MUTATION with 4 KiB of data is about 4.4 KiB and a COMMIT about 0.4 KiB:
  4.8 KiB per unit, one `Flush` (`writer.go:315`).
- Payload: one 4 KiB `pwrite`; its fsync is done by the background flusher.
- bbolt: 4 KiB pages. A commit rewrites every touched leaf, the branch pages
  above it and one meta page, and calls `fdatasync` twice. It also writes the
  **whole freelist** on every commit (`tx.go:219`, `commitFreelist`): 8 bytes
  per free or pending page, whatever the dirty set. So a checkpoint costs
  O(dirty blocks x log n + free pages). The free pages are bounded by the index
  size (2 MiB of freelist per GiB of index if all of it were free) and grow
  after a mass delete. The design selects `FreelistMapType`, which makes
  allocation cheap, and keeps the freelist synced (**D1**): `NoFreelistSync`
  would move the cost to a scan of the whole index at every start. It can be
  turned on later, and off again, without a format change: bbolt 1.4.3 writes
  no freelist when the option is set (`tx.go:219`-`:226`), rebuilds a missing
  one in memory at open (`db.go:420`-`:422`), and writes one again when the
  option is switched off (`db.go:308`). C commits at most every 16 MiB of journal
  (about 3,400 units). Best case (one hot file, neighbouring blocks): about 40
  pages per checkpoint, 0.05 KiB per unit. Worst case (every unit in a
  different checksum group): about 1,750 pages, 2 KiB per unit. C1 pays about
  5 pages plus meta on every unit.
- An overwrite that does not cover whole blocks adds one 4 KiB read, and, the
  first time a block is touched after a cut, a 4.1 KiB pre-image and one more
  fsync, issued in parallel with the journal flush.
- Code size: from the code being replaced (`storage` 3,640 lines, `apply`
  1,464, plan and execute in `fsservice` about 620), plus about 500 lines for
  the in-memory interval layer, flusher and committer.

Why not the others:

- **A** does not meet the rule. A file hash must be recomputed over the whole
  file after every change, the image still grows with the number of files, and
  restart still replays all history.
- **B** is the honest alternative. Its checkpoint and its restart cost grow
  with the catalog, and the whole catalog, block checksums included, sits in RAM
  (256 MiB of checksums for 32 GiB of data; the lab guests have 2 GiB). Fixing
  that means writing our own on-disk tree.
- **C1** puts four fsyncs on every write for no gain: the journal already makes
  the write durable.
- **D** multiplies the bytes written by eight and puts all data in one file
  that never shrinks.

The weak point of C: bbolt needs a real file and `mmap`, so it cannot run on
`vfs.Simulator`. The simulator crash suites cannot tear bbolt pages. See
section 5.7 for how that is covered and what stays unproven until the lab test.

### What ZFS checksums cover and what they do not

Covered by ZFS: every ZFS block is checksummed from its parent pointer, so bit
rot, a write torn at device level, a device-level misdirected or phantom write,
and a lost flush of a whole transaction group are detected or cannot occur. A
file is never seen with half an old and half a new ZFS record.

Not covered by ZFS:

- **Bugs in our code.** A write to the wrong offset or the wrong file is a
  valid ZFS block.
- **Tearing between our files.** ZFS does not make "payload block, checksum,
  catalog record" one atomic step. A large `pwrite` may be split over two
  transaction groups.
- **Memory corruption** before ZFS computes its checksum.
- **A stale store.** `zfs rollback` or a restored snapshot is consistent for
  ZFS and wrong for us. Data and journal are separate datasets
  (`docs/Journal-storage.md`) and can be rolled back separately.
- **A replica's copy.** ZFS checksums cannot be compared between two pools.

So we need end-to-end checksums that our own code verifies, and a binding
between store and journal. We do not need to repeat ZFS's device-level work.

### ZFS record size

ZFS rewrites a whole record when any part of it changes. With the default
128 KiB record size a 4 KiB payload change costs up to 128 KiB on disk (before
compression), and every changed 4 KiB index page the same. The byte counts in
the table above are therefore a lower bound on a default dataset.

Recommendation, to be measured, not assumed (**D9**): `recordsize=16K` for the
data dataset, which holds both payload and `index.db`; the journal dataset
keeps the default, because it is written sequentially. 4 KiB records would
avoid all read-modify-write but cost more metadata, more fragmentation and
almost no compression. Task `o55` (S7) measures 4K, 16K and 128K: bytes written
to the pool per unit and the latency of one unit. If index and payload want
different sizes, the index moves to its own child dataset; that changes a path,
not a format.

## 3. Recommendation

Option **C**, behind a narrow `index` interface (**D1**, accepted by the
observer):

1. An index with logarithmic lookup holds the catalog, the block checksums and
   one checkpoint record. Commands read and change only the keys they name.
2. Payload stays in `objects/<aa>/<allocation>/payload`, in fixed 4096-byte
   blocks, each with a SHA-256 in the index (**D2**). Only written blocks are
   rehashed. Content is verified on every read and by a background pass.
3. A command fsyncs only the journal. Payload and index are made durable in the
   background; until then the journal suffix can redo them.
4. The per-commit image and `APPLIED` disappear from the write path. The
   checkpoint record in the index replaces them. Budgets are running totals.
5. One checkpoint mechanism: the bbolt commit of one interval. The journal is
   trimmed behind it (`k55`). `105` and `8r3` later add one condition ("no
   replica still needs this") and use the same checkpoint as the catch-up base.
6. **A checkpoint does not stall writes.** The worker never syncs payload,
   never writes or commits bbolt, never verifies the journal and never reads
   blocks back for a checkpoint. Section 5.3 gives the mechanism and section 8
   the bound for one write's wait.

Three actors:

- the **worker**: the single goroutine that runs every command, as today
  (`service.go:189`). It appends to the journal, writes payload blocks into the
  page cache and records index changes in an in-memory **interval layer** (an
  ordered map of changed and deleted keys). It reads through the layers first
  and through a short bbolt read transaction second;
- the **flusher**: syncs dirty payload files and new directories in small
  portions, all the time, and reads written blocks back;
- the **committer**: writes one closed interval layer into bbolt, commits, and
  does the clean-up and the trim.

The decision between bbolt and an own format is reversible: only the `index`
package knows bbolt. If the power-cut gate (`o55`) fails, option B's snapshot
format can be put behind the same interface without touching the other steps.


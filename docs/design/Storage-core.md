# Storage core: one design for file size, files, catalog copies and journal trim

Task `n55`, 2026-12-17, **revision 2** (after review round 1 and the
observer's decision; section 12 maps every point). Design only: nothing here is
implemented. It covers
`g55` (file size), `l55` (Export hashing and fsync), `m55` (catalog copy per
commit) and `k55` (single-node journal trim), and builds on `f55` (verified
journal tail). Evidence: task `i55`, `docs/Performance.md` "Write cost must not
grow with stored data".

**`fsapi.Filesystem` is kept unchanged** (`internal/fsapi/filesystem.go:146`,
one method, `Dispatch`). `fsapi.Command`, `fsapi.Result` and the NFS front end
do not change. All changes are below `fsservice`: in `storage`, `apply` and the
private parts of `fsservice`. The journal record and segment formats do not
change either.

Decisions are marked **D1..D10** and listed in section 10. Known limits are in
section 11.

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
production code (`internal/guestbridge/transport_ledger.go:191`,
`internal/controlledvalidation/provider.go:255`). `github.com/google/btree`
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
| Grows with | history, file size, files, data | files; file size on every change | nothing per unit; checkpoint and RAM grow with the catalog | log of the index size | log | log |
| Crash safety | rebuild from genesis | as today | our own snapshot and sidecar formats, tested in the VFS simulator | bbolt commit is atomic (two meta pages, copy-on-write pages); our ordering around it | as C | simplest: one atomic file |
| Code (rough) | - | 600 lines | 5,500 lines, 3 new formats | 4,500 lines, 2 new formats | 4,000 lines | 3,000 lines |
| Recovery time | all history, all data rewritten | as today | load snapshot (about 1 s per million records) + redo of one interval | open (milliseconds, plus the freelist) + redo of at most three intervals | open only | open only |
| RAM | whole catalog | whole catalog | whole catalog | page cache, plus the changes of at most two intervals | page cache | page cache |
| Replication fit | baseline = full copy | same | snapshot file is a ready transfer unit | checkpoint = position + digests; transfer by a copy of the index | as C | poor: one growing file |

How the numbers were estimated:

- Journal: `i55` row (a) rereads 137 KiB in 37 records at 10 commits, so a
  MUTATION with 4 KiB of data is about 4.4 KiB and a COMMIT about 0.4 KiB:
  4.8 KiB per unit, one `Flush` (`writer.go:315`).
- Payload: one 4 KiB `pwrite`; its fsync is done by the background flusher.
- bbolt: 4 KiB pages. A commit rewrites every touched leaf, the branch pages
  above it and one meta page, and calls `fdatasync` twice. With the default
  array freelist it also rewrites the whole freelist and scans it on every
  allocation, which grows with the file; the design therefore selects
  `FreelistMapType` and keeps the freelist synced (`NoFreelistSync` would make
  open a scan of the whole file). C commits at most every 16 MiB of journal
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

## 4. Formats

Formats change **without migration**: only disposable data exists. Every format
has a version, and a reader refuses any other version without rewriting
anything (`docs/spec/Versioning.md`).

### 4.1 New and changed

| Format | Change | Step |
|---|---|---|
| Store marker `format.json`, `HOMELABFS-STORE` (S14) | `major` 1 becomes **3**, both roles. Major 2 is reserved for E2 (`Emergency-format.md` l.866-873). A 1.0 store is refused. | S3 |
| `data/index.db` (new) | bbolt file. Bucket `meta`, key `format`: magic `HFSIDX`, major 1. | S3 |
| `data/preimage/<epoch>.log` (new) | magic `HFSPIMG`, major 1. | S5 |
| Progress root: `APPLIED` (`HFSAPPL` 1), `image-<workspace>-<n>.json` | Bytes unchanged. **No longer written per commit.** Written once per controlled suspend, for the frozen 9p restart path (section 9, S4). Removed with that path by `d55` (NFS10). | S4 |
| Catalog image JSON, `HOMELABFS-CATALOG` 1.0 (S16) | Off the write path at S4; kept as the export codec for `Capture`, transfer and the frozen 9p paths. Becomes **3.0** at S6: receipts cover only `(receipt_floor, sequence]`. | S6 |
| Limits | See the table below. Not a file format. | S4, S6 |

Limits after the change:

| Limit | Today | After |
|---|---|---|
| `storage.Limits.Objects` | live + retired, for the life of the volume (`mutation.go:537`) | **live objects only**. Retired allocations are counted and reported, not limited. |
| `storage.Limits.Entries` | live + removed names | **live names only**. Removed names are counted and reported. |
| `storage.Limits.Operations` | all receipts since genesis | receipts in the retained window |
| `apply.MaxFrames`, `MaxBytes`, segment `Limits.Bytes`, `Limits.Segments` | whole journal since genesis | retained journal |
| `apply.MaxProgressBytes` | images of every commit | images of controlled suspends only |

Index buckets. Integers are big-endian. Every value ends with a CRC32C over
key and value.

| Bucket | Key | Value |
|---|---|---|
| `meta` | `format`, `state` | format marker; checkpoint record (below) |
| `obj` | allocation UUID (16) | descriptor, attributes, symlink text, ledger revision, references, parent: the fields of `storage.Object` |
| `ent` | parent allocation (16), raw name | revision u64, target ObjectID (32): live names only |
| `tomb` | parent allocation (16), raw name | revision u64: removed names |
| `pin` | pin UUID | object, generation, incarnation, active |
| `pinobj` | allocation (16), pin UUID | empty: active pins by object |
| `ret` | allocation (16) | retired descriptor |
| `sum` | allocation (16), group u64 | 64 x 32-byte SHA-256, one per block; all zero = hole. The last block of a file is hashed padded with zeros to 4096 bytes. |
| `op`, `opid` | slot u64; operation UUID | receipt (UUID, SHA-256); slot |
| `del` | allocation (16) | epoch u64 of the checkpoint that recorded the reclaim |

Checkpoint record (`meta/state`), version 1:

- `epoch`, the checkpoint counter `K`;
- `through`: reference of the last journal frame the checkpoint covers (its
  cut); `applied`: reference of the last applied effect;
- `floor`: reference of the SEAL below which the journal is trimmed, or none;
- `next_floor`: the only SEAL the next checkpoint may raise the floor to;
- for `floor`, `next_floor` and `through`: history digest, selected-prefix
  digest and slot count at that frame;
- totals: live objects, retired, live names, removed names, pins, logical
  bytes, receipts;
- three local set digests (catalog = `obj`+`ent`+`tomb`+`ret`, payload =
  `sum`, ledgers = `pin`+`op`);
- last completed background pass; CRC32C.

A **local set digest** is the XOR of `SHA-256(bucket, key length, key, value)`
over all records. A change costs two hashes. It is for **accident detection on
this node only**: XOR of hashes is linear, and a client who chooses names and
contents can construct a different set with the same value. It is never sent to
another node, never compared between nodes and never written into an
authenticated field (section 4.3).

The history digest becomes a hash chain, `D(n) = SHA-256(D(n-1), length, frame,
selected flag)`, so that 32 bytes carry it across a checkpoint (**D5**,
accepted). Today it is one SHA-256 over all frames (`replay.go:235`), which
cannot be continued once frames are trimmed. It is an in-process value: only
`apply` computes it, `validationAuthorizer` ignores it, `BarrieredRestart`
compares it in-process (`restart.go:34`), and no file or message carries it.
`f55` has no code for it yet and should adopt the chain directly, so S5 need
not rewrite it. Required property test: for random histories and every cut,
the carried value equals a full recomputation from the first frame.

Pre-image log: a header (magic, major, volume, epoch), then records of
allocation, block number, 4096 bytes, SHA-256 of the bytes, CRC32C. Naming:
**`PRE(e)` holds the pre-images taken in interval `e`, the interval that ends
at cut `e`.** Their content is the block as it was at cut `e-1`.

### 4.2 Affected tests, messages and specs

- **Golden vectors that encode formats: none change.** Checked and unaffected:
  `internal/journal/record/testdata/`, `internal/journal/emergency/testdata/`
  (with `checkpoint/`, `control/`, `v21/`), `internal/snapshot/testdata/`,
  `internal/transport/testdata/`, `internal/fencebroker/codec/testdata/`
  (journal, object and wire formats); `internal/viewcontrol/testdata/`,
  `internal/controlledruntime/testdata/`, `internal/runtimeprep/testdata/`
  (`zq3-spec.json`), `tools/lab/testdata/`, `tools/lab/directlaunch/testdata/`,
  `tools/lab/retained9p/testdata/` (view, runtime and lab inputs; none holds
  store bytes).
- **Golden files that change when a step adds metrics:**
  `internal/metrics/testdata/node-merged.prom` and `volume.prom`, as soon as
  checkpoint, flusher, backlog or background-pass counters are exported (S3 on).
- **Golden test that gains a row:** `internal/compat/inventory`
  (`golden_matrix_test.go`; `storeFamily`, `markers.go:55`) must classify store
  marker and catalog 3.0.
- **Tests bound to changed behaviour:** `internal/apply` (`progress_test.go`,
  `replay_test.go`, `install_test.go`, `crash_test.go`, `advance_test.go`);
  `internal/storage` (all, they build stores from images); `internal/fsservice`
  (restart and crash tests, `write_scaling_test.go`);
  `normalnode.TestBaselineHashIsDomainSeparated` when the catalog becomes 3.0.
  **Must stay green unchanged through S4-S6:** `apply/restart_test.go`, the
  controlled-restart tests in `internal/fsservice` and
  `internal/controlledruntime/restart_test.go`.
- **Replication messages: none change**, and this design gives the closure
  checkpoint object (E6) no new source for its fields. See 4.3.
- **Emergency formats: no bytes change**, and no E2 reader exists (S8, S9,
  S20). One text is affected: `Emergency-format.md` l.866-873 defines the E2
  store unit as "the v1 marker and catalog schema with major 2". It must say
  which store layout an E2 unit uses once v1 is gone (`p55`).
- **Specs to rewrite with each step:** `Backing-store.md` (layout, apply and
  replay), `Storage-implementation.md`, `Apply-engine.md` (fresh rebuild,
  progress), `Checkpoints.md` "Scoped v1", `Journal-segments.md` (anchored
  open), `Durability.md` (section 6 below), `Versioning.md` S14-S19,
  `Takeover.md` l.1850 (L5 "fresh private roots").
- **Retired later, bytes untouched until then:** `internal/checkpoint` v1
  (`baseline-*.hfb`, `manifest-*.json`, `CURRENT`, S19) and the staging helpers
  in `storage/publication.go` (S17, S18). Neither is on a service path.

### 4.3 The authenticated digests of the closure checkpoint (**D10**)

`Checkpoints.md` l.20-21 calls the catalog and payload digests of the closure
manifest **authenticated**; l.640 defines `Catalog, Payload, Ledgers Hash`.
They must stay collision-resistant. They are **not** filled from the local set
digests.

Decision: when `105`/`8r3` wire E6, each of the three fields is a plain SHA-256
over the canonical ordered stream `(bucket, key length, key, value)` of its
buckets, taken from one consistent copy of the index at the checkpoint. That
costs one pass over the index per capture. A capture is rare (replica catch-up,
backup) and never on the write path. The copy is made by one sequential read
transaction (about 1 s per 256 MiB); the hash is computed from the copy, so no
read transaction is held while hashing. A collision-resistant incremental
multiset hash (LtHash with vetted parameters) is the alternative if captures
become frequent; that is a decision for `105`/`8r3`, not for this design. The
E6 layout and its golden vector do not change.

## 5. Crash and recovery argument

### 5.1 State, intervals and invariants

- `J`: the journal, v1 segments, unchanged. Segments are at most 8 MiB, so a
  SEAL exists at least every 8 MiB without any extra sealing.
- A **cut** `T(K)` is a journal position between two commands. **Interval `K`**
  is the frames in `(T(K-1), T(K)]`. The worker makes a cut by closing the
  current interval layer and dirty set and starting new ones. A cut does no
  I/O.
- `IDX(K)`: the index as committed by checkpoint `K`: the catalog after all
  selected effects up to `T(K)`, the checksum `c_K(B)` of every block `B`, and
  the checkpoint record. Checkpoint `K` is committed some time after cut `K`,
  while interval `K+1` is already running.
- `PAY`: the payload files. `PRE(e)`: the pre-image log of interval `e`.

Invariants. Each is established by one ordering rule.

- **I1, journal first.** A payload byte or an index record changes only while
  applying a frame that is already fsynced in `J`.
- **I2, payload before index.** Commit `K` starts only when every payload file
  written in interval `K` was fsynced by an `fdatasync` that began after its
  last write of interval `K` returned, and the directories of objects created
  in interval `K` are synced. A block written again after `T(K)` may hold
  newer bytes on disk at that moment; I3 covers it.
- **I3, pre-image before partial change.** Before a block that is not a hole is
  changed in part (partial overwrite, or cut by a truncate) **for the first
  time after the latest cut**, its old content, verified against the worker's
  current checksum, is fsynced in the pre-image log of the current interval.
  The payload write waits for that fsync. A block that was already written
  after the latest cut needs no pre-image. Because the rule counts from the
  cut and not from the commit, it needs no second version for blocks changed
  while checkpoint `K` is being flushed and committed: those changes belong to
  interval `K+1`, and their pre-images hold the content at `T(K)`.
- **I3a, log name before use.** The log of an interval exists, and its
  directory entry is synced, before the cut that starts the interval. A cut is
  refused until then.
- **I4, floor before unlink.** A segment is unlinked only when a committed
  checkpoint record names a floor at or above its last frame.
- **I5, deferred delete, one checkpoint behind.** A payload file whose reclaim
  was recorded by commit `K` is unlinked only after commit `K+1`.
- **I6, one writer per file.** Only the worker writes journal, payload and
  pre-image logs. Only the committer writes the index. The index is locked
  exclusively.

### 5.2 Command: order of every write and fsync

One mutating command (for example a 4 KiB write), all on the worker:

| Step | Action | Durable after it |
|---|---|---|
| W1 | Plan: read the named objects and names (layers, then index), check permission and budget totals, build MUTATION. | - |
| W2 | Append MUTATION and COMMIT to the open segment (`pwrite`). | - |
| W3 | Only if I3 applies: append pre-images to the current log, `fdatasync` it. | pre-images |
| W4 | `fdatasync` the segment (`Flush`). W3 and `Protect` run in parallel with it. **W6 starts only after both W3 and W4 returned.** | the command |
| W5 | `f55`: read back and validate only the new frames; extend the verified tail and the chain digest. | |
| W6 | Apply to payload: for a partly covered block read it, verify it, merge; `pwrite` whole blocks. No fsync. Note block, checksum and write sequence in the dirty set. | |
| W7 | Record the index changes in the current interval layer: `obj`, `sum`, `op`, `opid`, totals. | |
| W8 | Reply. | |

The only fsyncs a command waits for are W4, sometimes W3, and, when the 8 MiB
segment is full, the existing rotation in `Append` (`writer.go:116`-`:129`:
seal, rename, directory sync, new segment).

### 5.3 Checkpoint: nothing of it runs on the worker

**Flusher** (always running, off the worker). It starts a portion when 32 files
or 1 MiB are unsynced, or after 1 s. For each file in the portion:

| Step | Action |
|---|---|
| F1 | Note the file's last write sequence `s`. `fdatasync` the file. Then mark it synced through `s`. |
| F2 | For a created object: sync `identity.json`, its directory, the `<aa>` directory, and `objects/` if `<aa>` is new. |
| F3 | Read back each block written up to `s` and compare it with the checksum noted in the dirty set. If the block was written again meanwhile (its entry changed), skip it; the newer write gets its own read-back. A mismatch on an unchanged entry blocks the volume. |

F3 reads the page cache. It checks our write path and memory. It proves
**nothing about durability**; a lost fsync is covered only by the margins in
5.6.

**Cut `K`** (worker, no I/O): allowed when interval layer `K-1` has been
committed and `PRE(K+1)` exists durably (I3a). Triggers (**D7**): 16 MiB or
4096 frames journaled in the interval, 1024 files written in the interval, 60 s
with anything dirty, or `Close`.

**Committer** for checkpoint `K` (off the worker):

| Step | Action |
|---|---|
| C1 | Wait until the flusher has satisfied I2 for interval `K` (F1, F2) and finished F3 for it. |
| C2 | Check that the verified tail of `f55` covers `T(K)`. Frames of a closed segment that neither the tail (since this start) nor the background recheck (since the segment was sealed) has covered are verified now, here, off the worker. Normally that is nothing; it is never more than the retained journal. |
| C3 | Choose the floor: `next_floor` of record `K-1` if every pin allows it (5.5), else the old floor. |
| C4 | One bbolt write transaction: put and delete the records of interval layer `K`; update the set digests; delete `op`/`opid` at or below the floor slot; put the checkpoint record `K`. Commit: bbolt writes the pages, `fdatasync`, writes the meta page, `fdatasync`. |
| C5 | Reread the checkpoint record through a new read transaction and compare. |
| C6 | Tell the worker to drop layer `K`; it now reads those keys from the index. |
| C7 | Unlink the payload files that `del` lists with an epoch at or below `K-1` (I5), sync their directories, and remove those `del` records in the next commit. |
| C8 | Create `PRE(K+2)` and sync its directory (I3a). Delete `PRE(K-1)` and sync the directory. Kept after this step: `PRE(K)`, `PRE(K+1)` (in use), `PRE(K+2)` (empty). |
| C9 | Trim (5.5). |

A bbolt write transaction lives only for C4. No transaction spans commands.

**When background work falls behind.** Nothing grows without limit, and writes
slow down gradually before they wait:

| Resource | Soft limit: delay starts | Hard limit: the write waits |
|---|---|---|
| unsynced payload files | 256 | 1024 |
| unsynced payload bytes | 16 MiB | 32 MiB |
| current interval while the previous one is not yet committed | at its cut trigger (16 MiB, 4096 frames) | at twice the trigger |
| retained journal while trim is blocked by a pin or by commits | 4 intervals | `Limits.Bytes`, then NO_SPACE as today |

Between soft and hard limit each mutating command is delayed in proportion to
the excess, from 0 to 20 ms. At a hard limit a command waits until the flusher
or committer has brought the resource below it. Memory is bounded by the hard
limits: at most two interval layers and two dirty sets. The background pass has
no backlog; if it cannot finish in its time it reports that (section 6) and
delays nothing.

**Failures.** A failed commit, a failed `fdatasync` anywhere, or any mismatch
in F3 or C5 blocks the service. An fsync is never retried after an error. The
store is reopened through R1-R8 from the last committed checkpoint; the lost
interval layers are rebuilt by redo. When the data dataset is short of space
(less than two intervals plus index head-room free), new mutating commands get
NO_SPACE first, while flusher, committer and trim keep running, so the journal
does not fill behind a store that can no longer checkpoint.

### 5.4 Recovery

| Step | Action | Refuses when |
|---|---|---|
| R1 | Open the index. bbolt takes the valid meta page with the highest transaction number. Check marker, volume, root, record CRC. | marker or identity differ; no valid meta |
| R2 | Open the journal as an anchored suffix (`PreviousSeal`). The first segment's OPEN frame names the SEAL before it. That SEAL must be `floor` or `next_floor` of the record (`next_floor` covers a trim whose own commit was lost, 5.6). Older segments are leftovers of a trim: skip them, remove them in R7. Run the full `f55` verification from the anchor. | the first kept segment follows neither SEAL; any gap; a torn tail without repair authority (as today) |
| R3 | Find frame `through` in the journal and compare its reference. Recompute the chain digest from the anchor's stored digest up to `through` and compare. | frame missing or different, or digest differs: the store is ahead of or foreign to the journal |
| R4 | Authorize the selection (base at the anchor plus the effects since), as today. | authorizer refuses |
| R5 | Frames between the anchor and `through` are checked as bytes only (R2, R3). They are not applied and their references are not resolved: the checkpoint record covers them. Before any redo: make sure the pre-image logs of the current and the next interval exist with synced names (I3a); existing records are kept. | |
| R6 | Redo every selected effect after `through` through the normal apply path (W6, W7), with the original cuts replaced by cuts at the same triggers. One difference, only in redo: if an operation needs the old content of a block and the block on disk does not hash to the checksum redo currently holds for it, take a record from the pre-image logs whose SHA-256 equals that checksum. A reference of a redone effect to a frame at or below the floor is refused. | block differs and no pre-image matches; reference below the floor |
| R7 | Let flusher and committer finish a checkpoint. Finish `del` and trim leftovers. | |
| R8 | Serve. Start the background pass. | |

A refusal blocks the volume and preserves every file. Nothing is repaired by
guessing.

### 5.5 Trim (**D4**)

The floor trails. Record `K` names `next_floor`: the last SEAL at or below
`T(K-1)`. Checkpoint `K+1` may raise the floor to exactly that SEAL, or leave
it. It raises it only if every pin allows it: an unresolved PREPARED, and later
the replica floor of `105`/`8r3`. A pin whose position is unknown blocks.
Single-node input today: the PREPARED frames found in the retained journal.

| Step | Action |
|---|---|
| T1 | C3 chooses the floor; C4 commits it with record `K+1`, together with the new `next_floor`. |
| T2 | After that commit: unlink closed segments whose last frame is at or below the floor, oldest first, with a directory sync after each (the order of `checkpoint.go:273`). |

So after commit `K+1` the journal holds the frames after the last SEAL at or
below `T(K-1)`: intervals `K` and `K+1`, the running interval, and less than
one segment below. With the defaults that is at most 72 MiB at the hard limit,
unless a pin holds more.

What a retained frame may refer to (code S6 changes: `prior()`,
`operation.go:110`; the "sequence equals index plus one" check,
`replay.go:250`; the frame index, `journal_index.go:162`; `discover`,
`service.go:290`; all index history from the anchor, not from sequence 1):

- every COMMIT names the position before it as a dependency
  (`service.go:398`). For a frame at or below `through` that is not
  interpreted (R5). For a redone frame the dependency is at or above
  `through`, which the record or the retained journal contains;
- `prior()` looks up the MUTATION of a COMMIT or the PREPARED of an INSTALL. A
  redone effect lies after `through`; its MUTATION is the frame before it. A
  PREPARED older than the floor cannot exist, because it pins the floor.

### 5.6 A crash at each step, torn writes, a lost fsync, a stale checkpoint

"Lose", "keep" and "tear" are the three fates of unsynced data in
`vfs.Simulator`. A name is durable only after its directory was synced
(`simulator.go:114`).

**Redo lemma.** Let `o1..on` be the operations after the cut of the committed
checkpoint, each "set these bytes to this data" or "set the size to this
number". Let the disk hold, for every block and for the file size, the state
after any `oi` (a different `i` per block is allowed, and a torn block). Then
applying `o1..on` in order gives the state after `on`:

- size: after the first truncate in the list both runs have the same size; with
  no truncate the size is the maximum of the old size and all write ends in
  both runs;
- a byte written by some operation gets the data of the last such operation in
  both runs;
- a byte no operation writes is either dropped or zero-filled by the same
  truncate in both runs, or it keeps its value at the cut. Whether it still has
  that value is exactly what I2, I3 and the checksum decide: for a block no
  operation touches, the checksum must match; for a block touched in part, the
  old content comes from a matching disk block or a matching pre-image.

| Crash | What recovery finds | Why it is correct |
|---|---|---|
| in W2, W3 | Maybe a torn frame at the tail; maybe an unused pre-image. | Tail handling is today's. A pre-image is matched by content hash only, so an unused one is harmless. The command was not acknowledged. |
| after W4, before W6 | Frame durable, store untouched. | R6 applies it. |
| in W6 | Blocks of this command lost, kept or torn. | A fully covered block is overwritten from the journal. A partly covered block either still hashes to the checksum at the cut (lost), or is a hole (old content is zeros by definition), or was written earlier in redo (then it is exactly what redo wrote), or has a pre-image: I3 put it in the log, W4's rule made the log durable before the write, and I3a made the log's name durable before the interval began. |
| any time between cut `K` and commit `K` | Index at `K-1`. Payload anywhere between `T(K-1)` and the crash. `PRE(K)` and `PRE(K+1)` present. | Redo from `T(K-1)` over intervals `K` and `K+1`. A block first touched in interval `K` has its content at `T(K-1)` in `PRE(K)`. A block first touched in interval `K+1` has its content at `T(K)` in `PRE(K+1)`; when redo reaches that operation it holds the checksum at `T(K)`, which is what the pre-image hashes to. |
| in F1, F2 | Some files synced, some not. | No index record depends on it yet (I2). |
| in C4, pages written, meta not | bbolt's meta still names `K-1`. The new pages sit in space that was free in `K-1`. | Copy-on-write: no page of `K-1` was overwritten. As the row above. |
| in C4, meta torn | The torn meta fails its checksum; the other meta names `K-1`. | Same. |
| after C4 | Index at `K`. Every block written in interval `K` was synced after its last write of that interval (I2). A block written again in interval `K+1` may be newer or torn. | Redo starts at `T(K)`. For a block changed in part after `T(K)`, `PRE(K+1)` holds its content at `T(K)` (I3). |
| in C7 | Some `del` files unlinked, records still listed. | R7 repeats it; unlinking twice is harmless. Every file unlinked was reclaimed by commit `K-1` or earlier, so neither `IDX(K)` nor `IDX(K-1)` has the object live. |
| in C8 | `PRE(K+2)` missing or unnamed; `PRE(K-1)` present or gone. | No cut `K+1` happened without `PRE(K+2)` (I3a), so no pre-image was written to it. R5 creates it. `PRE(K-1)` is needed by no checkpoint that can still be opened. |
| before the commit that raises the floor | Old floor; all segments present. | Nothing was unlinked (I4). |
| in T2 | New floor committed; some old segments still present. | R2 skips segments wholly below the anchor and R7 removes them. A crash during redo itself changes nothing of this: the index is still at the old checkpoint and no pre-image log was deleted. Unlinking oldest first leaves no hole above the floor. |

Truncate, create and reclaim under redo:

- Truncate sets a fixed size. Redo repeats it in order. A block cut in the
  middle is a partial change (I3). A block dropped entirely needs no old
  content.
- Create is repeated. The object is not in the index, so whatever its
  directory holds came from the lost intervals and may be torn. Redo removes
  identity file and payload and writes them again (today `ensureObject` with
  `reset` only empties the payload, `format.go:167`, and `immutable` refuses a
  torn identity file, `publication.go:372`); later writes are redone. An
  object in the index is never created again, because allocations are never
  reused (`ret`).
- Reclaim only records `del` (I5), so a payload file that redo may still need
  is never missing, also not after a lost commit (below).

**Torn write.** Journal: CRC32C and the frame hash, as today. Payload block:
row "in W6". Index: bbolt never overwrites a page of the committed state; a
torn meta page falls back to the other one. Pre-image: CRC and content hash; a
bad record is as if absent. Checkpoint record: inside the bbolt commit, plus
its CRC.

**Lost fsync** (the device or host broke its promise; we detect, we do not
repair, with one exception):

- journal, frames at or below `through` while the index survived: R3 refuses;
- journal tail only, index older than the lost frames: acknowledged writes are
  lost without a trace, exactly as today;
- journal tail lost, but payload blocks of the lost frames reached the disk
  (journal dataset rolled back to a point after `through`): R3 passes. The
  blocks are ahead of the index. They are caught by the verify on the next
  read, by the old-content verify of the next partial write (W6), and by the
  background pass;
- payload at F1: the block does not hash to its checksum; the next read or the
  background pass refuses;
- pre-image: R6 finds a changed block without a pre-image and refuses;
- **index commit `K` lost: recoverable.** bbolt opens at `K-1`. Checked against
  everything that ran after commit `K`:
  - trim T2 unlinked segments up to the floor of `K`, which is `next_floor` of
    record `K-1`: R2 accepts that anchor, and every frame after `T(K-1)` is
    above it;
  - C7 unlinked only files that `del` listed at epoch `K-1` or lower: in
    `IDX(K-1)` those objects are already reclaimed, so redo from `T(K-1)` never
    writes to them;
  - C8 deleted `PRE(K-1)` and kept `PRE(K)` and `PRE(K+1)`: redo from `T(K-1)`
    needs exactly those two;
  - between two commits bbolt writes nothing, so the pages of `K-1` are intact.

  A loss of more than one commit ends in a refusal at R2 or R6.

**Stale checkpoint** (rollback or restore of the data dataset to a
crash-consistent snapshot): the index names an old floor. If the journal was
trimmed past its `next_floor`, R2 refuses. If not, redo brings the store
forward: the snapshot's payload and pre-images are as old as its index, which
is the "lose" case of the table.

**Our own misdirected write**: the hit block no longer matches its checksum;
F3, the next read or the background pass refuses.

### 5.7 What the simulator cannot check, and how it is covered

bbolt cannot run on `vfs.Simulator`. Three measures:

1. The `index` interface gets a second, in-memory implementation whose commit
   is atomic and which can be told to lose the last commit or to return to any
   earlier one. The simulator suites run the real journal, payload, pre-image,
   flusher and committer code against it and crash at every step of 5.2, 5.3
   and 5.5 under lose, keep and tear.
2. Kill tests on the OS backend with real bbolt: `SIGKILL` at every hook, then
   reopen and compare with an independent model.
3. A power-cut test in the FreeBSD lab on ZFS (`o55`): hard stop of a guest
   during writes, flushes, commits and trims, many rounds.

What measures 1 and 2 leave **unproven**:

- our use of the bbolt API: one write transaction per checkpoint, short read
  transactions, rollback of a failed commit, the map freelist;
- the lock between readers and a growing file. In bbolt 1.4 every read
  transaction holds `mmaplock` shared, and a commit that must grow the file
  remaps under the exclusive lock. A long read transaction would hold up the
  commit, and it pins every page freed meanwhile. The design therefore has no
  long read transaction (section 6), sets `InitialMmapSize` with head-room
  (twice the file size, at least 1 GiB of address space), and keeps the commit
  off the worker, so a remap delays the committer and, for the length of one
  `mmap` call, the worker's reads;
- `SIGBUS`: bbolt reads through `mmap`, so an I/O error on a read kills the
  daemon. That is a fail-closed stop followed by a normal recovery;
- the real order in which the bbolt file, payload and journal reach the disk
  under power loss. `SIGKILL` keeps the page cache and cannot drop unsynced
  data.

Only `o55` checks these. Therefore **S5 (reuse) and S6 (trim) each ship behind
a switch that is off by default** (`docs/Direction.md`, item 4) and stay off
until `o55` has passed. With reuse off, every start rebuilds from genesis as
today. On ZFS a mapped file is cached twice; the index is small, so this is
accepted.

## 6. Integrity: what is verified when

| Check | Today | New |
|---|---|---|
| Journal frame CRC and hash | whole journal on every commit | new frames on every commit; whole retained journal at open and after errors; closed segments by the background recheck (`f55`); anything still uncovered at C2 |
| Payload content | never on read; rebuilt from the journal at every start | every block on every read; every written block after its flush (F3); every block by the background pass |
| Catalog invariants | whole catalog on every apply | the touched objects and names on every apply; whole catalog by the background pass and at open of a restored store |
| Catalog bytes | SHA-256 of a full image per commit, compared only on the 9p restart path | CRC per record on every read; local set digests updated at every commit, recomputed by the background pass |
| Store and journal belong together | implied by rebuild | frame reference and chain digest in the checkpoint record (R3) |
| Budgets | summed over everything on every command | running totals; recomputed by the background pass (**D6**) |

**The background pass** never holds a long transaction and never runs on the
worker:

- it walks the buckets in key order in short read transactions (at most 256
  records or 4 MiB of blocks each) and remembers the last key;
- it keeps a running XOR of the records it has scanned. When the committer
  changes a key at or below the pass position, it applies the same change to
  that running value (two hashes, under a mutex the pass and the committer
  share; the worker never takes it). At the end the running value must equal
  the set digest of the newest record;
- it skips blocks in a dirty set; F3 covers those;
- it pauses under load like the `f55` recheck and also runs on idle volumes;
- its time grows with the index, which includes removed names and retired
  allocations (section 11). Target: one pass in 24 hours (**D7**). If a pass
  takes longer it is reported as a metric and a status reason; it delays no
  command. Any mismatch blocks the volume.

Weaker than today, with reason and compensating check:

| | Weaker point | Reason | Compensating check |
|---|---|---|---|
| V1 | A restart trusts the checkpointed store. It no longer rebuilds everything from the journal. | Restart time and journal size must be bounded. | Block checksums on every read, F3, the background pass, set digests, R3. Until trim is switched on, a failed check can still fall back to a rebuild from genesis. |
| V2 | The whole catalog is no longer validated on every apply. | It costs a pass over everything per command. | The local check is complete by induction: a valid catalog plus an operation whose touched objects and names are valid gives a valid catalog. The full check stays, in the background pass. |
| V3 | After a trim the node has one copy of old data, not two (store and journal). | That is what trimming means. | The floor trails by one committed checkpoint, which survives one lost index commit (5.6). F3 does not make a checkpoint safe to trim at; only the margin does. ZFS redundancy; later the replica condition. |
| V4 | A duplicate of an operation whose receipt was trimmed is not recognised by its receipt (**D3**). | The receipt table must be bounded. | Section 6.1: every kind is refused by a precondition that does not need the receipt, or has no effect. |
| V5 | The local set digest is weaker than a SHA-256 over a canonical image. | It must be updated in constant time. | It is local accident detection only. Authenticated fields use a canonical SHA-256 (4.3). |
| V6 | Journal prefix not reread on every commit. | `f55`; documented there. | `f55` background recheck; C2. |

Not weaker: **durability**. A command is acknowledged after the same journal
fsync and the same `Protect` as today (`service.go:415`-`:437`). The fsyncs
removed from the command path (payload, identity files, directories, images)
protected state that the retained journal can redo; they now happen in the
flusher, before the checkpoint that lets the journal be trimmed.

Stronger than today: reads are verified end to end; a misdirected write of our
own is detected.

### 6.1 D3: why a trimmed receipt is not needed (single node)

Today `storage.Apply` checks identity in two places: the receipt of the same
slot for an exact retry (`catalog.go:30`-`:37`, `:70`-`:75`), and a scan of all
receipts for "operation identity reused" (`:76`-`:80`). D3 keeps `op` and
`opid` only for slots above the floor.

Scope: **the single node only** (observer's decision). There, operation IDs are
made by the service (`newUUID`, `reservation.go:99`; for example
`mutation.go:36`, `execute.go:283`, `:339`),
and a duplicate can only come from a bug or from a journal that repeats an
effect. `105`/`8r3` must argue it again for replicas.

A duplicate is an effect frame, in the retained journal, of an operation whose
first effect was trimmed. It is applied without a receipt. This is what refuses
it, per kind. Revisions only grow, removed names keep their revision (`tomb`),
released pins stay (`pin`), retired allocations stay (`ret`):

| Kind | Refused by | Where today |
|---|---|---|
| Create, Mkdir, Symlink | the object exists with revision >= 1 while the edit expects 0; or the allocation is retired | `catalog.go:275`, `:271` |
| Write, Truncate, Setattr | the one object edit expects the old revision; the first apply raised it | `catalog.go:275` |
| Link, Unlink, Rmdir, Rename | each name edit expects the exact old name state and revision; the parent's object edit expects its old revision | `catalog.go:302`, `:275` |
| foreign-home fragment of Link, Unlink, Rename (object edits, no names) | object revision | `catalog.go:275` |
| Rename without name edits (same-object no-op, or a foreign-home fragment) | with object edits: object revision, as above. With none: not refused, and applying it again changes nothing in the catalog | `catalog.go:458`-`:463`, `:275` |
| HandlePin | the pin exists | `catalog.go:323` |
| HandleRelease | the pin is no longer active | `operation.go:84`, `catalog.go:326` |
| Reclaim | the object no longer exists; expected revisions | `catalog.go:335`-`:341` |

A refusal blocks the service and changes nothing: `Apply` validates on a copy
and touches payload only afterwards (`catalog.go:84`-`:106`); the new apply
path keeps that order.

What D3 gives up: a **different** operation that reuses an old, trimmed ID is no
longer refused for the reuse alone. Its effect is still checked like any other.
The only place an ID is stored is `Descriptor.Creation`; two objects could then
name the same creating operation. On the single node this needs a collision of
two random UUIDs. It is listed as a known limit (section 11). If the replica
argument cannot be made, the fallback is to keep `opid` for ever (24 bytes per
operation, the same growth class as `ret`) and bound only `op`.

Required tests (observer's condition): after a trim, a duplicate of a trimmed
**write, create, rename and unlink** is refused and neither catalog nor payload
changes; the same for mkdir, symlink, truncate, setattr, link, rmdir, pin,
release and reclaim; the no-op rename leaves the catalog unchanged.

## 7. How each finding is resolved

| Finding | Cause today | After |
|---|---|---|
| (a) history | `Recover` and `Advance` over all frames | `f55` tail; in-memory history and selection carry only the window since the anchor (`k55`) |
| (b) file size | full-file hash, three times | one SHA-256 over each written 4 KiB block; one 2 KiB group record |
| (c) files | 6 fsyncs per object per export; plan and budget over all objects; full image per commit | keyed reads; totals; no image; no fsync on the command path except the journal |
| (d) stored data | every file hashed three times | untouched files are not read |
| NO_SPACE at file 378 | images never deleted | no images per commit |
| restart, journal size, memory | replay from genesis; all frames kept | redo of at most three intervals; journal at most 72 MiB with the defaults |

`ReadDir` and the emptiness check become a seek in `ent`. Removed names live in
`tomb`, so a directory with many removed names stays cheap. A truncate costs in
proportion to the checksum groups it drops, 64 blocks per record.

## 8. Acceptance

1. `TestWriteWorkBoundedByHistory`, `...ByFileSize`, `...ByFiles` and
   `...ByStoredData` run **without skip** and the `knownFailures` map is empty.
   They count all work, background included, averaged per unit.
2. **Bound for one write's wait** (observer's requirement). New tests
   `TestWriteWaitBoundedBy{History,FileSize,Files,StoredData}` count the work
   done **on the worker** between admission and reply (bytes written, read and
   hashed, fsyncs, index records visited) and take the **maximum over single
   commands**, not the average. Each run spans at least three cuts, three
   commits, one segment rotation and one trim, so the commands that coincide
   with a cut, a commit, a rotation and a trim are in the sample. The maximum
   at the large point may be at most twice the small point plus a constant.
   The bound, with the flusher and committer keeping up:

   | A command waits for | At most |
   |---|---|
   | its own journal append and fsync | its frames, 1 fsync |
   | a pre-image fsync | 1, only for a partial block change |
   | its own payload and layer work | its blocks, O(log n) index reads |
   | a segment rotation | 4 fsyncs, under 1 KiB, once per 8 MiB of journal |
   | a cut | no I/O |
   | payload sync, index commit, journal verification, read-back, trim | **nothing** |

3. **Slow-down, not growth.** A test stops the flusher and the committer by a
   hook and keeps writing. It checks that the delay per command rises
   gradually from the soft limit, never exceeds 20 ms below the hard limit,
   that unsynced files, unsynced bytes, layers and retained journal never
   exceed their hard limits, and that writes resume when the hook is released.
   At a hard limit a command waits for at most the rest of one checkpoint,
   whose work is bounded by the hard limits (1024 file syncs, 32 MiB of
   payload, the pages of one interval) and does not depend on the volume. The
   same test runs at the small and the large point of all four dimensions.
4. A test bounds one checkpoint's background work by the dirty set, not by the
   volume (same two points per dimension).
5. Bounds per command, amortised over everything. `n` is the number of index
   records (it includes removed names and retired allocations, section 11),
   `w` the bytes written, `d` the blocks dropped:

   | Dimension | Bound for a write |
   |---|---|
   | history | O(1) |
   | file size | O(w / 4096 + log n) |
   | number of files | O(log n), no fsync but the journal's |
   | stored data | O(log n) |

   Lookup, getattr, create, unlink, rename, setattr: O(log n). Readdir:
   O(log n + page). Truncate: O(log n + d / 64). Checkpoint: O(dirty blocks x
   log n), in the background. Restart: at most three intervals of redo plus
   the freelist load. Journal on disk: at most 72 MiB with the defaults,
   unless a pin holds it.
6. The existing crash and recovery suites pass: `internal/apply`,
   `internal/storage`, `internal/fsservice`, `internal/journal/segment`, ported
   to the hooks of section 5. Every step of W, F, C, T and R has a crash test
   under lose, keep and tear, a lost index commit and a stale index. Named
   cases from the review: crash after the first pre-image of an interval with
   the log's data kept and an unsynced name impossible by construction (the
   test asserts no cut happens before the next log's directory sync); lost
   commit `K` after C7 unlinked files, with a redo that would have written to
   a reclaimed object; a block written in interval `K`, flushed, and partly
   rewritten in interval `K+1` before commit `K`.
7. Refusal tests: store ahead of journal, foreign journal, trimmed gap, changed
   block without pre-image, bad record CRC, marker 1.0, the duplicates of 6.1.
8. The chain digest property test of 4.1.
9. The controlled-restart tests named in 4.2 pass unchanged at every step.
10. No format golden changes except the compat inventory matrix.
11. Before a canary, and before the reuse and trim switches are turned on:
    `o55`.

## 9. Plan

One step, one merge, each with its own review; S5 and S6 each with a separate
durability review. Each step leaves main usable and updates specs and
`README.md` in the same change. `f55` is being implemented now and changes no
format. Observer's order: S2 may start once the crash review has passed, S3
after it; S5 and S6 only after the observer has seen this revision.

| Step | Task | Content | Relative to `f55` | Turns on |
|---|---|---|---|---|
| S0 | `i55` | Merge the counters and the four tests (still skipping). | independent | - |
| S1 | `f55` | Verified tail, background recheck. Recommended: the chain digest from the start. | - | history |
| S2 | `l55`, part 1 | Plan reads objects and names on demand from the store; budgets from totals kept in memory; secondary in-memory order for readdir. No format change. Export leaves the two planning paths. | independent of `f55` (touches `plan.go`, `execute.go`) | - |
| S3 | `g55` | `index` package (interface, bbolt, model). `sum` records, block-wise apply, verify on read, background pass. Marker 3.0. The store is still rebuilt at every start, so the index is a derived cache and no crash argument changes. | independent (touches `storage`) | - |
| S4 | `l55` part 2 + `m55` | Catalog records into the index; interval layer; local validation; totals and digests; checkpoint record; limits table of 4.1; `Advance` stops calling `Export` and `publish`. Still rebuilt at start. **The frozen 9p restart keeps working:** `SuspendRestart` (`apply/restart.go:35`) itself builds the image from the store at suspend time and writes that one image and `APPLIED` through the unchanged `publish`; `Reopen` and `storage.Open(image)` keep their contract. The progress root stays for that. | **after `f55`** (both change `Advance`) | file size, files, stored data |
| S5 | `k55`, part 1 | Reuse the store: flusher, committer, cuts, pre-image logs, deferred delete, recovery R1-R8, chain digest, back-pressure, write-wait tests, crash suites. **Behind a switch, off by default.** No trim: on any refusal the service may still rebuild from genesis. Own durability review. | after S4 | - |
| S6 | `k55`, part 2 | Trim T1-T2, anchored open that skips leftovers, receipt window with the tests of 6.1, history indexed from the anchor (5.5), window limits, catalog 3.0. **Behind a second switch, off by default.** Own durability review. | after S5 | bounded journal, memory, restart |
| S7 | `o55` | Lab power-cut test on FreeBSD/ZFS; record-size measurement (4K, 16K, 128K). Gate for the two switches and for `yr3`, `pv3`. | after S5 | the switches |
| S8 | `p55` | Remove `internal/checkpoint` v1 and `storage/publication.go` helpers; update `Emergency-format.md` l.866-873. | after S6 | - |
| later | `d55` (NFS10) | Removes the 9p code, and with it the controlled restart, `publish`, `APPLIED` and the progress root. | - | - |
| later | `105`, `8r3` | Add the replica floor to the trim; transfer a checkpoint (index copy plus verified blocks) as catch-up base; fill the E6 digests as in 4.3; argue D3 for replicas. | after S6 | - |

Why this order keeps integrity level at every merge: block checksums and
verify-on-read arrive (S3) before the per-command file hashing is removed (S4),
and the store is trusted across a restart (S5) one step before the journal that
could rebuild it may be trimmed (S6), and neither is switched on before the
power-cut test.

## 10. Decisions

| | Decision | Taken | Status | Alternative |
|---|---|---|---|---|
| D1 | Index engine | bbolt 1.4.3 behind `index`, map freelist, model index in the simulator, kill tests, `o55` as gate | accepted by the observer | own format behind the same interface |
| D2 | Block size and hash | 4096 bytes, SHA-256, 64 per record | accepted | 16 KiB blocks: a quarter of the index, more partial writes |
| D3 | Receipt window | receipts only for the retained journal; older duplicates fail closed (6.1); single node only | accepted with the tests of 6.1; replicas to be argued in `105`/`8r3` | keep `opid` for ever |
| D4 | Trim margin | the floor trails by one committed checkpoint | accepted | floor at the newest checkpoint: no recovery from one lost index commit |
| D5 | History digest | hash chain, 32 bytes in the checkpoint record | accepted with the property test | persist the SHA-256 midstate |
| D6 | Budget recheck | by the background pass, not before serving | accepted | full recount at open: restart grows with the catalog |
| D7 | Triggers and limits | cut at 16 MiB, 4096 frames, 1024 files, 60 s dirty, close; flush portions of 32 files or 1 MiB; soft and hard limits of 5.3; full pass within 24 h | accepted, changed in revision 2; to be tuned by measurement | - |
| D8 | Old packages | `internal/checkpoint` v1 retired by `p55`, not adapted | accepted | adapt its baseline |
| D9 | ZFS record size | 16K for the data dataset, default for the journal; measured in `o55` | new in revision 2 | 4K; separate dataset for the index |
| D10 | E6 digests | canonical SHA-256 over an index copy at capture; set digests stay local | new in revision 2 | LtHash, to be decided in `105`/`8r3` |

## 11. Known limits

- **Removed names (`tomb`) and retired allocations (`ret`) grow for ever.** One
  small record per name ever removed and per object ever reclaimed. They are
  no longer counted against `Objects` and `Entries`, so they do not stop a
  volume, but the index, the background pass and a capture grow with them, and
  `n` in the bounds includes them. `Checkpoints.md` l.38-39 asks for a
  specified and proved replacement before such evidence is compacted; this
  design does not attempt one. Accepted for now by the observer.
- **Operation IDs are unique only within the retained window** plus the
  randomness of a UUID (6.1).
- **The index file never shrinks.** Space freed inside it is reused.
- **A truncate costs in proportion to the dropped checksum groups**, and a
  reclaim of a large file likewise.
- **A hard limit makes a write wait** for background work (5.3). The wait is
  bounded by one checkpoint's work, not by the volume, but it is not zero.
- **Byte counts are logical.** What reaches the pool depends on the record size
  (D9), measured in `o55`.

## 12. Changes in revision 2

Review `REVIEW-n55.md` (round 1, blocked) and the observer's decision.

| Input | Addressed in |
|---|---|
| B1 pre-image log name not durable | I3a (5.1); C8 and the cut precondition (5.3); R7; rows "in W6" and "in C8" (5.6); test in 8.6 |
| B2 "redo from K-1" false after `del` unlink | I5 now one checkpoint behind (5.1); `del` carries its epoch (4.1); C7 (5.3); "index commit `K` lost" checked against trim, C7 and C8 (5.6); test in 8.6 |
| B3 S4 breaks the 9p restart | S4 row (9): `SuspendRestart` writes the one image itself; progress root kept (4.1); tests that must stay green (4.2, 8.9); removal moved to `d55` |
| B4 E6 digest weakened | 4.3 and D10: canonical SHA-256 at capture; set digest declared local only (4.1); V5 |
| B5 background pass can stall the worker | no long read transaction, running value shared with the committer, never on the worker (6); commit off the worker (3, 5.3); `InitialMmapSize`, hazard named (5.7) |
| B6 D3 proof | 6.1: correct code references, per-kind table, what is given up, fallback, tests; D3 limited to the single node |
| N1 pre-image naming | convention in 4.1; kept and deleted files in C8 |
| N2 bbolt freelist, `n` grows with history | `FreelistMapType` (2, D1); `n` defined in 8.5; section 11 |
| N3 `Objects` budget grows with history | limits table (4.1) |
| N4 failed commit, full dataset | "Failures" (5.3) |
| N5 checkpoint tail latency; C2 over all history before S6 | checkpoint off the worker (5.3); C2 verifies only uncovered frames; bound in 8.2 |
| N6 "verified" checks no durability | F3 note (5.3); V3 |
| N7 dependencies on trimmed frames | R5, R6 (5.4); "What a retained frame may refer to" with the code S6 changes (5.5) |
| N8 testdata list incomplete | 4.2, each directory named |
| N9 `objects/` directory sync | F2 (5.3) |
| N10 what the model index leaves unproven; switches | list in 5.7; S5 and S6 behind switches until `o55` (9) |
| N11 chain digest | 4.1; S1 row; property test (8.8) |
| N12 journal rolled back past `through` | "Lost fsync", third item (5.6) |
| N13 W6 must wait for W3 | W4 row (5.2); I3 |
| Observer: checkpoint must not stall writes | section 3 item 6 and the three actors; 5.3 |
| Observer: C2 only what tail and background have not covered | C2 (5.3) |
| Observer: trigger on dirty files, sync in small portions | flusher F1-F2, cut trigger of 1024 files (5.3) |
| Observer: read-back spread out or off the worker | F3 (5.3) |
| Observer: upper bound for one write's wait | table in 8.2; hard-limit case in 8.3 |
| Observer: gradual slow-down, no unbounded growth | soft and hard limits (5.3); test 8.3 |
| Observer: I2 and I3 for blocks changed again during the checkpoint | I2 and I3 restated on cuts (5.1); rows "between cut `K` and commit `K`" and "after C4" (5.6); test in 8.6 |
| Observer: acceptance test for one write's wait, checkpoint commands too | 8.2 |
| Observer: ZFS record size | "ZFS record size" (2), D9, `o55` (9) |
| Observer: tombstones and retired IDs grow for ever | section 11 |
| Observer: D3 single node with tests | 6.1 |
| Observer: D5 property test | 4.1, 8.8 |
| Observer: S7 is `o55`, S8 is `p55`; one step, one merge | 9 |

What changed in substance since revision 1: the worker no longer holds a bbolt
write transaction. It keeps one interval's changes in memory; a committer
writes them. Checkpoints no longer end on a SEAL that the checkpoint itself
writes; a cut is any command boundary, and the floor is the last SEAL below the
previous cut. That removes the seal, the payload syncs, the commit, the
verification and the read-back from the command path.

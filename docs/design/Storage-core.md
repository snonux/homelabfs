# Storage core: one design for file size, files, catalog copies and journal trim

Task `n55`, 2026-12-17. Design only: nothing here is implemented. It covers
`g55` (file size), `l55` (Export hashing and fsync), `m55` (catalog copy per
commit) and `k55` (single-node journal trim), and builds on `f55` (verified
journal tail). Evidence: task `i55`, `docs/Performance.md` "Write cost must not
grow with stored data".

**`fsapi.Filesystem` is kept unchanged** (`internal/fsapi/filesystem.go:146`,
one method, `Dispatch`). `fsapi.Command`, `fsapi.Result` and the NFS front end
do not change. All changes are below `fsservice`: in `storage`, `apply` and the
private parts of `fsservice`. The journal record and segment formats do not
change either.

Decisions taken under the standing rule "assume the default" are marked
**D1..D8** and listed in section 10.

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
  holds catalog records, block checksums and the checkpoint record. All commands
  work inside one open write transaction. A checkpoint is the commit of that
  transaction. Payload stays in one file per object, updated in place in 4 KiB
  blocks.
- **C1. As C, but commit bbolt on every command.**
- **D. Everything in bbolt**, payload blocks too.

`go.mod` already has `go.etcd.io/bbolt v1.4.3` as a direct dependency, used in
production code (`internal/guestbridge/transport_ledger.go:191`,
`internal/controlledvalidation/provider.go:255`). `github.com/google/btree`
(in-memory only) is an indirect dependency. There is no other storage engine.

### Comparison

One unit is a 4 KiB block-aligned overwrite plus a `FileDurability` sync, as in
`i55`.

| | Today | A | B own | C bbolt | C1 | D |
|---|---|---|---|---|---|---|
| Bytes written per unit | 13 KiB (1 file) to 1.8 MiB (1000 files) | 5 KiB + one image (7 KiB to 1.8 MiB) | 9 KiB, plus up to 5 KiB amortised snapshot | 9 KiB, plus 0.05 to 2 KiB amortised | about 30 KiB | about 40 KiB |
| fsyncs per unit | 38 (2 objects) to 18,038 | about 6 | 1, plus about 8 per checkpoint | 1, plus about 8 + dirty files per checkpoint | 4 | 3 |
| Grows with | history, file size, files, data | files; file size on every change | nothing per unit; checkpoint and RAM grow with the catalog | log of the index size | log | log |
| Crash safety | rebuild from genesis | as today | our own snapshot and sidecar formats, tested in the VFS simulator | bbolt commit is atomic (two meta pages, copy-on-write pages); our ordering around it | as C | simplest: one atomic file |
| Code (rough) | - | 600 lines | 5,500 lines, 3 new formats | 4,000 lines, 2 new formats | as C | 3,000 lines |
| Recovery time | all history, all data rewritten | as today | load snapshot (about 1 s per million records) + redo of one interval | open (milliseconds) + redo of one interval (16 MiB at most) | open only | open only |
| RAM | whole catalog | whole catalog | whole catalog | page cache only | page cache | page cache |
| Replication fit | baseline = full copy | same | snapshot file is a ready transfer unit | checkpoint = position + three digests; transfer by read transaction | as C | poor: one growing file |

How the numbers were estimated:

- Journal: `i55` row (a) rereads 137 KiB in 37 records at 10 commits, so a
  MUTATION with 4 KiB of data is about 4.4 KiB and a COMMIT about 0.4 KiB:
  4.8 KiB per unit, one `Flush` (`writer.go:315`).
- Payload: one 4 KiB `pwrite`, no fsync before the checkpoint.
- bbolt: 4 KiB pages. A commit rewrites every touched leaf, the branch pages
  above it, the freelist and one meta page, and calls `fdatasync` twice. C
  commits at most every 16 MiB of journal (about 3,400 units). Best case (one
  hot file, neighbouring blocks): about 40 pages per checkpoint, 0.05 KiB per
  unit. Worst case (every unit in a different checksum group): about 1,750
  pages, 2 KiB per unit. C1 pays about 5 pages plus freelist and meta on every
  unit.
- Checkpoint fsyncs in C: seal the segment and open the next (4), one per dirty
  payload file, bbolt (2), pre-image directory (1), spread over up to 3,400
  units.
- An overwrite that does not cover whole blocks adds one 4 KiB read, and, the
  first time a block is touched in a checkpoint interval, a 4.1 KiB pre-image
  and one more fsync, issued in parallel with the journal flush.
- Code size: from the code being replaced (`storage` 3,640 lines, `apply`
  1,464, plan and execute in `fsservice` about 620).

Why not the others:

- **A** does not meet the rule. A file hash must be recomputed over the whole
  file after every change, the image still grows with the number of files, and
  restart still replays all history.
- **B** is the honest alternative. Its checkpoint and its restart cost grow
  with the catalog, and the whole catalog, block checksums included, sits in RAM
  (256 MiB of checksums for 32 GiB of data; the lab guests have 2 GiB). Fixing
  that means writing our own on-disk tree.
- **C1** is C with four fsyncs per write for no gain: the journal already makes
  the write durable.
- **D** multiplies the bytes written by eight and puts all data in one file
  that never shrinks.

The weak point of C: bbolt needs a real file and `mmap`, so it cannot run on
`vfs.Simulator`. The simulator crash suites cannot tear bbolt pages. See
section 5.6 for how that is covered.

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

## 3. Recommendation

Option **C**, behind a narrow `index` interface (**D1**):

1. An index with logarithmic lookup holds the catalog, the block checksums and
   one checkpoint record. Commands read and change only the keys they name.
2. Payload stays in `objects/<aa>/<allocation>/payload`, in fixed 4096-byte
   blocks, each with a SHA-256 in the index (**D2**). Only written blocks are
   rehashed. Content is verified on every read and by a background pass.
3. A command fsyncs only the journal. Payload and index are made durable at the
   next checkpoint; until then the journal suffix can redo them.
4. The per-commit image and `APPLIED` disappear. The checkpoint record in the
   index replaces them. Budgets are running totals in that record.
5. One checkpoint mechanism: the bbolt commit. The journal is trimmed behind a
   verified checkpoint (`k55`). `105` and `8r3` later add one condition ("no
   replica still needs this") and use the same checkpoint as the catch-up base.

The decision between bbolt and an own format is reversible: only the `index`
package knows bbolt. If the power-cut gate in section 8 fails, option B's
snapshot format can be put behind the same interface without touching the other
steps.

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
| Progress root: `APPLIED` (`HFSAPPL` 1), `image-<workspace>-<n>.json` | **Removed.** Replaced by the checkpoint record. | S4 |
| Catalog image JSON, `HOMELABFS-CATALOG` 1.0 (S16) | Off the write path at S4; kept as the export codec for `Capture`, transfer and the frozen 9p paths. Becomes **3.0** at S6: receipts cover only `(receipt_floor, sequence]`. | S6 |
| `fsservice` limits | `Operations`, `MaxFrames`, `MaxBytes`, `MaxProgressBytes`, segment `Limits.Bytes` change meaning from "life of the volume" to "retained window". Not a file format. | S6 |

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
| `del` | allocation (16) | empty: payload file to remove after the next commit |

Checkpoint record (`meta/state`), version 1: checkpoint counter `epoch`;
`through` (frame reference of the SEAL the checkpoint ends on); `applied`
(reference of the last applied effect); `previous` (the `through` of the
checkpoint before); `floor` (reference of the SEAL below which the journal is
trimmed, or none); for each of these three SEALs the history digest,
selected-prefix digest and slot count at it; totals (objects, retired,
live names, removed names, pins, logical bytes, receipts); three set digests
(catalog = `obj`+`ent`+`tomb`+`ret`, payload = `sum`, ledgers = `pin`+`op`);
last completed background pass; CRC32C.

A set digest is the XOR of `SHA-256(bucket, key length, key, value)` over all
records. A change costs two hashes. It detects accidental damage and lets two
stores be compared in constant time. It is not proof against a chosen-input
attacker; authority still comes from the journal's frame hashes.

The history digest becomes a hash chain, `D(n) = SHA-256(D(n-1), length, frame,
selected flag)`, so that 32 bytes carry it across a checkpoint (**D5**). Today
it is one SHA-256 over all frames (`replay.go:235`), which cannot be continued
once frames are trimmed. It is an in-process value (`apply.Authorization`); no
file or message carries it.

Pre-image log: a header (magic, major, volume, epoch), then records of
allocation, block number, 4096 bytes, SHA-256 of the bytes, CRC32C.

### 4.2 Affected tests, messages and specs

- **Golden vectors: none change.** `internal/journal/record/testdata/*.hex`,
  `internal/journal/emergency/testdata/` (with `checkpoint/`, `control/`,
  `v21/`), `internal/snapshot/testdata/`, `internal/transport/testdata/`,
  `internal/fencebroker/codec/testdata/` all encode journal, object or wire
  formats this design does not touch.
- **Golden test that gains a row:** `internal/compat/inventory`
  (`golden_matrix_test.go`; `storeFamily`, `markers.go:55`) must classify store
  marker and catalog 3.0.
- **Tests bound to removed or changed bytes:** `internal/apply`
  (`progress_test.go`, `replay_test.go`, `install_test.go`, `restart_test.go`,
  `crash_test.go`, `advance_test.go`); `internal/storage` (all, they build
  stores from images); `internal/fsservice` (restart and crash tests,
  `write_scaling_test.go`); `normalnode.TestBaselineHashIsDomainSeparated`
  when the catalog becomes 3.0 (its hash input is `Capture` output).
- **Replication messages: none change.** The closure checkpoint object (E6,
  `normal3_closure_checkpoint.hex`) keeps its layout. Its fields `Catalog`,
  `Payload`, `Ledgers` and `Baseline ArtifactRef` get a defined source, the
  three set digests and the index snapshot, when `105`/`8r3` wire it. That is
  a text change in `Checkpoints.md` E6, not a byte change.
- **Emergency formats: no bytes change**, and no E2 reader exists (S8, S9,
  S20). One text is affected: `Emergency-format.md` l.866-873 defines the E2
  store unit as "the v1 marker and catalog schema with major 2". It must say
  which store layout an E2 unit uses once v1 is gone.
- **Specs to rewrite with each step:** `Backing-store.md` (layout, apply and
  replay), `Storage-implementation.md`, `Apply-engine.md` (fresh rebuild,
  progress), `Checkpoints.md` "Scoped v1", `Journal-segments.md` (anchored
  open), `Durability.md` (section 6 below), `Versioning.md` S14-S19,
  `Takeover.md` where it says "fresh private roots".
- **Retired later, bytes untouched until then:** `internal/checkpoint` v1
  (`baseline-*.hfb`, `manifest-*.json`, `CURRENT`, S19) and the staging helpers
  in `storage/publication.go` (S17, S18). Neither is on a service path.

## 5. Crash and recovery argument

### 5.1 State and invariants

- `J`: the journal, v1 segments, unchanged.
- `IDX(K)`: the index as committed by checkpoint `K`. It holds the catalog
  after all selected effects up to `through(K)`, the checksum `c_K(B)` of every
  block `B`, and the checkpoint record.
- `PAY`: the payload files. `PRE(e)`: the pre-image log of interval `e`.

Invariants. Each is established by one ordering rule.

- **I1, journal first.** A payload byte or an index record changes only while
  applying a frame that is already fsynced in `J`.
- **I2, payload before index.** When the commit of `IDX(K)` starts, every block
  is fsynced and hashes to `c_K(B)`.
- **I3, pre-image before partial change.** Before a block that is not a hole
  and has not been written in the current interval is changed in part (partial
  overwrite, or cut by a truncate), its old content, verified against the index,
  is fsynced in the pre-image log.
- **I4, floor before unlink.** A segment is unlinked only when a committed
  checkpoint record names a floor at or above its last frame.
- **I5, deferred delete.** A payload file is unlinked only after the checkpoint
  that records its reclaim is committed.
- **I6, one writer.** Only the service worker writes; the index is locked
  exclusively.

### 5.2 Write: order of every write, fsync and rename

One mutating command (for example a 4 KiB write):

| Step | Action | Durable after it |
|---|---|---|
| W1 | Plan: read the named objects and names from the index, check permission and budget totals, build MUTATION. | - |
| W2 | Append MUTATION and COMMIT to the open segment (`pwrite`). | - |
| W3 | Only if I3 applies: append pre-images, `fdatasync` the pre-image log. | pre-images |
| W4 | `fdatasync` the segment (`Flush`). In parallel: W3 and `Protect`. | the command |
| W5 | `f55`: read back and validate only the new frames; extend the verified tail and the chain digest. | |
| W6 | Apply to payload: for a partly covered block read it, verify it, merge; `pwrite` whole blocks. No fsync. Note the blocks and the file in the in-memory dirty set. | |
| W7 | Apply to the open index transaction: `obj`, `sum`, `op`, `opid`, totals, digests. Not committed. | |
| W8 | Reply. | |

Checkpoint, on the worker, when 16 MiB or 4096 frames were journaled since the
last one, or 60 s passed with anything dirty, or on `Close` (**D7**):

| Step | Action |
|---|---|
| C1 | Seal the segment: SEAL frame, `fdatasync`, rename to the closed name, directory sync (`writer.go:266`). `through` is the SEAL. |
| C2 | `f55` full verification of the retained journal. |
| C3 | `fdatasync` every dirty payload file and new `identity.json`; sync the directories of created objects. |
| C4 | Put the checkpoint record (`epoch+1`). Commit: bbolt writes the pages, `fdatasync`, writes the meta page, `fdatasync`. |
| C5 | Read back every block of the dirty set and compare with the index; reread the checkpoint record through a new read transaction. On success the checkpoint is **verified**. |
| C6 | Unlink payload files listed in `del`, sync their directories, clear `del` in the new transaction. Delete `PRE(epoch-1)`, sync the directory. |

Trim, after a verified checkpoint `K` (**D4**):

| Step | Action |
|---|---|
| T1 | New floor = `previous(K)`, the `through` of checkpoint `K-1`, lowered to the lowest frame any pin still needs (an unresolved PREPARED, later the replica floor). Unknown blocks the trim. |
| T2 | Put the floor, its history digest and slot in the checkpoint record; delete `op`/`opid` at or below the floor slot. This commits with the next checkpoint's C4. |
| T3 | After that commit: unlink closed segments whose last frame is at or below the floor, oldest first, with a directory sync after each (the order of `checkpoint.go:273`). |

### 5.3 Recovery

| Step | Action | Refuses when |
|---|---|---|
| R1 | Open the index. bbolt takes the valid meta page with the highest transaction number. Check marker, volume, root, record CRC. | marker or identity differ; no valid meta |
| R2 | Open the journal as an anchored suffix (`PreviousSeal`). The first segment's OPEN frame names the SEAL before it. That SEAL must be `floor`, `previous` or `through` of the record (the last two cover a trim whose own commit was lost, 5.5). Older segments are leftovers of T3: skip them, finish T3 later. Run the full `f55` verification from the anchor. | the first kept segment follows none of the three SEALs; any gap; a torn tail without repair authority (as today) |
| R3 | Find frame `through(K)` in the journal and compare its reference. Recompute the chain digest from the anchor's stored digest up to `through(K)` and compare. | frame missing or different, or digest differs: the store is ahead of or foreign to the journal |
| R4 | Authorize the selection (base at the floor plus the effects since), as today. | authorizer refuses |
| R5 | Redo every selected effect after `through(K)` through the normal apply path (W6, W7). One difference, only in redo: if a block that the index still has at `c_K` does not hash to `c_K` and the operation needs its old content, take a record from the pre-image logs whose SHA-256 is `c_K`. | block differs and no pre-image matches |
| R6 | Finish `del` and T3 leftovers. Run a checkpoint (C1-C6). | |
| R7 | Serve. Start the background pass. | |

A refusal blocks the volume and preserves every file. Nothing is repaired by
guessing.

### 5.4 A crash at each step

"Lose", "keep" and "tear" are the three fates of unsynced data in
`vfs.Simulator`.

| Crash | What recovery finds | Why it is correct |
|---|---|---|
| in W2, W3 | Maybe a torn frame at the tail; maybe an unused pre-image. | Tail handling is today's. A pre-image is matched by content hash only, so an unused one is harmless. The command was not acknowledged. |
| after W4, before W6 | Frame durable, store untouched. | R5 applies it. |
| in W6 | Blocks of this command lost, kept or torn. Index at `K`. | A fully covered block is overwritten from the journal. A partly covered block either still hashes to `c_K` (lost), or is a hole (old content is zeros by definition), or has a pre-image (I3). In all cases R5 computes the block from verified old content plus journal data and writes the whole block. |
| after W7, before C4 | As above for every block written since `K`; the index is at `K`. | Redo is order-preserving and every operation writes fixed bytes or sets a fixed size, so applying all operations after `K` to any mix of states between `K` and the crash gives the state after the last one. After redo's first write to a block, the block is exactly what redo wrote, so later operations verify it normally. |
| in C1 | SEAL torn, or sealed under the open name. | Today's segment recovery (`recovery.go`), unchanged. |
| in C3 | Some payload synced. Index at `K-1`. | Same as "before C4". |
| in C4, pages written, meta not | bbolt's meta still names `K-1`. The new pages sit in space that was free in `K-1`. | Copy-on-write: no page of `K-1` was overwritten. Same as "before C4". |
| in C4, meta torn | The torn meta fails its checksum; the other meta names `K-1`. | Same. |
| after C4 | Index at `K`. Payload synced before (I2). | Redo starts at `through(K)`. `PRE(K)` records and `PRE(K+1)` records are both still there. |
| in C5, C6 | Index at `K`; `del` entries left; an old pre-image file left. | R6 repeats C6. Deleting twice is harmless. |
| before the commit that carries T2 | Old floor; all segments present. | Nothing was unlinked (I4). |
| in T3 | New floor committed; some old segments still present. | R2 skips segments wholly below the floor and R6 removes them. Unlinking oldest first leaves no hole above the floor. |

Redo lemma, used in the rows above. Let `o1..on` be the operations after `K`,
each "set these bytes to this data" or "set the size to this number". Let the
disk hold, for every block and for the file size, the state after any `oi`
(a different `i` per block is allowed, and a torn block). Then applying
`o1..on` in order gives the state after `on`:

- size: after the first truncate in the list both runs have the same size; with
  no truncate the size is the maximum of the old size and all write ends in
  both runs;
- a byte written by some operation gets the data of the last such operation in
  both runs;
- a byte no operation writes is either dropped or zero-filled by the same
  truncate in both runs, or it keeps its value at `K`. Whether it still has
  that value is exactly what I3 and the checksum `c_K` decide: for a block no
  operation touches, the checksum must match; for a block touched in part, the
  old content comes from a matching disk block or a matching pre-image.

Truncate, create and reclaim under redo:

- Truncate sets a fixed size. Redo repeats it in order. A block cut in the
  middle is a partial change (I3). A block dropped entirely needs no old
  content.
- Create is repeated. The object is not in the index, so whatever its
  directory holds came from the lost interval and may be torn. Redo removes
  identity file and payload and writes them again (today `ensureObject` with
  `reset` only empties the payload, `format.go:167`, and `immutable` refuses a
  torn identity file, `publication.go:372`); later writes are redone. An
  object in `IDX(K)` is never created again, because allocations are never
  reused (`ret`).
- Reclaim only records `del` (I5), so a payload file that redo may still need
  is never missing.

### 5.5 Torn writes, a lost fsync, a stale checkpoint

- **Torn write.** Journal: CRC32C and the frame hash, as today. Payload block:
  section 5.4, W6. Index: bbolt never overwrites a live page; a torn meta page
  falls back to the other one. Pre-image: CRC and content hash; a bad record
  is as if absent. Checkpoint record: inside the bbolt commit, plus its CRC.
- **Lost fsync** (the device or host broke its promise; we detect, we do not
  repair):
  - journal, frames at or below `through(K)` while `IDX(K)` survived: R3
    refuses;
  - journal tail only: acknowledged writes are lost without a trace, exactly
    as today;
  - payload at C3: the block does not hash to `c_K`; the next read or the
    background pass refuses;
  - index commit `K`: bbolt opens at `K-1`. Commit `K` may have carried a new
    floor, and T3 may have run. The floor of `K` is `through(K-2)`, which is
    `previous` in record `K-1`, so R2 still accepts the journal, every frame
    after `through(K-1)` is present, and two pre-image files are kept: redo
    from `K-1` works. This is why the floor trails by one checkpoint. Between
    two commits bbolt writes nothing, so the pages of `K-1` are intact. A loss
    of more than one commit ends in a refusal at R2;
  - pre-image: R5 finds a changed block without a pre-image and refuses.
- **Stale checkpoint** (rollback or restore of the data dataset): the index
  names an old floor. If the journal was trimmed past it, R2 finds a gap and
  refuses. If not, redo brings the store forward, which is correct. A journal
  rolled back behind the store is caught by R3.
- **Our own misdirected write**: the hit block no longer matches its checksum;
  the next read or the background pass refuses.

### 5.6 What the simulator cannot check, and how it is covered

bbolt cannot run on `vfs.Simulator`. Three measures:

1. The `index` interface gets a second, in-memory implementation whose commit
   is atomic and which can be told to lose the last commit or to return to any
   earlier one. The simulator suites run the real journal, payload and
   pre-image code against it and crash at every step of 5.2 under lose, keep
   and tear. They prove our ordering, assuming an atomic index commit.
2. Kill tests on the OS backend with real bbolt: `SIGKILL` at every hook, then
   reopen and compare with an independent model.
3. A power-cut test in the FreeBSD lab on ZFS (hard stop of a guest during
   writes and during checkpoints, many rounds) checks the assumption itself. It
   is a gate before any canary, not before the unit steps.

bbolt reads through `mmap`: an I/O error on a read is a `SIGBUS`, which kills
the daemon. That is a fail-closed stop followed by a normal recovery. On ZFS a
mapped file is cached twice; the index is small, so this is accepted.

## 6. Integrity: what is verified when

| Check | Today | New |
|---|---|---|
| Journal frame CRC and hash | whole journal on every commit | new frames on every commit; whole retained journal at open, after errors, before checkpoint and trim, and in the background (`f55`) |
| Payload content | never on read; rebuilt from the journal at every start | every block on every read; every block written in an interval after its checkpoint (C5); every block by the background pass |
| Catalog invariants | whole catalog on every apply | the touched objects and names on every apply; whole catalog by the background pass and at open of a restored store |
| Catalog bytes | SHA-256 of a full image per commit, compared only on the 9p restart path | CRC per record on every read; set digests updated on every apply, recomputed by the background pass |
| Store and journal belong together | implied by rebuild | frame reference and chain digest in the checkpoint record (R3) |
| Budgets | summed over everything on every command | running totals; recomputed by the background pass (**D6**) |

The background pass walks all buckets and all blocks, skips blocks in the dirty
set, pauses under load like the `f55` recheck, also runs on idle volumes, and
must complete within 24 hours (**D7**). Any mismatch blocks the volume.

Weaker than today, with reason and compensating check:

| | Weaker point | Reason | Compensating check |
|---|---|---|---|
| V1 | A restart trusts the checkpointed store. It no longer rebuilds everything from the journal. | Restart time and journal size must be bounded. | Block checksums on every read, C5, the background pass, set digests, R3. Until trim is enabled (S5), a failed check can still fall back to a rebuild from genesis. |
| V2 | The whole catalog is no longer validated on every apply. | It costs a pass over everything per command. | The local check is complete by induction: a valid catalog plus an operation whose touched objects and names are valid gives a valid catalog. The full check stays, in the background pass. |
| V3 | After a trim the node has one copy of old data, not two (store and journal). | That is what trimming means. | Trim only behind a verified checkpoint, one checkpoint behind; ZFS redundancy; later the replica condition. |
| V4 | A duplicate of an operation whose frames were trimmed is no longer recognised as an exact retry (**D3**). | The receipt table must be bounded. | Such a duplicate fails closed: its MUTATION is gone (`operation.go:110`), or its pin or object state no longer matches. It can never apply twice. |
| V5 | The set digest is weaker than a SHA-256 over a canonical image. | It must be updated in constant time. | It is used only to detect accidents. Authority binds to frame hashes. |
| V6 | Journal prefix not reread on every commit. | `f55`; documented there. | `f55` background recheck. |

Not weaker: **durability**. A command is acknowledged after the same journal
fsync and the same `Protect` as today (`service.go:420`-`:437`). The fsyncs
removed from the command path (payload, identity files, directories, images)
protected state that the journal can rebuild; they now happen at C3, before the
checkpoint that lets the journal be trimmed.

Stronger than today: reads are verified end to end; a misdirected write of our
own is detected; two stores can be compared by three hashes.

## 7. How each finding is resolved

| Finding | Cause today | After |
|---|---|---|
| (a) history | `Recover` and `Advance` over all frames | `f55` tail; in-memory history and selection carry only the window since the floor (`k55`) |
| (b) file size | full-file hash, three times | one SHA-256 over each written 4 KiB block; one 2 KiB group record |
| (c) files | 6 fsyncs per object per export; plan and budget over all objects; full image per commit | keyed reads; totals; no image; no fsync except the journal |
| (d) stored data | every file hashed three times | untouched files are not read |
| NO_SPACE at file 378 | images never deleted | no images |
| restart, journal size, memory | replay from genesis; all frames kept | redo of one interval; journal at most two intervals plus the open segment |

`ReadDir` and the emptiness check become a seek in `ent`. Removed names live in
`tomb`, so a directory with many removed names stays cheap. A truncate costs in
proportion to the checksum groups it drops, 64 blocks per record.

## 8. Acceptance

1. `TestWriteWorkBoundedByHistory`, `...ByFileSize`, `...ByFiles` and
   `...ByStoredData` run **without skip** and the `knownFailures` map is empty.
   Each test forces a checkpoint before its measured units, so a checkpoint
   never falls into one point and not the other.
2. A fifth test bounds the checkpoint: its bytes written, hashed and its
   fsyncs depend on the dirty set, not on the volume (same two points per
   dimension).
3. Bounds per command. `n` is the number of index records, `w` the bytes
   written, `d` the blocks dropped:

   | Dimension | Bound for a write |
   |---|---|
   | history | O(1) |
   | file size | O(w / 4096 + log n) |
   | number of files | O(log n), no fsync but the journal's |
   | stored data | O(log n) |

   Lookup, getattr, create, unlink, rename, setattr: O(log n). Readdir:
   O(log n + page). Truncate: O(log n + d / 64). Checkpoint: O(dirty blocks x
   log n). Restart: O(one interval). Journal on disk: at most two intervals
   plus the open segment (48 MiB with the defaults), unless a pin holds it.
4. The existing crash and recovery suites pass: `internal/apply`,
   `internal/storage`, `internal/fsservice`, `internal/journal/segment`, ported
   to the hooks of section 5.2. Every step of W, C, T and R has a crash test
   under lose, keep and tear, a lost index commit and a stale index.
5. Refusal tests: store ahead of journal, foreign journal, trimmed gap, changed
   block without pre-image, bad record CRC, marker 1.0.
6. No golden vector changes except the compat inventory matrix.
7. Before a canary: the lab power-cut test of section 5.6.

## 9. Plan

Each step leaves main usable and updates specs and `README.md` in the same
change. `f55` is being implemented now and changes no format.

| Step | Task | Content | Relative to `f55` | Turns on |
|---|---|---|---|---|
| S0 | `i55` | Merge the counters and the four tests (still skipping). | independent | - |
| S1 | `f55` | Verified tail, background recheck. | - | history |
| S2 | `l55`, part 1 | Plan reads objects and names on demand from the store; budgets from totals kept in memory; secondary in-memory order for readdir. No format change. Export leaves the two planning paths. | independent of `f55` (touches `plan.go`, `execute.go`) | - |
| S3 | `g55` | `index` package (interface, bbolt, model). `sum` records, block-wise apply, verify on read, background pass. Marker 3.0. The store is still rebuilt at every start, so the index is a derived cache and no crash argument changes. | independent (touches `storage`) | - |
| S4 | `l55` part 2 + `m55` | Catalog records into the index; local validation; totals and digests; checkpoint record; `Advance` stops calling `Export` and `publish`; progress root removed. Still rebuilt at start. | **after `f55`** (both change `Advance`) | file size, files, stored data |
| S5 | `k55`, part 1 | Reuse the store: checkpoints C1-C6, pre-image log, deferred delete, recovery R1-R7, chain digest, crash suites. No trim yet: on any refusal the service may still rebuild from genesis. Own durability review. | after S4 | - |
| S6 | `k55`, part 2 | Trim T1-T3, anchored open that skips leftovers, receipt window, selection base, window limits, catalog 3.0. Own durability review. | after S5 | bounded journal, memory, restart |
| S7 | new task | Lab power-cut test on FreeBSD/ZFS; gate for `yr3`, `pv3`. | after S5 | - |
| S8 | new task | Remove `internal/checkpoint` v1 and `storage/publication.go` helpers; update `Emergency-format.md` l.866-873. | after S6 | - |
| later | `105`, `8r3` | Add the replica floor to T1; transfer a checkpoint (index snapshot plus verified blocks) as catch-up base; define the E6 digests. | after S6 | - |

Why this order keeps integrity level at every merge: block checksums and
verify-on-read arrive (S3) before the per-command file hashing is removed (S4),
and the store is trusted across a restart (S5) one step before the journal that
could rebuild it may be trimmed (S6).

## 10. Decisions taken by default

| | Decision | Default taken | Alternative |
|---|---|---|---|
| D1 | Index engine | bbolt 1.4.3 behind `index`; fallback is option B behind the same interface | own format now |
| D2 | Block size and hash | 4096 bytes, SHA-256, 64 per record | 16 KiB blocks: a quarter of the index, more partial writes |
| D3 | Receipt window | receipts kept only for the retained journal; older duplicates fail closed | keep 48 bytes per operation for ever |
| D4 | Trim margin | floor is one verified checkpoint behind | floor at the newest checkpoint: half the journal, no recovery from one lost index commit |
| D5 | History digest | hash chain, 32 bytes in the checkpoint record | persist the SHA-256 midstate (depends on Go's encoding) |
| D6 | Budget recheck | by the background pass, not before serving | full recount at open: restart grows with the catalog |
| D7 | Triggers | checkpoint at 16 MiB, 4096 frames, 60 s dirty, close; full pass within 24 h | to be tuned by measurement |
| D8 | Old packages | `internal/checkpoint` v1 retired after S6, not adapted | adapt its baseline |

`Checkpoints.md` asks for "a separate specified and proved replacement" before
permanent evidence is compacted. D3 is such a replacement for operation
receipts and needs the reviewer's explicit agreement. Allocation tombstones
(`ret`) and removed names (`tomb`) stay permanent; this design compacts neither.

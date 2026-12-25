# Storage core: one design for file size, files, catalog copies and journal trim, part 2 of 5: Formats, invariants, command order and checkpoint

> **What:** part 2 of 5 of
> [Storage core: one design for file size, files, catalog copies and journal trim](../Storage-core.md),
> lines 234-629 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the on-disk formats (4), the state and invariants
> (5.1), the order of writes and fsyncs of a command (5.2) and the checkpoint
> (5.3). **Sections:** 4. Formats (4.1 to 4.3); 5. Crash and recovery argument
> (5.1 to 5.3). This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 4. Formats

Formats change **without migration**: only disposable data exists. Every format
has a version, and a reader refuses any other version without rewriting
anything (`docs/spec/Versioning.md`).

### 4.1 New and changed

| Format | Change | Step |
|---|---|---|
| Store marker `format.json`, `HOMELABFS-STORE` (S14) | `major` 1 becomes **3**, both roles. Major 2 is reserved for E2 (`Emergency-format.md` l.866-873). A 1.0 store is refused. | S3 |
| `data/index.db` (new) | bbolt file. Bucket `meta`, key `format`: magic `HFSIDX`, major 1. | S3 |
| `data/index.db` HFSIDX **2.0** | The catalog buckets below and the checkpoint record `meta/state`. A 1.x index is removed unread at start; a 2.x reader refuses 1.x. Still a derived cache until S5 (rebuilt at every start, `NoSync`). | S4 |
| `data/preimage/<interval>-<attempt>.log` (new) | magic `HFSPIMG`, major 1. | S5 |
| Progress root: `APPLIED` (`HFSAPPL` 1), `image-<workspace>-<n>.json` | Bytes unchanged. **No longer written per commit.** Written once per controlled suspend, for the frozen 9p restart path (section 9, S4). Removed with that path by `d55` (NFS10). | S4 |
| Catalog image JSON, `HOMELABFS-CATALOG` 1.0 (S16) | Off the write path at S4; kept as the export codec for `Capture`, transfer and the frozen 9p paths. Becomes **3.0** at S6: receipts cover only `(receipt_floor, sequence]`. | S6 |
| Limits | See the table below. Not a file format. | S4, S6 |

Limits after the change:

| Limit | Today | After |
|---|---|---|
| `storage.Limits.Objects` | live + retired, for the life of the volume (`mutation.go:537`) | **live objects only**. Retired allocations are counted and reported, not limited. |
| `storage.Limits.Entries` | live + removed names | **live names only**. Removed names are counted and reported. |
| `storage.Limits.Operations` | all receipts since genesis | receipts in the retained window |
| `apply.MaxFrames`, `MaxBytes`, segment `Limits.Bytes`, `Limits.Segments` | whole journal since genesis; service defaults 4096 frames and 64 MiB (`service.go:558`-`:562`) | retained journal. New defaults at S6: 16 hard-limit intervals, that is 131,072 frames and 512 MiB. The old defaults are below one hard-limit interval (8192 frames) and below the keeping-up peak of 88 MiB (5.5). |
| `Segment.MaximumBytes` | 16 MiB (`service.go:568`) | **8 MiB** (D7), half an interval, at S6 |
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
| `pinobj` | allocation (16), pin UUID | empty: every pin of the object, active or released; the `pin` value says which (S4 plan P17) |
| `ret` | allocation (16) | retired descriptor |
| `sum` | allocation (16), group u64 | 64 x 32-byte SHA-256, one per block; all zero = hole. The last block of a file is hashed padded with zeros to 4096 bytes. |
| `op`, `opid` | slot u64; operation UUID | receipt (UUID, SHA-256); slot |
| `orph` | allocation (16) | empty: derived, the objects with no name and no reference (reclaim candidates; S4 plan P4) |
| `del` | allocation (16) | epoch u64 of the checkpoint that recorded the reclaim. Stays until the payload file is unlinked and the object's `sum` groups are deleted. |

Checkpoint record (`meta/state`), version 1:

- `epoch`, the checkpoint counter `K`;
- `through`: reference of the last journal frame the checkpoint covers (its
  cut); `applied`: reference of the last applied effect;
- `floor`: reference of the SEAL below which the journal is trimmed, or none;
- `next_floor`: the only SEAL the next checkpoint may raise the floor to;
- for `floor`, `next_floor` and `through`: history digest, selected-prefix
  digest and slot count at that frame;
- totals: live objects, retired, live names, removed names, pins, **active
  pins**, receipts, orphans, logical bytes, orphan bytes;
- `clean`: set only by the checkpoint that `Close` writes;
- four local set digests (catalog = `obj`+`ent`+`tomb`+`ret`, payload =
  `sum`, ledgers = `pin`+`op`+`del`, derived = `opid`+`pinobj`+`orph`), so
  every bucket but `meta` is covered (at S4 the payload digest is zero in
  the record: the worker writes `sum` directly, outside the layer, and the
  payload part of the background pass checks it against the payload);
- last completed background pass; CRC32C.

A **local set digest** is the XOR of `SHA-256(bucket, 0x00, key length u32,
key, value)` over all records; the zero byte after the bucket name keeps one
bucket name from being a prefix of another's input (P17). A change costs two hashes. It is for **accident detection on
this node only**: XOR of hashes is linear, and a client who chooses names and
contents can construct a different set with the same value. It is never sent to
another node, never compared between nodes and never written into an
authenticated field (section 4.3).

The history digest becomes a hash chain, `D(n) = SHA-256(D(n-1), length, frame,
selected flag)`, so that 32 bytes carry it across a checkpoint (**D5**,
accepted; built by k55 A1). The old flat SHA-256 could not be continued once
frames are trimmed. Progress APPLIED records carry the prefix digest, so an
older APPLIED record fails closed with `Stale` (S5 plan K20); S5 checkpoint
marks carry it too. `f55`'s `AdvanceAppended` continues the chain. Required property test: for random histories and every cut,
the carried value equals a full recomputation from the first frame.

Pre-image log: a header (magic, major, volume, interval), then records of
allocation, block number, 4096 bytes, SHA-256 of the bytes, CRC32C. Naming:
**`PRE(e)` is the set of log files of interval `e`, the interval that ends at
cut `e`.** Their content is the block as it was at cut `e-1`. In normal
service an interval has one file. Each recovery attempt adds a new file with a
new attempt number (5.4); a file from an earlier start is only ever read. A
reader stops at the first bad record of a file. A record is found by its
content hash, in whatever file it is. Neither the attempt number nor any
"generation" is stored in the checkpoint record.

### 4.2 Affected tests, messages and specs

- **Golden vectors that encode formats: none change.** Checked and unaffected:
  `internal/journal/record/testdata/`, `internal/journal/emergency/testdata/`
  (with `checkpoint/`, `control/`, `v21/`), `internal/snapshot/testdata/`,
  `internal/transport/testdata/`, `internal/fencebroker/codec/testdata/`
  (journal, object and wire formats); `internal/fsservice/testdata/`
  (`zq3-spec.json`), `tools/lab/testdata/` and the 9p packages' test data,
  removed by `d55` (view, runtime and lab inputs; none holds store bytes).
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
  **Must stay green unchanged through S4-S6:** `apply/restart_test.go` and the
  controlled-restart tests in `internal/fsservice`.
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
They must stay collision-resistant.

This design builds **no capture and no index copy**. Nothing on one node needs
one; it belongs to `105`/`8r3` (observer's decision). The design only fixes
three requirements for whoever builds it:

1. each E6 field is a canonical SHA-256 (or another collision-resistant hash)
   over the ordered records of its buckets, **never** a local set digest;
2. the capture holds no long read transaction on the live index;
3. the capture does not stall the committer.

How to meet 2 and 3 is for `105`/`8r3` to design and review. The E6 layout and
its golden vector do not change.

## 5. Crash and recovery argument

### 5.1 State, intervals and invariants

- `J`: the journal, v1 segments, unchanged. Segments are at most 8 MiB (a
  design decision, **D7**; today's service default is 16 MiB), so a SEAL exists
  at least every 8 MiB without any extra sealing.
- A **cut** `T(K)` is a journal position between two commands. **Interval `K`**
  is the frames in `(T(K-1), T(K)]`. The worker makes a cut by closing the
  current interval layer and dirty set and starting new ones. A cut does no
  I/O.
- `IDX(K)`: the index as committed by checkpoint `K`: the catalog after all
  selected effects up to `T(K)`, the checksum `c_K(B)` of every block `B`, and
  the checkpoint record. Checkpoint `K` is committed some time after cut `K`,
  while interval `K+1` is already running.
- `PAY`: the payload files. `PRE(e)`: the pre-image log files of interval `e`.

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
- **I7, recovery deletes nothing.** From open until the commit **following**
  the first commit at the journal's end, no pre-image log, no `del` payload
  file and no segment is deleted, and no existing log is appended to. The floor
  stays too, with one exception that deletes nothing: after a lost commit of the
  first trim the redo commit takes the floor that the journal proves (rc5, N7).

### 5.2 Command: order of every write and fsync

One mutating command (for example a 4 KiB write), all on the worker:

| Step | Action | Durable after it |
|---|---|---|
| W1 | Plan: read the named objects and names (layers, then index), check permission and budget totals, build MUTATION. | - |
| W2 | Append MUTATION and COMMIT to the open segment (`pwrite`). | - |
| W3 | Only if I3 applies: append pre-images to the current log, `fdatasync` it. | pre-images |
| W4 | `fdatasync` the segment (`Flush`). W3 and `Protect` run in parallel with it. **W6 starts only after both W3 and W4 returned.** | the command |
| W5 | `f55`: read back and validate only the new frames; extend the verified tail and the chain digest. | |
| W6 | Apply to payload: for a partly covered block read it, verify it, merge; a hole (all-zero checksum) is taken as zeros **without reading the disk**; set the object's write sequence to the next **odd** value; `pwrite` whole blocks; no fsync; note block and checksum in the dirty set; set the sequence to the next **even** value. | |
| W7 | Record the index changes in the current interval layer: `obj`, `sum`, `op`, `opid`, totals. | |
| W8 | Reply. | |

The only fsyncs a command waits for are W4, sometimes W3, and, when the 8 MiB
segment is full, the existing rotation in `Append` (`writer.go:116`-`:129`:
seal, rename, directory sync, new segment).

**The write sequence** is a sequence lock per object: an atomic counter that
only the worker changes. It is odd while a write to the object's payload is
between its first `pwrite` and its note in the dirty set, and even otherwise.
A truncate changes payload too: its `ftruncate` and the zeroing of a cut
block run under the same odd and even steps, and it removes the dropped
blocks from the dirty set. F3 also skips a block at or beyond the current
size.
The worker publishes the sequence in a table of **open groups**: per object,
the `sum` groups that have a change not yet in the index. A group enters the
table before the first `pwrite` or truncate that touches it and leaves it
when the last layer that holds a change of it has been committed and dropped
(C6); a truncate or reclaim opens every group from its cut on. In S3, before
layers exist, the index is updated by each command, and a group is open from
W6's odd step until the index holds its new checksums. The dirty set and the table are guarded by a
mutex that is held for map operations only, never across I/O, so the worker
never waits for a reader of them. Readers off the worker (F3, the background
pass) use the rule: read the sequence; if it is odd, skip; read the checksum
and the block; read the sequence again; if it changed, skip.

### 5.3 Checkpoint: nothing of it runs on the worker

Three rules hold for the whole section (round-5 review, N1-N3, added at merge):

- One committer runs at a time, and it finishes a whole checkpoint (C1-C9,
  T1-T2) before the next starts. The journal peaks of 5.5 rely on this.
- Frames the service writes on its own (at start, during repair, and the redo
  commit) come out of the journal reserve, as do freeing commands that fill a
  limit exactly. Open refuses only above `MaxFrames` and on the
  (`Segments`+1)th segment, so the reserve, not the limit, must absorb them.
- "Retained journal" means the segments on disk, including leftover segments
  that recovery step R2 skips: the segment scan counts them against
  `Segments`.

**Flusher** (always running, off the worker). It starts a portion when 32 files
or 1 MiB are unsynced, or after 1 s. For each file in the portion:

| Step | Action |
|---|---|
| F1 | Note the file's last write sequence `s`. `fdatasync` the file. Then mark it synced through `s`. |
| F2 | For a created object: sync `identity.json`, its directory, the `<aa>` directory, and `objects/` if `<aa>` is new. |
| F3 | Read back each block written up to `s` and compare it with the checksum noted in the dirty set, under the sequence-lock rule of 5.2: skip when the object's sequence is odd or changed during the read; the newer write gets its own read-back. A mismatch with an even, unchanged sequence blocks the volume. |

F3 reads the page cache. It checks our write path and memory. It proves
**nothing about durability**; a lost fsync is covered only by the margins in
5.6.

**Cut `K`** (worker, no I/O): allowed when interval layer `K-1` has been
committed and the log of interval `K+1` exists durably (I3a). Triggers
(**D7**): 16 MiB or 4096 frames journaled in the interval, 1024 files written
in the interval, 16,384 keys or 8 MiB in the layer, 60 s with anything dirty,
or `Close`.

**Layer size.** A truncate or a reclaim puts **one range entry** into the layer
("the `sum` groups of this allocation from group `g` on are gone"), not one
entry per group. Reads through the layer honour it, and a later write into the
range lies above it. So a command adds a number of layer keys that depends
only on the names it touches and the bytes it writes (one `sum` key per
256 KiB), never on the size of what it drops.

**Committer** for checkpoint `K` (off the worker):

| Step | Action |
|---|---|
| C1 | Wait until the flusher has satisfied I2 for interval `K` (F1, F2) and finished F3 for it. |
| C2 | Check that the verified tail of `f55` covers `T(K)`. Frames of a closed segment that neither the tail (since this start) nor the background recheck (since the segment was sealed) has covered are verified now, here, off the worker. Normally that is nothing; it is never more than the retained journal. |
| C3 | Choose the floor: `next_floor` of record `K-1` if every pin allows it (5.5), else the old floor. |
| C4 | Take the pass mutex (section 6). One bbolt write transaction: put and delete the records of interval layer `K`. For the range entry of a truncate, delete the `sum` groups of the range (`d / 64` records read, few pages written). For a reclaim, put the `del` record only; its `sum` groups are deleted by this and later commits, at most 4096 groups per commit, and the `del` record stays until they are gone. Update the set digests; delete `op`/`opid` at or below the floor slot; put the checkpoint record `K`. Commit: bbolt writes the pages and the freelist, `fdatasync`, writes the meta page, `fdatasync`. Apply the same changes to the pass's running values. Release the mutex. |
| C5 | Reread the checkpoint record through a new read transaction and compare. |
| C6 | Tell the worker to drop layer `K`; it now reads those keys from the index. |
| C7 | Create the log of interval `K+2` (file `<K+2>-<a>.log`, `a` being the attempt number of this start) and sync its directory (I3a). **The next cut needs C1-C7 and nothing after.** |
| C8 | Unlink the payload files that `del` lists with an epoch at or below `K-1` (I5) and sync their directories. Delete every pre-image log file whose interval is at or below `K-1`, whatever its attempt number, and sync the directory. Kept after this step: the logs of intervals `K`, `K+1` (in use) and `K+2` (empty). |
| C9 | Trim (5.5). |

A bbolt write transaction lives only for C4. No transaction spans commands.
The freelist is kept synced (**D1**): every commit writes 8 bytes per free
index page, whatever the dirty set. That is background work; no write waits
for it below a hard limit. The term is in the bounds of section 8, and the
number of free pages is exported as a metric.

**When background work falls behind.** Nothing grows without limit, and writes
slow down gradually before they wait:

| Resource | Soft limit: delay starts | Hard limit: the write waits |
|---|---|---|
| unsynced payload files | 256 | 1024 |
| unsynced payload bytes | 16 MiB | 32 MiB |
| current interval while the previous one is not yet committed | at its cut trigger (16 MiB or 4096 frames of journal, 16,384 keys or 8 MiB of layer) | at twice the trigger |
| retained journal while trim is blocked by a pin or by commits | 6 hard-limit intervals (192 MiB; the hard-limit peak is 168 MiB, 5.5) | `Limits.Bytes` less `Gj` for growing commands (default 512 MiB less 64 MiB), then NO_SPACE |

Between soft and hard limit each mutating command is delayed in proportion to
the excess, from 0 to 20 ms. At a hard limit a command waits until the flusher
or committer has brought the resource below it. Memory is bounded by the hard
limits: at most two interval layers of at most 16 MiB each and two dirty sets
(during recovery one merged layer of at most five intervals, 80 MiB; 5.4). The
background pass has no backlog; if it cannot finish in its time it raises an
alert (section 6) and delays nothing.

**Failures.** A failed commit, a failed `fdatasync` anywhere, or any mismatch
in F3 or C5 blocks the service. An fsync is never retried after an error. The
store is reopened through R1-R9 from the last committed checkpoint; the lost
interval layers are rebuilt by redo.

**Short of space** (observer's decision: a full volume must be freeable;
built for the single node in smaller form, see
[el5](../../spec/Durability/05-full-dataset.md)).
Commands are split by their plan, as `admitPlan` does today by judging the
planned state (`mutation.go:537`-`:546`):

- **growing**: the plan raises the logical bytes or the number of live index
  records;
- **freeing**: it does not (unlink, rmdir, truncate to smaller, release,
  reclaim, setattr).

Two reserves exist that only freeing commands may use:

- on the **data** dataset, `G`: two commits of a hard-limit layer in the worst
  case of one new page per key (2 x 32,768 x 4 KiB = 256 MiB), plus the
  pre-images of two hard-limit intervals (2 x 8192 records, 66 MiB): about
  320 MiB with the defaults. Freeing takes two commits (I5), each with
  copy-on-write pages, and a truncate may need a pre-image;
- on the **journal**, `Gj`: two hard-limit intervals, in **every unit the
  journal is limited in**: 64 MiB of bytes, 16,384 frames, and 10 segments
  (8 for 64 MiB, plus 2 for rotations). A freeing command is journaled like
  any other.

**Small volumes.** Every trigger, limit and reserve above is a multiple of one
number, the interval size `I` (16 MiB of journal by default). `I` is
min(16 MiB, the volume's byte budget / 32), at least 1 MiB; the other values
scale with it (frames, layer keys, layer bytes, segment size `I / 2`, `G`,
`Gj`, the journal limits). A volume with `e55`'s default budget of 64 MiB so
runs with 2 MiB intervals, `G` of about 40 MiB and `Gj` of 8 MiB. A volume is
never refused at start for being small. The reserves are **dataset space on
top of the byte budget**, not part of it. Sizing rule: the data dataset holds
at least the byte budget + `G` + the unsynced payload limit + the index; the
journal dataset at least `Limits.Bytes`. On a dataset with a quota equal to
the budget most of a small budget would go to `G`. `G` assumes one new index
page per key, which is very pessimistic; `o55` measures the real page cost
per key so that `G` can shrink. Start logs and reports the interval,
the limits and both reserves, and how much of each dataset remains for
growing commands; if that is nothing, growing commands get NO_SPACE with this
reason from the first command on.

A growing command gets NO_SPACE when either dataset has less free than its
reserve plus the unsynced payload limit, **or** when its frames would take
the retained journal above any of these hard limits for growing commands:

| Journal limit, as the open checks it | Growing commands stop at |
|---|---|
| `Limits.Bytes`, `apply.MaxBytes` (512 MiB) | the limit less 64 MiB |
| `apply.MaxFrames` (131,072; counted as `discover` counts, `service.go:307`) | the limit less 16,384 frames |
| `Limits.Segments` | the limit less 10 segments |

A freeing command is refused only when its own frames, and the rotation they
may cause, would pass one of the limits themselves. So no admitted command
ever takes the retained journal above a limit that the next open checks.

**At S4 and S5** there is no trim: the journal is the whole history, and the
limits are today's (4096 frames, 64 MiB, 16 MiB segments, unless configured).
The same rule applies with the reserve set to one eighth of each limit: 512
frames, 8 MiB, and an eighth of `Limits.Segments`, at least 2. Such a volume
fills for good once its history reaches the limit; that is today's behaviour.
New is only that it still opens, and that freeing commands still pass until
the reserve is used. Flusher, committer and trim
keep running, so the journal does not fill behind a store that can no longer
checkpoint.

Free space is what the dataset reports as available (`statfs`), so blocks
still held by a ZFS snapshot count as used. Space freed by an unlink returns
only after the second commit, and only when no snapshot still holds the
blocks. On the lab the replication snapshots (every 10 minutes,
`docs/Lab-replication.md`) hold them for a while. This design never destroys a
snapshot to make room; NO_SPACE for growing commands lasts until the snapshots
age out.

Known limit, to be measured in `o55`: under snapshots **freeing itself costs
pool space**. Every rewritten index page, every journal frame and every
pre-image is new space until the snapshot goes, and each freeing command adds
a `tomb` or `ret` record (intended: they are not live records, so they do not
make a command "growing"). A long `rm -rf` of small files can use up `G`. So
"a full volume can be freed" holds without snapshots, and under snapshots for
a bounded amount of freeing work. When a reserve is used up, further freeing
commands get NO_SPACE with the reason "reserve exhausted, space held by
snapshots", and nothing blocks. Only if the pool itself fills does a write
fail and the service block as under "Failures".

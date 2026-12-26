# Storage core step S4: implementation plan (m55 + l55 part 2)

> **What:** the plan (revision 2) for storage step S4 of `docs/design/Storage-core.md`
> (task m55 + l55 part 2), phase 1: read and plan, no production code. It
> splits S4 into two merges: S4a takes the per-commit image, `Export` and the
> whole-catalog copy off the write path (fixes NFS11-F1, m55, l55 part 2 and
> the READ cost, no format change); S4b moves the catalog into the index
> (interval layer, totals, set digests, checkpoint record, live-only limits).
> **When:** before coding S4, when reviewing it, and before starting `265`
> (NFS reclaim) or S5. The design text decides; this plan only orders it.
> **Sections:** 0 base; 1 cost map; 2 change list; 3 commit order and split;
> 4 crash tests and acceptance 12; 5 how 265 fits; 6 background pass in the
> daemon; 7 tests turned green; 8 risks, questions and defaults.

Task m55 + l55 part 2, phase 1, 2026-12-17, cloud container (`uname -n`:
`vm`). Read: `docs/design/Storage-core.md` (S4 row of section 9, 5.3, 5.4,
8.12), `docs/spec/Backing-store.md`, `docs/Performance.md`,
`docs/spec/Durability.md` ("Journal prefix verification"),
`docs/NFS11-result.md`, `internal/apply`, `internal/storage`,
`internal/fsservice`, `internal/nfsfront/budget_exhaustion_test.go`, the S2
branch `claude/homelabfs-storage-lazy-plan-si3g44` (7z4, l55 part 1) and the
S3 branch `claude/s3-storage-step-bwbvhv` (g55). Line numbers below are on
`main` at `8fc9308` unless a branch is named.

Decisions taken here under Paul's standing rule (safest default, record it)
are marked **P1..P16** and listed in section 8 (P15 and P16 were taken while
coding A3 and A5).

**Status (2026-12-17):** S4a, commits A1 to A7, is implemented (`m55`);
numbers in [Performance](../Performance.md), limits in
[Durability](../spec/Durability.md#known-limits-of-storage-step-s4a-task-m55-2026-12-17).
The rmdir, rename and reclaim rows stay known failures until S4b.
**S4b (2026-12-18):** B1 to B8 implemented (`m55`); the rows are on (B4).

**Revision 2** (review m55-1, BLOCKED on two points; the observer decided
both): no count limit on any apply, replay, load or encode path, and only
active pins count against `Limits.Pins` (B1, P3); a refused apply uses a
per-command overlay, not an undo list, and the differential test feeds one
invalid effect per refusal branch (B2, P13); the background pass stays on
without an off switch at S4 (P10); rmdir, rename and reclaim get
work-bounded rows, known failures until S4b; 265's reference drop rule
with a 300 s default (P14). Cheap non-blocking notes are folded in: the
frozen `Reopen` exception, the leftover `APPLIED.tmp`, the `releases`
mechanism, refused sweep reclaims, crash rows for rotation, create fsync
and index removal, the index budget, a second reopen at the hard limit,
frozen 9p package runs, the A3-A5 `Operations` gap.

## 0. Base and scope

- **Base.** Coding starts on `main` after `g55` (S3) is merged. S3 is built
  on `0be4d13` and S2 is not on `main` yet; both touch `storage/catalog.go`,
  `types.go`, `image.go`, `projection.go`. **S4 needs S2 as well** (lazy plan,
  running totals, `Store.ObjectAt`/`EntryAt`/`NamesAt`, `VerifyIndex`).
  If S2 is not merged when S4 starts, commit A0 below merges it first (P1).
- **Not in S4** (design section 9): store reuse, flusher, pre-image logs,
  recovery R1-R9, deferred delete `del`/I5, back-pressure with gradual delay,
  write-wait tests 8.2 (all S5); trim, receipt window, catalog 3.0, 8 MiB
  segments (S6). **The store is still rebuilt from genesis at every start**,
  into a fresh workspace, and the old workspace is never read. That is why
  no crash argument of S4 depends on payload or index durability.
- `fsapi.Filesystem`, `fsapi.Command`/`Result`, the NFS front end's protocol
  and the journal record and segment formats do not change.

## 1. Where the cost comes from, and which commit removes it

| Cost (evidence) | Cause on `main` | Removed by |
|---|---|---|
| NFS11-F1: NOSPC after ~500 one-byte writes, reopen fails "replay into workspace: NO_SPACE" | `applyNew` encodes and publishes one image per effect (`apply/advance.go:117`-`:136`), counted against `MaxProgressBytes` (256 MiB, `:84`-`:87`); `Replay` does the same at reopen (`replay.go:201`-`:221`) | A2 |
| m55: image per commit, never deleted (NO_SPACE at file 378; 15 KiB -> 1.8 MiB per write) | `publish` (`progress.go:72`) writes `image-<ws>-<n>.json`; nothing unlinks it | A2 |
| l55-2: three `Export` per write; 6 fsyncs per object (56 -> 18,038 fsyncs) | `Export` per effect in `applyNew` (`advance.go:117`); planning `Export` (`execute.go:68`, removed by S2); start `Export` (`service.go:71`) | A2 (apply), S2 (plan), A5 (start) |
| whole-catalog copy and check per apply | `Store.Apply`: `copyCatalog`, `validateCatalog`, receipt scan (`storage/catalog.go:76`-`:96`) | A3 |
| READ cost (e55 review: 64 reads of 64 KiB from a 4 MiB file, 10.2 s at 4 MiB stored, 28.8 s at 63 MiB) | `Export` + full-image plan per READ (`execute.go:68`-`:72`) | S2; pinned by the new read test in A1 |
| `Export` on other per-command paths | `reap` (`fsservice/lifetimes.go:57`), `HandleRelease` lookup (`apply/operation.go:73`), journal scan per reap (`lifetimes.go:145`) | A4 |
| catalog in RAM, limits "for the life of the volume" | Go maps in `storage.Store` (S3 `types.go`); `admitPlan` counts retired objects and removed names | S4b |

## 2. Change list

### 2.1 S4a: off the write path (no format change)

**`internal/apply`**

- `advance.go` `applyNew`: delete the `Export`, `EffectsDurable` hit,
  `EncodeImage`, progress budget and `publish` (`:84`-`:87`, `:117`-`:136`).
  Keep `BeforeApply`/`AfterApply`, `r.Applied`, `r.Slots`, `seen`.
- `replay.go` `Replay`: delete the per-effect `Export`, `EncodeImage`,
  budget and `publish` (`:162`-`:168`, `:201`-`:222`). `checkProgress` stays
  (read-only check that an existing progress root belongs to this history).
  `Config.MaxProgressBytes` doc: "images of controlled suspends only".
  Boundary docs: `EffectsDurable`..`AppliedDurable` are reached only in
  `SuspendRestart`.
- `restart.go` `SuspendRestart` (`:35`): **new step before the capture**:
  `Store.Export` (the durability barrier the frozen 9p restart needs:
  payload, identity and directory fsyncs), hit `EffectsDurable`, then
  `publish` of one image with index `len(selected)-1`, checked against
  `MaxProgressBytes - r.used`; `r.used` grows. If that image name already
  exists with the same hash (a second suspend without a commit), reuse it;
  with another hash refuse `Stale` (P2). A leftover `APPLIED.tmp-<ws>-<n>`
  of a suspend that failed before its rename makes the next suspend at the
  same index fail `EEXIST` (`progress.go:89`, `:197`, exclusive create):
  fail closed, it refuses a suspend, never an open, and the leftover is
  preserved. Then read `APPLIED` and continue as today. `Reopen` and
  `storage.Open(image)` keep their contract.
- `operation.go` `HandleRelease` (`:73`): replace the `Export` scan with
  `Store.Pin(id)` (new, O(1)).

**`internal/storage`** (S3 files)

- `catalog.go` `Apply`: replace `copyCatalog` + `installCatalog` +
  `validateCatalog` with **local apply through an overlay** (observer's
  decision, review m55-1 B2; no undo list):
  1. `installCatalog` writes into a small per-command **overlay**, never into
     the catalog: objects, names, pins, retired, totals, name order, op IDs,
     orphan set and orphan bytes, and the S3 per-object group digests if the
     operation touches them. Reads during install go overlay first, then the
     unchanged catalog.
  2. `validatePrimitive(before, op)` reads its pre-images from the
     **unchanged catalog** (old size, old Nlink/References/Parent, kinds,
     emptiness) and its post-images from catalog plus overlay. Nothing is
     compared "new with new".
  3. `validateTouched`: the per-object and per-name rules of
     `validateCatalog`, restricted to the keys in the overlay, evaluated on
     catalog plus overlay. **No count rule** (see below).
  4. On any refusal the overlay is dropped: the catalog and every derived
     structure are byte for byte as before. Nothing to undo.
  5. On success the overlay is **merged once** into the catalog and derived
     structures, then the payload is changed, as today (catalog checks
     before the first payload change, 6.1). A failure in the physical step
     (`ensureObject`, `applyPayload`, `removePayload`) happens after
     `ready = false` (`catalog.go:109`): the store stays closed until a
     rebuild (`readable()` refuses; only `Format`/`Open`/`Restore` set
     `ready`), so the merged catalog is never served and needs no undo.
  S4b's interval layer has the same shape: the overlay of a command becomes
  its delta in the current layer (2.2).
- `catalog.go`: replace the receipt scan (`:76`-`:80`) with a map
  `opids map[fsapi.UUID]uint64`, rebuilt by every wholesale load beside S2's
  totals and checked by `VerifyIndex`.
- **No count limit in apply or replay** (observer's decision, review m55-1
  B1): `Apply` checks no count limit at all. The `Operations` refusal
  (`:97`) goes, and the count rules of `validateCatalog`
  (`catalog.go:516`-`:518`: Objects + retired, Entries, Pins) are removed
  from **every** path that rebuilds or loads a catalog: `Apply`, replay,
  `Open(image)`, `loadImage`, `Restore` and `EncodeImage` (`image.go:151`,
  `:291`, `:297`-`:309`, `:372`). So neither a replay nor `SuspendRestart`
  can refuse on a count. Structural decode bounds (record and file sizes,
  `FileBytes`, decode budgets) stay. All count limits are checked at
  admission only (P3).
- `validateCatalog` (without count rules) stays for `Open`, `loadImage`,
  `Restore`, projections, `VerifyIndex` and as the test oracle.
- S2's `catalogIndex` (`storage/index.go` on the S2 branch) gains an
  ordered **orphan set** (allocated, `Nlink == 0`, not retired) and
  `OrphanBytes`; new `Store.Orphans(after fsapi.ObjectID, limit int)` and
  `Store.Pin(id)`.
- `Export` is unchanged; its callers are now only the frozen paths,
  `Capture`, `Snapshot` and `SuspendRestart`.

**`internal/fsservice`**

- `lifetimes.go` `reap`: `reap(ctx, candidates ...fsapi.ObjectID)`. A
  command passes the objects it unlinked or whose pin it released; start
  passes `Store.Orphans` page by page (64 per page). No `Export`.
  `releasedPins` (`:145`, a full journal scan per reap) is replaced by a map
  `releases map[fsapi.ObjectID][]record.FrameRef`. Mechanism: at start,
  `discover` (`service.go:306`), which already reads every frame, adds each
  selected `HandleRelease` reference; online, `journalProtected` adds the
  reference of every `HandleRelease` frame it appends (all of them are
  service-written). Entries leave with the reclaim. A test checks that a
  reclaim's `PinsReleased` equals the full scan's result after restarts.
- A start-sweep reclaim that admission refuses leaves the orphan and the
  open continues: the sweep never fails `New`. A pin or release refused at
  a hard limit refuses the client call that needs it (lookup, open),
  before anything is journaled; it never blocks the volume.
- `service.go` `New` (`:71`-`:77`): the start `Export` + `admitPlan` become
  S2's `VerifyIndex` plus `admitPlan` on totals (if S2 left one, remove it).
- **Journal reserves of design 5.3 "At S4 and S5"**, new file
  `journal_budget.go`: the service keeps the counts `discover` computes
  (`service.go:306`; frames, bytes, segments) and advances them on every
  append and rotation. A plan is **growing** (raises logical bytes or live
  objects/names) or **freeing** (unlink, rmdir, truncate to smaller,
  release, reclaim, setattr), judged by the plan as `admitPlan` does.
  Growing commands get `NoSpace` when their frames would pass 7/8 of
  `Apply.MaxFrames`, `Apply.MaxBytes`, `Segment.Recovery.Limits.Bytes`, or
  `Limits.Segments` less max(2, Segments/8). Freeing commands, and frames the
  service writes itself (pins, releases, reclaims, start), are refused only
  when they would pass a limit itself. `Limits.Operations` moves here with
  the same split (P3). The tiers in force are in P16.
- **Pins** (observer's decision): admission counts only **active** pins
  against `Limits.Pins`. A pin is a service-written frame of a growing
  lookup or open, so the check runs on that lookup or open, before its
  frame is journaled: the client call gets `NoSpace`, the frame is never
  refused after it is journaled. Released pins stay recorded (6.1 needs
  them) and are counted and reported (status, STATFS), not limited: a known
  growth until S6, listed in `Durability.md`'s known limits by A7.
- `admitPlan` (`mutation.go:527`): unchanged rule on S2 totals; documents
  that orphans count until reclaimed (fail closed: their bytes are on disk).
- Start the background pass (section 6) and close it in `Close`.

**Other**: `internal/fsservice/write_scaling_test.go` (marks removed, A6);
`internal/nfsfront/budget_exhaustion_test.go` (F1 skip removed, A6);
docs (A7).

**On disk at S4a: nothing changes.** Store marker 3.0, `index.db` HFSIDX
1.0, journal, catalog image 1.0, `APPLIED` and image bytes unchanged. An
older progress root (one image per commit) is read by `checkProgress` as
before and **never deleted** (preserve; it just stops growing). No
migration, no refusal of old stores beyond S3's.

### 2.2 S4b: catalog into the index

**`internal/index`** (S3 package)

- Buckets `obj`, `ent`, `tomb`, `pin`, `pinobj`, `ret`, `op`, `opid` with the
  keys and values of design 4.1 (big-endian, CRC32C by `seal`). Plus
  **`orph`** (allocation -> empty): derived, the orphan set, in the derived
  set digest (P4). Plus one field in the `pin` value: the release frame
  reference, zero while active (P5), so `releases` needs no journal scan
  and S5 can open without replay.
- `meta/state`: checkpoint record version 1 of design 4.1 (epoch, `through`,
  `applied`, `floor`/`next_floor` = none at S4, chain digest of `f55`,
  totals including active pins and orphan bytes, `clean`, four set digests,
  last pass, CRC32C).
- `digest.go` (new): local set digest = XOR of `SHA-256(bucket, key length,
  key, value)`, updated by every put and delete of a commit.
- Format: **HFSIDX major 2** (P6). A 1.x index is removed unread at start, as
  S3 already does for every index; a 2.x reader refuses 1.x. Store marker
  stays 3.0: the payload layout does not change.
- `Model` implements every bucket; conformance tests run on both.

**`internal/storage`**

- `layer.go` (new): the **interval layer**: ordered map of changed and
  deleted keys per bucket, range entries for truncates and reclaims (5.3
  "Layer size"), totals and digest deltas. Reads go current layer, closing
  layer, then a short bbolt read transaction.
- `committer.go` (new): **cut** on the worker (no I/O; triggers of D7 scaled
  by the interval size `I` = min(16 MiB, budget / 32), at least 1 MiB) and a
  committer goroutine doing C4 (one `Update`, **`NoSync` at S4**: the index
  is still a derived cache), C5 (reread the record and compare), C6 (drop
  the layer). C1-C3 and C7-C9 are S5/S6. If the next cut is due while the
  previous layer is uncommitted, the worker waits at **twice** the trigger
  (memory bound); the gradual delay is S5 (P7).
- `types.go` `Store`: the maps `objects`, `entries`, `pins`, `retired`,
  `receipts`, S2's totals and name order, S3's `digests` and A3's `opids`
  go; `cat *layered` replaces them. `Stat`, `Lookup`, `ReadDir`,
  `ObjectAt`, `EntryAt`, `NamesAt`, `Pin`, `Orphans` read through it.
  `ReadDir` seeks in `ent`; removed names live in `tomb`.
- `catalog.go` `Apply`: the S4a overlay is built the same way and, on
  success, merged into the current layer as the command's delta (W6, W7);
  a refusal drops the overlay and the layer is untouched.
- Work bounds that S4a leaves open: `installCatalog`'s Reclaim scans all
  pins and entries (`catalog.go:348`-`:357`), `validatePrimitive`'s Rmdir
  and Rename scan all entries, and the directory Nlink rule scans all
  entries per directory. S4b replaces them with seeks: `pinobj` for the
  pins of an object, an `ent` range scan of one parent for emptiness and
  link counts, the object's own `References` for its names. The A1 rows
  for rmdir, rename and reclaim (section 7) turn on here.
- `image.go` `Export`/`loadImage`, `snapshot.go` `Capture`/`Restore`,
  `projection.go`, `publication.go`: read and write the catalog through the
  index. `Export` and `Capture` first force a cut and wait for its commit,
  then scan in slices of at most 256 records per read transaction (no long
  transaction, 5.7); their callers already exclude writers.
- `VerifyIndex`: recount = the index part of the background pass, run to the
  end; compares totals and set digests with the record.
- `Close`: final cut and commit with `clean` set (not trusted before S5).

**`internal/fsservice`**: `admitPlan` uses the limits table of design 4.1:
`Objects` counts live objects only, `Entries` live names only, `Pins`
active pins only (as at S4a); retired objects, removed names and released
pins are counted and reported (STATFS, status), not limited. `Operations`
counts all receipts until S6. The image and restore paths check no count
(S4a), so a suspend or restore never refuses on one.

**On disk at S4b:** `index.db` HFSIDX 2.0 with the buckets above; nothing
else. The index is still removed and rebuilt at every start, so no old
store is migrated or refused beyond the index itself.

## 3. Order of commits

Every commit builds, passes the full suite, and records "Red first" where it
fixes a behaviour. `-race` once per merge, in the final check.

### S4a (one merge)

| # | Commit | Tests that turn red first |
|---|---|---|
| A0 | Only if S2 is not on `main`: merge S2 and resolve against S3. | S2's and S3's own suites |
| A1 | Tests only: `TestReopenAfterEveryBudget` (section 4.3, all budgets including pins, skipped with `known failure (S4a)` where red), `TestManyRestartsManyFiles` (4.3), `TestReadWorkBoundedByStoredData` (64 reads of 4 MiB at 4 vs 64 MiB stored), `TestApplyLocalMatchesFull` (differential, valid **and invalid** effects, red until A3), `TestSuspendWritesOneImage`, and work-bounded rows for **rmdir, rename and reclaim** (`TestDeleteWorkBoundedBy{Files,Names}`, marked known failures until S4b) with matching rows in `docs/Performance.md`'s table, marked "known failure until S4b" (a mass delete is normal use). | as listed |
| A2 | `apply`: no image per effect; `SuspendRestart` publishes once; ported crash tests (4.1). (The run of the 9p packages is void: removed, tag `last-9p`.) | `TestExhaustedVolumeReopens` passes locally; progress root holds 0 images after 2,000 writes |
| A3 | `storage`: local apply through the overlay, `opids` map, no count rule in apply, replay, `Open(image)`, `loadImage`, `Restore`, `EncodeImage`. Between A3 and A5 service-written frames are not limited by `Operations` (more permissive, not unsafe). | `TestApplyLocalMatchesFull`; `TestManyRestartsManyFiles`; "visited" counter flat in the files test |
| A4 | `apply`/`fsservice`: `Store.Pin`, `Store.Orphans`, bounded `reap`, `releases` map. | new `TestReapWorkBoundedByCatalog` |
| A5 | `fsservice`: journal reserves (growing/freeing), active-pin admission, start without `Export`. | journal and pins cases of `TestReopenAfterEveryBudget` |
| A6 | `fsservice`/`daemoncli`: background pass started and stopped by the service; test through the daemon (section 6). Remove the `files` and `data` marks; remove `t.Skip(knownF1)`. | `TestDaemonRunsBackgroundPass`; i55 tests without skip |
| A7 | Docs: `Performance.md` table, `Durability.md`, `Backing-store.md` (Apply and replay, progress root), `NFS11-result.md` (F1 fixed), design S4 row status, `README.md` status only if a milestone line changes. | doc checks |

### S4b (second merge, own review)

| # | Commit |
|---|---|
| B1 | `index`: buckets, value codecs, HFSIDX 2.0, set digests; `Model` parity; conformance tests on both. No caller yet. |
| B2 | `index`: checkpoint record v1 codec, CRC, refusal tests. |
| B3 | `storage`: layer and reads through it, behind an internal constructor; storage model test runs maps and layer side by side and compares every read (differential). |
| B4 | `storage`: `Apply` overlay merged into the layer; cut; committer (C4-C6, `NoSync`); hard-limit wait. Maps removed. Reclaim, rmdir and rename by seeks (`pinobj`, `ent` range); the A1 delete rows lose their marks. |
| B5 | `storage`: `Export`, `Capture`, `Restore`, `Open(image)`, projection and publication through the index; `VerifyIndex` = pass index part. |
| B6 | `fsservice`: limits table (live-only), totals and orphan bytes from the record. |
| B7 | Background pass index part checks set digests and totals against the record (6). |
| B8 | Docs, specs (`Backing-store.md`, `Versioning.md` S14 index row, `Storage-implementation.md`), compat inventory row for HFSIDX 2. |

### Why the split is safe

- **S4a changes no format and no trust.** Every start still formats fresh
  roots and replays from genesis (`replay.go:157`); the old workspace is
  never read. The one exception is the frozen controlled `Reopen`
  (`fsservice/controlled_restart.go:88`), which opens the same data root
  from the image `SuspendRestart` wrote and verifies every byte against the
  RAM snapshot; S4a keeps its barrier and its image. The per-effect `Export` fsyncs protected nothing a restart
  used: design section 1 shows its hashes are compared only on the frozen
  9p restart, and that path keeps its own barrier in `SuspendRestart`.
  Durability of an acknowledged write is the journal fsync and `Protect`,
  unchanged (`service.go:430`-`:447`).
- **S4a fixes the urgent findings alone**: F1, m55, l55-2, READ cost and all
  four i55 dimensions (section 7). The NFS gate needs nothing from S4b.
- **S4b changes only a derived cache.** The index is removed and rebuilt at
  every start until S5, so a wrong index can at worst refuse or block, never
  survive a restart. Its checkpoint record is written and reread (C5) but
  not trusted for anything. S5 then adds durability (flusher, fsync on
  commit, pre-images, R1-R9) to a representation that already runs.
- Reverting S4b leaves S4a intact; reverting S4a needs S4b reverted first.

## 4. Crash tests and acceptance 12

At S4 the expected state after every crash is the same: **reopen rebuilds
from the journal into a fresh workspace; every acknowledged byte and name
is readable; nothing acknowledged depends on payload, index or progress
files of the crashed workspace; the crashed workspace is preserved.** What
differs per point is what is acknowledged and what must not be refused.

### 4.1 Crash points, S4a

| Point | Expected after reopen |
|---|---|
| in W2 (append, before `Flush`) | torn or absent frame; command not acknowledged; tail handling as today |
| after `Flush`, before `Protect` returns | frame durable; reopen selects it under local validation (as today) |
| after `Flush`, in f55 read-back | as above; the service had blocked; reopen verifies completely |
| in `applyNew`: `BeforeApply`, `AfterApply` | effect durable in the journal, store partly applied; reopen replays it |
| in local apply: mid-install into the overlay, after a refused `validatePrimitive`/`validateTouched`, mid-merge | in-process: a refusal drops the overlay, the catalog is unchanged, the service blocks, no payload was touched; a crash mid-merge leaves only RAM state; reopen as above |
| in a segment rotation (`writer.go:116`-`:129`): before or after the SEAL frame, before or after the rename, before or after the directory sync, before the new OPEN | as today's segment recovery: a torn SEAL or an unnamed new segment is tail handling; every acknowledged frame was fsynced before its reply (an empty or OPEN-less next segment and a stream ending in its SEAL reopen since task b65; before, a65 findings F1, F2) |
| in a create's identity file and directory fsync (kept by P11, `ensureObject`) | the object's files in the crashed workspace may be lost or torn; never read again; the create frame is replayed |
| at start, in the removal of `index.db` (S3 `openIndex` unlinks it on every `Format`/`Open`/`Restore`) | a half-removed or stale index is removed again at the next start; never read |
| in the payload `pwrite` (no fsync) | crashed workspace may hold lost, kept or torn blocks; never read again |
| in the S3 `sum` update (`NoSync`) | stale `index.db` in the crashed workspace; removed unread at the next start |
| in `SuspendRestart`: `EffectsDurable`, `ImageDurable`, `BeforePublish`, `AfterRename`, `AppliedDurable` | the old `TestEveryApplyBoundaryCrash` cases, moved here: a new `APPLIED` is durable only after `AppliedDurable`; before it, the previous `APPLIED` (or none) is valid; `checkProgress` at the next replay accepts either |
| during start (replay), at any `BeforeApply`/`AfterApply` | a second fresh workspace; the first preserved; the replay repeats |
| in a reap (release or reclaim frame written, not applied) | the frame is replayed; a reclaim whose object is already gone is refused by its precondition (6.1) only if duplicated, otherwise applied once |

### 4.2 Crash points, S4b

| Point | Expected after reopen |
|---|---|
| any time between cut `K` and commit `K` | index of the crashed workspace at `K-1` or older; removed at start; rebuild |
| in C4 (pages written, meta not; meta torn) | bbolt opens `K-1` if opened at all; removed at start anyway |
| after C4, before C5 / C6 | as above |
| C5 mismatch in a running service | service blocks; reopen rebuilds |
| worker waiting at the hard limit, then kill | the waiting command is not acknowledged; rebuild |

These pin S4b behaviour only. The real index crash argument (5.6) is S5's,
when the index is reused.

### 4.3 Acceptance 12 at S4

`TestReopenAfterEveryBudget` (`fsservice`, `os` backend; one subtest per
budget x stop kind). For each budget: **journal bytes**, **journal frames**
(small metadata commands), **journal segments**, **logical bytes**,
**objects**, **names**, **operations** (receipts), **pins** (many lookups
and opens across serving generations until active pins reach
`Limits.Pins`, with released pins far above it), and at S4b **live
objects/names** under the new table. Design 8.12 also lists an **index**
budget: at S4 the index is a `NoSync` derived cache removed at every
start and has no budget of its own; its case arrives with the data-dataset
reserve `G` in S5.

1. fill with growing commands until one gets `NoSpace`;
2. stop: once by `Close`, once by `SIGKILL` of a child process (the
   pattern of `nfsfront/crash_test.go`: the child runs the service, the
   parent kills it after the first `NoSpace`);
3. reopen with **the same settings**: must succeed;
4. every acknowledged byte and name reads back equal to a model kept by the
   parent;
5. unlink, truncate to smaller, release and reclaim succeed (reclaim by a
   test `ReclamationPolicy` until 265 lands);
6. for logical bytes, objects, names: a growing command succeeds again. For
   the three journal budgets and operations at S4 the journal never shrinks
   (no trim until S6): freeing commands pass until their reserve is used,
   growing commands stay refused with the reason "journal history limit",
   and the volume still reopens (design 5.3 "At S4 and S5");
7. use the freeing reserve up to its hard limit, then stop (clean and kill)
   and **reopen a second time**: the riskiest state, it must open and read
   back as in step 4.

`TestManyRestartsManyFiles` (observer's condition for pins): 1,500 files,
20 restarts, each serving generation looks up and opens every file (so
released pins pass 4096, the old default `Limits.Pins`, many times over),
some files written and some removed in between; after every restart every
acknowledged byte and name reads back equal to the model, and no reopen
or `SuspendRestart` refuses.

The NFS form is `TestExhaustedVolumeReopens` (un-skipped in A6, with its
`OpenWithBudget` reopen). Both run again unchanged after S4b, and again at
S6 with the switches (design 8.12).

### 4.4 Fault-injection harness

One harness, `internal/storage/storagecrash` (test-only package, new),
used by `apply`, `storage` and `fsservice` tests:

- **Named hooks**, one per row of 4.1 and 4.2 (`apply.Boundary` values plus
  new storage hook names `apply-overlay-built`, `apply-merged`,
  `payload-written`, `sum-updated`, `cut`, `commit-pages`, `commit-meta`,
  `commit-reread`, `layer-dropped`, `hard-limit-wait`), registered through
  `internal/failpoint` so production builds keep the disabled fast path.
- **Three ways to die at a hook:** (a) `vfs.Simulator.Crash()` with `Lose`,
  `Keep`, `Tear` and `Random` (runs everything but bbolt; the index is
  `index.Model`, which can drop its last commit); (b) `SIGKILL` of a child
  process on the `os` backend with real bbolt; (c) an injected error
  (`EIO`, `ENOSPC`) that must block the service without a crash.
- **Oracle:** an independent model of acknowledged state (names, sizes,
  bytes), updated only when the parent sees a reply. After reopen the
  harness compares the model, checks the journal verifies end to end, and
  checks the crashed workspace is still on disk.
- **Coverage rule:** a table test enumerates every registered hook and
  fails if one has no case, so a new hook cannot be added untested.
- Seeded random sequences (create, write, truncate, unlink, rename, pin,
  release, reclaim) with a crash at a random hook hit, 200 seeds in the
  normal suite, more under `HFS_CRASH_SEEDS`.

**Built (a65, 2026-12-18):** way (b), the table and the stale-index mutant; 200 seeds in the normal suite since d65 (finding F3 there).
Table, findings F1 and F2 (rotation) and gaps: [Storage-crash-harness](Storage-crash-harness.md).

## 5. How 265 fits in (NFS reclaim, NFS11-F3)

Observer rule: an unlinked file frees its budget **at once** if nothing holds
it, otherwise **at release**, and leftovers **at restart**. NFSv3 has no
close, so the front end's own references decide.

S4 provides the mechanism; 265 provides the NFS policy. Split:

| Part | Where |
|---|---|
| orphan set and `OrphanBytes` in the store; `Store.Orphans`, `Store.Pin` | S4a (RAM); S4b (`orph` bucket, record totals) |
| bounded `reap(candidates)`: after a command that unlinked or released, only those objects; at start, the orphan set in pages | S4a |
| release references without a journal scan | S4a (`releases` map); S4b (`pin` value, P5) |
| budget: orphans count until reclaimed; a reclaim frees its bytes and its object at once in the totals | S4a (totals), S4b (record) |
| front-end references: `nfsfront` counts calls in flight per object (taken when a handle is resolved, dropped when the reply is sent), and holds the service's lookups/handles (`s.lifetimes`, which `reap` skips, `lifetimes.go:62`) by the drop rule below | 265 |
| a local `ReclamationPolicy` for the disposable local-validation profile: grants retirement when the object has no active pin and no front-end reference; refuses `Busy` otherwise | 265 |
| triggers: after REMOVE, RMDIR, RENAME over an existing name; when a call drops the last front-end reference of an orphan; once at start | 265 (using S4a's `reap`) |
| un-skip `TestRemoveReleasesBudget` (F3) | 265 |

**When the NFS front end drops its references** (observer's decision; NFS
has no close). The front end releases its service lookups and handles of
an object:

- **at once** when the object is unlinked (`Nlink == 0`) and no request on
  it is in flight: the drop runs when the last in-flight call on it sends
  its reply, or right after the REMOVE/RMDIR/RENAME that unlinked it if
  none is in flight. Then the object is reaped;
- otherwise after **no handle use for a set time: default 300 s**
  (`IdleRelease`, a setting, at least 1 s). Five minutes is above the
  Linux client's default maximum attribute-cache time (60 s), so a client
  that is still using a file keeps touching it within the window. A drop
  costs nothing but a new pin on the next use;
- when the front end's reference table is full (`Limits.Lookups`,
  `Limits.Handles`), the least recently used unpinned reference first,
  never one with a call in flight.

Without this rule "at release" never fires on NFS and orphans wait for
the next restart. Order: 265 can start once S4a is merged; it does not
need S4b. Reclaim at
S4 unlinks the payload in `Apply` as today (the store is rebuilt at start,
so I5's deferred delete is not needed until S5). Leftovers after a crash
are orphans in the replayed catalog; the start sweep reaps them before the
first serve, once the front end holds nothing (P8).

**265 done (2026-12-18):** `nfsfront/refs.go`, `fsservice.LocalReclamation`,
start sweep in `New`, `Reap` with an object. Defaults taken: the front end
keeps lookups only; open handles stay per call (a kept handle would skip the
open's per-credential check). The policy never fences, so an orphan whose pin
a crash left active stays until S6. `Server.Close` drops all references.

## 6. Background checksum pass in the daemon (g55)

S3 built `Store.RunPass`/`VerifyPass`/`PassStatus`; nothing starts it. A6:

- `fsservice.New` starts `RunPass` after `Serving` with the service's pass
  options (default: one pass per 24 h, pause under load); `Close` cancels
  it and waits. A confirmed mismatch blocks the store; the service then
  blocks with stop reason `payload-check-failed` or `index-check-failed`.
- `Status` gains the pass fields (passes completed, last end, longest
  unverified group age, overdue alert). No metric golden changes in S4a
  (P9: metrics wait for the metrics exporter task).
- **Always on, no off switch at S4** (observer's decision, P10); its rate
  (pass period, pacing, pause under load) stays a setting. It only reads,
  skips open groups, and blocks only after a second read confirms. Every
  start still rebuilds the store from the journal, so even a false
  mismatch cannot lock a volume for good: the restart rebuilds and serves.
  Decided again at S5, when the store is reused across restarts.
- **Test through the real daemon:** `TestDaemonRunsBackgroundPass` in
  `internal/daemoncli` opens the service through `openLocal`
  (`lifecycle.go:37`, the daemon's own path) with a short pass period,
  writes a file, waits for `passes >= 1`, then flips one payload byte under
  the data root and waits for the volume to block with the reason above.
  A second case does the same through `nfsdev.OpenWithBudget`.
- At S4b the index part also recounts totals and set digests against the
  checkpoint record (B7), which is what `VerifyIndex` runs at open.

## 7. What turns green

i55 tests (`internal/fsservice/write_scaling_test.go`, marks at `:216`):

| Dimension | Before S4 | After S4a | After S4b |
|---|---|---|---|
| history | on since f55 | on | on |
| file size | mark `g55`; removed by S3 | on | on |
| files | mark (Export fsyncs and visits per object) | **on** (no Export, no catalog copy; S2 removed the plan visit) | on, and RAM no longer grows with files |
| stored data | mark (Export hashes; S3 removed the hashing) | **on** | on |
| reads (new, A1) | - | **on** | on |
| rmdir, rename, reclaim (new, A1) | - | known failure (scans of all names and pins remain) | **on** (seeks, B4) |

Expected per unit after S4a: 1 journal fsync (plus 2 per create for the
identity file and directory, kept until S5, P11), no payload or image
fsync, index records O(1), visited O(1).

Known failures un-skipped:

- `TestExhaustedVolumeReopens` (NFS11-F1): A6. `TestNFS11F1Evidence` then
  fails as written ("the volume reopened"): A6 rewrites it into a passing
  evidence test that asserts the reopen and logs the counts.
- `TestRemoveReleasesBudget` (NFS11-F3): by 265, not S4.
- NFS11-F2 (soft mount): no Go test. After S4a the orchestrator reruns
  `tools/lab/nfs11-budget.sh`; if `soft-default` passes, it sets
  `HFS_NFS11_SOFT_REQUIRED=1` (outside this cloud session).
- Acceptance 1 of the design (all four bounds without skip, `knownFailures`
  empty): after S4a.

## 8. Risks, open questions and the defaults chosen

| | Risk or question | Default chosen (safest) |
|---|---|---|
| P1 | S2 and S3 are on separate branches and overlap in `storage`. | S4 starts only after both are on `main`; A0 merges S2 if needed, never rebases either. |
| P2 | Two suspends without a commit write the same image name. | Same bytes: reuse; different bytes: refuse `Stale`. Each suspend still costs an image; the progress root can still fill after many suspends: that refuses a **suspend**, never an open (frozen 9p path, removed by `d55`). |
| P3 | A count rule in `Apply` or `validateCatalog` also refuses at replay, `Open(image)`, `Restore` and `EncodeImage` (review m55-1 B1: Pins, Objects, Entries, Operations). | Observer's decision: no count limit on any apply, replay, load or encode path; all count limits are admission-only, with the growing/freeing split; `Pins` counts active pins only, released pins are reported, a known growth until S6. Structural decode bounds stay. |
| P4 | Leftover orphans at start need a scan of all objects. | Derived bucket `orph`, in the derived set digest, cross-checked by the pass against `obj` (`Nlink == 0`, not in `ret`). |
| P5 | Release references come from a journal scan. | Release frame reference in the `pin` value (S4b); in RAM at S4a. |
| P6 | Index layout changes after S3 shipped HFSIDX 1.0. | HFSIDX 2.0; 1.x removed unread at start (still a derived cache). Store marker unchanged. |
| P7 | Committer falls behind at S4b. | Hard-limit wait only (twice the trigger); no gradual delay before S5. |
| P8 | Reaping at start races a front end that has not connected yet. | Start sweep runs before `Serving`, when no front-end reference can exist; later orphans are reaped by triggers only. |
| P9 | Pass metrics would change metric goldens. | Status fields only in S4; metrics later. |
| P10 | Pass on by default contradicts "new wiring off by default". | Observer's decision: always on, no off switch at S4, rate a setting; a false mismatch cannot outlive a restart because every start rebuilds. Decided again at S5. |
| P13 | A refused apply must leave no trace (review m55-1 B2). | Observer's decision: per-command overlay validated against the unchanged catalog, merged once on success; no undo list. S4b's layer delta has the same shape. |
| P14 | NFS has no close, so front-end references must end by rule (265). | At once for an unlinked object with no request in flight; otherwise after 300 s without handle use (setting); LRU when the table is full. |
| P15 | Pins of an earlier serving generation stay active after a restart (no close evidence; only a fenced reclaim ends them), so "active pins" counted over the whole catalog would refuse every lookup of a reopened volume at the limit (found in A3). | `Limits.Pins` bounds the active pins of the **current** serving generation (its lifetimes), checked before the pin frame is journaled; released pins and earlier generations' pins are recorded, not limited (they cannot grow within a generation); a known growth until S6, listed with released pins. |
| P16 | Acceptance 12 step 7 reads back after the freeing reserve is used, and every read journals a pin (found in A5). | Three journal tiers, not two: growing client commands stop at 7/8 (segments less max(2, n/8)), freeing client commands at 15/16 (segments less 1), service-written frames (pins, releases, reclaims) at the limit less one start (SEAL+OPEN). `Limits.Operations` is checked with the same tiers, not in `admitPlan`. **Changed by task 2c5:** five tiers, and owed releases and reclaims are counted; the table is in [Durability part 2](../spec/Durability/02-journal-verification-and-limits.md#known-limits-of-storage-step-s4a-task-m55-2026-12-17). A clean stop's releases had used the whole freeing share, so a full volume refused every remove. |
| P17 | Design 4.1 calls `pinobj` "active pins by object", but the retirement request carries every pin of the object (S4a A4 `objectPins`), and `PinsOf` must serve it from the index (found in B1). | `pinobj` keys every pin of the object, active or released; the `pin` value says which. Record hashes take the bucket name followed by a zero byte, so no bucket name is a prefix of another's input. |
| P11 | Create still fsyncs identity file and directory. | Kept in S4 (constant per create, not per write); moved to the flusher (F2) in S5. Since 2026-12-26 the replay of a start without `Reuse` leaves them out ([06](../spec/Durability/06-old-workspaces.md#what-a-start-does-not-sync)). |
| P12 | Removing the per-commit `Export` drops its per-commit look at identity files under the data root. | Accepted: nothing reads them before a restart, and a restart rebuilds. Outside changes to payload are found by verify-on-read (S3) and the pass. Recorded as a weaker point in `Durability.md` (A7). |

Further risks, no decision needed now:

- **Local validation misses a rule** that `validateCatalog` enforced
  globally. Mitigation: `TestApplyLocalMatchesFull` runs random sequences
  (including the 6.1 duplicates) through both, demanding the same accept or
  refuse and the same catalog. It also feeds **invalid effects, one per
  refusal branch** of `installCatalog`, `validatePrimitive` and the
  per-object and per-name rules (stale revision, wrong kind, non-empty
  rmdir, Setattr changing Nlink/References/Parent, a Reclaim with a stray
  object change, a conflicting duplicate, and so on; a table test fails if
  a branch has no case), and after each refusal compares the **whole**
  catalog and every derived structure (totals, name order, op IDs, orphan
  set and bytes, group digests) with the state before. `VerifyIndex` at
  open and the pass keep the full check.
- **Old workspaces accumulate**: every restart replays into a new
  workspace directory and the old one is kept (`nfsdev/volume.go:231`).
  Unchanged by S4 (one per restart, not per write); S5 reuse ends it.
- **bbolt `NoSync` page writes on the worker at S4a** (S3's `sum` update
  per command) also write the freelist per commit. Bounded while there are
  few free pages; after a mass delete it grows. S4b moves it to the
  committer, off the worker.
- **Journal reserves change admission**: growing commands now stop at 7/8 of
  the journal limits. `nfsbudget` sizes the journal at 4x the budget, so
  the NFS budget test still fills `LogicalBytes` first; A5 checks that
  `TestNFS11*` budget cases keep passing.
- **Open question for the observer, defaulted:** should the S4 acceptance-12
  journal cases demand that growth resumes after freeing? Default: no, not
  before S6 (design 5.3 says the volume fills for good at S4 and S5); the
  test asserts reopen and freeing only.

# W3 checkpoint producer (task fb5)

> **Summary (not normative; the text below decides).** What: how a node writes,
> publishes and proves its closure checkpoints and their artifacts; off by
> default; one key starts it for the snapshot barrier, another its variant beside clients; part of
> [Checkpoints](Checkpoints.md) (E1, E5, E6) and the evidence source of the
> [retention GC](Checkpoints-W3-daemon-retention.md). When: before changing `internal/checkpoint/closurestore`, `internal/checkpoint/baseline`,
> `internal/normalnode/checkpoint.go`, `checkpoint_lease.go` or a format below.
> Sections: the store, publication, archive artifact, `VerifyArchive`, baseline
> artifact, claim artifacts, what a pass reads, healing, capture at A, decisions, the survey, evidence for a snapshot barrier
> (why a daemon refuses one today), the key, beside clients, default path, tests, not done.

2026-12-22. Only tests with synthetic data have run it, no lab run. Since 2026-12-27
[a key](#the-key) starts it in `replication-serve`. Since 2026-12-23 `all_origin_checkpoints` starts a variant
beside the client path, over the same store and format: no gate, no archives and no
lease ([Core client I/O, 6b](../design/Core-client-io.md#the-checkpoint-producer-beside-the-clients-6b)).
What follows about the capture, the survey and the wiring is about the gated one.

## The store

`closurestore.Open` owns `closure-v3/<cluster>/<closure>/` on the node's private
storage root, beside `origin-v3/` and `replica-v3/`. **One store per directory:**
`Open` takes an exclusive lock on the directory (`vfs.Locker`; `flock` on a real
disk) and keeps it until `Close`. A second open, in this process or another one,
fails with `vfs.ErrLocked` and touches no file of the store. The lock ends with
the process, so a crash leaves none behind. It is advisory: it stops another
store, not another program. So a directory on the path (`closure-v3`, the
cluster's, the closure's) that group or others can write is refused with
`ErrCorrupt`; its mode is not repaired. The directory holds:

| Name | Content |
| --- | --- |
| `artifact-<sha256>` | one artifact, exactly its bytes |
| `manifest-<D>` | the closure checkpoint object (E6) with digest D |
| `CURRENT` | the pointer to the published manifest |
| `tmp-<32 hex digits>` | a file being written; never read, and removed by the next open |
| `damaged-<name>-<16 hex digits>` | a copy of a damaged file, with the start of its hash, for inspection; never read, never removed |

An `ArtifactRef` names its artifact by the hexadecimal SHA-256 of its bytes,
which fits the 64 bytes of `[a-z0-9-]` that E6 allows. The same content is
therefore one file, and two checkpoints share what did not change.

`CURRENT` is 120 bytes, big-endian: `magic:"HFSNCURR"`, `version:u32=1`,
`reserved:u32=0`, `cluster:UUID`, `closure:UUID`, `D:bytes[32]`,
`manifest-length:u64`, then the SHA-256 of the preceding 88 bytes. Any other
size, version, reserved value or sum is `ErrCorrupt`. The open that creates the
directory writes a `CURRENT` with D and length zero, "nothing published", before
any other file but temporary ones. So **a missing `CURRENT` beside an artifact or
a manifest was lost**: the open refuses with `ErrCorrupt` and starts no second
chain.

## Publication

The rule: **a published pointer never names bytes that are not durable.**

1. Each artifact, then the manifest: written to `tmp-<random>`, file synced,
   renamed to its name when that is absent, directory synced.
2. `Publish` refuses a manifest of another closure, one whose `Predecessor` is
   not exactly the current D (absent for the first), and one naming an artifact
   this store does not know to be durable. The producer hands it the claim artifacts too,
   which only the baseline names. Durable is what this store wrote, or read back and verified (`Get`).
3. The pointer: written to `tmp-<random>`, file synced; the caller's `permit` is
   asked a last time; renamed over `CURRENT`; directory synced.

- **A name exists only with synced bytes.** So after a crash a present file is
  whole or damaged by the disk, never half written.
- **Every open syncs the directory before it reads a name.** A rename whose
  directory sync failed may be visible and still vanish; the sync settles it
  before anything is exposed or reused. No ordering property of ZFS is relied
  on.
- Before a rename, a failure leaves the store usable and the old checkpoint
  current; the temporary file is removed when possible, also after a failed
  rename. From a rename on, the
  outcome is unknown (`ErrUncertain`): every call fails until the store is
  opened again, which finds the old or the new checkpoint, whole.
- An open that has verified the store removes the temporary files that are left,
  under the lock: private regular files with exactly that name form. If this fails,
  the open goes on. A store that is refused keeps every file.
- Cancellation is honored up to the rename and not between it and its sync.
- An existing file must hold exactly the same bytes; one that differs is
  `ErrCorrupt` and never replaced; the one exception is [healing](#healing). A missing file that a durable one names is
  `ErrCorrupt` too, not absence.
- Open verifies the pointer and the current manifest in full, and only presence,
  mode and size of the artifacts. `Get` and `VerifyArchive` read every byte.

## Archive artifact

One artifact holds one sealed instance of one stream (big-endian):

| Bytes | Field |
| ---: | --- |
| 8 | magic `HFSNARCH` |
| 4 + 4 | version 1, reserved 0 |
| 104 | the stream: cluster, volume, generation, configuration, epoch:u64, origin, journal |
| 80 | the instance's exact seal (`HFSNSEAL`, [Normal-format](Normal-format.md)) |
| rest | the instance's exact frames, concatenated in sequence order |

The seal carries index, first, last, byte count and the SHA-256 of the frames,
and bounds them (4096 frames, 64 MiB). Frames carry their own length.
`DecodeArchive` accepts only a known version, the expected stream, a matching
seal and exactly the frames First..Last, each decodable and of that stream and
sequence.

`Store.Archive` writes every sealed instance the source still holds, those below
the anchor included, and returns one `ArchiveRef` per instance (`FirstIndex` =
`LastIndex`). An instance the current checkpoint already names is not read
again, nor is one this lifetime already archived. The open instance is never
archived, so an archive ends at the last seal.
The caller excludes a trim meanwhile (the authority lease) and keeps [the limit](Checkpoints-W3-daemon-wiring.md#the-archive-and-its-limit).

## VerifyArchive

`VerifyArchive(stream, from, through)` is what a retention lease needs before a
trim. It walks back from the current checkpoint through the predecessors until
their archives hold `from` to `through` without a gap, and reads each artifact
of that range again in full. Where a checkpoint names the frame at its cut, the
archived frame must be that one. A `from` below the chain's `Anchor`, a gap, a
cut below `through` or an unlisted stream is `ErrRefused`; damage is
`ErrCorrupt`. So success never leaves open which frames it is about. Nothing is
cached: each call rereads the whole range. The retention pass gives as `from`
the first frame still on the disk, or the end of the instance that an
interrupted trim left in part.

## Baseline artifact

Format decision of 2026-12-22 (left to this task by the owner). E6 names one
artifact and the digests of three parts "inside the baseline", and defines no
bytes for them. Version 1 (big-endian, `internal/checkpoint/baseline`):

| Bytes | Field | Must equal in the manifest |
| ---: | --- | --- |
| 8 | magic `HFSNBASE` | |
| 4 + 4 | version 1, reserved 0 | |
| 16 + 16 | cluster, closure | `Cluster`, `Closure` |
| 32 | authority hash | `Authority`, and K's |
| 8 | serial of K | `Cut` |
| 178 | K's certificate (encoded `NormalRef`) | `Cut` |
| 16 + 16 | volume, generation | the one `VolumeCut` |
| 3 x (8 + 32) | length and SHA-256 of each section | `Catalog`, `Payload`, `Ledgers` |
| rest | the three sections, in that order | |

- **Catalog**: `storage.EncodeImage`, the strict versioned codec of the local
  store. It gives each file's size and digest.
- **Payload**: the file contents concatenated in catalog order, holes included.
- **Ledgers**: the canonical JSON of `logicalview.RecoveryState`, the view's
  existing recovery form, with K as its only version and without that version's
  images: claims, retired and admitted identities, allocations, handles, source
  coverage and frontiers. Every vector that comes from a map is sorted.

The same state gives the same bytes. Bounds: 256 MiB catalog, 512 MiB payload,
255 MiB ledgers; larger is refused when writing and when reading.
`Decode(manifest, bytes)` needs the manifest: a field that differs, an unknown
version, a wrong length, a digest, a section that is not in canonical form, or
sections of different cuts are all `ErrInvalid`. So everything is bound to D and
the artifact needs no checksum of its own. Decoding proves no authority:
`logicalview.Restore` with its verifier decides. `Baseline.Restore` calls it
with the view generation of the baseline in place of the configured one: open
handles are of that generation, and a new lifetime would pick a random one.

`logicalview.Store.CheckpointState(cut)` takes the state. It refuses while a
candidate is open, a version is pinned, or selected, visible and `cut` are not
the same. It copies the ledgers and shares the immutable images, so the encoding
can run after the gate opened again.

Not reused, and why: the v1 local baseline (`checkpoint-v1`) binds one stream
and `apply.Baseline`, not a closure's K; the plain recovery JSON embeds images
in base64 and would give no separate catalog and payload digest.

### Version 2 and its claim artifacts

Since 2026-12-24 (9d5, 6c4; [design](../design/Core-client-retirement.md#checkpoint-and-restore)). Only the producer beside clients
writes it, and only with `all_origin_retirement`. Header, catalog and payload are as above, with version 2, or **3** once the image has a
[receipt floor](../design/Core-client-receipts.md) (6c6): then its catalog is of version 1.1. Version **4**, with a floor or none, is of a view with `all_origin_nameless_end` ([tg5](../design/Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5)); the state says it too. All else holds for all three.
The **ledgers** are binary, all numbers big-endian; every list ascends strictly and has its count (4) before it:

| Bytes | Field |
| ---: | --- |
| 4 + n | the canonical JSON of the state without claims, IDs, objects and allocations |
| 4 + 17 each | operation ID, state: 1 refused after its reservation, 3 retired. An ID with a claim is always 3 here |
| 4 + 48 each | object (home, allocation), the operation it was allocated for or zeros |
| 8 | receipt floor of the image, which must say the same: zero in version 2, never zero in version 3, either in 4 |
| 4 + 120 each | range: authority hash, first and last slot, then length, SHA-256 and chunk root of its claim artifact |

The ranges of one authority join without a gap from slot 1. Those of K's authority are the last ones and end at K. An
artifact's name is its hash, and its chunk size the constant, as everywhere in the store.

A **claim artifact** has the claims of one range and is written once: magic `HFSNCLMS`, version 1, reserved 0,
cluster, closure, authority hash, first and last slot, then for each slot in order the length (4) and the
canonical JSON of its claim. A reader (`Baseline.EachClaim`) takes one artifact at a time and refuses: other bytes
than the hash says, another range, a claim without its own evidence, a slot that does not name the cut of the one
before it, an ID that the ledger does not have as retired, a last claim that is not K's, and (6c6) operations of one authority whose positions leave a gap or do not end at the image's.

- `Baseline.Restore` reads the artifacts through `ClaimsFrom`, checks each claim and keeps none. It needs a view with a permanent
  ledger. Software before 6c4 refuses version 2 as unknown, and that before 6c6 version 3. Version 1 is read and, without the key, written as before.
- The disabled resync copies claim artifacts too. It refuses `HFSNBASE` images over 64 MiB while finding the ranges.
  Keep daemon offers off until replica and archive coverage is proved (`hb5`).

### What a pass reads

Of the producer beside clients, since 2026-12-24 (9d5, 6c4b). Every pass that writes reads every byte of the claim artifacts **once**, and of the
streams what is new and a part of the rest (8r3, 2026-12-31). It does not hold them.

- **Claim artifacts** (`baseline.Decoded`). The first time one is met, it is decoded and checked in full. After that its bytes are read and
  hashed in each pass. *What that proves:* the name is the SHA-256 of the bytes, so equal bytes are the bytes that were decoded, and each check that depends
  on them alone would end as it did then. What depends on something else is checked again in each pass, from facts that were kept:
  the cut before the first claim, the last cut, and that this baseline's ledger has each ID as retired.
- *A disk that changes bytes in between* gives another hash. The artifact is damaged from then on, whatever was known of it: the checkpoint
  loses its proof, the log names file and slots, and the bytes are never decoded. A change after the read of a pass is found by the next one.
- **The order.** The old artifacts are read before anything is written, by the look for the checkpoint to build on. The new one is read
  back after it was written, with the baseline, both manifests and `CURRENT`.
- **The streams.** Read whole first (also by a new authority, or after a trim); then a pass begins behind a *mark* (each 128 frames, the last 32) before all it needs: frames after the checkpoint before,
  its unresolved grants, and frames of claims that leave the view or that A's memory forgets. Without such a mark, or if its frame cannot be read, it reads the whole stream. In
  memory stay only the frames that a manifest can name, and each end. Of the older frames each pass reads the next 512 (4 MiB) again, or twice what was new if that is more: a damaged or exchanged one still fails it, only later.
- **Cost:** known claims come at about 460 MB/s, decoded ones at 95: this part, the smaller one, still grows with the history. The frames that a pass reads do not.
- **The lease** (`VerifyArchive`) takes a baseline of version 2 only with all its claim artifacts, each decoded.

### Healing

Of the producer beside clients with `all_origin_retirement` (9d5, 6c5c; [why](../design/Core-client-retirement.md#when-the-view-is-full)): its store
(`OpenHealing`) is the only one that writes over a name that exists.

- **What allows it:** the file is the store's own kind (mode 0600, one link, at most 1 GiB), it was read to its end, and its length or hash is not that of
  the right bytes. Nothing changes for whole bytes, another mode, a second link, a file that cannot be opened or is missing.
- **Unreadable (6c5c2):** ZFS gives no byte of a block with a wrong checksum, but `EIO`, each time. A manifest or artifact, whose name is the hash of its content, is
  written again if its reads failed in three passes in a row for that (`vfs.Unreadable`: `EIO`; also ZFS's own `ECKSUM`, `EBADE` on Linux and `EINTEGRITY` on
  FreeBSD, which `zfs_read` turns into `EIO`). One whole read ends the count, and so do the healing itself and a restart. Never `CURRENT`, and never for another error.
- **The steps:** right bytes to `tmp-`, synced; copy of the damaged bytes (an unreadable file gets a second name instead), as far as that works; one line in the log with name, length, hash and copy (at most 4 different ones an hour, the rest are counted);
  rename over the name; directory synced. A failure or a kill leaves the damaged file or the right one. It is no `ErrUncertain`, and the next pass
  repeats it. Until the directory is synced, every call of the store tries that first and fails without it: a crash could bring the damage back.
  A second name whose rename did not come is taken back by the next call or open, or the file would be refused for its two links.
- **At most four** `damaged-` files stay in a store. Of later ones the log line tells alone ("kept of it is nothing"). Nobody deletes them; an operator may.
- **Where from:** `Put` and `Publish` from the caller's bytes; `Mend` both manifests, `Point` the pointer, from what the store knows.
- **The pointer** has no hash for a name. It is written after the files are proven, if it is damaged or that of the checkpoint before (a lost write).
  A whole one that names a checkpoint of this closure which this lifetime does not know is refused at the open and by `Point`, but `Publish` writes over it.
  One of another cluster or closure stays and is refused everywhere, by `Publish` too.
- **After `ErrUncertain`** the next open gets what the last store knew and puts manifest and pointer right; an artifact of a wrong length is left to the pass.

## Capture at A

`ReplicationConfig.Checkpoints` (`normalnode/checkpoint.go`) starts the producer.
It needs `Roles`, `SnapshotGate` and `Promises`: without the promise floor a
capture on a hung disk would keep the old authority permitted. Only the installed sequencer A captures. One
capture:

1. Takes the authority lease. A retention pass and another capture are waited
   for; an install or another change of the authority is not: it cancels the
   capture and waits until it has let go. A promise of this node cancels it
   too, but waits for nothing: one accepted while the pointer is already being
   renamed does not undo that publication.
2. Archives the sealed instances of every listed stream, admission open, if the
   [free space](Checkpoints-W3-daemon-wiring.md#the-archive-and-its-limit) allows it, asked again before each artifact.
3. Closes the closure gate of the snapshot barrier (`snapshot_gate.go`; there is
   no second gate) under its own hold, drains, and takes K, the end of A's own
   stream and the view's state at K. Then it opens the gate.
   The drain does not wait for a request that has no room in A's full stream: it
   gets `BUSY`, ungranted (`Machine.DenyWaiting`). Otherwise it would hold up the
   checkpoint that alone lets a trim make room, and the stream would stay full. A
   drain step that outlives its capture refuses nothing once the hold is gone.
   The gate is asked again after the view's state is copied: if it opened
   meanwhile, the copy may hold a later request's reservation and is refused.
4. Reads A's own stream up to that end and the other origins' durable copies,
   writes the baseline, and lets `closure.Capture` map and verify all of it.
5. Publishes. The last question before the pointer moves is whether the install
   is still current (`SnapshotCurrent`): no later install, and no promise that
   closed the authority. The same question comes before step 2, so a closed
   authority writes nothing.

**How long admission is closed.** The capture itself reads and writes no
checkpoint or journal file with the gate closed. It takes three values from
memory; not even the tail of A's stream is read then, because frames below the
noted end never change and the lease excludes a trim. This is about what the
capture adds: during the drain A still finishes accepted work, and appends and
syncs its frames as ever. In all, one pass keeps admission closed for
at most `Drain` (2 s), counted from the hold: work that does not drain ends the
pass, and a timer opens the gate if anything else hangs. A capture that finds
the gate open, or the view past K, refuses; the loop retries.

**A slow read of A's own journal.** The capture reads A's stream while A appends
to it. `OriginSource` used to hold its mutex over each file read, so a read that
hung stopped every write. Now it holds the mutex only to look up the verified
bounds: a frame inside them never changes. A read that meets a trim returns the
exact bytes or an error, as before between the unlink and the reopen; a cursor
returns `ErrReleased` if the base passed it meanwhile. The reserve (W3 cleanup,
"Room") is not touched by such a read: slots, rooms and bounds are read and
written under the mutex only, and `ReserveRelease` alone reads the stream under
it, once at the start. What can still hang is under "Not done", 9.

**This holds for the loop only.** The barrier holds its own gate around its whole
capture. The wait for the lease, archive, reads, baseline and publication then
all happen with admission closed, bounded only by the context the barrier gives.

The caller supplies what A cannot know: the **inventory**, at least one stream of
every admitted node with A's durable copy of it, and the latest **promise**. A
missing node, copy or frame, or a stream that the current checkpoint covers and
the inventory no longer lists, refuses the capture.

- **When.** The loop (one minute) publishes the first checkpoint, then one when a
  sealed instance is not archived yet, 2048 slots are new (a manifest lists at
  most 4096), or the inventory has a stream that the current one does not list: no
  trim accepts that one any more. Otherwise it writes nothing.
- **For the barrier.** `Node.CheckpointCapturer` is a `barrier.Capturer` that
  captures the same way at the barrier's closed gate. It always publishes. The
  daemon's barrier uses it if the node runs a producer. While a barrier holds the gate the loop publishes nothing, so `CURRENT` stays the set's.
- **After a trim** the manifest keeps the chain's `Anchor`, provided the chain
  archives everything up to the first frame still present; else it refuses.
- **Another authority.** A checkpoint of another authority is not succeeded:
  nothing shows that A's view, which starts at its committed baseline, continues
  it. After a transition the producer reports that and publishes nothing.
- After `ErrUncertain` the next capture closes the store and opens it again.
  Between captures the producer keeps it open, and so locked, until its `Close`.
- **Close** cancels the loop's and the barrier's capture, waits for both, and
  refuses later ones. A disk that hangs keeps it waiting, as it keeps an install
  waiting: `CheckpointObservation.ChangesWaiting` shows those, and the
  observation itself never waits for a disk.
- A's own stream, and the other copies together, are bounded by 256 MiB each in
  memory. The producer beside clients keeps the bound, but not the frames.

Safest defaults, taken without a question (AGENTS.md):

- **One instance per artifact**, so a sealed instance is written once and shared
  by every later checkpoint. The bound of 4096 `ArchiveRef` per manifest is
  above the 1024 instances a stream may retain.
- **The archive reuses the seal** instead of a new header: it already carries
  bounds and digest, and it is the object an anchor refers to.
- **One volume per baseline.** A's role state has exactly one volume per
  authority; a closure of more is refused (`Unsupported`), not half written.
- **An unknown baseline version is refused**, never skipped or converted. A new
  field means a new version.
- **No checkpoint is deleted**: superseded manifests and artifacts of failed attempts
  stay. The store grows with every checkpoint. Temporary files are removed.

## The survey

`CheckpointLeaser` (`normalnode/checkpoint_lease.go`) is the `RetentionLeaser` of
A's current own stream. One value is given to `RetentionOptions.Leases` and to
`CheckpointOptions.Leaser`; until the producer has started it refuses. It works
only inside the authority lease that the retention pass holds, so no capture and
no change of the authority runs meanwhile. It writes no file of its own (the
producer's store may be opened, and so created, by it).

**Categories.** One without a source is left out of `Surveyed`, so its floor is
UNKNOWN and nothing is trimmed. A source that fails, or that returns a pin of
another category, refuses the lease.

| Category | Source |
| --- | --- |
| CHECKPOINT | the authority lease: no capture runs |
| HOME, TRANSACTION, RESULT | every frame from the stream's anchor on is read; what a half-done trim left below it was read by the pass that released it. Surveyed only if each is of a kind on a fixed list (`plainFrame`) and none belongs to a transaction's grant. The leased baseline then holds them; it is read and decoded before anything is trimmed |
| SNAPSHOT, BACKUP | `Snapshots`, meant to be `snapshotServe.Pins` |
| REPLICA (removed ones), CATCHUP, transfer, PITR, MEMBERSHIP | **none in this node**: `Surveys`, from the caller |
| RECOVERY holds | **none in this node**: `Holds`, from the caller |

So with the real sources of today alone, **nothing is ever trimmed**. Removed
replicas stay without a source on purpose: the operator's authority files do not
prove that a node left the configuration.

**One checkpoint for two passes.** A release is appended in one pass and used in a
later one, under the same checkpoint. The lease reads the newest release frame of
the stream. While a frame that it released is still there, the lease gives the
checkpoint that this frame names, found by walking the published chain back from
the current one. It must still verify against today's inventory and promise; if
not, or once the release is finished, the current checkpoint is given. A manifest on
the way that is damaged refuses the lease instead. The state is
the frame itself, so a restart or a crash between the passes changes nothing. This
also frees a stream that is full at an install.

**Snapshot pins (review N5).** Under the authority lease the survey first refuses
while the barrier or an install holds the gate, and only then reads the pins. A
barrier closes the gate before its capture, the capture needs the authority lease,
and CUT and `SetPins` follow with the gate still closed. So a barrier that starts
after the check cannot reach its CUT before the pass ends, and one that started
before is seen. **Condition:** every capture of the barrier goes through
`Node.CheckpointCapturer`; another capturer takes no lease.

`VerifyArchive` refuses another stream, a frame beyond the leased cut, and any use
after `Release`. The producer's `Close` ends a survey and waits for it.

## Evidence for a snapshot barrier

Task 9b5, 2026-12-23. A barrier needs, at the closed and drained gate
(`normalnode.SnapshotEvidence`):

| Evidence | From fb5's producer | In a daemon today |
| --- | --- | --- |
| K, A's own stream to its end, the view at K | yes | with the key, once somebody writes |
| A's durable copy of every other listed stream, at least to what K covers | reads it, refuses a gap | with the key, from catch-up's copies |
| baseline, archives, predecessor, promise | yes; the promise from the caller | with the key |
| the manifest, durable before CUT | yes, on A's disk only | with the key |
| B's copy of each barrier record, and B's decision | not its part: bb5 | yes, with the holder key |
| one hold-ack for each dataset | not its part: [the hold tool](Backup-policy/05-hold-tool.md) | yes, over the socket |

**What still refuses it in `replication-serve`.** The first refusal hides the others:

| Refusal | Lifted by |
| --- | --- |
| `barrier-conflict`: "this daemon has no checkpoint producer to capture the closure with" (`snapshotServe.config`), before any effect | `all_origin_snapshot_checkpoints`, or the [producer beside clients](#a-set-beside-clients) |
| "the inventory has no stream of admitted node …" or "the durable copy of origin … ends at …" | `all_origin_retention` (gb5) has rolling journals, delivery and copies, which the key's `FromCatchUp` reads |
| "nothing is published, so there is no cut to capture". With the key A refuses with it at once, before the gate closes, until somebody wrote | a client ([beside clients](#beside-clients)); over data that is there also `9d5` 6e with `ad5` |
| No code refuses this one: a trim would take the barrier's records out of A's stream (13) | gb5 pins them (`ownEvidencePins`) |

The set holds every dataset including A's checkpoint. Distributing that checkpoint
(3) still limits trims and what can be restored without A's part.

**Coverage.** `snapshotServe` takes `Node.CheckpointCapturer` when a producer
runs: by a key, or in tests through `serveOptions.assemble`. Three daemons use their sockets, journals, promise floors, producer, barrier and record books.
Most tests supply the plan, trust and grant answers, and hold acknowledgements as fixtures. `TestSnapshotHoldCommand` takes them from the hold tool, `TestZFSHoldBarrier` from real ZFS.
`TestSnapshotEvidenceEndToEnd` populates A's copies by hand for `restore.Validate`.
`TestSnapshotFromDeliveredJournals` uses bulk delivery and checks both A's and B's
cut against CURRENT. `TestSnapshotCheckpoints*` and `TestReviewSnapshotCheckpoints*` start three daemons by the key alone. D7 excludes trailing receiver checkpoints from delivery debt.
`TestDeliveredBarrierContinuation` reconstructs two consecutive baselines in fresh
views, checking the predecessor digest, symlinks, file bytes and both truncations.
`TestDeliveredBarrierInternalRequests` uses `InternalPlanner` on B and C's class 2 documents. With `PlanSnapshotRequests` the carrier checks the admitted session and stream against A's installed volume and uses the role's permission view.
`ExactRequests` denies a changed plan before grant. No client or storage snapshot runs here. With the installed planner A checks space and opens and releases its own temporary handle for each WRITE. `TestDeliveredBarrierWrite` checks the resulting bytes from two origins with the shared empty baseline and unmounted client trust.
`TestCoordinatedDeliveredCapture` uses an in-memory coordinator, installed authority and journal disk space. `TestCoordinatedHoldDeniesWrites` checks final BUSY for B and C during HELD and the next publication after release.

**Found on the way, fixed for every all-origin daemon.** A session was closed, and
its origin gated until the next install, when a `DURABLE` overtook its DATA or
the first live message overtook READY ([Transport](Transport.md), "Ordering").

**FromCatchUp** uses the single-volume sequencer's shared copies and earlier journals under the capture lease. Unknown history, refused or lost copies and any promise without its frame stop capture. No trim.
Its inventory reads the published cuts once, including the installed root when no checkpoint is current. Each covered remote stream must be present, with the exact last frame if nonempty.
A restart with data and the promise frame after a transition stay open.

### The key

`all_origin_snapshot_checkpoints` (9b5, 2026-12-27, off by default; needs the holder key and `all_origin_retention`, excludes `all_origin_transition`) gives every node this producer with `FromCatchUp`, the installed planner and exact requests, over a shared empty baseline. Only A finds something to do.
- **An authority over earlier data is refused**, by the daemon and `authority-install` ([6a](../design/Core-client-io.md#never-an-empty-volume-over-earlier-data-6a-built)). Else a restarted A would certify an empty view. So **after a restart of A or B no write and no barrier works over that data**, and a set that was open never becomes RELEASED. A restarted C does not join again.
- **Requests outlive their session**, as with a client (16): an origin sends again or takes back, A answers CANCEL and repeats, and a clean stop ends the node's write first, if it has a session with A and that takes at most about 5 s; else it is like a crash. A node that crashes inside a write leaves the slot open for good: A denies the others and logs `WAITING(slot-holder)`, and no barrier gets a cut.
- **A full view refuses before the grant**: A's memory role has room for every claim of the view.
- **A pass that began to write and failed doubles the pause**, up to 64 intervals. The log has `checkpoint producer`.

### Beside clients

With `all_origin_client_io` too (9b5, 2026-12-27) A plans the clients' requests instead of internal ones, and this producer, not that of 6b, publishes.
- **The wait.** A closed gate answers BUSY, final and without effect. The client's one worker asks again as a new operation, for at most 3 s from the call's arrival (the loop closes the gate for at most 2 s), then the call ends with `Unavailable`; the NFS front end says "try again later". Reads go on. Nothing waits at A or on the carrier's worker, whose messages the drain needs.
- **Order and bounds.** One call waits at a time, the others behind it in the queue of 64; each counts from its own arrival. A 65th gets `Unavailable`. A stop or another install ends the wait.
- **`Unavailable` means no effect. `IO` means in doubt**, as without the gate: a session that ends under an ask gives it, also while the call waits.
- **A Sync goes through the closed gate**, for it confirms a change that is done already: a refusal there would make NFS repeat the change. It changes nothing that a cut takes. The cut waits until A holds no Sync, and so it does if a Sync comes after the drain. If its session ends the Sync fails, and A gives its cut up when the node is back.
- **The kernel mount** ([Lab mount](../design/Lab-mount.md)) runs beside it: a change ends with JUKEBOX after 3 s and the client sends it again after the release. A read goes on, unless it waits behind a change on the same connection or, at A, behind any change passed to C: n such changes hold it up for n times 3 s. With this mount's options Linux also keeps back `ls` and every look at a name in a directory where a CREATE waits, until the release ([seen in VMs](../lab/results/20261229-snapshot-s01-vm/README.md#what-a-linux-client-feels)).
- **A capture waits for a client's read** that holds a handle or pins the view, as long as the gate is held.
- **Every node has both keys or none has**: rule 3 of [`EarlierDataChecked`](Normal-format/02-control-async-release-transition.md).

Tests: `TestThroughGate`, `TestSnapshotBesideClients`, `TestSnapshotsUnderClientLoad`, `TestReviewClients*`, in process by calls to `Node.Client`; `TestLabMountBesideASnapshot` and `TestLabMountUnderTheGate`, by NFS calls.

### A set beside clients

cb5, 2026-12-31, off by default. `all_origin_snapshot_holder` goes with `all_origin_checkpoints` and `all_origin_retirement` too. The producer [beside the clients](../design/Core-client-io.md#the-checkpoint-producer-beside-the-clients-6b) then captures for the barrier, and `all_origin_snapshot_checkpoints` stays off: one store has one producer. So a set and [a takeover](Takeover/19-the-successor.md) go together, as a takeover needs the permanent ledger of that producer.
- **The capture.** The barrier closed the gate and A holds nothing. The producer publishes a checkpoint of the newest slot, due or not, and reads it back whole before the set gets it. If the current checkpoint has that slot already, the set gets that one: it is read back, and [written again](#healing) if it is damaged. If the disk fails, the set is aborted.
- **While the barrier holds the gate** the loop takes no turn: it publishes, retires and heals nothing, so `CURRENT` stays the set's checkpoint. The next turn comes about a second behind the release, whatever the interval, and gives the view its room; if it fails, or keeps the claims as a copy is behind, each new slot of a view that gets full asks for another. Without a set too, the room counts from before a turn that kept the claims. A view that is full already asks for no more: the interval does. Until then it says "later", or `NO_SPACE` behind a turn that failed.
- **Room.** A's stream keeps [room for a whole set](Checkpoints-W3-cleanup.md#room-for-a-snapshot-set), as with the gated producer. Every node reports rule 3 of [`EarlierDataChecked`](Normal-format/02-control-async-release-transition.md), as with the gated producer beside clients.
- **A is lost while a set is open.** The next sequencer reads the two books of the new pair, and ends the set ([how a set ends](Backup-policy/04-how-a-set-ends.md#how-a-set-ends)): with the decision that a book has, else as `ABORTED(restart)`, which the status calls `INCOMPLETE`. Only then it lets the clients in. If its disk is full or fails just there, the volume stays closed, as at every install. This is so too if the new pair goes down before its first write and starts cold. A set that was complete before stays complete and pinned.
- **A set behind a takeover** has the cuts of the two nodes that are left. It still needs the hold-acks of all three hosts, so none completes before the host of the lost node is back.
- **A node whose own journal is damaged** by more than a cut end does not start with the barrier: the snapshot book looks its records up there. The log says so. Without the barrier it starts, and a cold start waits for a person.
- **DECIDED:** at a takeover no step waits for a set or asks about one. The hold tool learns the end from the status at the next sequencer. The ZFS holds of such a set stay for the operator to release, as with every aborted one.
- **Not with it:** C's restart (`all_origin_nfs_lab_restart`), the larger volume (`all_origin_nfs_lab_large`, not tried), `replica-inspect`, `replica-resync`, transitions.

Tests: `TestSetCapture*` and `TestAFullViewWaitsBehindASet` in `normalnode`; `TestSnapshot*FromTheProducerBesideClients*`, `TestATakeoverEndsASetThatWasHeld`, `TestTheEndOfASetBeforeTheFirstWrite`, `TestSetsOverTwoTakeovers` and `TestDamageBesideTheBarrier` in `daemoncli`, in process. `HFS_TAKEOVER_HOLDER=NAME` gives every node of the takeover tests a barrier. With real ZFS and hold tools: `TestLabTakeoverSetThreeVMs`.

## Default path

Without the key `ReplicationConfig.Checkpoints` is nil: no store, goroutine or hold exists (`TestSnapshotCheckpointsKeyAbsent`). Nothing in `daemoncli` builds a `CheckpointLeaser`.
`OriginSource` reads (`Read`, `Cursor`, `Next`) hold no mutex over the file, with or without the key.

## Tests

- `internal/checkpoint/closurestore/store_test.go`: `TestPublishFailureAtEveryStep`
  (one failed step or one lost result, at every step of a first and a later
  publication, live and with a crash, three data-loss and two name-loss modes),
  `TestOpenFailureAtEveryStep`, `TestPublishCanceledAtEveryStep`, refusals and
  damage. Its backend tracks durability itself and fails when the pointer moves
  before every earlier name is durable. `TestOneStorePerDirectory` runs on a real
  disk with two roots.
- `archive_test.go`: coverage, reuse, the chain after a trim, the cut, the
  format, and that `receiver.NewStageHolder` (E5) accepts the artifacts.
- `internal/journal/segment/origin_source_instance_test.go`;
  `origin_source_hang_test.go`: an append goes on while a read hangs.
- `internal/checkpoint/baseline/baseline_test.go`: round trip, every single
  changed byte, every manifest field, consistent but wrong sections. `claims_test.go`: version 2 and the
  claim artifacts. `internal/normalnode/client_checkpoint_claims_test.go`: their producer and Restore.
- `internal/logicalview/checkpoint_test.go`: a view restored from the artifact
  alone, same bytes for the same state, refusals.

- `internal/normalnode/checkpoint_test.go`: three nodes in memory. A failed step
  at every step of a publication, live and with a crash; an install at every
  step; the inventory, the bounded drain, the barrier, a real `retention.Trim`
  between two checkpoints, a released gap, no disk access at the closed gate, and
  Close during a barrier's capture. Each published checkpoint is
  verified from the disk: manifest, baseline and archives.
- `checkpoint_room_test.go`: the producer on a full stream with the reserve on: a
  capture, open slots and an authority change at once. `checkpoint_waiting_test.go`:
  requests that wait for room, the capture and the trim that makes it.
- `checkpoint_lease_test.go`: the real retention pass at A with this leaser, real
  receivers at B and C, and empty surveys where no source exists. A failed step at
  every step on both disks in both passes, live and with a crash and a new role
  state; two passes with checkpoints published in between; each source missing or
  failing; the barrier held back from its CUT; damage; an install; a new stream; a
  transaction's frame before a plain one; the promise; `Close` during a check.
- `internal/daemoncli/snapshotevidence*_test.go` (9b5): one barrier over three
  daemons, restored from the artifacts and compared byte for byte; A, B or the
  third node stopped at seven points (in process, A's next start on a copy of its
  disk from that moment: no SIGKILL, no lost page cache); a slow B; missing
  evidence and a missing ack; an install and a new pair; A's stream full at each
  kind of record. An incomplete set is never reported or accepted as captured.

## Not done

Beside the client path 7, 10, 12, 14, 15 and 16 are gone through one by one
([6b](../design/Core-client-io.md#the-checkpoint-producer-beside-the-clients-6b)): 7 does
not arise there (no gate), 16 is done with that key, and the rest waits for a trim, a barrier or a
new install. For the gated producer they stay as written.

1. **Sources of the survey** for REPLICA (removed replicas), CATCHUP, transfer,
   PITR, MEMBERSHIP and the RECOVERY holds. The leaser exists ("The survey"), but
   without them it releases nothing. It covers A's current own stream only: a trim
   of a copy or of an earlier own stream (gb5) needs a lease of another kind.
2. Wiring in `replication-serve`: done with [the key](#the-key), without a trim.
3. The way of a checkpoint to the other creators, which trim against it.
4. Wiring after a transition still needs a materialized baseline and promise.
   Capture restarts at serial 1 under a new authority or sequencer, retaining
   the predecessor digest. In one lineage, capture and restore check the first
   new selection against the exact previous cut including the certificate.
5. Removing superseded checkpoints.
6. The cost of `VerifyArchive` on a long chain: a retention pass that waits for
   a discharge repeats it.
7. **A guest's write during a capture: done** ([beside clients](#beside-clients)), for the
   mount with `all_origin_nfs_lab_mount`. The M1 export without it stays excluded: its numbered
   requests are never sent twice. A second origin beside the mount could get BUSY for a Sync
   while A still has another one, an I/O error to NFS; the mount has one origin, C.
8. Limits left from the review of slices 1 to 3: more than 4096 new slots between
   two checkpoints fit no manifest (N5), a copy rebuilt with other instance
   bounds does not match its archive (N6), a damaged archive artifact is not
   written again (N7), and failed attempts leave files behind (N12, with 5).
9. **A hung open of a journal file still stops writes** (review 2, point 2). Reads
   hold no lock of `OriginSource` any more, but `vfs.OS` holds its one namespace
   mutex over each `open`, `rename` and directory sync. A disk that hangs in one of
   those holds back the next append's `open`. Changing that touches every user of
   `vfs.OS` and is no small change.
10. **A stream that is full at an install (open; required before a front end beside the key).** An
    install starts with no published cut, and a full stream grants nothing that could
    be published, so the loop captures nothing. The leaser frees it with the checkpoint from before, if there
    is one of the same authority and it lists the whole inventory. If a stream joins
    the inventory after that checkpoint, every pass ends with "obligated stream … is
    not listed", the loop still publishes nothing, and the stream stays full until a
    new epoch (review of slice 4, N2). Restart recovery must give the new install its
    K, so that the loop can publish.
11. Limits left from review 3:
    - **A duplicate append still reads under the mutex** of `OriginSource`: it
      compares the frame on the disk with the one given. A read that hangs there
      stops writes, as in 9.
    - **`ErrCorrupt` for a file that a trim unlinked.** On a real disk, `Read`, a
      resumed `Cursor` and `SealedInstance` can report it when the unlink falls
      between their open and their stat. It then means "released", not damage.
      `Next` says `ErrReleased` once the reopen is done.
    - **A fork can keep the store's lock for a moment.** A child process holds the
      descriptor between fork and exec, so a store that is closed and opened again
      right then fails with `ErrLocked`. The loop loses one pass and retries; a
      capture of the barrier fails once.
    - **A staged request without room holds up the drain**: `DenyWaiting` leaves it,
      because the view holds its candidate. It needs another frame to take the room
      between `Admits` and `Install`. **Condition for wiring the receiver and the
      trim:** every append to A's stream runs under the stream lock.
12. **A barrier record refused by a full stream (the key reserves the room).** When A's
    stream has no room for a CUT or a later record (`barrier.ErrRefused`), the hold
    of the barrier stays, and after the next install the service cannot write its
    final record either. The snapshot pins are then unknown, so no trim makes room:
    only the stream of a new epoch helps. The review of slice 4 tested the first part
    (a refused CUT: gate closed, pins unknown, nothing trimmed); the rest is from
    reading. That a new pair then ends the set is tested without the reserve
    (`TestSnapshotEvidenceFullJournal`: each record refused in turn; a refused
    `REQUESTED` began nothing). Done with the reserve on (hc5): `REQUESTED` counts
    [room for the whole set](Checkpoints-W3-cleanup.md#room-for-a-snapshot-set), or it
    is refused as `no-room` and nothing is closed
    (`TestSnapshotEvidenceReservedJournal`). Without the reserve this item stays:
    `all_origin_snapshot_holder` alone does not require it. The
    `FromCatchUp` producer reserves A's shared stream at install, even without trim.
13. **Snapshot records in A's own stream.** The book looks up a record of a failed
    write in the stream, and a missing file leaves it in doubt. So a trim must keep
    these records. gb5 pins them (`ownEvidencePins`), since qb5 only from the first
    one on that the book does not hold durably. One in doubt is never among those.
    Without the pins a trim removes them (review of slice 4, by test). Passing `Records`
    makes the book the only copy; a lost one [is noticed](Checkpoints-W3-daemon-retention.md#own-stream-evidence)
    (Q1). **Do not pass it before the cure of its review's F1 is reviewed.**
14. **One transaction frame stops the trim for good (required before a trim).** A
    retained frame that is not on the `plainFrame` list leaves HOME, TRANSACTION and
    RESULT unsurveyed, so nothing goes, and that frame never leaves either (review of
    slice 4, N3, from reading). This is safe, but the stream fills up. Nothing writes
    such frames to an own stream yet; whoever does must first add a survey that
    says which transactions are finished.
15. **Survey cost (N8, measured 2026-12-26).** The extra scan of A's stream holds the authority lease, delaying a barrier capture up to its cut timeout. Median times at 64, 1024 and 4096 small policy frames were 4.93, 78.64 and 311.61 ms.
    Reproduce with `GOMAXPROCS=2 go test ./internal/normalnode -run '^$' -bench '^BenchmarkCheckpointSurveyOwn$' -benchtime=7x -count=5`. Each sample averages seven scans, checking every frame in order.
    Linux EC2, EPYC 9R45, warm tmpfs, no race instrumentation. Includes lease take and release. Gathering evidence, verifying archives, other surveys and slow storage can add time. No upper bound or FreeBSD timing follows.
16. **An origin with an operation in doubt does not come back after its session
    with its memory recipient closes (9b5, 1d5).** Done with [the key](#the-key) and with clients; else it stays
    gated until the next install (RC/W), while its daemon reports READY and logs the
    gate. A session without traffic closes at the transport's timeout, 30 s, also
    under a longer HELD. With nothing in doubt the origin goes on with the next
    session ([part 2](Replication-protocol/02-reads-and-daemon-wiring.md), "An origin
    after its session"). Also, once A published,
    its close and an install of another authority in the same process end with
    `BUSY`: only a restart goes on, and with the key not even that over data.

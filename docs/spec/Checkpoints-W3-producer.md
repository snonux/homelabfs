# W3 checkpoint producer (task fb5)

> **Summary (not normative; the text below decides).** What: how a node writes,
> publishes and proves its closure checkpoints and their artifacts; off by
> default and not reachable from any configuration key; part of
> [Checkpoints](Checkpoints.md) (E1, E5, E6) and the evidence source of the
> [retention GC](Checkpoints-W3-daemon-retention.md). When: before changing
> `internal/checkpoint/closurestore`, `internal/checkpoint/baseline`,
> `logicalview.Store.CheckpointState` or a format below.
> Sections: the store, publication, archive artifact, `VerifyArchive`, baseline
> artifact, decisions, default path, tests, not done.

2026-12-22. Only unit tests with synthetic data have run it: no lab run, and
nothing in the daemon opens a store yet.

## The store

`closurestore.Open` owns `closure-v3/<cluster>/<closure>/` on the node's private
storage root, beside `origin-v3/` and `replica-v3/`. One process has it open
once. It holds:

| Name | Content |
| --- | --- |
| `artifact-<sha256>` | one artifact, exactly its bytes |
| `manifest-<D>` | the closure checkpoint object (E6) with digest D |
| `CURRENT` | the pointer to the published manifest |
| `tmp-<random>` | a file being written; never read |

An `ArtifactRef` names its artifact by the hexadecimal SHA-256 of its bytes,
which fits the 64 bytes of `[a-z0-9-]` that E6 allows. The same content is
therefore one file, and two checkpoints share what did not change.

`CURRENT` is 120 bytes, big-endian: `magic:"HFSNCURR"`, `version:u32=1`,
`reserved:u32=0`, `cluster:UUID`, `closure:UUID`, `D:bytes[32]`,
`manifest-length:u64`, then the SHA-256 of the preceding 88 bytes. Any other
size, version, reserved value or sum is `ErrCorrupt`.

## Publication

The rule: **a published pointer never names bytes that are not durable.**

1. Each artifact, then the manifest: written to `tmp-<random>`, file synced,
   renamed to its name when that is absent, directory synced.
2. `Publish` refuses a manifest of another closure, one whose `Predecessor` is
   not exactly the current D (absent for the first), and one naming an artifact
   this store does not know to be durable.
3. The pointer: written to `tmp-<random>`, file synced; the caller's `permit` is
   asked a last time; renamed over `CURRENT`; directory synced.

- **A name exists only with synced bytes.** So after a crash a present file is
  whole or damaged by the disk, never half written.
- **Every open syncs the directory before it reads a name.** A rename whose
  directory sync failed may be visible and still vanish; the sync settles it
  before anything is exposed or reused. No ordering property of ZFS is relied
  on.
- Before a rename, a failure leaves the store usable and the old checkpoint
  current; the temporary file is removed when possible. From a rename on, the
  outcome is unknown (`ErrUncertain`): every call fails until the store is
  opened again, which finds the old or the new checkpoint, whole.
- Cancellation is honored up to the rename and not between it and its sync.
- An existing file must hold exactly the same bytes; one that differs is
  `ErrCorrupt` and never replaced. A missing file that a durable one names is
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
again. The open instance is never archived, so an archive ends at the last seal.
The caller excludes a trim meanwhile (the authority lease).

## VerifyArchive

`VerifyArchive(stream, through)` is what a retention lease needs before a trim.
It starts at the `Anchor` of the stream's cut in the current checkpoint, walks
back through the predecessors until their archives reach from there to
`through` without a gap, and reads each artifact again in full. Where a
checkpoint names the frame at its cut, the archived frame must be that one.
A gap, a cut below `through` or an unlisted stream is `ErrRefused`; damage is
`ErrCorrupt`. Nothing is cached: each call rereads the whole range.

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
`logicalview.Restore` with its verifier decides.

`logicalview.Store.CheckpointState(cut)` takes the state. It refuses while a
candidate is open, a version is pinned, or selected, visible and `cut` are not
the same. It copies the ledgers and shares the immutable images, so the encoding
can run after the gate opened again.

Not reused, and why: the v1 local baseline (`checkpoint-v1`) binds one stream
and `apply.Baseline`, not a closure's K; the plain recovery JSON embeds images
in base64 and would give no separate catalog and payload digest.

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **One instance per artifact**, so a sealed instance is written once and shared
  by every later checkpoint. The bound of 4096 `ArchiveRef` per manifest is
  above the 1024 instances a stream may retain.
- **The archive reuses the seal** instead of a new header: it already carries
  bounds and digest, and it is the object an anchor refers to.
- **One volume per baseline.** A's role state has exactly one volume per
  authority; a closure of more is refused (`Unsupported`), not half written.
- **An unknown baseline version is refused**, never skipped or converted. A new
  field means version 2.
- **Nothing is deleted**: superseded manifests, artifacts of failed attempts and
  temporary files stay. The store grows with every checkpoint.

## Default path

Nothing opens a store. New code in shared packages is
`OriginSource.SealedInstance`, `segment.VerifySealedInstance` and
`logicalview.Store.CheckpointState`, which nothing else calls.

## Tests

- `internal/checkpoint/closurestore/store_test.go`: `TestPublishFailureAtEveryStep`
  (one failed step or one lost result, at every step of a first and a later
  publication, live and with a crash, three data-loss and two name-loss modes),
  `TestOpenFailureAtEveryStep`, `TestPublishCanceledAtEveryStep`, refusals and
  damage. Its backend tracks durability itself and fails when the pointer moves
  before every earlier name is durable.
- `archive_test.go`: coverage, reuse, the chain after a trim, the cut, the
  format, and that `receiver.NewStageHolder` (E5) accepts the artifacts.
- `internal/journal/segment/origin_source_instance_test.go`.
- `internal/checkpoint/baseline/baseline_test.go`: round trip, every single
  changed byte, every manifest field, consistent but wrong sections.
- `internal/logicalview/checkpoint_test.go`: a view restored from the artifact
  alone, same bytes for the same state, refusals.

## Not done

1. Removing superseded checkpoints and temporary files.
2. The cost of `VerifyArchive` on a long chain: a retention pass that waits for
   a discharge repeats it.

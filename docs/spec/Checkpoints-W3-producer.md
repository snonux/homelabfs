# W3 checkpoint producer (task fb5)

> **Summary (not normative; the text below decides).** What: how a node writes,
> publishes and proves its closure checkpoints and their artifacts; off by
> default and not reachable from any configuration key; part of
> [Checkpoints](Checkpoints.md) (E1, E5, E6) and the evidence source of the
> [retention GC](Checkpoints-W3-daemon-retention.md). When: before changing
> `internal/checkpoint/closurestore` or a format below.
> Sections: the store, publication, archive artifact, `VerifyArchive`,
> decisions, default path, tests, not done.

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

## Decisions

Safest defaults, taken without a question (AGENTS.md):

- **One instance per artifact**, so a sealed instance is written once and shared
  by every later checkpoint. The bound of 4096 `ArchiveRef` per manifest is
  above the 1024 instances a stream may retain.
- **The archive reuses the seal** instead of a new header: it already carries
  bounds and digest, and it is the object an anchor refers to.
- **Nothing is deleted**: superseded manifests, artifacts of failed attempts and
  temporary files stay. The store grows with every checkpoint.

## Default path

Nothing opens a store. New code in shared packages is
`OriginSource.SealedInstance` and `segment.VerifySealedInstance`, which nothing
else calls.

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

## Not done

1. Removing superseded checkpoints and temporary files.
2. The cost of `VerifyArchive` on a long chain: a retention pass that waits for
   a discharge repeats it.

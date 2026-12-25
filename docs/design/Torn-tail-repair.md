# Torn tail repair (task 9c5)

> **What:** when and how half a frame at the end of the owner journal may be
> cut, so that a kill or a power cut inside a write no longer refuses a volume
> for good. A full pool is task gc5's part. Built 2026-12-23. **When:** before
> changing or reviewing the repair; to run it, read the
> [operator page](../NFS-guest-path.md#half-a-frame-at-the-end-of-the-journal).
> **Sections:** As built; A kept store; Problem; Decision; Conditions; No acknowledged
> write is lost; A lying or failed fsync; Order of steps; What still refuses;
> Where it is started; Replicated profiles; Test plan; Implementation order;
> Probes; Not verified; Still open. This summary is not normative; the text below decides.

The code was read at main plus three branches, `candidate-vb5`,
`0c5-guard-on-blocked-close` and `2c5-remove-when-full`, which are merged now
(2026-12-23). (0c5) marks what came with the second. "Probe Pn" is a throwaway
test that was run on that code and is not in the repository; see
[Probes](#probes).

## As built

2026-12-23, on Paul's order, after power cuts on the lab had left half frames:
`segment` (`tail.go`, `tail_cut.go`), `storage/kept_evidence.go`,
`fsservice/tail_repair.go`, `daemoncli/repair_tail.go`. It differs from the text
below in these points. The first only refuses more:

- **C6** also tries frame n as ending at the next magic, at every one in the
  tail, at the first bytes of one at the tail's end, and at that end. If the
  checksum is right once both length fields say so, frame n is whole and only
  damaged, not cut off (K1 of the code review).
- **C6, how it is computed (task rc5).** It took the checksum anew for each magic, so its
  time grew with the square of the tail. Now every checksum follows exactly from kept
  sums of the tail's beginnings (`tail_sums.go`). It still tries every place and every
  end. For an inner frame the identity, the sequence and the checksum decide, without
  `record.Decode`, which requires the same checksum: this refuses more, never less.
  Worst tails, one core at 2.3 GHz:

  | Tail | Full of magics: before, now | Full of headers of frame n: before, now |
  | --- | --- | --- |
  | 64 KiB, the most the service writes in one frame | 11 ms, 4 ms | 2 ms, 0.4 ms |
  | 1 MiB, a whole segment of today's volumes | 2.5 s, 0.07 s | 0.3 s, 0.01 s |
  | 8 MiB, the most the format allows | 212 s, 0.7 s | 25 s, 0.07 s |
- **S4 on a full dataset.** ZFS can cut and still return `EDQUOT`, and no fsync
  makes that cut durable. So the truncate is repeated for up to 15 s, nothing is
  synced before one has succeeded, and if none does the command says `NOT done`.
- **The start's message** for a torn tail names the operator page, in the
  disposable profile only.
- **The kept store** is read since task rc5 found the gap: [its own section](#a-kept-store).
  `nfsdev` has no repair: a function without a caller was removed after the code
  review.
- **Tests.** `TestTornTailStartCut` is gc5's `TestStartSyncsBeforeItCommits`.
  `TestTornTailUndoFailed` uses gc5's model of a full dataset, not
  `RLIMIT_FSIZE`. `TestTornTailLyingSync` pins the case with Reuse off.
- **Not told apart** from half a frame, so the operator has to check the logs
  for memory and disk errors (step 3 of the page):
  - a tail with a right header, whose later bytes are zeros and that is shorter
    than its frame. A file may hold zeros;
  - a whole frame n with both length fields damaged alike and one more fault: in
    the frame itself, or behind it, where something else than the beginning of
    the next frame stands. No kill, power cut or full dataset does this.

## A kept store

Added 2026-12-23. With Reuse on, a start goes on from the store that
`workspaces/REUSE` names. After a trim that store is the only copy of what the unlinked
segments held. The first version of the command refused every volume with that
pointer, so half a frame there had no way out. Nobody has Trim on yet.

**Reading it.** Under the volume's lock, before anything else of the volume:

1. The pointer, with the reader that `nfsdev`'s starts use (`internal/keptstore`). No
   pointer means no evidence, as before. Any other failure is C7.
2. The workspace and its data root must be private directories of the volume.
3. `storage.ReadKeptEvidence`: the format marker must name this volume and root, and the
   index must open and hold a record. "Found nothing" is C7 too: a start writes the
   pointer only to a store that it can serve.
4. The record gives the anchor of the scan (C3), as for a start.

The index is opened read-only: `O_RDONLY`, a shared lock, and bbolt then neither fills an
empty file nor grows or commits. The first version opened it for writing, and a 0 byte
index got 16384 bytes from the dry run (review finding R1). An empty file, or one shorter
than its own meta pages say, is C7 before bbolt opens it: bbolt maps past the end of a
short file, and a read there kills the process. No other file of the store is opened for
writing, and no step removes, renames or makes anything
under `workspaces/`.

**What may be cut** is the same half frame n as without a store, under C1 to C10. The
record must name a frame before n that the retained journal, or its anchor, has with
the same SHA-256. The proof does not change: [Reuse, Trim and the guard](#no-acknowledged-write-is-lost)
are part of the lemmas. The next start finds the store as the killed process left it
and redoes the whole frames after `Through`.

**What is refused**, each with the journal and the store as they were:

| State | Refusal |
| --- | --- |
| Pointer unreadable, not a UUID, a dangling link, or to a missing workspace | C7 |
| Workspace without a store, of another volume, or with an index or record that cannot be read | C7 |
| Record names frame n or a later one | C7. Such a frame was synced once, so it may be acknowledged |
| Record names a frame that the journal has with another hash, or not at all | C7 |
| Journal begins at neither the floor nor the next floor of the record | C3 |
| Journal does not begin at frame 1, and there is no pointer | C3. Only a trim does that, so a store is missing |
| Redo bucket, or a floor without its guard | C8 |

**The store is never lost by it.** The plan and the `done` text of a trimmed volume name
the directory and say that nobody may remove it. If the start after the cut refuses the
store, it does not rebuild: a floor leaves no genesis to rebuild from, so the start fails
closed. Without a floor it builds a second workspace and leaves the first, as always.

**Limits.**

- Only the named store is read. Another workspace that names frame n is not found. With
  J0 before each redo no crash leaves one, only storage that lost a sync.
- The command does not check that a start will take the store: payload and catalog are
  the start's to verify. A cut in front of a refused store loses nothing: the bytes
  belong to no acknowledged write, and the evidence has them.
- The daemon's key is [`trim`](../spec/Configuration.md#trim) (task rc5, off by
  default). Its start goes on from the kept store with the key on, and with it off
  once a trim has dropped the journal's beginning; it refuses half a frame either way
  until this command has cut it (`TestTrimKilledHalfFrame`). Trimmed volumes of
  `nfsdev` have another kind of `volume.json`, and the command does not open them.

**Tests.** `repair_tail_trimmed_test.go` in `daemoncli`: a process trims, is killed, and
leaves half a frame. The good case ends with two starts that reuse the store and serve
every file; a kill at each step; each refusal of the pointer and the store. In
`storagecrash`, `TestTornTailRefusals` and `TestTornTailRecordNamesIt` have the rest, and
every repair there compares the store before and after. In `daemoncli` the comparison has
every byte, size, mode and mtime of `workspaces/`, for the good case and each refusal.
On ZFS: `HFS_ZFS_TAIL_TRIMMED=1`, [measured](#not-verified).

## Problem

The writer appends a frame with one `WriteAt`. If only its first part reaches
the file, `segment.Recover` returns `*TornTail`, and `fsservice` accepts no
`Repair` callback. Every start then refuses:

```text
incomplete journal tail segments/.../owner/00000000000000000317-open.hfj at 738 of 985
```

Freeing space or rebooting does not help, although every acknowledged write
is in the file before byte 738 (P1). Task 0c5's review, section 4 (branch
`0c5-review-1`), lists the faults that lead here.

**Task gc5** takes the most likely one, a write that fails while the process
lives: ENOSPC, a quota, a short write, EIO. The writer truncates the file back
to the end of its last good write and stays failed. The cut is synced before the
error is reported or, on a full ZFS dataset, in the background
([Durability](../spec/Durability/03-reuse-trim-performance.md#the-undo-on-a-full-zfs-dataset)).
The writer knows that end, so this needs no fsync contract and no operator.
**Left for 9c5:**

- a kill or a power cut inside a write, or before gc5's undo is durable;
- an undo whose truncate or sync fails;
- a volume torn before it ran with gc5.

Terms: **B**, the end of the last complete frame; **S**, the file size; the
**tail**, bytes B to S; **n**, the sequence after the last complete frame.

## Decision

1. An explicit offline operator command makes the cut. A start never does:
   it refuses as today, and `configure` keeps rejecting `Repair`.
2. Only in the disposable local profile. Replicated profiles are refused.
3. Every condition C1 to C10 must hold. One that cannot be checked counts as
   not met.
4. The tail is copied to an evidence file that is synced and read back before
   the truncate. No code deletes evidence.
5. The proof ends at the fsync contract, which no code can check. The command
   says so, and the operator confirms the exact cut.
6. (Lifted by Paul, 2026-12-23.) **Nothing is built before gc5 is merged and the o55 power cuts on
   FreeBSD/ZFS have run.** They show whether ZFS leaves torn tails at all, and
   whether Lemma 3 holds there. If none appears, 9c5 may stay a design.

## Conditions

"Today" names code that already reads the proof; "new" must be written.

| | Condition | Where the proof is read |
| --- | --- | --- |
| C1 | Nobody else has the volume open. A tail seen while a writer runs may be a write in progress. | Today: exclusive flock on `volume.json`, in `daemoncli.openLocalWith` and `nfsdev.lockVolume`. The command takes the same lock before it reads anything and holds it to the end. |
| C2 | Disposable profile, owner stream: `Validation` set, `Protocol` nil, `Stream.Kind` 1, `Storage.Closure` nil. | Today: `fsservice.configure`. New: the command calls it and also refuses a set `Protocol`. |
| C3 | The scan starts where a start would: at genesis, or after the kept record's floor or next floor. | Today: `Service.startAnchor` and `Service.recovery`. New: split the choice of the anchor from J0, which `startAnchor` also runs, and give it the strict reader of C7. As it is, it uses the lenient `KeptRecord` and would scan a trimmed journal from genesis when the index is damaged. Start and command then share the choice; the dry run syncs nothing. |
| C4 | The tail is the last bytes of the last segment, that segment is open and starts with a complete OPEN, and every earlier frame passes its checks. | Today: `recoverStream` and `scanFile` return `*TornTail` only then; anything else is another error. |
| C5 | The tail is the beginning of frame n of this stream. Every header byte that is present is checked: magic, version, header length, kind, zero fields, both lengths (and S - B less than the frame length), volume, generation, configuration, epoch, sequence n, owner incarnation. Kinds: 2, 3, 5, 6, 7 and 68 (SEAL). | New. Today `validateTail` accepts anything shorter than 144 bytes: 143 bytes of 0xff count as a torn tail (P2). |
| C6 | No complete frame of this stream with a sequence of n or more lies inside the tail. `record.Decode` is tried at every later magic, also inside a frame already found. | New. The header has no checksum of its own. If both length fields of an interior frame are damaged alike, `Recover` reports a torn tail that contains the complete frames behind it (P3). |
| C7 | The kept index record names no frame at or after n: `Through` < n, and the journal's frame at `Through` has the record's exact reference. This covers the workspace a start would reuse, also when Reuse is now off but the volume's `REUSE` pointer names one. | Data today: `index.Checkpoint.Through`. New: a strict reader. `storage.KeptRecord` answers "not found" without an error for a damaged index (P4) and for one it cannot open; a store whose record cannot be read must refuse. |
| C8 | No redo bucket exists. If the record names a floor, the S6b guard is on and names the record's epoch. | Data today: `loadRedo`, `readGuard` in `internal/storage`. New: exported through the reader of C7. |
| C9 | The tail is stable: the segments and the directory are synced first, and the scan after that sync gives the same file, B, S and tail SHA-256 as the operator's plan. | Today: `segment.SyncAfter` (J0). New: the comparison. |
| C10 | The operator confirmed this exact plan, and the evidence is durable and equal to the tail. | New: plan digest; evidence read back through a new descriptor. |

Notes:

- **C7 matters most with Reuse on and Trim off.** After a cut that skips it,
  the start finds its record ahead of the journal, falls back to genesis and
  silently serves without an acknowledged write (P5). With Reuse off, as in the
  daemon, C7 proves nothing: the record names frame 0 (P5).
- **C8, guard.** Every floored start puts the guard before its writer opens,
  and only a clean stop with an empty suffix drops it. A torn tail without
  the guard was not written by a run of this code.
- **C6, copies.** A file written into the volume may hold a copy of its own
  journal. Those frames have sequences below n, which the scan already found
  before B, so here they are payload and do not refuse. Frames hidden behind
  a damaged frame n have n+1 and up (P3).

## No acknowledged write is lost

**Lemma 1, one torn frame, and it is the last write.** `Writer.write` writes
at `state.offset`, the verified end. Any error or short count goes to
`Writer.fail`, which is sticky: later appends return the first error (P6). So
no byte written by that writer follows the torn frame. gc5's undo only removes
bytes from `state.offset` on.

**Lemma 2, its command was not answered.** `journalProtected` appends all
frames of a command, calls `Flush`, and only then applies them and answers. A
command with a torn frame never reached a successful `Flush`. Its earlier
frames may be complete, such as a MUTATION before a torn COMMIT. They stay, as
the "failed write, whole or absent" state that a start accepts today.

**Lemma 3, an answered frame cannot become torn.** Its `Flush` succeeded, so
its bytes and the file size covering them are durable
([Local I/O](../spec/Local-io.md#assumed-storage-contract)). This is where the
proof needs the fsync contract; Lemmas 4 and 5 lean on it in the same way.

**Lemma 4, a frame that a start served is durable too.** A start can serve a
complete frame that nobody was answered for. Before serving, `NewWriter`
syncs the open segment and its directory, and a sealed segment was synced
before its rename. Reads based on such a frame are covered like answers.

**Lemma 5, nothing that is kept depends on frame n. Precondition: gc5 runs J0
at every start with Reuse on, before it reads the first frame.** While the
service runs, apply follows `Flush`. A start redoes every complete frame, also
one that was never synced, and commits a record that names it. After J0 that
frame is as durable as an answered one and cannot be torn later. With Reuse
off the workspace is never used again.

Without the precondition the lemma is false (review finding B1). Today J0
runs only when the record names a floor, and the writer's sync comes after
the commit. A kill and then a power cut in that start leave a torn frame that
the record names (P16). That also happens when the workspace is empty and when
the start falls back to genesis, so gc5's J0 must cover the starts for which
`startAnchor` returns early: no store, no readable record, no floor. (The
reservation file of a torn create is removed by the next start: vb5, P7.)

So everything answered or served lies before B, and the cut keeps it. The next
frame takes sequence n again with other bytes. No durable state names the old
frame n except the evidence file, whose name includes the tail's hash.

| Fault | What is in the file | Why the lemmas hold |
| --- | --- | --- |
| ENOSPC or a short write | With gc5 nothing; the first part if the undo failed or was cut off. | The write returns an error (`io.ErrShortWrite` for a short count, P6), so 1 and 2 apply. |
| kill -9, then a power cut during the next start | As for a power cut. | J0 came first, or no record names the frame (5). |
| kill -9 | Up to one partial write in the cache; earlier frames whole. | The process never reached `Flush` for it. C9 makes the read bytes durable before anything depends on them. |
| Power cut between two ZFS transactions of one write | A prefix of the unsynced bytes. | Synced bytes stay (3). Unsynced bytes belong to the one unanswered command. |
| Power cut that leaves zeros or a hole (not expected on ZFS) | A full-length frame with wrong bytes, or a bad magic. | Not a torn tail: bad CRC or magic, refused as today, [on purpose](../spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal). |

**Reuse.** With J0 at every Reuse start, a record names only frames that were
synced first, by `Flush` or by J0. So `Through` < n in every fault above, and
C7 only confirms it. After the cut the start redoes the complete COMMITs after
`Through`, as after any crash. A record written by a start before gc5 may name
frame n; C7 then refuses, although the cut might be harmless.

**Trim.** Trim unlinks closed segments at or below the floor; the tail is in
the open one, so the two never meet. A torn SEAL is cut like any frame: the
segment stays open and the next rotation seals it again.

**S6b guard.** The cut does not touch the index. The guard stays on after a
kill or a blocked stop (0c5), so the start takes the crash path: J0, then the
redo of the suffix up to B. U1 does not fire (P1 with Trim on, P8).

**Redo buckets.** A start writes the bucket after J0 and a clean scan, and the
redo commit deletes it before the writer opens, so no append falls in between.
A torn tail beside a bucket means that synced bytes changed: damage. If the
bucket names frame n, the start would also refuse after a cut (P9). C8 refuses.

## A lying or failed fsync

Lemma 3 falls if fsync reports success for bytes that a power cut then loses:
`sync=disabled`, a device that drops its cache, a hypervisor that ignores
flushes. The torn frame can then be an acknowledged one, and **the journal
alone cannot tell the difference**.

| Case | Caught? |
| --- | --- |
| The record already names the torn frame | Yes, C7. |
| A redo bucket exists | Yes, C8. |
| Reuse on, but the record lags behind the lost frame | **No.** P10 killed a Trim volume, tore the last acknowledged COMMIT and cut it: the volume started and an acknowledged rename was gone. |
| Reuse off (the daemon today) | **No.** P5: the volume starts without the last acknowledged write. |
| Complete frames lost as well, B on a frame edge | No, and no repair is involved: a start today accepts the shorter journal. |

The storage causes such a loss, not the cut. But today the refusal is its only
sign, and the cut removes it. This decides [where it is started](#where-it-is-started).

**fsync fails, then succeeds after a restart** (finding N4 of the 0c5 review).
Within one process the error is sticky. After a restart the C9 sync may return
success for pages that never reached the disk. The frames at risk are those
of the last, unanswered command, so the cut loses no acknowledged write. A
start may serve them, and if they vanish later the journal has interior
damage; that exposure exists today without a repair.

**fsync fails inside the command.** It stops at that step and reports it. There
is no truncate without a successful evidence sync.

## Order of steps

The command holds the volume lock throughout. R steps read, S steps write.

- **R1.** Check C1 to C8, print the plan and its digest. A dry run ends here.
  It uses a backend that refuses every write, because `Recover` itself can
  finish an interrupted rotation.
- **S1.** Sync the segments and the stream directory (`SyncAfter`).
- **R2.** Scan again, check C2 to C8 again, compare the digest (C9, C10).
- **S2.** Create the evidence directories (0700), syncing each parent.
- **S3.** Write `<name>.json`, then the exact tail bytes to `<name>.partial`,
  each through a temporary name: write, sync, read back through a new
  descriptor, rename, sync the directory.
- **R3.** Read the tail from the segment again; compare it with the evidence.
- **S4.** Truncate the segment to B.
- **S5.** Sync the segment, then the stream directory (not done today, P11).
- **R4.** Scan without a `Repair` callback: no tail, last sequence n - 1, last
  segment of size B. Print the result. The command does not start the volume.

Evidence lives in the source root, outside the scanned directory, because a
foreign name inside it refuses every start (P12):

```text
torn-evidence/<volume>/<generation>/<configuration>/e<epoch>/owner/s<n>.<sha256 of the tail>.partial
```

A directory there does not disturb a start (P12). The JSON holds the segment
name, B, S, n, the SHA-256 of the segment's bytes 0 to B, the last complete
frame's reference, `Through`, floor and guard, and the plan digest. This
mirrors `TornEvidencePath` of the origin streams.

| Crash | State | Next start | Next run of the command |
| --- | --- | --- | --- |
| before or in S1 | tail as before; a power cut may shorten it | refuses as today | new plan |
| in S2 or S3 | tail unchanged; perhaps directories, a temporary file, or the JSON without the bytes | refuses as today | overwrites temporary files, keeps a finished file if its bytes match, refuses if they differ |
| after S3, before S4 | tail unchanged, evidence complete | refuses as today | same plan; uses the evidence |
| in or after S4, before S5 | the old size or B; the simulator's `Tear` also leaves sizes between, always a prefix of the old bytes (P13) | at B it opens: `NewWriter` syncs the segment before it serves. Otherwise it refuses as today | at B: "no torn tail". Otherwise a new plan and a second evidence file for the shorter tail |
| after S5 | cut and durable | opens | "no torn tail" |

In no state are bytes gone that are neither in the segment nor in synced
evidence. In no state does a start open with part of the tail.

**A full pool.** S3 needs space for the tail (about 1 MiB for the largest
write, 8 MiB at most) and one JSON file. If it fails, the journal is unchanged.
Nothing inside a volume that does not start can be deleted, so the runbook
names what helps: raise the quota or reservation, add a vdev, or let the owner
of a snapshot release it (lab snapshots: `docs/Lab-replication.md` first).
There is no option to put the evidence on another filesystem: gc5 makes the
case rare, and evidence should stay with its journal.

## What still refuses

A start's messages do not change, but for the pointer in [As built](#as-built). The daemon puts `recover genesis into
retained workspace <dir>:` before them.

| State | Message today | The command |
| --- | --- | --- |
| Torn tail, not yet cut | `incomplete journal tail <file> at <B> of <S>` (P1) | offers the plan |
| First OPEN torn or missing | `closed/interior truncation or interrupted OPEN in <file>`, `missing/incomplete OPEN` (P14) | refuses, same text |
| OPEN torn after a rotation, on a stream with a verified SEAL before it | none: the start removes the file (b65; P1) | "no torn tail" |
| Cut or damage in a closed segment | `closed/interior truncation ...`, `segment gap/overlap at <file>` | refuses, same text |
| Complete frame with a bad CRC, magic or schema, also at the end | `<file> at <offset>: journal format ...: CRC32C` (or `magic`, P2) | refuses, same text |
| Header of another stream or sequence | `incomplete frame has conflicting stream identity/sequence` | refuses, same text |
| Bytes after a SEAL; foreign name in the stream directory | `bytes after SEAL`; `invalid segment filename <name>` (P12) | refuses, same text |
| Record ahead of the journal | `checkpoint <P> names frame <k>, not a selected frame of this journal` (P5) | C7 refuses before a cut |
| Redo bucket for another suffix | `redo suffix changed between attempts` (P9) | C8 refuses before a cut |
| No guard on a floored suffix | `U1: floored epoch <P> has a suffix of <k> frames ...` | C8 refuses before a cut |
| Journal starts at neither floor | `... stale index` | refuses, same text |
| Volume open elsewhere | `exclusive volume lifecycle: ...`, `nfsdev: volume in use: ...` | refuses, same text |
| `Repair` set in the service configuration | `INVALID` (P15) | not affected |

New refusals of the command start with `torn tail repair refused: C<k>:` and
name the values compared. They claim no more than was read. For C7:

```text
C7: checkpoint 76 names frame 261, and frame 261 is torn. It may have been
acknowledged, or an earlier start redid it before it was synced; the files do
not show which. Nothing was changed; keep the volume.
```

## Where it is started

**Default taken: an explicit offline command**, under AGENTS.md's rule to take
the safest default and record it:

```text
homelabfs volume-repair-tail --config FILE --disposable-validation
homelabfs volume-repair-tail --config FILE --disposable-validation --confirm DIGEST
```

The first form is the dry run. It prints the plan, which conditions had
evidence to read, and which had none ("C7: no record evidence, no kept store").
The digest covers the plan and the evidence read, so any change needs a new
dry run. Then it says what is at stake: "If this storage ever reported a sync
it did not keep, this cut can drop the last acknowledged writes, and nothing
on disk will show it." The operator checks what code cannot:

- `sync` is not `disabled` on the dataset, and `zpool status` shows no errors.
- Every layer below honours flushes. In the lab the pools sit on bhyve virtual
  disks, and whether bhyve passes a flush on to the host is **not verified**.
- A kill, a power cut or a failed undo explains the fault.
- A failed journal sync: the command says that it cannot know. The service
  keeps only an error code in memory and logs no line of its own for it.

Why not automatic at start:

- The last step rests on Lemma 3, which code cannot check, and P5 and P10 show
  a silent loss when it is false. A refused start is the only alarm then.
- A crash loop on bad storage would cut again at every start.
- The specs say that the service never repairs a torn tail
  ([Filesystem service](../spec/Filesystem-service.md),
  [Journal format, part 2](../spec/Journal-format/02-record-kinds-and-segments.md#torn-tails-corruption-and-recovery)).
  A command beside the service keeps that true.
- The usual cause, a full pool, no longer needs it (gc5).

The price is an outage until an operator acts; it ends with one command instead
of never. An admin socket request does not fit: a refused start opens no socket.

## Replicated profiles

Excluded: with `Protocol` set, C2 refuses. A partner may hold an acceptance
for frame n in memory or on disk, and the owner's files do not show it.

`ClassifyTornTail` does not prove it for this stream today. It compares a
`record.TornTail` of an origin-v3 stream with durable assertions for that same
`OriginStream`. The v1 owner stream has another format and identity, and
nothing collects assertions for it. Origin streams keep their own path,
`ReleaseOriginTornTail` or, for an earlier journal,
[`journal-repair-tail`](../spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal). A receiver's *copy* of one is repaired at the open, without an
operator, since its origin still has the frame
([rules](Core-client-release.md#a-copy-whose-last-frame-was-cut-off)).

A later task may lift the exclusion only if it brings all assertions for the
owner stream from every member, requires `TornReleasable` for n, and refuses
when a member is unreachable. An absent answer is not evidence.

## Test plan

Tests go to `internal/storage/storagecrash` unless noted. Red: written first
against a stub that returns "not implemented", so each fails for that reason.

| Test | What it does | Requires |
| --- | --- | --- |
| `TestTornTailCut` | A child is killed (live and recover arms; Reuse off, Reuse, Trim). The parent shortens the in-flight frame: MUTATION, COMMIT, SEAL, HANDLE_PIN at 1, 143, 144, half and all but one byte. | Start refuses and changes no file; dry run changes no file; after the cut the acknowledged model is served, the failed command is absent, the guard is on until the clean stop, and a second start works. |
| `TestTornTailUndoFailed` | A real short write in a child (`RLIMIT_FSIZE`) whose gc5 undo fails, or is killed before its sync; Trim on and off. | As above. |
| `TestTornTailPowerCut` | `simSource` with `Tear`, many seeds; the last frame is unsynced. | A torn tail is repaired; every other outcome, zeros included, opens or refuses exactly as before 9c5. |
| `TestTornTailStartCut` | P16 with gc5: kill, then a power cut in the next start after its record commit; kept, empty and refused workspace. | No torn tail; the frame is served. With J0 taken out the test fails. |
| `TestTornTailRefusals` | One planted state per condition: volume in use; `Protocol` set; foreign bytes below 144; both lengths damaged alike; complete frame in the tail; record at n, with Trim, and with Reuse and a fresh workspace; damaged `index.db`; redo bucket; guard missing; tail changed after the dry run; wrong digest. | The message names the condition; no file changes. |
| `TestTornTailKilledRepair` | SIGKILL at each new point: `repair.synced`, `repair.evidence-written`, `repair.evidence-synced`, `repair.truncated`, `repair.done`. | The crash table; a rerun ends with the model served and all evidence present. |
| `TestTornTailRepairPowerCut` | The same points on the simulator with Lose, Keep, Tear and Random. | At each point, the segment and the evidence together hold every byte of the tail. |
| `TestTornTailEvidenceFails` | Write, sync, read-back, rename and directory sync of the evidence fail in turn. | No truncate was called; the journal is byte-identical. |
| `TestTornTailLyingSync` | P10 as a kept test: record lags, acknowledged COMMIT torn. | Pins the known limit: the dry run prints that C7 has no evidence for frame n. If a later change detects the case, this test must change. |
| `TestStopSeedsTorn` | Seeded: a random journal write is cut at a random byte. | Every seed is repaired; no acknowledged command is lost. |
| segment unit tests | C5 for every tail length 1 to 143 and every header field; C6 with inner frames n-1, n and n+1. | Refusal on each single damaged byte of a checked field; for C6 at n and n+1 only. |

`TestBlockedCloseTornFrame` (0c5) belongs to gc5, which turns it around. Tests
that must stay green unchanged: `TestSourceRepairAndSuffixOnlyRecoveryRejected`,
`TestCorruptionNeverRepairs`, `TestEveryFinalFrameTruncationAndPreservedEvidence`.

Mutants, each of which must fail a test: drop any one of C1 to C10; truncate
before the evidence sync; skip R2, R3 or S5; treat an unreadable record as
absent; scan from genesis on a floored volume.

## Implementation order

0. **Wait** (Decision 6): gc5 merged, with the undo and J0 at every Reuse
   start; then the o55 runs. Review this design again against their results.
1. Stub, red tests and failpoint names.
2. `segment`: C5, C6, the evidence writer.
3. `storage`: the strict evidence reader for C7 and C8.
4. `fsservice`: split `startAnchor` (C3), plan and cut; `New` behaves as before.
5. `daemoncli`: the command. (`nfsdev` was to call the same function; dropped.)
6. Text: Journal-segments, Filesystem-service, Configuration (its startup
   refusal of a torn history), Durability part 3, Storage-crash-harness, and
   an operator section in NFS-guest-path.

A durability review comes before the merge. The three branches named at the top
merge first; they conflict, and the probes ran on a hand-made local merge.

## Probes

All passed or logged what is stated. "Cut" means a plain truncate to B with no
check, to see what today's start does with the result.

| | Probe | Result |
| --- | --- | --- |
| P1 | MUTATION, COMMIT, SEAL, next OPEN torn at 5 lengths; Reuse off, Reuse, Trim (60 cases) | The first three refuse twice with one message; after a cut all acknowledged bytes are read, a write succeeds and a restart works; the guard is on with Trim. A torn next OPEN starts today. |
| P2 | 1, 143, 144, 300 bytes of 0x00 and 0xff after the last frame | below 144: torn tail; from 144: `magic` |
| P3 | Both lengths of the first record after OPEN raised by 4096, three complete frames behind it | torn tail at that record |
| P4 | `index.db` overwritten, `KeptRecord` | not found, no error |
| P5 | Last acknowledged COMMIT torn, then cut; clean and blocked stop, 3 sizes | Reuse off: record names 0, serves without the write. Reuse with a fresh workspace: record names it, falls back, serves without the write. Reuse without one, and Trim: refuses. |
| P6 | Short write by the kernel (`RLIMIT_FSIZE`) | 100 of the frame's bytes stay; the next append fails with the same error; torn tail at the synced end |
| P7 | Torn frame in a create | reservation files: 1 after the stop, 1 after the refused start, 0 after the cut and a start |
| P8 | SIGKILL with Trim, last frame halved | refused, no file changed; after a cut the acknowledged model is served |
| P9 | Redo bucket names the torn frame | after a cut: `redo suffix changed between attempts`. With the tail behind the bucket's end, a cut volume opens; C8 refuses that too. |
| P10 | SIGKILL with Trim, record behind, last acknowledged COMMIT torn | in both kills that gave this state (of 60 tried) the start serves without an acknowledged rename |
| P11 | Directory syncs in `Recover` with `Repair` | 0 |
| P12 | Foreign file in the stream directory; directory beside it | first refuses; second does not matter, with Trim on or off |
| P13 | Simulator crash after the truncate, 200 seeds per mode | Lose: S. Keep: B. Tear: 133 sizes from B to S, always a prefix. |
| P14, P15 | First OPEN cut at 5 lengths; `New` with `Repair` | `ErrCorrupt`, never a torn tail; `INVALID` |
| P16 | Reuse on, Trim off: SIGKILL, the journal copied to the simulator with its last frame (153) unsynced, record at 151; the next start is cut at the writer's first sync. Kept, empty and refused workspace; Lose and six Tear seeds each. The last two with a commit forced after every frame. | The record names 153 in all 21. Then Lose: rebuilt from genesis without the frame. Tear: 2 of 6 a torn tail at 153, 4 of 6 `magic`. With `SyncAfter` run first, all 21 open and serve the frame. |

## Not verified

- **ZFS itself.** Measured on full datasets (FreeBSD 15.1, 2026-12-23): a failed
  frame leaves its first 131072 bytes, a truncate cuts them and still returns
  `EDQUOT`, and a power cut at once after the failed write leaves a refused
  volume, 2 of 2 (numbers in Durability, linked above). P6 used a file size limit
  and P8 a truncate as stand-ins.
- **The repair on ZFS: measured** on FreeBSD 15.1 with ZFS in a local VM, the power
  cut by killing qemu (2026-12-23). `TestZFSTornTail` passed 14 of 14, each time
  with all 40 acknowledged files:
  - 6441bab6: one plain, 3 with the power off at "done", 3 with a full dataset, where
    the truncate met the quota, and the power off at "done";
  - ec777f81: one plain, 2 with the power off when the evidence was durable, 3 after
    the truncate and before its sync, one with a full dataset at "done". In those
    5 the half frame was there again after the boot, the start refused it, and a
    second dry run and confirmed run repaired it. So a truncate without its sync is
    not durable on ZFS, and "done" has to wait for the sync.

  A trimmed volume (`HFS_ZFS_TAIL_TRIMMED=1`) at 36f22464, FreeBSD 15.1 in a local VM: 9 of 9.
  That was before the index was opened read-only.
  Every start reused the kept store and served all 40 acknowledged files.
  - one plain;
  - 4 with the power off, 2 when the evidence was durable and 2 after the truncate: the
    half frame was back each time, and a second call repaired it;
  - 2 with the power off at "done";
  - 2 on a dataset that stayed full, without a power-off: "NOT done" after 15 s, and the
    volume starts once there is room.

  Not measured: a host that loses its power, and a device that lies about a flush.
- **Other filesystems.** The command is meant for ZFS only. Elsewhere, CI hosts
  included, a power cut can leave zeros at full length, as the simulator does
  in 4 of 6 seeds (P16). That is refused as today and stays refused.
- **gc5** was not readable when this was written. Read since: it does what this
  text expects, except that its cut can become durable after the error is
  reported (Problem).
- Lemmas 1 to 5 were argued from the code; the probes sample them. Messages
  without a probe number were read in the code, not triggered.

## Still open

**A marker that lets a start cut (proposal from gc5, not decided, not built).**
On a full ZFS dataset an unlink still works and is logged (by reading the source,
to be measured). So the writer keeps an empty marker file per open segment,
outside the scanned directory. When a frame write fails it unlinks the marker and
syncs that directory, which logs none of the half frame's writes, and then cuts.
Marker gone plus a torn tail at B then proves that the tail is unacknowledged
(Lemmas 1, 2), and a start may cut it; with the marker there it refuses as today.
The marker covers only a tail: bytes of a half frame behind an acknowledged one
stay corruption. So nothing is appended, and no new marker made, before a
truncate has succeeded (gc5: `Writer.Ready`). Decision 1 would have to change.
Conditions from the review: a new marker is durable before its segment's first
frame; making and removing it are new crash points; and it does not answer a lying
fsync (C7): a torn frame with its marker still refuses.

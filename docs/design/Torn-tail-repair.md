# Torn tail repair (task 9c5, design)

> **What:** when and how half a frame at the end of the owner journal may be
> cut, so that one full pool or power cut no longer refuses a volume for good.
> Design only: nothing here is built. **When:** before implementing 9c5 or
> reviewing it. **Sections:** Problem; Decision; Conditions; No acknowledged
> write is lost; A lying or failed fsync; Order of steps; What still refuses;
> Where it is started; Replicated profiles; Test plan; Implementation order;
> Probes; Not verified. This summary is not normative; the text below decides.

The code was read at main plus three unmerged branches: `candidate-vb5`,
`0c5-guard-on-blocked-close`, `2c5-remove-when-full`. Functions and tests
marked (0c5) exist only there. "Probe Pn" is a throwaway test that was run
on that code and is not in the repository; see [Probes](#probes).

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

Terms: **boundary** B, the end of the last complete frame; **size** S; the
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

## Conditions

"Today" names code that already reads the proof; "new" must be written.

| | Condition | Where the proof is read |
| --- | --- | --- |
| C1 | Nobody else has the volume open. A tail seen while a writer runs may be a write in progress. | Today: exclusive flock on `volume.json`, in `daemoncli.openLocalWith` and `nfsdev.lockVolume`. The command takes the same lock before it reads anything and holds it to the end. |
| C2 | Disposable profile, owner stream: `Validation` set, `Protocol` nil, `Stream.Kind` 1, `Storage.Closure` nil. | Today: `fsservice.configure`. New: the command calls it and also refuses a set `Protocol`. |
| C3 | The scan starts where a start would: at genesis, or after the kept record's floor or next floor. | Today: `Service.startAnchor` and `Service.recovery`. The command must share this code, not copy it. |
| C4 | The tail is the last bytes of the last segment, that segment is open and starts with a complete OPEN, and every earlier frame passes its checks. | Today: `recoverStream` and `scanFile` return `*TornTail` only then; anything else is another error. |
| C5 | The tail is the beginning of frame n of this stream. Every header byte that is present is checked: magic, version, header length, kind, zero fields, both lengths (and S - B less than the frame length), volume, generation, configuration, epoch, sequence n, owner incarnation. Kinds: 2, 3, 5, 6, 7 and 68 (SEAL). | New. Today `validateTail` accepts anything shorter than 144 bytes: 143 bytes of 0xff count as a torn tail (P2). |
| C6 | No complete frame of this stream lies inside the tail: at each later magic in it, `record.Decode` must fail or name another stream. | New. The header has no checksum of its own. If both length fields of an interior frame are damaged alike, `Recover` reports a torn tail that contains the complete frames behind it (P3). |
| C7 | The kept index record names no frame at or after n: `Through` < n, and the journal's frame at `Through` has the record's exact reference. This covers the workspace a start would reuse, also when Reuse is now off but the volume's `REUSE` pointer names one. | Data today: `index.Checkpoint.Through`. New: a strict reader. `storage.KeptRecord` answers "not found" without an error for a damaged index (P4) and for one it cannot open; a store whose record cannot be read must refuse. |
| C8 | No redo bucket exists. If the record names a floor, the S6b guard is on and names the record's epoch. | Data today: `loadRedo`, `readGuard` in `internal/storage`. New: exported through the reader of C7. |
| C9 | The tail is stable: the segments and the directory are synced first, and the scan after that sync gives the same file, B, S and tail SHA-256 as the operator's plan. | Today: `segment.SyncAfter` (J0). New: the comparison. |
| C10 | The operator confirmed this exact plan, and the evidence is durable and equal to the tail. | New: plan digest; evidence read back through a new descriptor. |

Notes:

- **C7 matters most with Reuse on and Trim off.** If an acknowledged frame is
  torn and cut without C7, the start finds its record ahead of the journal,
  falls back to genesis and serves without that write, silently (P5). With
  Trim on, or with no fresh workspace, it refuses.
- **C7 proves nothing with Reuse off**, which is what the daemon uses: the
  record then names frame 0 (P5). Only the fsync contract is left.
- **C8, bucket.** A start writes the bucket after a clean scan, and the redo
  commit deletes it in the transaction of its record, before the writer
  opens. No append falls in between. A torn tail beside a bucket therefore
  means the journal changed after J0 synced it: damage, so refuse always.
- **C8, guard.** Every floored start puts the guard before its writer opens,
  and only a clean stop with an empty suffix drops it. A torn tail without
  the guard was not written by a run of this code.
- C6 can refuse a harmless tail whose payload holds a copy of a frame of this
  same stream. That is the safe direction.

## No acknowledged write is lost

**Lemma 1, one torn frame, and it is the last write.** `Writer.write` writes
at `state.offset`, the verified end. Any error or short count goes to
`Writer.fail`, which is sticky: later appends return the first error (P6). So
no byte written by that writer follows the torn frame.

**Lemma 2, its command was not answered.** `journalProtected` appends all
frames of a command, calls `Flush`, and only then applies them; the answer
comes after that. A command with a torn frame never reached a successful
`Flush`. Its earlier frames may be complete: a whole MUTATION before a torn
COMMIT, for example. Those stay. They are the "failed write, whole or absent"
state that a start accepts today.

**Lemma 3, an answered frame cannot become torn.** Its `Flush` succeeded, so
its bytes and the file size covering them are durable
([Local I/O](../spec/Local-io.md#assumed-storage-contract)). This lemma is
the only one that needs the fsync contract.

**Lemma 4, a frame that a start served is durable too.** A start can serve a
complete frame that nobody was answered for. Before serving, `NewWriter`
syncs the open segment and its directory, and a sealed segment was synced
before its rename. Reads based on such a frame are covered like answers.

**Lemma 5, nothing else depends on frame n.** Apply follows `Flush`, so no
payload, index record or redo holds its effect. The reservation file of a
torn create is removed by the next start (vb5; P7: one file after the stop,
none after the cut and a start).

So everything answered or served lies before B, and the cut keeps it. The next
frame takes sequence n again with other bytes. No durable state names the old
frame n except the evidence file, whose name includes the tail's hash.

| Fault | What is in the file | Why the lemmas hold |
| --- | --- | --- |
| ENOSPC inside a write | The chunks before the failed one. | The write returns an error, so 1 and 2 apply. Nothing was synced for this command. |
| Short write without an error | The first part. | `Writer.write` turns it into `io.ErrShortWrite`; as above. A real short write by the kernel behaves so (P6). |
| kill -9 | Up to one partial write in the cache; earlier frames whole. | The process never reached `Flush` for it. C9 makes the read bytes durable before anything depends on them. |
| Power cut between two ZFS transactions of one write | A prefix of the unsynced bytes. | Synced bytes stay (3). Unsynced bytes belong to the one unanswered command. |
| Power cut that leaves zeros or a hole | A full-length frame with wrong bytes, or a bad magic. | Not a torn tail: bad CRC or magic, refused as today. |

**Reuse.** The record commits frames that are synced and applied, so
`Through` < n in every fault above, and C7 only confirms it. After the cut the
start redoes the complete COMMITs after `Through`, as after any crash.

**Trim.** Trim unlinks closed segments at or below the floor; the tail is in
the open one, so the two never meet. After the cut the journal still starts
after the floor, and the last segment still has its OPEN. A torn SEAL is cut
like any frame: the segment stays open and the next rotation seals it again.

**S6b guard.** The cut does not touch the index. The guard stays on after a
kill or a blocked stop (0c5), so the start takes the crash path: J0, the redo
of the suffix up to B, the commit that ends the epoch. U1 does not fire. P1
covers this with Trim on, P8 after a real SIGKILL.

**Redo buckets.** The bucket's header holds the end of the suffix it was made
for. A bucket that names frame n makes the start refuse after a cut (`redo
suffix changed between attempts (end 155, now 154)`, P9), so a cut there would
only destroy evidence. C8 refuses before that.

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

The cut does not cause such a loss; the storage did. But today the refusal is
the only sign of it, and the cut removes that sign. This decides
[where it is started](#where-it-is-started).

**fsync fails, then succeeds after a restart** (finding N4 of the 0c5 review).
Within one process the error is sticky. After a restart the C9 sync may return
success for pages that never reached the disk. The frames at risk are those
of the last, unanswered command, so no acknowledged write is lost by the cut.
The start may serve them, and if they vanish later the journal has interior
damage. That exposure exists today without a repair. The command cannot see
an earlier fsync error, so it asks the operator about one.

**fsync fails inside the command.** It stops at that step, reports it, and
never goes on to a later step. In particular there is no truncate without a
successful evidence sync.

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
- **R3.** Read the tail from the segment again and compare it with the
  evidence.
- **S4.** Truncate the segment to B.
- **S5.** Sync the segment, then the stream directory. `truncateTail` does
  the first; today `Recover` with `Repair` syncs no directory (P11).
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

A full pool: S3 needs space for the tail (less than 8 MiB, usually a few KiB)
and one JSON file. If it fails, nothing in the journal has changed. The
operator must free space first in any case, because the start needs room too.

## What still refuses

A start's messages do not change. The daemon puts `recover genesis into
retained workspace <dir>:` before them.

| State | Message today | The command |
| --- | --- | --- |
| Torn tail, not yet cut | `incomplete journal tail <file> at <B> of <S>` (P1) | offers the plan |
| First OPEN torn or missing | `closed/interior truncation or interrupted OPEN in <file>`, `missing/incomplete OPEN` (P14) | refuses, same text |
| OPEN torn after a rotation, on a stream with a verified SEAL before it | none: the start removes the file (b65; P1) | "no torn tail" |
| Cut or damage in a closed segment | `closed/interior truncation ...`, `segment gap/overlap at <file>` | refuses, same text |
| Complete frame with a bad CRC, magic or schema, also at the end | `<file> at <offset>: journal format ...: CRC32C` (or `magic`, P2) | refuses, same text |
| Header of another stream or sequence | `incomplete frame has conflicting stream identity/sequence` | refuses, same text |
| Bytes after a SEAL | `bytes after SEAL` | refuses, same text |
| Foreign name in the stream directory | `invalid segment filename <name>` (P12) | refuses, same text |
| Record ahead of the journal | `checkpoint <P> names frame <k>, not a selected frame of this journal` (P5) | C7 refuses before a cut |
| Redo bucket for another suffix | `redo suffix changed between attempts` (P9) | C8 refuses before a cut |
| No guard on a floored suffix | `U1: floored epoch <P> has a suffix of <k> frames ...` | C8 refuses before a cut |
| Journal starts at neither floor | `... stale index` | refuses, same text |
| Volume open elsewhere | `exclusive volume lifecycle: ...`, `nfsdev: volume in use: ...` | refuses, same text |
| `Repair` set in the service configuration | `INVALID` (P15) | not affected |

New refusals of the command start with `torn tail repair refused: C<k>:` and
name the values compared, for example `C7: checkpoint 76 names frame 261, the
torn frame is 261: an acknowledged frame is damaged; keep the volume`.

## Where it is started

**Default taken: an explicit offline command**, under AGENTS.md's rule to take
the safest default and record it:

```text
homelabfs volume-repair-tail --config FILE --disposable-validation
homelabfs volume-repair-tail --config FILE --disposable-validation --confirm DIGEST
```

The first form is the dry run. It prints the plan, which conditions had
evidence to read, and which had none ("C7: no record evidence, Reuse is off").
It then asks the operator to check what code cannot: `sync` is not `disabled`
on the dataset, the pool shows no errors, no fsync error was logged, and the
fault is explained by a full pool, a kill or a power cut. The digest covers
the plan and the evidence read, so any change needs a new dry run.

Why not automatic at start:

- The last step rests on Lemma 3, which code cannot check, and P5 and P10 show
  a silent loss when it is false. A refused start is the only alarm then.
- A crash loop on bad storage would cut again at every start.
- The specs say that the service never repairs a torn tail
  ([Filesystem service](../spec/Filesystem-service.md),
  [Journal format, part 2](../spec/Journal-format/02-record-kinds-and-segments.md#torn-tails-corruption-and-recovery)).
  A command beside the service keeps that true.
- The usual cause is a full pool, where someone has to act anyway.

The price is an outage until an operator acts. It ends with one command
instead of never. An automatic cut could be a later task, off by default,
once ZFS power-cut tests (o55) support Lemma 3 on the target.

An admin socket request does not fit: a refused start opens no socket.

## Replicated profiles

Excluded: with `Protocol` set, C2 refuses. A partner may hold an acceptance
for frame n in memory or on disk, and the owner's files do not show it.

`ClassifyTornTail` does not prove it for this stream today. It compares a
`record.TornTail` of an origin-v3 stream (one `HFSNREC` file per frame) with
durable assertions for that same `OriginStream`. The v1 owner stream has
another format and identity, and nothing collects assertions for it. Origin
streams already have their path, `ReleaseOriginTornTail`, which 9c5 leaves
alone.

A later task may lift the exclusion only if it brings all assertions for the
owner stream from every member, requires `TornReleasable` for n, and refuses
when a member is unreachable. An absent answer is not evidence.

## Test plan

Tests go to `internal/storage/storagecrash` unless noted. Red: written first
against a stub that returns "not implemented", so each fails for that reason.

| Test | What it does | Requires |
| --- | --- | --- |
| `TestTornTailCut` | A child is killed (live and recover arms; Reuse off, Reuse, Trim). The parent shortens the in-flight frame: MUTATION, COMMIT, SEAL, HANDLE_PIN at 1, 143, 144, half and all but one byte. | Start refuses and changes no file; dry run changes no file; after the cut the acknowledged model is served, the failed command is absent, the guard is on until the clean stop, and a second start works. |
| `TestTornTailShortWrite` | A real short write in a child (`RLIMIT_FSIZE`), then a blocked stop, with Trim on and off. | As above. |
| `TestTornTailPowerCut` | `simSource` with `Tear`, many seeds; the last frame is unsynced. | A torn tail is repaired; every other outcome opens or refuses exactly as before 9c5. |
| `TestTornTailRefusals` | One planted state per condition: volume in use; `Protocol` set; foreign bytes below 144; both lengths damaged alike; complete frame in the tail; record at n, with Trim, and with Reuse and a fresh workspace; damaged `index.db`; redo bucket; guard missing; tail changed after the dry run; wrong digest. | The message names the condition; no file changes. |
| `TestTornTailKilledRepair` | SIGKILL at each new point: `repair.synced`, `repair.evidence-written`, `repair.evidence-synced`, `repair.truncated`, `repair.done`. | The crash table; a rerun ends with the model served and all evidence present. |
| `TestTornTailRepairPowerCut` | The same points on the simulator with Lose, Keep, Tear and Random. | At each point, the segment and the evidence together hold every byte of the tail. |
| `TestTornTailEvidenceFails` | Write, sync, read-back, rename and directory sync of the evidence fail in turn. | No truncate was called; the journal is byte-identical. |
| `TestTornTailLyingSync` | P10 as a kept test: record lags, acknowledged COMMIT torn. | Pins the known limit: the dry run prints that C7 has no evidence for frame n. If a later change detects the case, this test must change. |
| `TestStopSeedsTorn` | Seeded: a random journal write is cut at a random byte. | Every seed is repaired; no acknowledged command is lost. |
| segment unit tests | C5 for every tail length 1 to 143 and every header field; C6. | Refusal on each single damaged byte of a checked field. |

Tests that must stay green unchanged: `TestBlockedCloseTornFrame` (0c5),
`TestSourceRepairAndSuffixOnlyRecoveryRejected`, `TestCorruptionNeverRepairs`,
`TestEveryFinalFrameTruncationAndPreservedEvidence`.

Mutants, each of which must fail a test: drop any one of C1 to C10; truncate
before the evidence sync; skip R2, R3 or S5; treat an unreadable record as
absent; scan from genesis on a floored volume.

## Implementation order

1. Stub, red tests and failpoint names.
2. `segment`: C5, C6, the evidence writer.
3. `storage`: the strict evidence reader for C7 and C8.
4. `fsservice`: plan and cut, sharing `startAnchor`; `New` is unchanged.
5. `daemoncli`: the command; `nfsdev` calls the same function.
6. Text: Journal-segments, Filesystem-service, Configuration (its startup
   refusal of a torn history), Durability part 3, Storage-crash-harness, and
   an operator section in NFS-guest-path.

A durability review comes before the merge. The three branches named at the
top merge first. In a local trial merge 0c5 and vb5 conflicted in Durability
part 3 (summary block), and 2c5 conflicted in `fsservice/mutation.go` and
`service.go`; the probes ran on that hand-made resolution.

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
| P14 | First OPEN cut at 5 lengths | `ErrCorrupt`, never a torn tail |
| P15 | `New` with `Repair` | `INVALID` |

## Not verified

- **ZFS itself.** That one write is split over several transactions, that
  ENOSPC or a power cut lands between them, and that a truncate works on a
  full pool come from the 0c5 review and general knowledge, not from a run.
  P6 used a file size limit and P8 a truncate as stand-ins. A quota test in a
  disposable guest and the o55 power cuts should confirm them before the
  command is offered for canaries.
- Lemmas 1 to 5 were argued from the code. The probes sample them.
- The remaining messages in "What still refuses" without a probe number were
  read in the code, not triggered.

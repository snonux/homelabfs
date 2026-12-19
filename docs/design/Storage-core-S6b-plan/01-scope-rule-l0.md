# Storage core step S6b: torn-block exception with a durable L0 (m65), part 1 of 3: Scope, the merge rule and where L0 lives

> **What:** part 1 of 3 of
> [Storage core step S6b: torn-block exception with a durable L0 (m65)](../Storage-core-S6b-plan.md),
> lines 44-319 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the crash model, the upgrade precondition, the
> merge rule with Lemmas 0-5, the redo bucket, check U1, the guard bucket
> s6b-open and the reader table. **Sections:** 0. Base and scope; 1. The rule;
> 2. Where L0 lives. This summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 0. Base and scope

- **Why S6b.** S6a refuses every block that fails its sums during the redo.
  With a floor set there is no genesis to rebuild from, so a SIGKILL
  between a payload `pwrite` and its sum update can leave a volume that
  never opens again (`TestTrimKillMidRewriteFailsClosed`). Trim therefore
  stays off outside tests, and "reopen time stays bounded" stays open.
- **Why the earlier rounds failed.** Each time, the merge took a
  mismatching block as "torn by the kill" while the mismatch came from a
  lost byte. Round 1: the payload was removed outside the store. Round 2:
  the file was cut and then extended by an earlier redo op. Round 3: L0
  was in memory only, so a redo killed after extending a cut file handed
  the next start a grown length.
- **What S6b adds.** A journal sync before the suffix is read (J0), a
  durable per-epoch L0, a per-pass start length, a "discarded later"
  clause from a pre-scan of the suffix, a tighter rule 1a, and durable
  acceptance records with the counter and status of round 2 (M2a-c).
- **Out of scope.** Pre-image logs (A5), the F3 read-back, catalog image
  3.0, a daemon key for Trim, and simulator crashes in the harness (way a).
  9p and zq3 stay frozen. Nothing here touches production data, PVs or NFS.
- **Precondition, pinned in commit 1:** the killed run applies a frame
  only after it is durable (design W2 before W4/W6). If that is false, it
  is an S5 finding and S6b stops until it is fixed.
- **Crash model (Q20).** SIGKILL keeps the page cache. A power cut loses
  any write that was not synced. Two properties are used:
  - an explicit fsync makes that file durable (the ZIL may keep it while
    earlier unsynced writes to other files are lost; that is Lemma 3
    (ii));
  - the journal, `index.db` and the payloads of a volume are on **one**
    ZFS dataset, so a rollback or a transaction-group boundary takes all
    three back together.

  o55 runs only on ZFS. Another file system, or a layout that splits these
  across datasets, needs its own power-cut run first.
- **Upgrade precondition (round 2, point 1).** A floored epoch whose redo
  began under S6a is never continued by S6b. Its workspace is discarded,
  or S6a is first run to a clean stop. Floors exist only with Trim on, so
  this concerns tests and lab volumes only. It is enforced in code from
  both sides (section 2):
  - check U1 stops S6b from continuing an epoch that an older binary
    wrote;
  - the guard bucket `s6b-open` stops an S6a binary from opening an
    epoch that S6b left with a suffix.

## 1. The rule

Terms, for one object `x` during the redo of epoch P (the kept record):

- **Suffix plan.** Built by `apply` after J0 and R5 from the selected frames
  after the mark, with the duplicate rule `redoSuffix` uses: an op whose
  identity is already in `seen` is skipped, and an op without a store
  effect has none. The plan holds only **applied** ops:
  the set `X` of objects whose payload one changes (Write, Truncate,
  Create, Reclaim); per `x` its Truncates as (op index, size) and the
  index of its Create and Reclaim; and the suffix end mark (last selected
  frame, chain digest).
- **L0(x).** The payload length of `x`, or `absent`. It is stat'ed by the
  first pass of epoch P before that pass changes anything, and it is
  durable (section 2). Later passes load it and never stat it again.
- **Lpass(x).** The same stat, taken by every pass at its own start before
  it changes anything. It is in memory only and is taken again by each
  pass.
- **cut_i(x).** The smallest size that this pass's applied ops before op i
  have cut `x` to. A Create or a Reclaim counts as a cut to 0. With no such
  op it is infinite.
- **S_i(x).** The object's size in the redo's catalog layer just before op
  i (today's `oldSize`).
- **Kept bytes of op i in block b.** The bytes the merge takes from the
  file and the op does not write: for a Write, the offsets of `b` outside
  the op's range and below `S_i`; for a downward Truncate, the cut block's
  `[start(b), size)`. Offsets at or above `S_i` are the gap of an
  extending write, zeros by definition.
- **Discarded later.** Offset `o` of `x` is discarded later if an applied
  op of the plan after i is a Truncate of `x` to a size of at most `o`, or
  a Reclaim of `x`.

**Merge rule (only when the kept record names a floor, Q2).** When the
redo reads block `b` to merge it and `b` fails its sums:

1. If `L0(x)` is `absent`, T1 fails for every offset, so only clause D can
   accept. After this pass's Create, no mismatch can arise, because the
   Create dropped every sum.
2. Otherwise, accept only if **every** kept byte at offset `o` is either
   discarded later, or meets all of (T1) `o < L0(x)`, (T2)
   `o < Lpass(x)`, (T3) `o < cut_i(x)`.
3. On acceptance, the gap offsets (at or above `S_i`) are merged as zeros,
   not as the file's bytes. The kept bytes come from the file as read.
4. Every acceptance is written as an acceptance record in the **same index
   transaction** as the block's new sum (section 2). The total of all
   passes of the epoch goes to `ReuseStatus.RedoUnverified`, the start line
   (`redo_unverified=N`, with object, block, pass and clause per record),
   and the expvar counter. Commit P+1 carries the total on (Meta key
   `redo-unverified`).
5. Anything else is refused (`ErrIntegrity`, then `ErrReuseRefused`). With
   a floor set, the start fails closed and every file is kept.

**Tightened rule 1a (with a floor set).** A payload that is missing at a
Write or Truncate that this pass's own Create does not precede is
recreated empty only when the object has no sum record **and** the plan
applies a Reclaim of it after this op. With no floor, S5's rule 1a is unchanged (Q9).

**Safety argument.** A "lost committed byte" is a byte that the journal
through the suffix end defines, that P+1 does not hold, and whose sum says
otherwise.

- *Lemma 0 (only durable frames).* J0 syncs every segment holding a frame
  after P's mark, and the journal directory, before R2 reads the suffix.
  Every frame in the plan is therefore durable, and every later pass of P
  reads the same suffix.
- *Lemma 1 (L0 is the length before any S6b redo).* The bucket is written
  in one synced transaction before the first change that any S6b pass of P
  makes, to a payload or to the index. A pass that finds no bucket
  therefore knows that no **S6b** redo of P has changed anything. A redo of
  P by an older binary cannot have happened either:
  - if an older binary wrote P, U1 refuses whenever a suffix remains;
  - if S6b wrote P and left a suffix, `s6b-open` is present, so S6a
    refuses to open the index (U3).

  So the stat is the length the killed normal run left.
- *Lemma 2 (a normal run never shortens a file except by a suffix op).*
  `pwrite` only grows a file or overwrites bytes. Truncate and Reclaim are
  suffix ops (by Lemma 0 and the precondition). An offset below `S_i` and
  at or above L0 was therefore either cut by a later applied op (clause D)
  or lost outside the store (T1 refuses it).
- *Lemma 3 (a mismatch inside every length is the kill's, or damage).* If
  every kept byte is below L0, Lpass and cut_i, the bytes are in the file
  the pass started with. The mismatch then has one of four causes: (i) a
  suffix op's `pwrite` landed but its sum did not (SIGKILL); (ii) its sum
  landed but its `pwrite` did not (power cut: sums are synced per
  transaction, K18, payloads only at C1); (iii) a sector of its write was
  torn (power cut); (iv) damage in place: bit rot, an outside write inside
  the length, or an outside cut then extension before pass 1. Causes (i)
  to (iii) change only bytes inside applied suffix ops' ranges, which the
  redo rewrites. The kept bytes outside those ranges are as they
  were committed. Cause (iv) is the residual that round 3 accepted. It is
  recorded durably and shown (rule 4, Q16).
- *Lemma 4 (discarded bytes do not matter).* Every op acts per offset. No
  op copies bytes between offsets. The plan lists only ops that are
  applied, and Lemma 0 makes the list the same in every pass. The value at
  `o` after a later applied Truncate to at most `o`, or after a Reclaim,
  therefore does not depend on `o`'s earlier value.
- *Lemma 5 (cleanup is atomic and comes after the data).* The bucket is
  deleted in the same index transaction that writes record P+1 and the
  `redo-unverified` key. That transaction runs after C1 has synced every
  payload the redo changed (`commitIndexAfter`'s `before`). A start
  therefore sees either P with its complete bucket, or P+1 with none.

## 2. Where L0 lives

- **No format version change (Q5).** The index stays HFSIDX 2.0. `Layout`
  gains `Optional []string`, and `V2.Optional = {redo, s6b-open}`: known
  buckets that open neither creates nor requires (`checkExisting` and
  `OpenBolt` accept them when present). `Recount` and the digests skip
  both, because `GroupOf` does not know them. The Meta keys are read by
  key only, like `StateKey`. So S6b opens every 2.0 index, and an S6a
  binary (whose layout has no `Optional`) refuses with `ErrVersion`, fail
  closed, while either bucket exists.
- **Guard bucket `s6b-open` (round 3; Q21).** It holds one key, `epoch`,
  the epoch of the record it was put with.
  - **Put:** in the `Update` of every commit whose record names a floor,
    whether C4 or the redo commit P+1, idempotently. The first floored
    record and the bucket therefore become durable together, and no
    floored S6b record exists without it.
  - **Deleted:** only in the `Update` of a **clean-stop commit that leaves
    the suffix empty**. `fsservice` closes the writer, then calls
    `Store.CloseClean(end)` with the last frame of the journal. The final
    commit's `Update` deletes `s6b-open` only when its record's `Through`
    is exactly `end`. Otherwise the bucket stays.
  - **Never deleted** by `Close` or `Abandon`, by a failed or refused
    start, by the redo commit P+1, or by any commit with a suffix left.
  - **Effect:** after any S6b crash (SIGKILL, power cut, failed close) the
    bucket is on disk, so S6a refuses the index and no S6a redo over an
    S6b record can start (U3). After a clean S6b stop the bucket is gone,
    S6a may open, and anything S6a then commits leaves `s6b-epoch` stale,
    which U1 catches.
  - **Remedy text in S6a's refusal path:** none, because S6a cannot be
    changed. In S6b's docs and start line: "start S6b to a clean stop, then
    downgrade". The `redo` bucket uses the same remedy.
  - **Reader (S6b, floor set):** a missing `s6b-open` is legitimate only
    after a clean stop. U1 then sees the suffix empty, or `s6b-epoch`
    stale. A present `s6b-open` whose record names no floor is refused
    (corrupt), because floors never go back to none.
- **Index API (commit 1).**
  - `Writer` gains `DeleteBucket(name)`, for optional buckets only, on
    bolt and on `index.Model`.
  - A `Put` to an optional bucket creates it if it is missing.
  - `Model.commit` walks `Buckets` and `Optional`. Otherwise a `redo` put
    on a Model-backed store would be dropped at commit without an error.
- **Meta keys** (read by key only, outside every digest):
  - `redo-unverified`: the last redo's total.
  - `s6b-epoch` (round 2): the epoch of the record it was put with. S6b
    puts it in every commit `Update` that writes a record (C4 and P+1), so
    under S6b it always equals the kept record's epoch. An S6a commit
    leaves it behind.
- **Check U1 (upgrade, floor set, after R5, before anything is written).**
  The start is refused when all three hold:
  - there is no `redo` bucket;
  - `s6b-epoch` is missing or differs from the kept record's epoch;
  - the suffix is not empty.

  The reason given is "floored epoch P was written by an older binary and
  has a suffix to redo; finish it under that binary to a clean stop, or
  discard the workspace". With an empty suffix there is no redo, so the
  start opens and the next commit writes the key. This catches every S6a
  record with a suffix, including an S6a redo after S6a commits. What it
  cannot see, an S6a redo begun over a record that S6b wrote, cannot start
  at all: `s6b-open` makes S6a refuse the index (U3).
- **Downgrade note.** An S6a binary neither shows `redo-unverified` nor
  keeps it current, and the next S6b redo commit overwrites it. An earlier
  redo's residual then survives only in its logged
  `recover.unverified-reported` line. The commit 9 docs say so.
- **Records** (each value carries the index's CRC, `checksum(bucket, key,
  value)`):
  - Key `\x00header`: version 1, the kept record's epoch, the SHA-256 of
    the encoded record P (`EncodeCheckpoint`), the suffix end mark
    (sequence, frame reference, chain digest), the entry count, and the
    SHA-256 of all L0 entries sorted by key.
  - **L0 entry.** Key: the object ID (16 bytes). Value: a flag (`present`
    or `absent`) and the length (u64, zero when absent).
  - **Acceptance record.** Key: `\x01`, object ID, block (u64). Value:
    clause (T or D), pass number, and epoch P. It is put in the same
    `Update` as the block's sum (`writeGroups` takes the acceptance). It
    is not covered by the header digest, and a later pass that accepts the
    same block overwrites it.
  - **Pass counter.** Key `\x02pass`: u32, raised by one in its own synced
    transaction when a pass starts (step 4 below), so acceptance records
    name their pass.
  - **Running count.** Key `\x03count`: u64, the number of acceptance
    records. It is raised in the same `Update` that puts a new record (not
    when a record is overwritten). The reader compares it with the records
    it finds, and a difference refuses ("redo acceptance records lost").
- **Write order (first pass of epoch P, floor set).**
  1. J0: sync every segment file holding a frame after P's mark, then the
     journal directory (`recover.journal-synced`).
  2. R2 to R5 as today; nothing is written.
  3. Build the suffix plan; stat every `x` in `X`. This is Lpass
     (`recover.l0-scanned`).
  4. One `ix.Update` puts the header, every L0 entry and `\x02pass = 1`
     (`recover.l0-pages` inside it). bbolt syncs on commit, because Reuse
     sets no `NoSync` (`recover.l0-committed`).
  5. Read the bucket back in a new read transaction and compare it byte for
     byte (`recover.l0-reread`), as C5 does.
  6. Only now may the first redo op run. A guard in the store refuses any
     redo write before the bucket is sealed for this epoch: a payload
     write, truncate, recreate or unlink, or a sum or catalog put. A
     violation is a programming error and fails closed.
- **Later passes of the same epoch.** J0, R2-R5, load and check the bucket
  (table below), stat for Lpass, then one synced `Update` that raises
  `\x02pass` (`recover.l0-reused`). Header and L0 entries are never
  rewritten.
- **Cleanup.** The redo commit P+1 (`RecoverDone` → `flushLayer` with
  `job.redo`) adds two things to the `Update` that puts the layer and
  record P+1: `Put(meta, redo-unverified, {epoch P+1, from P, total,
  digest of the acceptance records})` and `DeleteBucket(redo)`. The total is also logged before that `Update` (`recover.unverified-reported`).
  The next start reports the Meta key as "last redo". Nothing else deletes
  the bucket.
- **Reader (fail closed, floor set).**

  | State found | Action |
  |---|---|
  | no bucket, U1 passes | first pass: steps 3-6 above |
  | header or entry CRC, version, length or entry digest wrong | refuse: "redo L0 record corrupt" |
  | header names another epoch or record digest | refuse: "redo L0 record is stale (epoch E, kept P)" |
  | header suffix end differs from this pass's plan | refuse: "redo suffix changed between attempts" |
  | L0 entry count or key set differs from the plan's `X` | refuse: "redo L0 record incomplete" |
  | `absent` for an `x` that the plan neither creates nor reclaims | refuse: a missing payload of a committed object |
  | `absent` for an `x` that the plan creates or reclaims | accepted (rule 1) |
  | an acceptance record for an object not in `X`, or of another epoch | refuse: "redo acceptance record corrupt" |
  | `\x03count` differs from the number of acceptance records | refuse: "redo acceptance records lost" |
  | no bucket, `s6b-epoch` missing or stale, suffix not empty (U1) | refuse: "floored epoch P was written by an older binary" |
  | bucket present while the record names no floor | refuse; with no floor this leads to the K3 rebuild |
  | `s6b-open` present while the record names no floor | refuse: corrupt (floors never go back to none) |

  Every refusal keeps `index.db` and every payload as they are and names
  its reason in the start line. No refusal deletes the bucket.


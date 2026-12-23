# Storage core step S6b: torn-block exception with a durable L0 (m65), part 1 of 3: Scope, the merge rule and where L0 lives

> **What:** part 1 of 3 of
> [Storage core step S6b: torn-block exception with a durable L0 (m65)](../Storage-core-S6b-plan.md),
> lines 58-358 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the crash model, the upgrade precondition, the
> merge rule with Lemmas 0-5, the redo bucket, check U1, the guard (s6b-open,
> s6b-epoch) and its states, and the reader table. **Sections:** 0. Base and
> scope; 1. The rule; 2. Where L0 lives. This summary is not normative; the
> text below decides.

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
  - the guard bucket `s6b-open`, put at every floored S6b start and kept
    until a clean stop, stops an S6a binary from opening any epoch that
    S6b may have left with a suffix.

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

**Growth and cut in the redo (with a floor set; change of 2026-12-22, task
db5, code review round 3 B2; needs a durability review).** The branch of a
redone op goes by where its sums and file bytes can be, not by one length.
The redo of a Truncate of `x` to `size` always cuts first, to
`c = min(size, S_i)`, and then extends to `size`. The redo of a Write at
`off > S_i` first does the same with `c = S_i` and extends to `off`. The cut
verifies the block holding `c` (kept bytes `[start, c)`; the merge rule above
decides a mismatch), rehashes it, and drops **every** sum record of `x` above
it, found in the index and not from a length. One `Update` writes both. Then
`cut_i = c` holds for the file and for the sums.

- *Why.* The first version extended when the file was no longer than `size`,
  kept every sum, and still set `cut_i` to `min(size, S_i)`. But the file or
  the sums can be ahead of the redo where the catalog **grows** too. A later
  partial write of the suffix then met a mismatch that the merge rule
  refused, in every pass: no byte was lost, and the volume never opened
  again. The ways there: a pass killed between the cut and its sums, with the
  later write applied by the killed run (two SIGKILLs); a write torn after
  the Truncate up (one SIGKILL); the grown range lost and later sums durable
  (power cut; a Truncate up or a Write past the end).
- *Why it is safe.* By the journal, the offsets `[c, new size)` that the op
  does not write are zeros right after it, so nothing the cut removes is a
  committed byte: it belongs to later applied ops, which this pass redoes
  (Lemma 4). T1 to T3 and clause D are unchanged, so no kept byte is accepted
  that they refused. A later pass is no worse off: its Lpass can now be `c`,
  but an op before this one keeps only bytes below its own `S`, which is at
  most `c`, or bytes that a Truncate between them discards (clause D).
- *What it gives.* After any op, each byte in `[S_P, S_i)`, with `S_P` the
  size at P, was put by this pass together with its block's sum. A mismatch
  the kill explains therefore has kept bytes below `S_P` only, or discarded
  later. P's C1 synced the file to at least `S_P`, so L0 is at least `S_P`,
  and T1 to T3 or D accept it.
- *Now refused.* Growing verifies the block at the old size, so bytes below
  `S_i` lost outside the store are refused there (T1). The first version kept
  the stale sum and could open with an unreadable block.
- *Now repaired.* A byte damaged in the gap of a redone Write between two
  passes is overwritten with the journal's zeros; before, a later write into
  its block was refused.
- *The other ops.* **Create** drops every sum by an index scan and cuts to 0.
  **Reclaim** drops the sums up to the catalog's size: every earlier op of
  the suffix is redone before it and each cut drops all sums above it, so
  none is above that size. A **Write** at or below `S_i` leaves no gap, and
  its kept bytes are covered by the point above. With no floor (S6a) the rule
  is unchanged: a refusal there falls back to the rebuild from genesis.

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
  - when no guard is on disk (no `s6b-open`, no `s6b-epoch`), the last S6b
    run ended in a clean stop with an empty suffix, or an older binary
    wrote P. Any suffix then comes from an older binary, and U1 refuses it.
    This covers order (b) of round 4;
  - when the guard is on disk, S6a could not open the index after S6b put
    it (U3). The guard is put at every floored S6b start before any frame
    is appended and before any redo write, and also with every floored
    record. Order (a) of round 4 is covered by this.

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
  - **The guard** is `s6b-open` and the Meta key `s6b-epoch` together.
    For a floored record, S6b always puts or deletes the two in the same
    `Update`.
  - **Put (round 4, ii):** by the **guard put**, one synced `Update` at
    every S6b start whose kept record names a floor. It runs after U1 and
    the reader checks pass, before the L0 write (step 3a below), before
    `NewWriter`, and so before any frame is appended or any redo write is
    made (`storage.guard-put` after it). It is also put in the `Update` of
    every floored commit (C4 and P+1), idempotently. The first floored
    record and the guard therefore become durable together.
  - **Deleted (round 4, i):** both keys, only in the `Update` of a
    **clean-stop commit that leaves the suffix empty**. `fsservice` closes
    the writer, then calls `Store.CloseClean(end)` with the last frame of
    the journal. The final commit's `Update` writes the record and, only
    when its `Through` is exactly `end`, puts neither key and deletes both.
    When `Through` is not `end`, it is an ordinary floored commit and puts
    both. Task 0c5: `end` is 0, which never matches, when the service was
    blocked or the writer cannot vouch that the file ends at the last
    selected frame (a failed write, sync or rotation, or an unselected last
    frame). Before, `end` was the last selected frame even then (U9).
  - **Never deleted** by `Close` or `Abandon`, by a failed or refused
    start, by the redo commit P+1, or by any commit with a suffix left.
  - **Effect:**
    - After any S6b start on a floored record, until its clean stop, the
      guard is on disk. S6a refuses the index (U3, U6), so no S6a redo
      over an S6b record can start.
    - After a clean S6b stop, neither key is on disk. S6a may open, but
      any suffix S6a then leaves, committed or not, meets a missing key,
      and U1 refuses it (U7).
  - **Remedy text in S6a's refusal path:** none, because S6a cannot be
    changed. In S6b's docs and start line: "start S6b to a clean stop, then
    downgrade". The `redo` bucket uses the same remedy.
  - **Reader (S6b, floor set), the guard states:**

    | `s6b-open` | `s6b-epoch` | suffix | Meaning and action |
    |---|---|---|---|
    | present | = P | any | S6b ran since its last clean stop (or crashed): continue (redo or open); the guard put is a no-op |
    | absent | absent | empty | clean stop (S6b's, or an older binary's): open; the guard put writes both |
    | absent | absent | not empty | an older binary wrote it, or wrote a suffix after a clean stop: **refuse (U1)** |
    | absent | present | any | corrupt: S6b deletes both together; refuse |
    | present | absent or ≠ P | any | corrupt: S6b puts both together; refuse |

    A present `s6b-open` whose record names no floor is refused as corrupt,
    because floors never go back to none.
- **Index API (commit 1).**
  - `Writer` gains `DeleteBucket(name)`, for optional buckets only, on
    bolt and on `index.Model`.
  - A `Put` to an optional bucket creates it if it is missing.
  - `Model.commit` walks `Buckets` and `Optional`. Otherwise a `redo` put
    on a Model-backed store would be dropped at commit without an error.
- **Meta keys** (read by key only, outside every digest):
  - `redo-unverified`: the last redo's total.
  - `s6b-epoch` (round 2, round 4): the epoch of the kept record when it
    was put. S6b puts it at the guard put and in every commit `Update` that
    writes a record, except a clean-stop commit with an empty suffix,
    which deletes it. While present, it therefore equals the kept record's
    epoch. An S6a commit does not touch it, but S6a can only run when it
    is absent (U3).
- **Check U1 (upgrade, floor set, after R5, before anything is written).**
  The start is refused when there is no guard (no `s6b-open`, no
  `s6b-epoch`) and the suffix is not empty (row 3 of the table above). The
  reason given is "floored epoch P has a suffix that an older binary left;
  finish it under that binary to a clean stop, or discard the workspace".
  This holds whether that binary wrote P or S6b did before a clean stop,
  and whether the older binary committed or not. With an empty suffix
  there is no redo: the start opens, and the guard put writes both keys.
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
  2. R2 to R5 as today; then U1 and the reader checks. Nothing is written.
  2a. The **guard put** (above): one synced `Update` with `s6b-open` and
     `s6b-epoch` = P (`storage.guard-put`). With an empty suffix the start
     goes on to `NewWriter` from here.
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
  | no guard (`s6b-open` and `s6b-epoch` both absent), suffix not empty (U1) | refuse: "floored epoch P has a suffix that an older binary left" |
  | half a guard (one of `s6b-open`, `s6b-epoch` present, or the epoch not P) | refuse: corrupt guard |
  | bucket present while the record names no floor | refuse; with no floor this leads to the K3 rebuild |
  | `s6b-open` present while the record names no floor | refuse: corrupt (floors never go back to none) |

  Every refusal keeps `index.db` and every payload as they are and names
  its reason in the start line. No refusal deletes the bucket.


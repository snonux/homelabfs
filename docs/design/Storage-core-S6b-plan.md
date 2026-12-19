# Storage core step S6b: torn-block exception with a durable L0 (m65)

Task m65, plan only, 2026-12-19, cloud container, on `main` at `07c1ea2`.
Read: `REVIEW-k55s6.md` rounds 1-4 with appendices B and C (branch
`origin/k55s6-review-1`); [S5 plan](Storage-core-S5-plan.md) (status,
sections 4, 6, 8, 9); [Durability](../spec/Durability.md) "Reuse of the
store" and "Journal trim"; [crash harness](Storage-crash-harness.md);
`internal/storage/{blocks,reopen,committer}.go`, `internal/apply/recover.go`,
`internal/index/{index,bolt,digest}.go`, `internal/journal/segment/writer.go`,
`internal/fsservice/service.go`. Decisions taken under the standing rule
(safest default, recorded) are **Q1..Q21** in section 8.

**Review m65 round 1 (BLOCKED, `REVIEW-m65.md` on `origin/m65-review-1`)
is addressed:** (1) the redo reads only durable frames (J0, rows J1-J3);
(2) an `absent` L0 is legitimate when the suffix creates or reclaims the
object; (3) each acceptance is durable with its sum, and the total of all
passes is carried through P+1 (rows A1-A3); (4) the missing rows and cases
are added; (5) no format version change: `redo` is an optional bucket of
HFSIDX 2.0 (Q5). Non-blocking: old commits 6 and 7 merged; clause D counts
only applied ops; the ZFS ordering assumption (Q20); the outside
cut-then-extend case named (D5).

**Review m65 round 2 (BLOCKED, `b5283458`) is addressed as well:**
- (1) A redo begun by an S6a binary is excluded by an upgrade
  precondition, enforced where it can be: a Meta key `s6b-epoch`, which
  S6b writes with every record, plus the check U1. Lemma 1 is restated
  for S6b redos only, Q20 gains the one-dataset condition, and the cases
  `upgrade-from-s6a` pin the rule.
- (2) E2 and E5 have named cases, and a `held` arm makes E5's E1 and E3
  tails reachable.
- The non-blocking points are fixed: J2's Simulator variant, the Writer's
  bucket delete and the Model, a running count key, the wording of Q14
  and Q20, and the downgrade note on the Meta key.
- The plan is split into an index plus parts (AGENTS.md).

**Review m65 round 3 (BLOCKED, `d3f5a5e5`) is addressed as well.** The gap
U3 (an S6a redo over a record S6b wrote) is closed in code, as the reviewer
designed it. A guard bucket, `s6b-open`, is present whenever S6b holds a
floored epoch whose suffix may be non-empty, so after any S6b crash an
S6a binary refuses the index (`ErrVersion`). U3 becomes a refusal, Q21
becomes a code rule, and new cases and mutants pin it. Non-blocking: why
E2's "count 0" is deterministic.

**Review m65 round 4 (BLOCKED, `d227c199`) is addressed as well.** After a
clean stop, two orders of events got round both guards: (a) S6b restarts
and crashes before its first floored commit; (b) after a downgrade, S6a
writes a suffix, crashes before any commit, and partly redoes P. Both are
closed in commit 1, as the reviewer proposed:
- (i) the clean-stop commit deletes both `s6b-open` and `s6b-epoch`;
- (ii) every S6b start on a floored record puts both in one synced
  `Update` (the **guard put**, point `storage.guard-put`) after U1 and the
  redo checks, before the L0 write and before `NewWriter`, so no frame is
  appended without them.

The reader states, rows U1-U8, cases, mutants M-r and M-s, commit 1, Q21
and the downgrade remedy are re-derived from that.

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
    both.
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

## 3. Kill points

Each row gives what is on disk after the kill, what the next start does,
and why no lost committed byte can pass. Points marked *new* are registered
in `failpoint.StorageNames()`.

**Entry states (the killed normal run, Trim on, floor set).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| E1 | `storage.payload-written` | new bytes of op j, old sums | pass 1: mismatch; kept bytes below L0 = Lpass → accepted (T) and recorded | Lemma 3 (i) |
| E2 | `storage.sum-updated` | consistent | verified merge | nothing unverified |
| E3 | `storage.truncate-cut` *new*, between `f.Truncate` and `writeGroups`, down and up | down: file shorter, the old sum covers the whole block; up: file longer | down: kept bytes `[start, size)` lie below L0 → T; up: no mismatch (zero padding hashes the same) | Lemma 3 (i) |
| E4 | `storage.payload-unlinked` (Reclaim) | sums dropped first, then the file unlinked | earlier ops: holes, nothing read; a missing file → tightened 1a → recreated | Lemma 4 |
| E5 | `storage.commit-floor-chosen`, `commit-pages`, `commit-meta`, `commit-reread`, `layer-dropped`, `cut`, `apply-overlay-built`, `apply-merged`, `apply.before_apply`, `apply.after_apply` | a commit or apply step cut short; the worker may sit at E1 or E3 of another op at the same moment (the `held` arm makes that certain) | pass 1 as for E1-E3: a torn tail is accepted by T and recorded; otherwise every merge verifies | as E1-E3; the commit points are all or nothing (bbolt) |
| E6 | `apply.before_apply` on a Create frame | the frame is durable, the Create not applied, no payload | pass 1: L0(x) = `absent`, and the plan creates x | rule 1; the redo's Create makes the file |

**The journal (review round 1, point 1).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| J1 | SIGKILL after a frame write and before its sync (no point: the writer's own window) | complete frames in the page cache only | J0 makes them durable, then they are redone; an in-flight command becomes applied ("all or nothing") | Lemma 0 |
| J2 | power cut before `recover.journal-synced` *new* | those frames are possibly lost; no bucket yet | a shorter suffix, pass 1 again | no redo state names a frame before J0 |
| J3 | any kill after J0, including a power cut in a pass or after P+1 | frames durable | the same suffix end in every pass; R3 finds every frame P+1 names | Lemma 0 |

**Upgrade from an older binary (review round 2, point 1).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| U1 | the first S6b start on a floored epoch whose record an older binary wrote, with a suffix; also after a partial S6a redo | no guard, maybe S6a's partial redo writes | refused before anything is written, every file kept (check U1) | Lemma 1 holds only for S6b redos; U1 keeps S6b from taking such a state as pass 1 |
| U2 | the same with an empty suffix (a clean S6a or S6b stop) | no guard, no redo to do | opens; the guard put writes both keys before `NewWriter` | no L0 is needed |
| U3 | S6b started on (or wrote) floored record P and crashed with a suffix (any kill, any time); then a downgrade | guard present, record P, the suffix | **S6a refuses (`ErrVersion`), every file kept**; after the remedy (S6b to a clean stop) S6a opens | no S6a redo over an S6b record can start |
| U4 | `storage.close-committed` *new*, after the clean-stop commit | suffix empty: neither key; suffix left: both keys | S6b opens; S6a opens only in the first case | the guard is deleted only with an empty suffix |
| U5 | a kill during the clean-stop commit (`storage.commit-pages` at close) | bbolt keeps the old meta: guard present | S6b opens; S6a refuses | all or nothing |
| U6 | order (a): after a clean stop, S6b starts again; a kill before or at `storage.guard-put` *new* | no guard, record P, no new frame (nothing appends before the guard put) | S6b: U2 again, opens; S6a: opens, and the suffix is empty | no frame exists without the guard |
| U6b | order (a): a kill after `storage.guard-put`, before the first frame or any time before the first floored commit | guard present (epoch P), record P, maybe a suffix | S6b continues (row 1 of the guard table); **S6a refuses** | the guard precedes every frame |
| U7 | order (b): after a clean S6b stop, S6a runs, writes a suffix, and crashes before any commit, maybe after part of a redo of P | no guard, record P (S6b's), a suffix | **S6b refuses (U1)**, every file kept | the clean stop deleted `s6b-epoch`, so S6a's suffix meets a missing key |
| U8 | the guard put itself, a power cut during it | bbolt keeps the old meta: no guard | as U6 | all or nothing |

**Pass 1 of epoch P, until the first change.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| P1 | `recover.index-opened` … `recover.suffix-measured` | nothing written by the redo | pass 1 again | nothing changed |
| P2 | `recover.l0-scanned` *new* | the same | pass 1 again | nothing changed |
| P3 | `recover.l0-pages` *new*; a power cut during the commit | bbolt keeps the old meta: no bucket | pass 1 again | all or nothing; no change before step 6 |
| P4 | `recover.l0-committed`, `recover.l0-reread` *new* | complete bucket, files unchanged | pass 2 loads it; Lpass = L0 | Lemma 1 |
| F1 | `apply.before_apply` of the first suffix op, after P4 | as P4 | as P4 | Lemma 1 |

**The first change and the redo ops.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| F2 | `recover.payload-recreated` *new* (tightened 1a) | bucket; an empty file | pass 2: present now, no sums, holes | Lemma 4: x is reclaimed later |
| F3 | `storage.object-payload` in a redo Create | file at 0, no sums | the Create resets again; cut_i = 0 after it | every byte of x comes from this pass |
| F3a | `storage.object-dir` in a redo Create | directory only | the repeated Create (format.go) makes identity and payload | as F3 |
| F3b | `storage.object-identity` in a redo Create | directory and identity | as F3a | as F3 |
| F4 | `storage.payload-written` in the redo | pass 1's bytes, old sums | mismatch; kept bytes below min(L0, Lpass) → T | Lemma 3 (i) |
| F5 | `storage.sum-updated` in the redo | consistent | no mismatch | - |

**Acceptance records (review round 1, point 3).**

| # | Point | On disk | Next start | Why safe and visible |
|---|---|---|---|---|
| A1 | `recover.torn-merged` *new*, accepted, before the `pwrite` | as before the op; no record | the next pass decides again the same way | the decision depends only on L0, Lpass and the plan |
| A2 | `storage.payload-written` after an acceptance | op bytes, old sum, no record | mismatch again, accepted again, recorded | as A1 |
| A3 | `storage.sum-updated` after an acceptance | new sum **and** the record (one transaction) | the block is now consistent, but the record stays and is counted | rule 4: the count survives every pass and P+1 |

**Repeated passes of the same epoch.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| R1 | `recover.redo-write` at the first, a middle and the last op of pass 1 | bucket; some ops redone | pass 2 from the mark, the stored L0 | header and L0 are never rewritten; Lpass is fresh |
| R2 | the same in pass 2, then pass 3 (`redo3`) | the same | the same L0 | pins "never stat L0 again" |
| R3 | a redo Write extends x, then a kill | file longer than L0 | Lpass > L0; T1 uses the durable L0 | Lemma 2 |
| R4 | `recover.l0-reused` *new* (pass counter raised) | bucket, pass + 1 | as R1 | nothing else changed |
| R5 | a redo Write into a gap past `S_i`, killed after its `pwrite` | gap bytes on disk | the gap is merged as zeros (rule 3) | zeros by definition |

**Truncate inside the redo.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| T1 | `storage.truncate-cut` in pass 1, down to s (op k) | file at s < L0, old sums | ops i < k: bytes at or above s → D; op k: kept bytes below s ≤ L0, Lpass → T | Lemmas 3 and 4 |
| T2 | `storage.truncate-cut` in pass 1, up | file longer | no mismatch | zero padding |
| T3 | `storage.sum-updated` after the truncate's `writeGroups` | sums above s dropped | ops i < k: holes; op k cuts again | Lemma 4 |
| T4 | a mismatch at `o ≥ cut_i` in the same pass | - | refused (T3) unless D | this pass dropped those sums; no kill explains it |

**Reclaim and recreation.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| C1 | pass 1 Reclaim after the sums are dropped, before the unlink | file, no sums | holes; the Reclaim is redone | Lemma 4 |
| C2 | `storage.payload-unlinked` in pass 1 | file gone, L0 `present` | missing, no sums, reclaimed later → recreated (F2) | Lemma 4 |
| C3 | a missing payload **with** sums, or without a later Reclaim or an earlier Create | - | refused | round 1 BLOCKING 1; all-zero objects refused at start |

**Redo commit P+1.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| K0 | `storage.commit-floor-chosen` in the redo commit (raises nothing) | bucket, P | the same epoch again | nothing committed |
| K1 | `storage.commit-flushed` (C1 fsync done) | as K0; payloads synced | as K0 | nothing committed |
| K1b | `recover.unverified-reported` *new* | as K1 | as K1; the total is logged again | the records are still in the bucket |
| K2 | `storage.commit-pages` (layer, record P+1, both Meta keys and the bucket deletion staged) | as K1 | as K1 | bbolt all or nothing |
| K3 | `storage.commit-meta`, `commit-reread`, `layer-dropped`, `recover.redo-committed`, `recover.serving` | P+1, the Meta key, no bucket | epoch P+1; "last redo" reported from Meta | Lemma 5 |
| K4 | the first normal commit P+2 and its T2 (`storage.trim-*`) | as S6 | as S6 (I7) | unchanged |
| K5 | a kill mid-rewrite after serving at P+1 | E1-E6 for P+1 | pass 1 of P+1, a new bucket | the epoch is bound in the header |

**Damage (must be refused, every file kept).** D1: the payload cut before
pass 1. D2: removed. D3: cut between passes (T2). D4: the bucket corrupt,
stale, incomplete, for another suffix, with an `absent` that the plan
neither creates nor reclaims, with a foreign acceptance record, or present
without a floor. D5 is the residual (Lemma 3 iv: bit rot, or an outside
cut and extend before pass 1, inside every length): accepted, recorded,
counted.

Outside the model: a synced bbolt transaction that vanishes while later
writes to the same dataset survive (Q20).

## 4. Crash harness cases

The observer's condition: every case below exists and passes **before** any
code review of S6b. Cases use the S6 settings (16 KiB segments; Trim with
a cut at apply 97 of 120, so a floor is set). The verdict gains
`wantRefused` (planted damage only) and `wantResidual` (D5 only: opens with
`RedoUnverified ≥ 1`, and the model check differs exactly at the planted
bytes). `TestVerdict` pins that no SIGKILL-only case may refuse or differ.

New arms:
- **`redo2`:** child 1 runs the workload with Trim on and is killed at its
  entry point. The default is `storage.payload-written` (hits 4 and 31,
  seed 3), which leaves a torn block. Variant `create-unapplied`:
  `apply.before_apply` on a Create frame. Child 2 reuses the workspace and
  is killed at the case's point in its redo. The parent reopens, and the
  volume must open and match the model (`afterReopen`).
- **`redo3`:** as `redo2`, then child 3 is killed at `redo-write#last`.
- **`plant`:** after a child's kill, the parent changes the workspace and
  requires the outcome. On a refusal, `index.db` and the payloads must be
  unchanged.
- **`held`** (round 2, point 2): the child blocks the worker at a hit of
  `storage.payload-written` (or `truncate-cut`) while a commit job is
  queued, lets the committer run to the case's commit point, and is killed
  there. Like `hard-limit-wait#0/live/inflight`, it tries each hit in turn,
  and `verdict` fails the case unless the held point was reached when the
  kill came.

| Kill point | Case name | Expected |
|---|---|---|
| E1 | `payload-written#4/live/trim`, `#31` | opens; count ≥ 1 |
| E2 | `sum-updated#4/live/reuse/trim`, `#31` (existing S6 cases, floor set) | opens; count 0. This is deterministic: payload writes run on the one apply worker, so at this kill no other op sits between its `pwrite` and its sum. A concurrent writer would make the case fail red, never falsely green |
| E5 | `commit-floor-chosen` with Trim (the existing 4 cases); new `commit-pages#1/live/trim`, `commit-meta#1/live/trim`, `commit-reread#1/live/trim`, `layer-dropped#1/live/trim`, `cut#1/live/trim`, `apply-overlay-built#1/live/trim`, `apply-merged#1/live/trim`, `before_apply#13/live/trim`, `after_apply#13/live/trim` | opens |
| E5 + E1 | `commit-pages#1/held/trim`, `commit-meta#1/held/trim`, `commit-reread#1/held/trim`, `layer-dropped#1/held/trim`, `commit-floor-chosen#1/held/trim` (held at `payload-written`) | opens; count ≥ 1 |
| E5 + E3 | `commit-meta#1/held-truncate/trim`, `layer-dropped#1/held-truncate/trim` (held at `truncate-cut`, down) | opens; count ≥ 1 |
| U1 | `plant/upgrade-from-s6a` (after a kill mid-rewrite, the parent deletes both `s6b-open` and `s6b-epoch`: a record an older binary wrote, with a suffix) | refused, reason U1, every file kept |
| U1 (corrupt) | `plant/guard-half` (delete only `s6b-open`, then only `s6b-epoch`) | refused as corrupt, every file kept |
| U2 | `plant/upgrade-from-s6a-clean` (a clean stop: neither key, empty suffix) | opens; the guard put writes both keys before the first frame |
| U6 | `guard-put#1/restart-after-clean/trim` (kill at the guard put of a restart after a clean stop) | opens under S6b; the guard is present after the kill, so the S6a layout refuses |
| U6, U6b | `before_apply#1/restart-after-clean/trim` (restart after a clean stop, killed at the first apply) | opens under S6b; the S6a layout refuses |
| U7 | `plant/s6a-suffix-after-clean-stop` (after a clean S6b stop, an S6a-mode store, a test option that never touches the guard, accepts writes and is killed before any commit; a second variant also runs part of a redo of P and is killed) | S6b refuses with U1, every file kept |
| U8 | in-process `TestGuardPutPowerCut` (`vfs.Simulator` crash inside the guard put) | as U6: opens; no frame was appended |
| U3 | `plant/downgrade-after-crash` (after a mid-run kill under S6b, and again after a kill in the redo after P+1, the parent opens `index.db` with the S6a layout, V2 without `Optional`) | refused (`ErrVersion`); `index.db` and every payload byte-identical before and after |
| U3 | `plant/downgrade-after-clean-stop` (S6b stopped cleanly, journal end = record `Through`) | the S6a layout opens; then `plant/upgrade-from-s6a-clean` applies |
| U4, U5 | `close-committed#1/live/trim`, `commit-pages#close/live/trim` | opens under S6b; `s6b-open` absent after U4 with an empty suffix, present after U5 |
| U1 | in-process `TestUpgradeFromS6aRedoRefused` (an S6a-mode store, a test option that skips the key, runs part of a redo and is killed; then S6b starts) | refused, reason U1 |
| E3 | `truncate-cut#1/live/trim`, `#3`, `truncate-cut#2/live/trim/up` | opens |
| E4 | `payload-unlinked#1/reap/trim` | opens; reclaim applied once |
| E6 | `before_apply#create/recover/trim` | opens |
| J1 | in-process `TestRedoSyncsTheJournalFirst` (below) | opens |
| J2 | `journal-synced#1/redo2` (SIGKILL); in-process `TestRedoAfterUnsyncedTailDropped/before-j0` (power cut) | opens; the power-cut variant opens without the lost frames and matches the model |
| J3 | in-process `TestRedoAfterUnsyncedTailDropped` (below) | opens |
| P1 | `suffix-measured#1/redo2` | opens |
| P2 | `l0-scanned#1/redo2` | opens; no bucket after child 2 |
| P3 | `l0-pages#1/redo2` | opens; no bucket after child 2 |
| P4 | `l0-committed#1/redo2`, `l0-reread#1/redo2`, `l0-committed#1/redo2/create-unapplied` | opens; the bucket loaded equals child 2's |
| F1 | `before_apply#first/redo2` | opens |
| F2 | `payload-recreated#1/redo2` (reap workload) | opens |
| F3, F3a, F3b | `object-payload#1/redo2`, `object-dir#1/redo2`, `object-identity#1/redo2` (all `create-unapplied`) | opens |
| F4 | `payload-written#1/redo2`, `#2` | opens; counted |
| F5 | `sum-updated#1/redo2` | opens |
| A1 | `torn-merged#1/redo2` | opens; count ≥ 1 |
| A2 | `payload-written#after-accept/redo2` | opens; count ≥ 1 |
| A3 | `sum-updated#after-accept/redo2` | opens; count ≥ 1 although the block is consistent |
| R1 | `redo-write#1/redo2`, `#mid`, `#last`, `redo-write#1/redo2/create-unapplied` | opens; the bucket unchanged byte for byte except the pass counter |
| R2, R4 | `redo-write#last/redo3`, `l0-reused#1/redo3` | opens; the header written once; pass = 3 |
| R3 | `redo-write#1/redo2/extend` | opens; L0 < Lpass seen |
| R5 | `payload-written#gap/redo2/gap` | opens; the gap reads zeros |
| T1 | `truncate-cut#1/redo2` (write, truncate down, write) | opens; clause D seen |
| T2 | `truncate-cut#up/redo2` | opens |
| T3 | `sum-updated#k/redo2/truncate` | opens |
| T4 | in-process `TestRedoRefusesMismatchAboveThisPassCut` (an `afterWrite` hook plants it mid-pass) | refused |
| C1, C2 | `payload-unlinked#1/redo2` (reap) | opens |
| C3 | `plant/removed-with-sums`, `plant/removed-not-reclaimed` (an all-zero object) | refused |
| K0 | `commit-floor-chosen#redo/redo2` | opens; bucket present |
| K1, K1b | `commit-flushed#1/redo2`, `unverified-reported#1/redo2` | opens; bucket present |
| K2 | `commit-pages#1/redo2` | opens; bucket present |
| K3 | `commit-meta#1/redo2`, `commit-reread#1/redo2`, `layer-dropped#1/redo2`, `redo-committed#1/redo2`, `serving#1/redo2` | opens; no bucket; Meta `redo-unverified` = child 2's total |
| K4 | `trim-before-unlink#1/recover/trim` (existing) | opens |
| K5 | `payload-written#4/redo2/again` | opens; the header names P+1 |
| D1 | `plant/cut-then-extended` | refused |
| D2 | `plant/removed`, `plant/removed-then-extended` | refused |
| D3 | `plant/cut-between-passes` | refused |
| D4 | `plant/l0-crc`, `l0-stale-epoch`, `l0-suffix-end`, `l0-missing-entry`, `l0-extra-entry`, `l0-absent-uncreated`, `l0-foreign-accept`, `l0-without-floor` | refused |
| D5 | `plant/bitrot-inside`, `plant/outside-cut-and-extend` | `wantResidual` |

In-process cases (`internal/storage` and `fsservice`, on `vfs.Simulator`,
because SIGKILL cannot drop page-cache data):

- `TestRedoAfterUnsyncedTailDropped` (J3): the killed run leaves two
  complete frames written and not synced. Pass 1 runs to `l0-committed`;
  then `Simulator.Crash()` drops every unsynced write; then pass 2 must
  open and match the model, including those two frames. Red without J0:
  pass 2 refuses with "redo suffix changed between attempts". A second
  variant lets pass 1 commit P+1 before the crash; the next start must open
  (R3 finds every frame). Variant `before-j0` (J2): the crash comes
  before `recover.journal-synced`. The suffix is shorter, pass 1 runs again
  and opens, and the model matches without those frames, which were never
  acknowledged.
- `TestRedoSyncsTheJournalFirst` (J1): the journal backend records calls.
  J0's syncs (the segments after the mark, then the directory) must come
  before the first read of the suffix.
- The plants of Lemma 3 (ii) and (iii): a durable sum ahead of the payload
  bytes, and a half-written block inside an op's range. Both must open.
- Format (section 2): `TestLayoutOptionalRedoBucket` covers both optional
  buckets, `redo` and `s6b-open`, and must show seven things:
  - S6b opens a 2.0 index without them;
  - the S6a layout refuses while either one exists;
  - the S6a layout opens once both are gone (after a clean stop);
  - `Recount` ignores both buckets and the Meta keys;
  - `s6b-open` and `s6b-epoch` are put in the same `Update` as a floored
    record and by the guard put, and both are deleted by a clean stop with
    an empty suffix;
  - on `index.Model`, puts to `redo` survive commit and `DeleteBucket`
    removes them;
  - `\x03count` is compared: a deleted record refuses.

Mutants that must die:

M-a: L0 taken again at every pass. M-b: T2 dropped. M-c: the gap merged
from the file. M-d: clause D for an *earlier* cut. M-e: tightened 1a
without "reclaimed later". M-f: the bucket deleted outside the P+1
transaction. M-g: a redo write before the seal. M-h: the header rewritten
by pass 2. M-i: the header epoch not compared. M-j: the acceptance record
in its own transaction after the sum. M-k: J0 removed. M-l: the plan
counting a skipped duplicate Truncate for clause D. M-m: `absent` refused
although the plan creates x. M-n: U1 removed (`upgrade-from-s6a` opens).
M-o: `Model.commit` without `Optional`. M-p: `s6b-open` deleted at
`Close` or at any commit with a suffix left. M-q: `s6b-open` never written.
Both M-p and M-q make `plant/downgrade-after-crash` open, so both must die.
M-r: no guard put at start, so `before_apply#1/restart-after-clean/trim`
opens under the S6a layout. M-s: `s6b-epoch` kept at a clean stop, so
`plant/s6a-suffix-after-clean-stop` opens. Both must die.
M2a-c (status, log and expvar) must die as well. `TestCrashSeedsReuse`
draws the new points too: every third seed runs with Trim on and a `redo2`
second kill.

## 5. The probes on paper

Setup (appendices B and C): `x` holds 2×4096 bytes of `A` under checkpoint
P. The suffix is w1 (10 `C` at 3×4096) and w2 (10 `B` at 2×4096−10). The
killed normal run applied w1, so the file was 12298 bytes before any
damage. A floor is set. The plan: `X = {x}`; no Truncate, Create or Reclaim.

- **RemovedThenExtended** (payload removed outside the store; its sums
  remain): L0 = `absent`, and the plan neither creates nor reclaims x, so
  the reader refuses. Without that row: at w1 the payload is missing and
  has sums, so tightened 1a refuses. Without 1a too: rule 1 refuses at w2.
  **Refused** three ways.
- **CutThenExtended** (cut to 4106 before pass 1): L0 = Lpass = 4106. w1
  covers its block and regrows the file to 12298. w2 merges block 1, with
  kept bytes 4096..8181. Offsets 4106..8181 fail T1, and no later cut
  exists for clause D. **Refused**.
- **CutExtendedKilledRedo** (pass 1 applies w1 and is killed): pass 1 had
  written L0 = 4106 durably. Pass 2: Lpass = 12298, and T1 fails at
  4106..8181 (the durable L0). **Refused**.
- **Cut between the passes** (D3): L0 = 12298, then the cut to 4106, then
  pass 2: Lpass = 4106, so T2 fails at 4106..8181 although T1 holds.
  **Refused**.
- **The legitimate twin** (no damage; pass 1 killed between w2's `pwrite`
  and its sum): L0 = Lpass = 12298, and kept bytes 4096..8181 lie below
  both. **Accepted**: one durable record, counted 1 in every later pass and
  carried by P+1.
- **Unsynced tail** (round m65-1, point 1): w2's frame is complete but not
  synced at the kill. J0 syncs it before R2, so a power cut in pass 1
  keeps it and pass 2 finds the same suffix end. **Opens**.
- **Create not applied** (round m65-1, point 2): the suffix is Create(y),
  Write(y), and the kill comes before the Create. L0(y) = `absent`. A kill
  at `l0-committed`, then pass 2: the plan creates y, so the reader
  accepts; the Create cuts y to 0, and the write merges nothing.
  **Opens**.
- **Acceptance then kill** (round m65-1, point 3): pass 1 accepts block 1
  of the twin; the record and the sum land in one transaction; then a kill.
  Pass 2 finds block 1 consistent, and `RedoUnverified` = 1 from the
  record. **Visible**.

## 6. Bounded reopen time, and when Trim may go on

**What "bounded" means.** Every start after any SIGKILL row of section 3,
and after any power cut once J0 has run, opens. Its work does not depend on
the history N:

frames read and verified stay under the S5 plan 9 window bound; frames
redone under the R5 bound (40,960 frames, ten intervals); J0 syncs at most
the suffix's segments and one directory; L0 costs per pass at most |X|
stats and one synced transaction (pass 1: at most |X| × 30 bytes; later:
the counter); acceptance records stay at or below the blocks redone, in
existing transactions; the merge verifies at most two blocks per op.

**Measured by:**

1. `TestRestartBoundedByHistory` (S5 plan 9; today
   `TestTrimBoundsJournalAndRestart`), extended: N = 4,000 and 64,000
   one-byte commits, each round ending in a SIGKILL at
   `storage.payload-written`. It asserts: every reopen opens; frames
   verified and redone stay under the bounds; counters at 64,000 are at
   most twice those at 4,000 plus a constant; at most |X| L0 entries; J0
   syncs at most the suffix segments; exactly one L0 sync on pass 1. Wall
   time is reported, not asserted.
2. `TestRepeatedRedoBounded`: kill k = 1, 2 and 5 times in the redo, then
   open. The work per pass is the same within a constant, and the header
   is written once.
3. The numbers go into `Performance.md` next to the S6 rows. `o55` repeats
   them on ZFS.

**When Trim may be turned on outside tests (Q15).** All of these must hold:

(1) S6b merged after its own durability review (PASS), every section 4
case passing before it; (2) measurements 1 and 2 hold; (3) `o55` (S7) has
passed: power cuts on FreeBSD/ZFS during writes, truncates, commits, trims
**and the redo** (a nonzero `RedoUnverified` is not a failure by itself;
o55's byte check of the model decides); (4) only on disposable lab and
canary volumes (AGENTS.md), through `nfsdev.OpenTrimming` or a daemon key
from its own task. Never on production.

## 7. Commits, in order

Each commit is red first (the named test fails on the commit before it,
recorded in the message), changes nothing while no record names a floor,
and passes `TestCrashCoverage` on its own: a point and its cases arrive
together. Trim stays off by default throughout.

1. **Precondition and format.** Pin "apply after durable". Add
   `Layout.Optional` with `redo`, `Writer.DeleteBucket` on bolt and the
   Model, and `Model.commit` over the optional buckets. Every record commit
   puts `s6b-epoch`, and every floored record commit puts `s6b-open`.
   The guard put runs at every floored start (after U1, before `NewWriter`,
   point `storage.guard-put`). `Store.CloseClean(end)` deletes both keys
   only when the suffix is empty (point `storage.close-committed`). U1 and
   the guard-state table come in here too, and so do the cases U1-U8.
   - Red: `TestLayoutOptionalRedoBucket`, `plant/downgrade-after-crash`,
     `before_apply#1/restart-after-clean/trim` and
     `plant/s6a-suffix-after-clean-stop`.
   - M-n, M-o, M-p, M-q, M-r and M-s die.
   - On disk: one Meta key, plus the guard bucket on floored volumes only
     (Trim on). Open itself creates no bucket: the guard put is a start
     step of S6b's floored start.
2. **J0.** Sync the suffix segments and the directory before R2, floor set,
   with `recover.journal-synced` and its cases. Red:
   `TestRedoAfterUnsyncedTailDropped`; M-k dies.
3. **L0 codec and reader.** The section 2 table as pure functions. Red:
   `TestRedoL0Reader`, one case per row.
4. **Suffix plan.** Built with `redoSuffix`'s duplicate rule; passed in by
   `storage.BeginRedo`. Red: `TestSuffixPlan`, which covers X, truncates,
   creates, reclaims, skipped duplicates and the end mark; M-l dies.
5. **Durable L0, no exception yet.** The section 2 write order, the seal
   guard, the pass counter, the running count, U1, the cleanup in P+1, the
   points `l0-*`, and the cases P1-P4, F1, R1, R2, R4 and K0-K3 (without the merge, these use a
   workload with no torn block). Red: `TestRedoL0WrittenOnceAndDropped`;
   M-f, M-g, M-h and M-m die.
6. **Tightened 1a.** `payload-recreated`, F2, C1-C3, D2. Red:
   `TestRecreateNeedsALaterReclaim`.
7. **The merge rule, durable acceptances and every remaining case.** Rules
   1-5 with T1-T3 and D, gap zeros, the acceptance records,
   `redo-unverified`, status, log and expvar. The points `truncate-cut`,
   `torn-merged` and `unverified-reported`, the arms `redo2`, `redo3` and
   `plant` and `held`, `wantRefused` and `wantResidual`, and every remaining section 4
   row. `TestTrimKillMidRewriteFailsClosed` becomes
   `TestTrimKillMidRewriteReopens`. Red: that test and `TestRedoMergeRule`
   (the twin, T1-T4, the plants of Lemma 3 ii and iii). The probes in
   `TestRedoRefusesALossAnEarlierRedoHides` stay refused. M-a to M-e, M-i,
   M-j and M2a-c die.
8. **Measurement.** Section 6, items 1 and 2.
9. **Docs.** Durability.md "Journal trim": the S6b rule, J0, the
   acceptance records, the residual, the upgrade precondition and U1, and
   the downgrade rule with its note on `redo-unverified` (section 2). Also
   the S5 plan's status and
   6.2 "payload blocks" row; the crash harness's "Storage step S6b cases"
   and coverage table; the help of `types.go` and `OpenTrimming`.

Review is asked for only when commit 7 is green.

## 8. Open questions and the defaults taken

- **Q1 Where L0 lives:** an index bucket (one durability mechanism, a CRC
  per record, cleanup atomic with P+1).
- **Q2 Gate:** a floor named by the kept record (genesis gone), whatever
  the switch says. With no floor, S6a plus the K3 rebuild is kept,
  including the path without J0.
- **Q3, Q4** One transaction for every L0 entry, up front, so a pass reads
  a complete bucket or none; a missing entry means corrupt: refuse.
- **Q5 No version bump.** `redo` and `s6b-open` are optional buckets of
  2.0. S6a opens an S6b index only after a clean S6b stop and refuses it
  otherwise. A bucket from another epoch is refused, never deleted
  automatically.
- **Q6-Q9** Clause D counts only later applied Truncates and Reclaims;
  `absent` is legitimate only when the plan creates or reclaims x; gap
  bytes are zeros only on the exception path; tightened 1a only with a
  floor set.
- **Q10, Q11** No payload identity in L0; no early "Lpass below every
  legitimate minimum" check (T2 covers it).
- **Q12 Power-cut states** are covered by in-process plants on
  `vfs.Simulator` and by `o55`. The harness stays SIGKILL-only.
- **Q14 RedoUnverified** counts **blocks**, not acceptances: the number of
  distinct (object, block) acceptance records over every pass of the
  epoch. A later pass that accepts the same block overwrites its record.
  After P+1, the Meta key keeps the last redo's total until the next redo
  commit replaces it.
- **Q13, Q15** No daemon key; Trim outside tests only under the four
  conditions of section 6.
- **Q16 Accepted residual.** Damage inside every length in a kept byte
  (Lemma 3 iv, D5) is merged, recorded durably and counted. Closing it
  needs pre-image records (A5).
- **Q17 J0's scope:** every segment holding a frame after P's mark, plus
  the directory. That is no wider than the suffix and makes no assumption
  about what rotation synced.
- **Q18 An unacknowledged frame made durable by J0** is redone. That is
  the in-flight "all or nothing" the harness already allows.
- **Q19 The pass counter** costs one synced transaction per later pass. It
  is kept, because acceptance records then name their pass.
- **Q20 Crash model:** an explicit fsync makes that file durable, and
  the journal, `index.db` and the payloads of a volume are on one ZFS
  dataset (section 0). With the ZIL, a synced file can survive while
  earlier unsynced writes to other files are lost; that is Lemma 3 (ii).
  o55 runs only on ZFS. Another file system, or a split across datasets,
  needs its own power-cut run first.
- **Q21 Upgrade and downgrade (code rules).** Neither binary may redo a
  floored epoch the other one left with a suffix:
  - **The guard:** `s6b-open` and `s6b-epoch` together. S6b puts it at
    every floored start before any frame and with every floored commit,
    and deletes it only at a clean stop with an empty suffix (round 4).
  - **S6a to S6b:** U1 refuses a floored start with no guard and a
    non-empty suffix, whether the older binary wrote P or only the suffix
    after a clean S6b stop. The remedy is to run S6a to a clean stop, or to
    discard the workspace.
  - **S6b to S6a:** the guard makes S6a refuse the index (`ErrVersion`)
    from S6b's first floored start until its clean stop (U3, U6b). The
    remedy is to start S6b to a clean stop, then downgrade.

  The rule is fail closed both ways, and it affects tests and lab volumes
  only, since floors need Trim. The marker does not have to be read by
  S6a: S6a's refusal of an unknown bucket is the marker (round 3).

No question here needs Paul. Each has its default, and the reviewer of S6b
checks them.

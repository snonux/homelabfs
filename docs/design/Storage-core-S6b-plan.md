# Storage core step S6b: torn-block exception with a durable L0 (m65)

> **What:** the plan for task `m65`, storage step **S6b**. It is a plan
> only, with no code. S6b brings back the torn-block exception that S6a
> removed, this time bound by a **durable L0** (option (a) of review k55s6
> round 3): each object's payload length when the redo of epoch P first
> looks at it is synced into the index before the redo's first change and
> is reused by every later start of the same epoch. The plan gives the
> merge rule, where L0 lives, every kill point with its outcome, the crash
> harness cases, the reviewer's three probes worked on paper, the measure
> for bounded reopen time, the commit order, and the open questions with
> their defaults.
> **When:** before coding S6b, when reviewing it, and before Trim is turned
> on anywhere outside tests.
> **Sections:** 0 base and scope; 1 the rule; 2 where L0 lives; 3 kill
> points; 4 crash harness cases; 5 the three probes on paper; 6 bounded
> reopen time and when Trim may go on; 7 commits; 8 open questions.

Task m65, plan only, 2026-12-19, cloud container, on `main` at `07c1ea2`.
Read: `REVIEW-k55s6.md` rounds 1-4 with appendices B and C (branch
`origin/k55s6-review-1`); [S5 plan](Storage-core-S5-plan.md) (status,
sections 4, 6, 8, 9); [Durability](../spec/Durability.md) "Reuse of the
store" and "Journal trim"; [crash harness](Storage-crash-harness.md);
`internal/storage/{blocks,reopen,committer}.go`, `internal/apply/recover.go`,
`internal/index/{index,bolt}.go`. Decisions taken under the standing rule
(safest default, recorded) are **Q1..Q16** in section 8.

## 0. Base and scope

- **Why S6b.** S6a refuses every block that fails its sums during the redo,
  with Trim on or off. With a floor set there is no genesis to rebuild
  from, so a SIGKILL between a payload `pwrite` and its sum update during
  normal running can leave a volume that never opens again
  (`TestTrimKillMidRewriteFailsClosed`). Trim therefore stays off outside
  tests, and "reopen time stays bounded" stays open.
- **Why the three earlier rounds failed.** Each time, the merge took a
  mismatching block as "torn by the kill" while the mismatch came from a
  lost byte. Round 1: payload removed outside the store. Round 2: the
  file was cut and then extended by an earlier redo op, so its current
  length hid the cut. Round 3: L0 was in memory only, so a redo killed
  after extending a cut file handed the next start a grown length.
- **What S6b adds.** A durable per-epoch L0, a per-pass start length, a
  "discarded later" clause built from a pre-scan of the suffix, a tighter
  rule 1a, and the counter and status of round 2 (M2a-c) back again.
- **Out of scope.** Pre-image logs (A5), F3 read-back, catalog image 3.0, a
  daemon key for Trim, simulator crashes (way a). 9p and zq3 stay frozen.
  Nothing here touches production data, PVs or NFS.
- **Precondition, checked in commit 1:** the killed run applies a frame
  only after it is durable (design W2 before W4/W6). Then every payload
  change on disk comes from a frame of the suffix. If a test shows
  otherwise, that is an S5 finding and S6b stops until it is fixed.

## 1. The rule

Terms, for one object `x` during the redo of epoch P (the kept record):

- **Suffix plan.** Built by `apply` right after R5 (`boundSuffix`) from the
  selected frames after the mark. It holds the set `X` of objects whose
  payload any suffix op changes (Write, Truncate, Create, Reclaim). For
  each `x` it holds its Truncates as (op index, size) and the index of its
  last Reclaim, if any. It also holds the suffix end mark: the last selected
  frame and its chain digest.
- **L0(x).** The payload length of `x`, or `absent`, as stat'ed by the
  first pass of epoch P before that pass changes anything. Durable (section
  2). Later passes load it and never stat it again.
- **Lpass(x).** The same stat, taken by every pass at its own start, before
  the pass changes anything. In memory only, taken again by each pass.
- **cut_i(x).** The smallest size that this pass's ops before op i have
  cut `x` to. A Create counts as a cut to 0, and so does a Reclaim. With no
  such op it is infinite.
- **S_i(x).** The object's size in the redo's catalog layer just before op
  i (today's `oldSize`).
- **Kept bytes of op i in block b.** The bytes that the merge takes from
  the file and the op does not write: for a Write, the offsets of `b`
  outside the op's range and below `S_i`; for a downward Truncate, the
  offsets of the cut block in `[start(b), size)`. Offsets of `b` at or above
  `S_i` are the gap of an extending write. Their content is zeros by
  definition.
- **Discarded later.** Offset `o` of `x` is discarded later if a suffix op
  after i is a Truncate of `x` to a size of at most `o`, or a Reclaim of
  `x`. No op copies bytes between offsets, so such a byte never reaches the
  state that P+1 commits (Lemma 4).

**Merge rule (replaces S6a's blanket refusal, only when the kept record
names a floor, Q2).** When the redo reads block `b` to merge it and `b`
fails its sums:

1. If `L0(x)` is `absent`: accept only if `x` is reclaimed later in the
   suffix (then every byte of `x` is discarded later). Otherwise refuse.
2. Otherwise accept only if **every** kept byte at offset `o` is either
   discarded later, or satisfies all of (T1) `o < L0(x)`, (T2)
   `o < Lpass(x)`, (T3) `o < cut_i(x)`.
3. On acceptance the gap offsets (at or above `S_i`) are merged as zeros,
   not as the file's bytes. The kept bytes come from the file as read.
4. Every acceptance is counted per block (`RedoUnverified`), logged with
   object, block, pass and clause (T or D), and shown in `ReuseStatus` and
   the start line. The expvar counter of round 2 comes back as well.
5. Anything else is refused (`ErrIntegrity`, then `ErrReuseRefused`). With
   a floor set the start fails closed and every file is kept.

**Tightened rule 1a** (with a floor set): a missing payload is recreated
empty only if the object has no sum record **and** the suffix reclaims it
after this op. With no floor, S5's rule 1a is unchanged (Q9).

**Safety argument.** "Lost committed byte" means a byte that the journal
through the suffix end defines but P+1 does not hold, while its sum says
otherwise.

- *Lemma 1 (L0 is the length before any redo).* The bucket is written in one
  synced transaction before the first change of any pass of epoch P,
  whether to a payload or to the index (section 2). A pass that finds no
  bucket therefore knows that no redo of P has changed anything, and its
  stat is the length that the killed normal run left. Damage between
  passes is caught by T2, not by L0.
- *Lemma 2 (a normal run never shortens a file except by a suffix op).*
  `pwrite` only grows a file or overwrites bytes in it. Truncate and Reclaim
  are suffix ops, which the plan knows. An offset below `S_i` and at or
  above L0 was therefore either cut by a later suffix op (discarded later)
  or lost outside the store (refused by T1).
- *Lemma 3 (a mismatch inside every length is the kill's or is damage).*
  If every kept byte is below L0, Lpass and cut_i, the bytes are in the
  file the pass started with. A mismatch then has one of four causes. (i)
  A suffix op's `pwrite` landed but its sum did not (SIGKILL). (ii) A
  suffix op's sum landed but its `pwrite` did not: sums are synced per
  transaction (K18), payloads only at C1 (power cut). (iii) A sector of a
  suffix op's write was torn (power cut). (iv) Damage in place (bit rot,
  an outside write inside the length). Causes (i) to (iii) change only bytes
  inside some suffix op's range, and the redo rewrites those. The kept bytes
  outside them are as they were committed. Cause (iv) is the residual that
  review round 3 accepted. It is counted and shown, never silent.
- *Lemma 4 (discarded bytes do not matter).* Ops act per offset, so the
  value at `o` after a later Truncate to at most `o`, or after a Reclaim,
  does not depend on `o`'s earlier value.
- *Lemma 5 (cleanup is atomic and comes after the data).* The bucket is
  deleted in the same index transaction that writes record P+1. That
  transaction comes after C1 has synced every payload the redo changed
  (`commitIndexAfter`'s `before`). A start sees either P with its complete
  bucket, or P+1 with none.

## 2. Where L0 lives

- **Bucket.** A new index bucket `redo` in the layout. HFSIDX goes from 2.0
  to 2.1. The bolt open refuses unknown buckets (`knownBucket`), so an S6a
  binary refuses an S6b index, which fails closed (Q5). The bucket is left
  out of the set digests and of the D11 recount (`digest.go` walks
  `Layout.Buckets`, which gains a "derived, not digested" flag). The
  background pass never sees the bucket, because it does not exist while
  the store serves (Lemma 5).
- **Records.** Every value carries the index's own CRC (`checksum(bucket,
  key, value)`).
  - Key `\x00header`, value: version 1; the kept record's epoch; the
    SHA-256 of the encoded record P (`EncodeCheckpoint`); the suffix end
    mark (sequence, frame reference, chain digest); the entry count; and
    the SHA-256 of all entries sorted by key.
  - Key: object ID (16 bytes). Value: flag (`present` or `absent`) and
    length (u64, zero when absent).
- **Write order (first pass of epoch P, floor set).**
  1. R1 to R5 as today; nothing is written.
  2. Build the suffix plan; stat every `x` in `X`; this is Lpass
     (`recover.l0-scanned`).
  3. One `ix.Update` puts the header and every entry
     (`recover.l0-pages` inside, before the commit returns). bbolt syncs
     on commit (Reuse sets no `NoSync`) (`recover.l0-committed`).
  4. Read the bucket again in a new read transaction and compare it byte
     for byte (`recover.l0-reread`), as C5 does.
  5. Only now may the first redo op run. A guard in the store refuses any
     redo write (payload write, truncate, recreate, unlink, sum or catalog
     put) before the bucket is sealed for this epoch: a programming error
     fails closed.
- **Later passes of the same epoch.** Load the bucket, check it (below),
  stat for Lpass only, write nothing to the bucket (`recover.l0-reused`).
  There is no insert, no overwrite, and no partial bucket: one transaction
  writes all of it.
- **Cleanup.** The redo commit P+1 (`RecoverDone` → `flushLayer` with
  `job.redo`) adds `DeleteBucket(redo)` to the same `Update` that puts the
  layer and record P+1. The bucket is never deleted anywhere else.
- **Reader (fail closed).** With a floor set:

  | State found | Action |
  |---|---|
  | no bucket | first pass: steps 2-5 above |
  | header CRC, version, length or entry digest wrong; an entry CRC wrong | refuse: "redo L0 record corrupt" |
  | header names another epoch or record digest | refuse: "redo L0 record is stale (epoch E, kept P)" |
  | header suffix end differs from this pass's plan | refuse: "redo suffix changed between attempts" |
  | entry count or key set differs from the plan's `X` | refuse: "redo L0 record incomplete" |
  | `absent` for an `x` that the suffix does not reclaim later | refuse (rule 1, tightened 1a) |
  | bucket present while the record names no floor | refuse; with no floor this leads to the K3 rebuild |

  Every refusal keeps `index.db` and every payload as they are, and
  names its reason in the start line. No refusal deletes the bucket.

## 3. Kill points

States E1 to E5 are what a killed **normal run** (Trim on, floor set) can
leave. Points marked *new* are registered in `failpoint.StorageNames()`. The
columns: on disk after the kill; what the next start does; why no lost
committed byte can pass.

**Entry states (the killed normal run).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| E1 | `storage.payload-written` | new bytes of op j, old sums | pass 1: the block fails its sums; its kept bytes are below L0 = Lpass → accepted (T), counted | Lemma 3 (i): only j's range differs, and j is redone |
| E2 | `storage.sum-updated` | bytes and sums agree | verified merge, nothing accepted | nothing unverified |
| E3 | `storage.truncate-cut` *new*, between `f.Truncate` and `writeGroups` (down and up) | down: file shorter, the old sum of the cut block covers the full block; up: file longer, sums unchanged | down: the cut block's kept bytes `[start, size)` lie below L0 (the cut length) → (T). Up: no mismatch, because zero padding hashes the same | Lemma 3 (i); the bytes above the cut are the truncate's own effect |
| E4 | `storage.payload-unlinked` (Reclaim) | sums dropped first, then the file unlinked | earlier ops on `x`: no sums, so holes and no read; a missing file → tightened 1a (reclaimed later) → recreated | Lemma 4: everything of `x` is discarded later |
| E5 | `storage.commit-*`, `cut`, `apply-*` (existing) | as S6a | as S6a, plus E1/E3 if a rewrite was cut short | unchanged |

**Pass 1 of epoch P, before and during the L0 write.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| P1 | `recover.index-opened` … `recover.suffix-measured` | nothing written by the redo | pass 1 again | nothing changed |
| P2 | `recover.l0-scanned` *new* | the same: stats are in memory | pass 1 again, same stats | nothing changed |
| P3 | `recover.l0-pages` *new*, inside the transaction; also a power cut during the bbolt commit | bbolt keeps the old meta page: no bucket | pass 1 again | bbolt commits all or nothing; no redo change before step 5 |
| P4 | `recover.l0-committed`, `recover.l0-reread` *new* | complete bucket; files unchanged | pass 2 loads it; Lpass equals L0 | Lemma 1 |

**Between the L0 write and the first change, and the first change itself.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| F1 | `recover.l0-reread` hit, and the before-apply hit of the first suffix op | bucket; nothing else | as P4 | Lemma 1 |
| F2 | `recover.payload-recreated` *new* (tightened 1a) | bucket says `absent`; an empty file exists | pass 2: `absent` and reclaimed later → content of `x` discarded; recreation is not needed again | rule 1, Lemma 4 |
| F3 | `storage.object-payload` during a redo Create (reset to 0, sums dropped) | file at 0, no sums | pass 2: the Create resets again; cut_i = 0 afterwards | every byte of `x` comes from this pass; no read verifies against stale sums |
| F4 | `storage.payload-written` during the redo | pass 1's bytes for op i, old sums | pass 2: mismatch; kept bytes below min(L0, Lpass) → (T) | Lemma 3 (i) |
| F5 | `storage.sum-updated` during the redo | consistent | no mismatch | - |

**Repeated passes of the same epoch.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| R1 | `recover.redo-write` at the first, a middle and the last op, pass 1 | bucket; some ops redone | pass 2 starts from the mark again with the stored L0 | the bucket is never rewritten (Q3); Lpass is fresh |
| R2 | the same in pass 2, then pass 3 completes (`redo3` arm) | the same | pass 3, the same L0 | as R1; this pins "never stat L0 again" |
| R3 | a redo Write extends `x`, then a kill (the shape of CutExtendedKilledRedo, **without** damage) | file longer than L0 | pass 2: Lpass > L0. Kept bytes below `S_i` and at or above L0 occur only if the content was longer than the file at L0, which Lemma 2 makes a later suffix cut (D) or a loss | Lemma 2; T1 uses the durable L0, not the grown length |
| R4 | `recover.torn-merged` *new*, after an acceptance and before its `pwrite` | as before the op | the next pass decides again, the same way | the decision depends only on durable L0, Lpass and the plan |
| R5 | a redo Write into a gap past `S_i`, killed after its `pwrite` | gap bytes on disk | pass 2 merges the gap as zeros (rule 3) | the gap is zeros by definition |

**Around Truncate (up or down) in the redo.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| T1 | `storage.truncate-cut` in pass 1, down to size s (op k) | file at s, below L0; old sums | pass 2, ops i < k: kept bytes at or above s lie past Lpass, but op k cuts to s later → (D). At op k: the cut block's kept bytes lie below s ≤ L0, Lpass → (T) | Lemma 4 for `o ≥ s`; Lemma 3 for `o < s` |
| T2 | `storage.truncate-cut` in pass 1, up | file longer; no new sums | no mismatch | zero padding |
| T3 | `storage.sum-updated` after the truncate's `writeGroups` (pass 1) | sums above s dropped | pass 2, ops i < k: holes, so no read; op k cuts again | holes read as zeros, and op k discards them |
| T4 | a later op of pass 2 merges at `o ≥ s` after op k | - | cut_i ≤ s, so T3 fails: refuse unless (D) | a mismatch there cannot come from a kill: this pass dropped those sums |

**Around Reclaim and recreation (rule 1a).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| C1 | pass 1 Reclaim: after the sums are dropped, before the unlink | file present, no sums | earlier ops: holes, no read; the Reclaim redone | Lemma 4 |
| C2 | `storage.payload-unlinked` in pass 1 | file gone, L0 `present` | pass 2: missing and no sums and reclaimed later → recreate (F2); Lpass `absent` | Lemma 4 |
| C3 | the payload is missing **with** sums, or **without** a later Reclaim | - | refuse | round 1 BLOCKING 1; the round-4 note on all-zero objects is now refused at start |

**Around the redo commit P+1.**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| K1 | `storage.commit-flushed` in the redo commit (C1 fsync done) | bucket; record P; payloads synced | pass again, with the stored L0 | nothing committed |
| K2 | `storage.commit-pages` in the redo commit (layer, record P+1 and the bucket deletion staged) | as K1 | as K1 | bbolt all or nothing |
| K3 | `storage.commit-meta`, `storage.commit-reread`, `recover.redo-committed`, `recover.serving` | record P+1, no bucket | start of epoch P+1: its suffix is empty or new; a fresh bucket only if it has payload changes | Lemma 5 |
| K4 | the first normal commit P+2 and its T2 (`storage.trim-*`, recover arm) | as S6 | as S6 (I7: no T2 for P+1) | unchanged |
| K5 | a kill mid-rewrite after serving at P+1 | E1-E4 for epoch P+1 | pass 1 of P+1 writes its own bucket | the epoch is bound in the header |

**Damage (must refuse, every file kept).** D1: payload cut before pass 1
(CutThenExtended). D2: payload removed (LostPayloadRedo,
RemovedThenExtended). D3: payload cut between pass 1 and pass 2 (T2 sees
Lpass below the kept bytes). D4: bucket corrupt, stale, incomplete, for
another suffix end, or present with no floor (reader table). D5: bit rot
inside every length: accepted and counted (Lemma 3 iv); this is the residual,
stated and not hidden.

Out of the crash model, stated as a residual risk: a synced bbolt
transaction that vanishes while later payload writes survive. Both live in
one data root (one ZFS dataset), so a rollback takes both back together.

## 4. Crash harness cases

The observer's condition: every case below exists and passes **before**
any code review of S6b. Cases use the S6 settings (16 KiB segments; Trim
cut at apply 97 of 120, so a floor is set). The verdict gains
`wantRefused` for planted damage only. `TestVerdict` pins that no
SIGKILL-only case may refuse.

New arms:

- `redo2`: child 1 runs the workload with Trim on and is killed at
  `storage.payload-written` (hits 4 and 31, seed 3, which leave a torn
  block; today `TestTrimKillMidRewriteFailsClosed`). Child 2 reuses the
  workspace and is killed at the case's point in its redo. The parent then
  reopens: the volume must open and match the model; `afterReopen` as usual.
- `redo3`: like `redo2`, then child 3 is killed at `recover.redo-write`
  (the last hit), then the parent reopens.
- `plant`: after a child's kill the parent changes the workspace (cut or
  remove a payload, flip a CRC, rewrite the header) and requires a
  refusal, an unchanged `index.db` and payload set, and the reason in the
  start line.

| Kill point | Case name | Expected |
|---|---|---|
| E1 | `payload-written#4/live/trim`, `#31` | opens; `RedoUnverified` ≥ 1; model holds |
| E3 | `truncate-cut#1/live/trim`, `#3` (down), `truncate-cut#2/live/trim/up` | opens |
| E4 | `payload-unlinked#1/reap/trim` | opens; the reclaim applied once |
| P1 | `suffix-measured#1/redo2` | opens |
| P2 | `l0-scanned#1/redo2` | opens; no bucket after child 2 |
| P3 | `l0-pages#1/redo2` | opens; no bucket after child 2 |
| P4 | `l0-committed#1/redo2`, `l0-reread#1/redo2` | opens; the bucket after child 2 equals the one the parent's pass loads |
| F2 | `payload-recreated#1/redo2` (reap workload) | opens |
| F3 | `object-payload#1/redo2` | opens |
| F4 | `payload-written#1/redo2`, `#2` | opens; counted |
| R1 | `redo-write#1/redo2`, `#mid`, `#last` | opens; the loaded bucket equals child 2's, byte for byte |
| R2 | `redo-write#last/redo3`, `l0-reused#1/redo3` | opens; the bucket was written once (header unchanged) |
| R3 | `redo-write#1/redo2/extend` (workload: the suffix extends a file before a merge) | opens; L0 < Lpass seen |
| R4 | `torn-merged#1/redo2` | opens; the same count in the parent |
| T1 | `truncate-cut#1/redo2` (suffix: write, truncate down, write) | opens; clause D seen |
| T3 | `sum-updated#k/redo2/truncate` | opens |
| C1, C2 | `payload-unlinked#1/redo2` (reap) | opens |
| K1 | `commit-flushed#1/redo2` | opens; the bucket is still present |
| K2 | `commit-pages#1/redo2` | opens; the bucket is still present |
| K3 | `commit-meta#1/redo2`, `redo-committed#1/redo2`, `serving#1/redo2` | opens; no bucket; epoch P+1 |
| K4 | `trim-before-unlink#1/recover/trim` (existing) | opens |
| K5 | `payload-written#4/redo2/again` (kill after serving at P+1) | opens; a new header names P+1 |
| D1 | `plant/cut-then-extended` | refused |
| D2 | `plant/removed`, `plant/removed-then-extended` | refused |
| D3 | `plant/cut-between-passes` (after a `redo2` kill) | refused |
| D4 | `plant/l0-crc`, `l0-stale-epoch`, `l0-suffix-end`, `l0-missing-entry`, `l0-extra-entry`, `l0-absent-not-reclaimed`, `l0-without-floor` | refused |

Also needed:

- Mutants that must die, run like round 2's: M-a: L0 taken again at every
  pass. M-b: T2 dropped (Lpass not checked). M-c: the gap merged from the
  file instead of zeros. M-d: clause D for an *earlier* cut. M-e: tightened
  1a without the "reclaimed later" check. M-f: the bucket deleted in a
  transaction of its own before P+1. M-g: a redo write allowed before the
  seal. M-h: the bucket rewritten by pass 2. M-i: the header epoch not
  compared. M-j: the acceptance not counted (and M2a-c for the status, log
  and expvar).
- `TestCrashSeedsReuse` draws the new points too; every third seed runs
  with Trim on and a `redo2` second kill.
- In-process tests in `internal/storage`, because SIGKILL cannot make
  states (ii) and (iii) of Lemma 3: plant a durable sum ahead of the payload
  bytes (a power-cut lost `pwrite`), and a half-written block inside an op's
  range. Both must open. The simulator (way a) is still not built. `o55`
  covers this on ZFS.

## 5. The three probes on paper

Setup in all three (appendices B and C): `x` holds 2×4096 bytes of `A`
under checkpoint P. The suffix is w1 (10 `C` at 3×4096) and w2 (10 `B` at
2×4096−10). The killed normal run applied w1, so the file was 12298 bytes
before any damage. A floor is set. The plan: `X = {x}`; no Truncate, no Reclaim.

- **RemovedThenExtended** (payload removed outside the store; its sums remain):
  pass 1 stats `absent`, so L0 = `absent`. w1 finds the payload missing; the
  object has sums, and the suffix does not reclaim it → refused
  (tightened 1a). Even with 1a off: L0 is `absent`, `x` is not reclaimed
  later → rule 1 refuses at w2. **Refused** both ways.
- **CutThenExtended** (cut to 4106 before pass 1): L0 = Lpass = 4106. w1
  covers its own block, so nothing is read, and the file grows to 12298. w2
  merges block 1: its kept bytes are 4096..8181, all below `S_i` = 12298.
  Offsets 4106..8181 are at or above L0, so T1 fails. No later Truncate or
  Reclaim, so D fails too. **Refused**.
- **CutExtendedKilledRedo** (pass 1 applies w1, killed; pass 2): pass 1 has
  written L0 = 4106 durably before w1. Pass 2 loads L0 = 4106 and stats
  Lpass = 12298. Redoing w1 again reads nothing. w2: T1 fails at 4106..8181
  (the durable L0, not 12298), and D fails. **Refused**. Round 3's code
  took 12298.
- **Same probe, cut between the passes** (D3): L0 = 12298 (pass 1 saw the
  whole file), then the cut to 4106, then pass 2: Lpass = 4106. T2 fails
  at 4106..8181, though T1 holds. **Refused**.
- **The legitimate twin** (no cut; pass 1 killed between w2's `pwrite` and
  its sum): L0 = Lpass = 12298, kept bytes 4096..8181, all below
  both, so T holds. **Accepted, counted 1**, and the bytes are the
  committed `A`s.

## 6. Bounded reopen time, and when Trim may go on

**What "bounded" means.** Every start after any kill of section 3 opens
(no fail-closed for a legitimate kill). Its work is bounded independently
of history N:

- frames read and verified ≤ the window bound of S5 plan 9
  (`ceil(5×2I/f) + ceil((I/2)/f)`);
- frames redone ≤ the R5 bound (40,960 frames, ten intervals);
- L0 cost per pass: stats ≤ |X| ≤ suffix frames, plus one synced
  transaction of ≤ |X| × 30 bytes on pass 1 and none later;
- reads verified by the merge ≤ two blocks per redone op.

**Measured by:**

1. `TestRestartBoundedByHistory` (S5 plan 9; today
   `TestTrimBoundsJournalAndRestart`), extended. At N = 4,000 and 64,000
   one-byte commits, each round ends with a SIGKILL at
   `storage.payload-written`, not a clean stop. It asserts: every reopen
   opens; frames verified and redone stay under the fixed bounds; work
   counters at 64,000 are at most twice those at 4,000 plus a constant; L0
   entries ≤ the suffix objects; exactly one L0 sync on pass 1 and none on
   later passes. Wall time is reported, not asserted.
2. `TestRepeatedRedoBounded`: the same volume killed in its redo k = 1, 2,
   5 times in a row, then opened. The work per pass is the same within a
   constant, and the bucket is written once.
3. The numbers go into `Performance.md` next to the S6 rows. `o55` repeats
   them on ZFS at canary size.

**When Trim may be turned on outside tests.** All of these must hold (Q15):

1. S6b is merged after its own durability review (PASS), with every case
   in section 4 passing before that review.
2. Measurements 1 and 2 hold.
3. `o55` (S7: power cut on FreeBSD/ZFS during writes, truncates, commits,
   trims and **during the redo**, many rounds) has passed. A nonzero
   `RedoUnverified` in o55 is not a failure by itself; o55's model check of
   every byte decides.
4. Then only on disposable lab and canary volumes (AGENTS.md), through
   `nfsdev.OpenTrimming` or a daemon key added by its own task. Never on
   production.

Until then `types.go`, `OpenTrimming`'s help and Durability.md keep
saying "not for use outside tests".

## 7. Commits, in order

Each commit is red first (the named test fails on the commit before it,
recorded in the message) and changes nothing while no record names a floor.
Trim stays off by default throughout.

1. **Precondition and layout.** A test pins "apply after durable" (section
   0), red only if it is false. Index layout 2.1 with the `redo` bucket,
   kept out of digests and the recount. Red: `TestLayoutRedoBucket` (an S6a
   open refuses the bucket; S6b opens it; the digest ignores it).
2. **L0 codec and reader.** Header and entry encoding, and the reader table
   of section 2 as pure functions. Red: `TestRedoL0Reader` (one case per
   row, including every refusal).
3. **Suffix plan.** `apply` builds the plan after R5; `storage.BeginRedo`
   takes it. Red: `TestSuffixPlan` (X, truncates, reclaims, end mark).
4. **Durable L0, no exception yet.** The write order of section 2, the
   seal guard, cleanup in the P+1 transaction, the points `l0-scanned`,
   `l0-pages`, `l0-committed`, `l0-reread` and `l0-reused`, and their
   harness cases P1-P4 and K1-K3 (the coverage rule demands them in the
   same commit). These cases use a workload without a torn block, because
   the exception is not in yet. Red: `TestRedoL0WrittenOnceAndDropped`,
   and mutants M-f, M-g, M-h die.
5. **Tightened 1a.** `payload-recreated`, F2, C1-C3, D2. Red:
   `TestRecreateNeedsALaterReclaim` (an all-zero object with its payload
   lost now refuses at start).
6. **The merge rule.** Rule 1-5 of section 1 with T1-T3, D, gap zeros and
   the counter, status, log and expvar. `storage.truncate-cut` and
   `recover.torn-merged` are registered. `TestTrimKillMidRewriteFailsClosed`
   becomes `TestTrimKillMidRewriteReopens`. Red: that test, and
   `TestRedoMergeRule` (the legitimate twin of section 5, T1-T4 and the
   planted states ii and iii). The three probes in
   `TestRedoRefusesALossAnEarlierRedoHides` stay as they are and must stay
   green (refused). Mutants M-a to M-e, M-i and M-j die.
7. **Harness arms and cases.** `redo2`, `redo3` and `plant`, every row of
   section 4, the verdict's `wantRefused`, the seeds. Red: the coverage
   rule fails until each new point has its case.
8. **Measurement.** Section 6, items 1 and 2, with the numbers.
9. **Docs.** Durability.md "Journal trim": replace "Consequence (S6a)"
   with the S6b rule and residual. The S5 plan's status. The crash harness's
   "Storage step S6b cases" section and its coverage table. The help text
   of `types.go` and `OpenTrimming`. The trust table row "payload blocks"
   of S5 plan 6.2.

Commits 4-7 may be squashed for review, but case and code arrive together.
The review is not asked for until commit 7 is green (the observer's
condition).

## 8. Open questions and the defaults taken

- **Q1 Where L0 lives.** An index bucket, not a separate file: one
  durability mechanism, a CRC per record, all-or-nothing writes, and
  cleanup atomic with P+1.
- **Q2 Gate.** The exception applies only when the kept record names a
  floor (genesis gone), whatever the switch says. With no floor, S6a's
  refusal plus the K3 rebuild is safer and is kept.
- **Q3 One transaction for all objects, up front.** Not lazily per object:
  a pass reads either a complete bucket or none, and the cost is one sync.
- **Q4 A missing entry** in a present bucket means corrupt: refuse.
- **Q5 A bucket from another epoch** (for example after a downgrade and
  upgrade) means stale: refuse, never deleted automatically. The S6a binary
  refuses the 2.1 layout anyway.
- **Q6 Clause D** counts only later Truncate and Reclaim, not later
  overwrites. That is the smallest set that lets T1 (section 3) open.
- **Q7 An `absent` L0** needs a later Reclaim; otherwise refuse.
- **Q8 Gap bytes** are merged as zeros only on the exception path. The
  verified path keeps S5's file-length merge.
- **Q9 Tightened 1a** applies only with a floor set; the Trim-off path is
  unchanged.
- **Q10 No payload identity** (inode or birth time) in L0. Damage inside
  every length is residual (iv), counted.
- **Q11 No early "Lpass below every legitimate minimum" check.** T2 already
  refuses where it matters, and an early check risks refusing a
  legitimate state.
- **Q12 Power-cut states** (Lemma 3 ii, iii) are covered by in-process
  plants and by `o55`. The simulator (way a) is not built in S6b.
- **Q13 No daemon key.** Turning Trim on stays a test and `OpenTrimming`
  matter until section 6's conditions hold.
- **Q14 RedoUnverified** counts per start, not across passes, and every
  acceptance is logged by object and block.
- **Q15 Trim outside tests** only under all four conditions of section 6.
- **Q16 Accepted residual.** Bit rot or an outside write inside every
  length, in a kept byte of a block that a suffix op partly rewrites, is
  merged and counted. Closing it needs pre-image records (A5), which is out
  of scope.

No question here needs Paul: each has its default, and the reviewer of S6b
checks them.

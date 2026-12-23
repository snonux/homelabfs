# Storage core step S6b: torn-block exception with a durable L0 (m65), part 3 of 3: Probes, bounded reopen time, commits, open questions

> **What:** part 3 of 3 of
> [Storage core step S6b: torn-block exception with a durable L0 (m65)](../Storage-core-S6b-plan.md),
> lines 613-810 of the old single file, moved unchanged except rebased links
> (task v55); section 9 added by the implementation (commit 9). **When:** for
> the reviewer's probes on paper, the reopen-time bound and when Trim may go
> on, the commit order, Q1-Q21 and the implementation's decisions.
> **Sections:** 5. The probes on paper; 6. Bounded reopen time, and when Trim
> may go on; 7. Commits, in order; 8. Open questions and the defaults taken;
> 9. Implementation decisions. This summary is not normative; the text below
> decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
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

## 9. Implementation decisions

Taken while implementing (branch `claude/m65-s6b-impl`, commits 1-9,
2026-12-19) under the standing rule: the safest default, recorded here and
in the commit that took it.

- **F2 delegated (commit 6).** `recover.payload-recreated` is not reachable
  by a killed run: the service commits the record that covers a write
  before it reclaims the object, so no suffix holds a Write and its
  object's Reclaim (a probe of 30 seeds and a reap tail, with and without
  SlowCommit, found none). F2 is the in-process
  `storage.TestRecreateCutThenReopened` (the start cut at the point, the
  next pass opens), with `TestRecreateNeedsALaterReclaim`; the coverage
  table lists the point as delegated.
- **truncate-cut (commit 7a).** The redo of a downward Truncate chooses its
  branch by max(file length, S_i), reads the cut block up to the file's own
  length (zero padded), and keeps `[start, size)` of it under the merge
  rule. Choosing by the file length alone took the extend branch and kept a
  stale sum (case `truncate-cut#1/live`).
- **The report names every pass (7b).** `RedoUnverified` and the start
  line list the acceptance records of all passes of the epoch, loaded from
  the bucket at a later pass, not only this pass's (rule 4; the T1 "D"
  check found the gap).
- **Held cases (7b).** `storage.layer-dropped` cannot be held while a later
  apply's sums wait: apply holds the store lock from its overlay through
  the sums, and the layer is dropped under that lock. The held arm covers
  commit-pages, commit-meta, commit-reread and commit-floor-chosen (and
  commit-meta for held-truncate); layer-dropped keeps its plain kill
  cases (`layer-dropped#1/live/reuse/trim`, `#1/redo2`), so
  `layer-dropped#1/held` and `#1/held-truncate` of section 4 are not
  cases.
- **R3 at the last redo write (7b).** Case R3 kills at
  `recover.redo-write#last` on the extend tail, whose last redone op is
  the Truncate up of interest, rather than at a fixed hit number.
- **K5 epochs (7b).** The second workload commits more records, so K5
  checks the header epoch against the kept record's epoch (equal, and
  above Meta `redo-unverified`'s), not against Meta's.
- **removed-then-extended is residual (7c).** A payload removed outside the
  store and then extended past L0 before pass 1 leaves kept bytes below
  every length that the redo cannot tell from a torn block; the plant
  requires it accepted and recorded (Lemma 3 iv), not refused.
- **l0-without-floor (7c).** A `redo` bucket on a record that names no
  floor refuses the reuse ("names no floor"); with no floor nothing was
  trimmed, so the start falls back to a rebuild in a new workspace and the
  kept workspace is unchanged.
- **simSource (7c).** The J2/J3 fixture leaves only the last, in-flight
  frame unsynced; leaving more made `before-j0` depend on scheduling under
  load. Its simulated root reports this process's uid (`ownedSim`), as the
  service's root admission requires, so it also runs as non-root.
- **Measurement (8).** A cut pass is a start failed by a returned error at
  the point (in process), so its counters can be read; the kill outcomes
  are the section 4 cases. Under `-race` the large N is 16,000.
- **Finding (8), an S6 gap, not the redo's.** With Trim on, the service's
  operation-ID set (`newUUID`) keeps IDs the window does not drop, so a
  long trimmed run reaches `NO_SPACE` at its ID budget (about 13,000
  one-byte writes with default limits). Not fixed in m65 but by q65
  ([rule](../../spec/Durability/03-reuse-trim-performance.md#operation-ids-under-trim-task-q65-2026-12-22));
  the measurement raises `Limits.Handles` and the operation limit
  ([Performance](../../Performance.md)).
- **K4 and T3 (code review round 1).** K4's named case did not exist, and
  T3's was killed at the write's `sum-updated`, before the Truncate. K4 is
  now two `redo2/serve` cases: the second child runs the rest of the script
  after P+1. P+1 keeps P's floor and next_floor, so P+2 trims only if P's
  next_floor is above its floor; the entry (`tailInterval`, 95th apply)
  leaves such a P and `floorDue` checks it. T3 is `redo-write#last` on the
  truncate tail. No product change was needed.
- **Telling the bucket's keys apart (code review round 2).** An L0 entry's
  key is a raw random allocation, so one in 256 starts with `\x01` like an
  acceptance key. `lastRedoValue` told them apart by the prefix alone and
  counted such entries in Meta `redo-unverified`: a false report, not
  damage. The key's length decides (16 or 25 bytes), as `loadRedo` always
  did (`TestLastRedoCountsAcceptancesOnly`). `redo` is the only bucket S6b
  scans whose keys are of mixed kinds; the format is unchanged. A
  volume whose redo commit was made before 97e4f2a1 may show a total that is
  too high in `redo-unverified` until its next redo commit; nothing reads
  the value but the report.
- **Growth in the redo (task db5; code review round 3, B2).** The rule of
  part 1, "Growth and cut in the redo", replaces the branch by max(file
  length, S_i) of commit 7a in a floored redo. It is a change of the merge
  rule's preconditions and needs its own durability review before m65
  merges. The review's scratch condition (cut also when size equals the
  file's length) fixes the reported sequence only: it leaves the one-kill
  case, the power-cut cases and the Write past the end.
- **Mutant M-a (task db5).** `TestRedoUsesTheDurableL0` used a byte damaged
  in the gap of a redone Write, which the redo now repairs. It now builds
  section 5's CutExtendedKilledRedo, where bytes are really lost
  (`TestRedoGapWriteRepairsItsGap` keeps the old state).
  M-c (the gap merged from the file) now dies by
  `TestRedoMergeDropsBytesAboveTheSize`: a write past the end resets its gap
  before the merge, so rule 3 decides only bytes above the size elsewhere.
- **Entries in lockstep (task db5).** A redo entry's suffix, floor and L0
  kinds no longer depend on the committer's speed, and no entry is retried
  ([crash harness](../Storage-crash-harness.md), Lockstep).

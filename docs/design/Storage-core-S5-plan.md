# Storage core step S5: journal trim plan (k55)

> **What:** the plan for task `k55`, single-node journal trim, phase 1: read
> and plan, no code. The design (`Storage-core.md`) splits `k55` into two
> steps: **S5** (part 1) reuses the checkpointed store across a restart, and
> **S6** (part 2) trims the journal behind it. This plan covers both, in two
> merges, each behind its own switch (off by default) and with its own
> durability review. It lists what `checkpoint`, `retention` and `journal`
> already provide, the one floor mechanism that `105`/`8r3` extend with a
> replica condition, the crash points for the a65 harness, what a restart
> trusts, the rollback, the measurement and the open questions with defaults.
> The status paragraph below says what part 1 built and what it did not.
> **When:** before coding S5 or S6, when reviewing either, and before `105`
> or `8r3` touch the trim. The design text decides; this plan only orders it.
> **Sections:** 0 base and scope; 1 inventory; 2 the one trim mechanism;
> 3 S5 change list; 4 S6 change list; 5 commit order; 6 durability: trust,
> verification, crash points; 7 segment rotation and b65; 8 switches, gate,
> rollback; 9 measurement; 10 open questions and defaults.

**Status (2026-12-18, k55 part 1, branch `claude/worker-card-task-bizmtd`):**
S5 is partly built, behind `storage.Config.Reuse` (off). Built: A1 (chain
digest), A2 (journal mark, switch; no daemon key yet, K17), C1 and C2 in
line in the committer, A7 (R1-R5, R7 without pre-images, R8, the K3
fall back, K10 in nfsdev), and A8 for these (crash points, `recover` arm,
mutants). Not built: the flusher as its own goroutine with F3 read-back,
pre-image logs (A5, I3a, R6, R7 c/d), C7, C8, soft back-pressure, the
index model crash mode (A3), the downgrade test, and acceptance 8.2-8.12
with reuse on. Without pre-images, a block a lost interval changed in
part refuses the reuse; the volume is then rebuilt from genesis. Reopen
after 2,000 one-byte writes on the test container: 3.28 s with reuse off,
2.72 s with it on. Most of the rest is three complete journal reads,
bounded at S6. See section 10 (K17-K20).

**Status S6 (2026-12-18, k55 part 2, branch `claude/worker-card-task-hoikec`,
on part 1):** built behind `storage.Config.Trim` (off, needs `Reuse`): B1
(floor chooser, C3, D4 trailing floor), B2 (T2 after C5 in the committer,
`segment.TrimClosed`, the three `storage.trim-*` crash points with harness
cases), B3 (anchored open at floor or `next_floor`, leftovers skipped, stale
index fails closed), B4 (history, selection and operation IDs from the
anchor), B5 (receipt window), B6 (8 MiB segments, 512 MiB window, K9
refusals), B7 (`nfsdev.OpenTrimming`; no daemon key, like K17), B8 (lost
commit, stale index, bounded growth: 12 rounds keep 1-2 journal files and
read at most 18 frames per start, while S5 alone grows to 41 files and
refuses writes from round 10). Found and fixed on the way: the S5 redo
refused a payload ahead of the record (masked by the K3 fall back); it now
verifies with the file's own length, and a missing payload is recreated
empty only for an object without sums (rule 1a). Review k55s6 rounds 1-2
(BLOCKED) are addressed: tests pin the sync after each trim unlink, no T2
after a failed commit, the 6.1 duplicate refusal for all eight kinds, and
every 6.2 row names its code and a test. Round 3 (BLOCKED: the torn-block
bound L0 lived only in memory, probe CutExtendedKilledRedo) led to a
split: this branch is **S6a**, without the torn-block merge. Redo never
merges unverified bytes, with Trim on or off; the three probes are tests
that require a refusal. **Consequence:** with Trim on, a kill in the
middle of a rewrite can leave a volume that refuses to open (no genesis
to rebuild from; `TestTrimKillMidRewriteFailsClosed`). Trim must not be
turned on outside tests until **S6b** (the torn-block exception with a
durable L0, its own task with a plan first) is merged. The requirement
that reopen time stays bounded stays open until S6b. **S6b (task m65,
2026-12-19, branch `claude/m65-s6b-impl`):** implemented per its
[plan](Storage-core-S6b-plan.md), Trim still off by default; with a floor
set the redo merges a torn block under the S6b rule, records it, and the
volume reopens (`TestTrimKillMidRewriteReopens`); reopen work is measured
bounded (`TestRestartBoundedByHistory`). Trim may go on outside tests only
after o55 (S7) passes (Durability.md "Journal trim"). Not built: catalog image 3.0 (Export refuses below a receipt floor), a
frame-count window limit, trimming of allocations (reservation files: vb5),
a daemon key.

Task k55, plan only, 2026-12-18, cloud container (`uname -n`: `vm`), on
`main` at `611ec1c` (S4a and S4b complete). Read: `docs/design/Storage-core.md`
sections 1, 3, 4.1, 5.1-5.7, 6, 6.1, 8, 9, 10, 11; the summary, 4.4 and 8 of
`Storage-core-S4-plan.md`; `docs/design/Storage-crash-harness.md` on branch
`origin/claude/worker-card-task-11m1hx` (a65, under review);
`docs/Performance.md` "After storage step S4"; `internal/checkpoint`,
`internal/retention`, `internal/journal/segment`, `internal/index`,
`internal/storage/committer.go`, `internal/apply/replay.go`,
`internal/fsservice/{service,commit_tail,journal_index}.go`.

Decisions taken here under the standing rule (safest default, record it) are
marked **K1..K16** and listed in section 10.

## 0. Base and scope

- **Numbering (K1).** The task card calls the trim "S5". The design numbers
  it differently, and the design decides: **S5 = reuse the store** (flusher,
  committer C1-C8, pre-image logs, recovery R1-R9, restart trusts the index;
  no trim), **S6 = trim** (T1-T2, anchored open, receipt window, history
  from the anchor). Both are `k55`. This file is "the S5 plan" for both,
  because the trim cannot be built without S5: a trim deletes the only
  other copy of the data (design V3), so the store must first be trusted
  across a restart, one step earlier (design 9, "Why this order").
- **Prerequisite (hard): `b65`** (a65 findings F1, F2: a crash inside a
  segment rotation refuses the reopen). No S5 code is written before `b65`
  is merged. See section 7.
- **Prerequisite: the a65 harness** (`internal/storage/storagecrash`) on
  `main`. S5 adds its points to the harness's registry; the coverage rule
  then forces a case for each.
- **Gate:** both switches stay off by default until `o55` (S7, power cut on
  FreeBSD/ZFS in the lab) has passed (design 5.7, 8.11). Coding and merging
  S5 and S6 does not wait for `o55`; switching them on does.
- Out of scope: replica floor, checkpoint transfer, E6 digests (`105`,
  `8r3`, design D10); removal of `internal/checkpoint` v1 (`p55`, D8);
  removal of 9p (`d55`).

## 1. Inventory: what exists today

| Package | What it provides | Usable for k55? |
|---|---|---|
| `internal/index` | bbolt behind `Index` (`bolt.go`), model `index.Model`, record buckets, set digests, checkpoint record v1 (`checkpoint.go:48`): `Epoch`, marks `Through`, `Floor`, `NextFloor` (frame + history digest + prefix digest + slots), `Applied`, totals, `Clean`, digests, `LastPass`, CRC32C. bbolt opens with `NoSync` (`bolt.go:47`), a derived cache. | **Yes, the core.** The record already has every field S5 and S6 need; at S4 the marks are written as none and nothing trusts the record. |
| `internal/storage` | Interval layer, cut, committer goroutine: C4 (one `Update`), C5 (reread and compare), C6 (drop layer) (`committer.go`); comment: "C1-C3 and C7-C9 are S5's and S6's". Block checksums (`sum`), verify on read, background pass (`pass.go`). Committer test hooks `cut`, `commit-pages`, `commit-meta`, `commit-reread`, `layer-dropped`, `hard-limit-wait` (`committer.go`). Note: the failpoint registry (`failpoint.StorageNames()`), the apply points and `index-reset`, `index-keep` are **a65 (under review; merges before S5 code)**, not on `main`. | **Yes.** S5 adds C1-C3, C7, C8 and the flusher around the existing C4-C6; S6 adds C9. |
| `internal/journal/segment` | v1 segments; `Recovery.PreviousSeal` anchors a retained suffix (`types.go:64`, checked at `recovery.go:222`); rotation in `Append` (`writer.go:116`-`:129`: seal, create, OPEN); `Cursor` for the verified tail (f55); `VerifyCheckpointSource`. | **Yes:** the anchored open (R2) exists in `segment`; `fsservice` refuses it today (`service.go:664`). |
| `internal/checkpoint` | v1 baseline `Publish`, `Recover`, `Trim` (`checkpoint.go:208`): durable boundary file first, then unlink covered sealed segments oldest first, a directory sync after each, a crash hook per step. No importer outside its tests. | **Order only.** Its baseline copies all data and keeps every frame (design 1); retired by `p55` (D8). S6 copies the unlink order, not the package (K5). |
| `internal/retention` | `Calculate`: pure floor per origin stream = minimum over eleven categories (replicas via `delivery.Derive`, pins, holds); unknown blocks. `Trim` (RC20, `trim.go:154`): leased unlink of **normal3 origin** streams (`s%020d.hfsn` files, reclaim intents). | **Shape only.** Neither touches the v1 stream `fsservice` writes. Its "minimum over holders, unknown blocks" shape is what C3 uses (section 2); its replica derivation is what `105`/`8r3` plug in. |
| `internal/apply` | `history` keeps **every entry since genesis** plus a prefix digest per entry (`replay.go:106`); the history digest is one running SHA-256 (`replay.go:223`), not the D5 chain; sequence must equal index + 1 (`replay.go:236`); `prior()` looks back in that history (`operation.go:108`). | **Changed by S5 (chain) and S6 (window).** |
| `internal/fsservice` | Start: `discover` reads the whole journal, `Replay` from genesis into a new workspace, `rebuildTail` (`commit_tail.go`). f55 tail per commit. `journalIndex`: 64 bytes per frame since genesis, capped at 4 MiB (`journal_index.go`). | **Changed:** start path (S5), anchor and window (S6). |

What grows today and which step bounds it:

| Grows with history | Today | After S5 (reuse on) | After S6 (trim on) |
|---|---|---|---|
| journal on disk | all frames | all frames | at most 168 MiB with defaults (design 5.5) |
| restart: apply work | replay from genesis | redo of at most 3 intervals (5 after a lost commit) | same |
| restart: journal verification (f55 complete read) | from genesis | **still from genesis** (R2 with floor none) | from the anchor |
| memory: `apply.history`, selection, `journalIndex` | all frames | all frames | the retained window |
| receipts `op`/`opid` | all | all | the window (D3) |

So S5 alone bounds the restart's apply work, not its total time: the f55
verification still reads every frame. Bounded restart time, journal size and
memory are the **S6** acceptance (design 9, "Turns on").

## 2. The one trim mechanism (and how 105 and 8r3 extend it)

The design has one checkpoint mechanism, the bbolt commit of an interval,
and one trim, T1-T2 inside the committer (design 3 item 5, 5.5). The code must
make "add a replica condition" a matter of adding one **holder**, never a
second trim. Shape (K4):

```
// package storage (or a small internal/trimfloor, pure, no I/O)
type FloorHolder interface {
    // Name for refusals and metrics.
    Name() string
    // Keep returns the oldest journal frame this holder still needs,
    // or Unknown. Unknown blocks every raise of the floor.
    Keep(ctx, candidate index.Mark) (Need, error)
}
type Need struct{ Unknown, None bool; From record.FrameRef }

func ChooseFloor(old, next index.Mark, holders []FloorHolder) (index.Mark, []Blocked)
```

- **C3** calls `ChooseFloor(record K-1 .Floor, record K-1 .NextFloor,
  holders)`: the floor becomes `next_floor` only if **every** holder answers
  `None` or a `From` above it; otherwise it stays (design 5.5: "exactly that
  SEAL, or leave it"). Any `Unknown` or error leaves it and reports why.
- **T1** is C4 committing record K+1 with the chosen floor and the new
  `next_floor` (last SEAL at or below the cut before). **T2** is the only
  code that unlinks a segment, in one place, after C8.
- **k55 registers one holder:** `preparedHolder`, the unresolved PREPARED
  frames in the retained journal (design 5.5, "single-node input today").
  A position it cannot resolve answers `Unknown`.
- **`105`/`8r3` register a `replicaHolder`** (for example an adapter over
  `retention.Calculate`'s replica part: a replica whose lag is unknown
  answers `Unknown`). They add nothing to T1, T2, R2 or the record. They
  also own D3 for replicas (design 6.1) and the catch-up transfer.
- Holders are evaluated **off the worker**, in C3, against values the
  worker publishes at the cut (as the record), so a holder never stalls a
  write (acceptance 8.2: "trim: nothing").

Test that pins this (S6, B1): a table of holder answers (none, above, at,
below, unknown, error, mixed) against `ChooseFloor`; and a structural test
that `segment` unlinks in production code happen only in the T2 function
(a grep test over non-test files, as the coverage rules elsewhere).

## 3. S5 change list (part 1: reuse; no trim)

Each item names the design rule it implements. Nothing here deletes a
segment; `Floor` and `NextFloor` stay none in every record S5 writes
(`NextFloor` is computed and written from S6 on, K8).

1. **Chain digest (D5).** Replace the running SHA-256 (`replay.go:223`)
   with `D(n) = SHA-256(D(n-1), length, frame, selected flag)`; carry it in
   `history`; f55's `AdvanceAppended` continues it. Property test of 4.1:
   for random histories and every cut, the carried value equals a full
   recomputation. No golden carries it, but the progress APPLIED records
   carry the prefix digest (correction, review k55s5 round 1): an APPLIED
   record written before the chain fails closed with `Stale`. Accepted
   default for disposable volumes (K20); checked by `go test ./...`.
2. **Journal mark at the cut.** The worker records `Through` (last frame of
   the interval, with chain digest, prefix digest, slots) and `Applied` in
   the cut's record. The a65 doc names this ("before S5 adds the journal
   mark to the record").
3. **Switch** `storage.Config.Reuse` (and the daemon key, K2), off by
   default. Off: every start rebuilds from genesis as today, index `NoSync`.
   On: index opened with sync, store reused, recovery R1-R9.
4. **Flusher** F1-F3 (design 5.3): portions of 32 files or 1 MiB or 1 s;
   F2 takes over the identity-file and directory fsyncs that create still
   does on the worker (S4 plan P11); F3 read-back under the sequence lock.
5. **Pre-image logs** `data/preimage/<interval>-<attempt>.log`, `HFSPIMG` 1
   (design 4.1): W3 (I3, partial change of a non-hole block, first time
   after the cut), parallel to W4, W6 waits for both; I3a: a cut is refused
   until the next interval's log exists durably.
6. **Committer C1-C3, C7, C8** around the existing C4-C6: C1 waits for the
   flusher (I2); C2 checks the f55 tail covers `T(K)`; C3 keeps the floor
   none at S5; C7 creates the log of interval K+2; C8 deferred delete of
   `del` payload files at epoch <= K-1 (I5) and of logs of intervals <= K-1.
7. **Back-pressure** soft/hard limits of design 5.3 (S4 has only the hard
   wait, P7), reserves `G` and `Gj` with the S4/S5 eighth-of-limit rule.
8. **Recovery R1-R9** (design 5.4) when `Reuse` is on: one redo interval, no
   cut, one commit at the journal's end (D12); C8 and C9 skipped for the redo
   commit (I7); D11 index pass before serving after an unclean stop; reuse of
   the **same workspace** instead of a new one per start (K10).
9. **Refusal path with reuse on (V1, K3):** any refusal in R1-R8 while the
   record's `Floor` is none moves the refused data root aside unchanged
   (preserved, never deleted) and rebuilds from genesis, as today; it is
   logged, exported as a counter and shown in status. With a floor set (S6)
   there is no genesis: the volume fails closed.
10. **Index model crash mode (design 5.7, measure 1):** `index.Model` can
    lose its last commit or return to any earlier one; the simulator suites
    run the real journal, payload, pre-image, flusher and committer code on
    `vfs.Simulator` with lose, keep and tear. This is the a65 gap "way (a)".
11. **Specs and docs** in the same merge: `Durability.md` (V1, what a restart
    trusts), `Backing-store.md` (layout, `preimage/`), `Configuration.md`
    (the key), `Apply-engine.md` (redo), `Performance.md` (numbers).

## 4. S6 change list (part 2: trim)

1. **B1 floor chooser** of section 2 with `preparedHolder`; C3 writes
   `Floor` and `NextFloor` marks.
2. **B2 trim T2** in the committer after C8, off the worker: unlink closed
   segments whose last frame is at or below the committed floor, oldest
   first, directory sync after each (the order of `checkpoint.go:273`).
   Skipped for the redo commit P+1 (I7); commit P+2 finishes leftovers.
3. **B3 anchored open:** `fsservice` passes `PreviousSeal` (lift the refusal
   at `service.go:664` under the switch); R2 accepts a first kept OPEN whose
   previous SEAL is `floor` or `next_floor`, skips older leftover segments,
   counts them against `Limits.Segments` (design 5.3 rule 3).
4. **B4 history from the anchor:** `apply.history` starts at the anchor with
   the stored chain digest; the "sequence equals index + 1" check becomes
   "anchor sequence + index + 1" (`replay.go:236`); `prior()` never looks
   below `through` (design 5.5: a reference below the floor is refused);
   `journalIndex` and `discover` start at the anchor; selection carries only
   the window.
5. **B5 receipt window (D3):** C4 deletes `op`/`opid` at or below the floor
   slot; catalog image 3.0 (receipts in `(receipt_floor, sequence]`) is
   deferred, not part of S6a (Export refuses below the floor, K9); the
   duplicate tests of design 6.1 for every kind.
6. **B6 window limits:** 8 MiB segments (D7, scaled `I/2`), 131,072 frames
   and 512 MiB defaults, `Gj` in bytes, frames and segments (design 4.1,
   5.3); `SuspendRestart` and the controlled source/view paths refuse while
   trim is on (design 9; K9). This refusal is the design's minimal
   fail-closed guard on the frozen 9p path, not new 9p work (Direction
   item 2); the S6 task states this.
7. **B7 switch** `storage.Config.Trim`, off by default; the config refuses
   `Trim` without `Reuse` (K2).
8. **B8 suites and numbers:** T1/T2 crash cases, lost commit after a trim,
   stale index after a trim, acceptance 12 again with both switches, the
   restart measurement of section 9.

## 5. Order of commits

**S5 (one merge, own durability review):** A1 chain digest and property
test; A2 journal mark and switch plumbing (no behaviour with the switch
off); A3 index model crash mode and simulator harness way (a); A4 flusher;
A5 pre-image logs and I3a; A6 committer C1-C3, C7, C8 and back-pressure;
A7 recovery R1-R9 and the refusal path; A8 crash suites (section 6.3) and
acceptance 8.2-8.4, 8.6, 8.12 with reuse on and off; A9 specs, numbers.
Each of A4-A7 lands with its crash points registered and covered, so the
harness's coverage rule never sees an untested point.

**S6 (second merge, own durability review, after S5 is merged):** B1, B2
with crash points, B3, B4, B5, B6 and B7, B8.

Why the split is safe: S5 changes what a restart trusts but deletes no
frame, so with reuse off, and on any S5 refusal, the old rebuild from
genesis is still there. S6 removes that fallback and so ships only on top
of an S5 that its own review has accepted.

## 6. Durability

### 6.1 No trim without a verified checkpoint that covers the segments

A segment is unlinked by T2 only when **all** of these hold, each checked
in code, not assumed:

1. a committed record K+1 names a floor at or above the segment's last frame
   (I4), and that record was reread through a new read transaction and
   compared (C5) **before** T2 runs;
2. the floor is the `next_floor` of record K: the last SEAL at or below
   `T(K-1)`, so one more committed checkpoint (K) lies above it (D4: a lost
   commit K+1 still opens at K, whose anchor R2 accepts);
3. the f55 tail, or the background recheck since the segment was sealed,
   has verified every frame up to `T(K+1)` (C2);
4. every payload file written up to `T(K+1)` was fsynced and read back (C1:
   I2 and F3);
5. every holder of section 2 allowed it (C3);
6. the segment is closed (has a SEAL) and is followed by a verified OPEN
   that names its SEAL: T2 keeps any segment not followed by such an OPEN
   (section 7), so the journal never ends in an unlinked SEAL;
7. the commit that made the floor is not the redo commit P+1 (I7).

A test per condition removes it in isolation (a hook that fakes the
condition false) and asserts that no unlink happens and the volume still
opens. "Verified checkpoint" in this plan means items 1-4 together.

### 6.2 What a restart trusts and how it checks it (reuse on)

Each row names the code that does the check and a test that fails without
it (review k55s6 round 2, BLOCKING 3: a row without both is removed).
Pre-image records and the F3 read-back are not built (status above), so
nothing reads or trusts them and they have no row.

| Trusted from disk | Checked at open by | Checked later by |
|---|---|---|
| the index at epoch P (catalog, `sum`, ledgers, derived buckets) | R1 and D11 at **every** reuse, clean stop or not (`storage.Reopen`, `openKept`): roots and format markers; `index.db` present and private; opened as an existing file; the checkpoint record's CRC and version and a journal mark (`loadRecord`); every catalog record recounted and the derived ones checked (`recount`), with totals and set digests (payload digest aside) equal to the record's, else refused; sum records loaded. Tests: `TestRecoverFallsBackOnMissingStaleCorrupt`, `TestReuseRefusesStaleAndCorrupt`, `TestTrustedCheckpointMutantsDie` | the background pass: the index part (record CRCs) and the catalog against the record (`passCatalog`; `TestPassChecksCatalogAgainstRecord`, `TestPassCatalogConfirmsBeforeBlocking`) |
| the record's `Through` mark | R3 (`apply.checkThrough`): the frame exists in the journal with the same reference; the chain digest recomputed from the anchor and the slot count equal the record's. Tests: `TestRecoverRefusesAnotherSelectionBeforeTheMark`, `TestRecoverRefusesSlotsThatAreNotReceipts` | - |
| the journal from the anchor | R2: anchored complete verification (CRC, frame hash, sequence, OPEN/SEAL chain; the first kept OPEN names the anchor), the anchor at the floor or `next_floor` only (`startAnchor`). Tests: `TestRetainedSuffixAnchorAndReaderStart`, `TestTrimLostCommitAndStaleIndex`, `TestTrimUnlinksAndReopens` | f55 tail per commit and the background recheck (`TestCommitTailOpenVerifiesCompletely`, `TestPrefixCheckRemovedSegmentStillBlocks`) |
| payload blocks | nothing at open (too large) | verify on every read (`readVerified`; `TestVerifyOnReadRefusesDamage`) and the payload part of the background pass (`TestPassBlocksOnConfirmedMismatch`); a mismatch blocks. Redo verifies every block it reads with the file's own length and merges no unverified block without a floor (S6a; `TestRedoRefusesATornBlock`, `TestRedoRefusesALostPayload`, `TestRedoRefusesALossAnEarlierRedoHides`); a missing payload is recreated only for an object without sums (`TestRedoRefusesARemovedPayloadWithSums`, `TestRedoOverAPayloadAhead`), and with a floor only when the suffix reclaims it later (S6b 1a; `TestRecreateNeedsALaterReclaim`). With a floor set (S6b), a mismatching block is merged only under the S6b rule (every kept byte below L0, Lpass and this pass's cut, or discarded later), recorded as an acceptance record and counted (`TestRedoMergeRule`, `TestTrimKillMidRewriteReopens`); anything else refuses. See Durability.md "Journal trim" |
| budgets and totals | recounted at every reuse with the index (row 1) and refused on a difference (`TestTrustedCheckpointMutantsDie`) | the background pass (row 1) |

Not trusted at all: the identity of an object created in the lost suffix
(redo rewrites it and drops its sums, design 5.6; `TestRedoCreationDropsLostSums`);
any journal file older than the anchor (skipped, `TestTrimLeftoversSkippedWhenAnchored`).
A mismatch in any row blocks the volume and preserves every file: with
floor none, K3's rebuild into a fresh workspace; with a floor set, the
start fails closed (`TestReuseRefusalFailsClosedWithoutFreshWorkspace`,
`TestTrimLostCommitAndStaleIndex`).

### 6.3 Crash points for the a65 harness

Names marked (a65) come from the a65 harness, which is **under review and merges before S5 code**; on `main` today only the committer's test hooks exist (section 1). New names, registered through
`failpoint.StorageNames()` so the coverage rule demands a case. Every point
runs with SIGKILL (way b) and, except the bbolt ones, with the simulator
under lose, keep and tear (way a, item A3). "Step" refers to the design.

| Step | Point (new unless marked) | Expected after reopen |
|---|---|---|
| W3 | `storage.preimage-appended`, `storage.preimage-synced` | model holds; unused pre-image harmless |
| W4/W6 | `apply.*` and `storage.payload-written` (a65) | redo; R7 (c) writes a missing pre-image |
| cut | `storage.cut` (a65); `storage.cut-refused-no-log` | I3a: no cut without the next log |
| F1 | `storage.flush-synced` | no record depends on it (I2) |
| F2 | `storage.flush-dirs` | as F1 |
| F3 | `storage.flush-readback` | as F1; a forced mismatch blocks |
| C1 | `storage.commit-flushed` | index at K-1, redo two intervals |
| C2 | `storage.commit-tail-covered` | as C1 |
| C3 | `storage.commit-floor-chosen` (S6) | as C1 |
| C4 | `storage.commit-pages`, `storage.commit-meta` (a65) | K-1 or K, both open |
| C5 | `storage.commit-reread` (a65) | K |
| C6 | `storage.layer-dropped` (a65) | K |
| C7 | `storage.log-created` | R6 makes this attempt's logs |
| C8 | `storage.del-unlinked` (per file), `storage.logs-deleted` | later C8 repeats it |
| T2 | `storage.trim-before-unlink`, `storage.trim-unlinked` (per segment), `storage.trim-dir-synced` (S6) | R2 skips leftovers below the anchor; no hole above the floor |
| rotation | `segment.before-rename`, `before-create`, `after-create` (a65) | **opens at the first reopen** (after b65; F1/F2 outcomes removed) |
| R1-R9 | `recover.index-opened`, `recover.anchored`, `recover.through-checked`, `recover.authorized`, `recover.suffix-measured`, `recover.logs-created`, `recover.redo-write` (per write), `recover.redo-commit-pages`, `recover.redo-commit-meta`, `recover.index-pass`, `recover.serving` | the same state as the first attempt plus this attempt's logs (I7); a second and third crash in a row recover too |

Named cases (design 8.6, all of them), plus for S6: a crash at each T2 point
followed by a lost index commit; a stale index (restored older snapshot of
the data dataset) after a trim past its `next_floor` (R2 must refuse, every
file kept); a crash after T2 with the newest SEAL as floor and no successor
OPEN on disk (section 7); and a kill during T2 of the commit P+2 that
finishes a redo's leftovers.

Mutants that must die (like a65's `TestStaleIndexMutantDies`): T2 at the
newest checkpoint instead of trailing by one (D4); T2 before C5; C8 at epoch
K instead of K-1; R7 appending to an old log; a cut before I3a.

### 6.4 Durability review

One review for S5, one for S6, each by a reviewer who did not write the
code, against design 5.1-5.6 and this section. The review checks: every
invariant I1-I7 has one ordering point in the code and a test that breaks
it; every row of design 5.6 has a crash case; the 6.1 conditions; the
summary of `Durability.md` against its text.

## 7. Segment sealing, rotation and b65

Facts (a65, F1 and F2): rotation in `Append` writes the SEAL, renames,
creates the next file, writes its OPEN. A kill after the SEAL and before
the OPEN makes the first reopen refuse (F1, `rebuildTail` sees the OPEN the
new writer appends); a kill after the create and before the OPEN leaves an
empty `NNN-open.hfj` that every reopen refuses (F2). `b65` fixes both
before S5 code starts.

How the trim relates:

- **The floor is always a SEAL**, and T2 only unlinks **closed** segments.
  The open segment is never a candidate. A rotation therefore never races
  T2 for the same file: T2 runs on the committer, rotation on the worker,
  and they touch disjoint files (I6 holds: the worker writes, T2 only
  unlinks below the floor).
- **The newest SEAL is never unlinked while it is the end of the journal**
  (6.1 item 6). With intervals of 16 MiB and segments of 8 MiB, a SEAL at
  or below `T(K-1)` is normally followed by the OPEN of the next segment,
  but F1 shows the journal can end in a SEAL. If T2 could unlink that
  segment, the retained journal would hold no complete segment and R2 would
  have nothing to anchor. So T2 keeps any segment that is not followed by a
  verified OPEN naming its SEAL.
- **b65 must cover the anchored open.** Its fix (repairing or accepting an
  unfinished rotation at the tail) has to work with `PreviousSeal` set and
  with a retained suffix that is only the leftover file of an unfinished
  rotation. S6's B3 adds that case to b65's tests if b65 did not.
- **Rotation frequency rises at S6** (8 MiB segments, D7), so the rotation
  points are hit more often in the crash soak; the a65 seeds run with the
  S6 segment size.
- **Repair authority is unchanged.** The service admits no
  `Recovery.Repair` today; whatever b65 decides for the tail applies to the
  anchored suffix too. A torn frame below the anchor cannot exist (it was
  verified before the trim) and is not looked at.

## 8. Switches, gate and rollback

**Switches (K2).** `Reuse` (S5) and `Trim` (S6) in `storage.Config`, read
from the daemon config (`Configuration.md`), both false by default; `Trim`
without `Reuse` refuses at config load. Status and metrics show both.

**Gate.** Neither switch is turned on outside tests, on the lab or a canary,
before `o55` (S7) has passed: power cut during writes, flushes, commits and
trims on FreeBSD/ZFS, many rounds, with D11 and the record size measured.
Until then the switches exist for tests and for `o55` itself only.

**Quota test (part of `o55`, before any canary; gc5 review N4).** In a
disposable FreeBSD guest, on a run-owned dataset with a `quota`: write until
a journal frame fails with `EDQUOT`, stop the service normally, raise the
quota and start. With `Reuse` and `Trim` off, `Reuse` on, and both on. Pass:
the journal ends at a complete frame after the stop (the writer's undo could
truncate at the quota), the start serves every acknowledged write, and the
next clean stop works. Repeat with the pool itself full. Also record J0's
time at start for a journal of the default maximum size. Until this has run,
both are argued from OpenZFS behaviour only. The writer alone has been measured
on full datasets, with power cuts (2026-12-23,
[Durability](../spec/Durability/03-reuse-trim-performance.md#the-undo-on-a-full-zfs-dataset));
the service with these switches has not.

**Rollback.**

| From | To | How | Data |
|---|---|---|---|
| reuse on | reuse off | set the switch off, restart | the next start rebuilds from genesis (the journal is whole while trim was never on); the reused data root is moved aside, not deleted |
| trim on | trim off | set the switch off, restart | trim stops; the journal grows again from the anchor; the store stays reused. The volume stays anchored (no genesis) |
| trim on (floor set) | reuse off | refused at start, with the reason "journal trimmed at <floor>; reuse cannot be turned off" | fail closed; for disposable lab volumes the remedy is a new volume |
| S5 or S6 code | revert the merge | the S4 binary rebuilds from genesis and treats `index.db` as a cache; with a trimmed journal it refuses (its open requires the stream to start at 1) | fail closed, nothing lost from the journal that remains |

A downgrade test (A8 and B8) opens an S5 and an S6 volume with the S4 open
path and asserts: S5 volume opens by rebuild; S6 trimmed volume refuses
cleanly and changes no file, and that the S4 open ignores or refuses
the unknown `preimage/` directory without touching it (not yet checked).

## 9. Measurement: restart time and journal size bounded after N commits

Today: reopen after 2,000 one-byte writes (4,008 frames) takes **1.5 s**
and grows with history (`Performance.md`, "After storage step S4").

New test `TestRestartBoundedByHistory` (fsservice, `os` backend, real
bbolt), at N = 4,000 and N = 64,000 one-byte write commits with a small
interval (`IntervalBytes` 1 MiB, segments 512 KiB) so that trims happen
within a CI run, three modes: switches off, reuse on, reuse and trim on.
It records after the last commit and after a clean and a killed restart:

- retained journal bytes, frames and segments on disk;
- restart work counters: frames read and verified, effects redone, index
  records visited, fsyncs (workstats);
- heap in use after the restart and `len` of the in-memory history;
- wall time of the reopen (reported, not asserted).

Assertions with reuse and trim on: journal bytes at most the hard-limit
peak scaled to the interval (`5 x 2I + I/2`, design 5.5); frames and work
counters at N = 64,000 at most twice those at N = 4,000 plus a constant;
and a fixed upper bound in frames: at every point the retained journal holds
at most `ceil(5 x 2I / f) + ceil((I/2) / f)` frames, `f` being the smallest
frame of the workload (a one-byte write's MUTATION or COMMIT), and frames
verified at restart stay under the same number, whatever N;
history length within the window. With reuse on and trim off: effects redone
bounded, frames verified still growing (the expected S5 shape, section 1).
With both off: today's growth, unchanged. The numbers go into
`Performance.md` beside the 1.5 s row; `o55` repeats the run at canary size
on ZFS with the default interval.

## 10. Open questions and the defaults chosen

| | Question | Default (safest, recorded) |
|---|---|---|
| K1 | The card says "S5" for the trim; the design says S5 = reuse, S6 = trim. | The design decides. One plan for `k55` covering both, two merges, two reviews, two switches. |
| K2 | One switch or two? | Two (design 5.7): `Reuse`, `Trim`; `Trim` requires `Reuse`; both off by default. |
| K3 | With reuse on, does a refusal fall back to a rebuild from genesis (design V1 allows it)? | Only while the floor is none, and only after moving the refused data root aside unchanged; counted, logged, in status. With a floor set: fail closed. |
| K4 | Where does the replica condition go? | One `FloorHolder` list evaluated in C3; `105`/`8r3` add a holder, never a trim. Unknown blocks. |
| K5 | Reuse `checkpoint.Trim` or `retention.Trim`? | Neither is wired. Copy the unlink order of `checkpoint.Trim` into T2; `checkpoint` v1 stays untouched for `p55`; `retention.Trim` is for normal3 streams. |
| K6 | f55 kept the running SHA-256, not the D5 chain. | S5 commit A1 switches to the chain with the property test; it is in-process only. |
| K7 | Is the trim evaluated on every commit? | Yes, C3 of every commit (cheap: holders read values published at the cut); T2 only when the floor rose or leftovers exist. |
| K8 | Does S5 write `next_floor`? | No. S5 writes `Floor` and `NextFloor` as none, so no S5 record can authorize a trim; S6 starts computing them. (Since rc5 a record written with trim off carries both marks of the record before it; a volume that never trimmed has none.) A volume that ran S5 and switches trim on raises its first floor two commits later. |
| K9 | The frozen 9p controlled restart and controlled source/view read the whole history. | They refuse while `Trim` is on (design 9); with only `Reuse` on they keep working. |
| K10 | A new workspace per start (`internal/nfsfront/nfsdev/volume.go:231`) prevents reuse. | Reuse on: open the existing workspace; a refused one is kept and a new one rebuilt (K3). Reuse off: as today. |
| K11 | Background pass switch (S4 P10: "decided again at S5"). | Stays on, no switch. With reuse on a false mismatch now survives a restart, so a mismatch blocks and preserves; with floor none the K3 rebuild is the way out. |
| K12 | Index `NoSync` with reuse on? | Off (bbolt syncs) whenever reuse is on; on, as today, when reuse is off. |
| K13 | `b65`'s fix is not known yet. | S5 coding waits for it; section 7 lists what S6 needs from it; B3 adds the anchored cases if missing. |
| K14 | PREPARED frames on the single node. | `preparedHolder` exists even if the service writes none today; an unresolved PREPARED blocks the raise; a position it cannot read is `Unknown`. |
| K15 | Pre-image logs and freed space under ZFS snapshots. | Counted in `G` (design 5.3); `o55` measures; no snapshot is ever destroyed. |
| K16 | Restart-time target. | Asserted by work counters (2x plus a constant), not by wall time; wall time is reported. |
| K17 | Daemon key for `Reuse` (K2) in part 1? | Deferred (smallest scope): the switch exists in `storage.Config`, `fsservice` and `nfsdev.OpenReusing`, for tests and `o55`; the daemon configuration is unchanged, so `TestNFSKeysAbsentChangeNothing` and `TestW1KeysAbsentChangeNothing` are untouched. |
| K18 | The worker writes `sum` straight to the index (S4b), not through the layer. | Kept at S5 part 1. With reuse on, the sum records can be ahead of the record. Redo verifies every block it reads against them. A creation redone over an old payload drops that object's sums. The index syncs every transaction while reuse is on. |
| K19 | D11 after an unclean stop only? | At every reuse (stronger). The service's own index verification at open runs as well. |
| K20 | The chain digest (A1) changes the prefix digest in progress APPLIED records, also with reuse off. | Accepted (review k55s5 round 1): an APPLIED record from an older binary fails closed with `Stale` and the volume is rebuilt in a fresh workspace; only disposable volumes exist. The sum drop on a repeated creation (K18) is not gated on reuse either: on the default path the payload is reset there too, so its old sums are stale; `TestRedoCreationDropsLostSums` covers it. |

Risks without a decision now: the redo path (R7) is the largest new code and
the least exercised in service, so the crash soak runs R1-R9 three times in
a row per case; bbolt behaviour under power loss is proven only by `o55`;
the first trusted index after S5 also makes a false pass mismatch durable
(K11).

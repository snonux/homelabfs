# Storage core: one design for file size, files, catalog copies and journal trim, part 5 of 5: Plan, decisions, known limits and revisions

> **What:** part 5 of 5 of
> [Storage core: one design for file size, files, catalog copies and journal trim](../Storage-core.md),
> lines 1220-1415 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for the steps (9), the decisions D1-D13 (10), the
> known limits (11) and what revisions 2 to 4 changed (12 to 14).
> **Sections:** 9. Plan; 10. Decisions; 11. Known limits; 12. Changes in
> revision 2; 13. Changes in revision 3; 14. Changes in revision 4. This
> summary is not normative; the text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 9. Plan

One step, one merge, each with its own review; S5 and S6 each with a separate
durability review. Each step leaves main usable and updates specs and
`README.md` in the same change. `f55` is being implemented now and changes no
format. Observer's order: S2 may start once the crash review has passed, S3
after it; S5 and S6 only after the observer has seen this revision.

| Step | Task | Content | Relative to `f55` | Turns on |
|---|---|---|---|---|
| S0 | `i55` | Merge the counters and the four tests (still skipping). | independent | - |
| S1 | `f55` | Verified tail, background recheck. Recommended: the chain digest from the start. | - | history |
| S2 | `l55`, part 1 | Plan reads objects and names on demand from the store; budgets from totals kept in memory; secondary in-memory order for readdir. No format change. Export leaves the two planning paths. | independent of `f55` (touches `plan.go`, `execute.go`) | - |
| S3 | `g55` | `index` package (interface, bbolt, model). `sum` records, block-wise apply, verify on read, background pass. Marker 3.0. The store is still rebuilt at every start, so the index is a derived cache and no crash argument changes. | independent (touches `storage`) | file size (implemented; see Status) |
| S4 | `l55` part 2 + `m55` | Catalog records into the index; interval layer; local validation; totals and digests; checkpoint record; limits table of 4.1; `Advance` stops calling `Export` and `publish`. Still rebuilt at start. Acceptance 12 (reopen after every budget refusal) passes from here on, with the journal reserves of 5.3 in bytes, frames and segments against the whole-history limits; `e55`'s red test turns green. **The frozen 9p restart keeps working:** `SuspendRestart` itself builds the image from the store at suspend time and writes that one image and `APPLIED` through the unchanged `publish`; `Reopen` and `storage.Open(image)` keep their contract. The progress root stays for that. | **after `f55`** (both change `Advance`) | file size, files, stored data; S4a done (`m55`) |
| S5 | `k55`, part 1 | Reuse the store: flusher, committer, cuts, pre-image logs, deferred delete, recovery R1-R9 (one redo interval, one commit), chain digest, back-pressure, write-wait tests, crash suites. **Behind a switch, off by default.** No trim: on any refusal the service may still rebuild from genesis. Own durability review. | after S4 | - |
| S6 | `k55`, part 2 | Trim T1-T2, anchored open that skips leftovers, receipt window with the tests of 6.1, history indexed from the anchor (5.5), window limits, catalog 3.0. Segment size 8 MiB and the journal window defaults of 4.1. Acceptance 12 again. **Behind a second switch, off by default.** The frozen controlled restart reads the whole history (`apply/restart.go:39`): `SuspendRestart` refuses when the trim switch is on, so the 9p path needs trim off. Own durability review. | after S5 | bounded journal, memory, restart |
| S7 | `o55` | Lab power-cut test on FreeBSD/ZFS; record-size measurement (4K, 16K, 128K). Gate for the two switches and for `yr3`, `pv3`. | after S5 | the switches |
| S8 | `p55` | Remove `internal/checkpoint` v1 and `storage/publication.go` helpers; update `Emergency-format.md` l.866-873. | after S6 | - |
| later | `d55` (NFS10) | Removes the 9p code, and with it the controlled restart, `publish`, `APPLIED` and the progress root. | - | - |
| later | `105`, `8r3` | Add the replica floor to the trim; transfer a checkpoint (index copy plus verified blocks) as catch-up base; fill the E6 digests as in 4.3; argue D3 for replicas. | after S6 | - |

Why this order keeps integrity level at every merge: block checksums and
verify-on-read arrive (S3) before the per-command file hashing is removed (S4),
and the store is trusted across a restart (S5) one step before the journal that
could rebuild it may be trimmed (S6), and neither is switched on before the
power-cut test.

## 10. Decisions

| | Decision | Taken | Status | Alternative |
|---|---|---|---|---|
| D1 | Index engine | bbolt 1.4.3 behind `index`, map freelist **kept synced** (8 bytes per free page per checkpoint, in the background, exported as a metric), model index in the simulator, kill tests, `o55` as gate | accepted by the observer, freelist choice confirmed for revision 3 | own format behind the same interface; `NoFreelistSync` later, without a format change, at the price of an index scan at every start |
| D2 | Block size and hash | 4096 bytes, SHA-256, 64 per record | accepted | 16 KiB blocks: a quarter of the index, more partial writes |
| D3 | Receipt window | receipts only for the retained journal; older duplicates fail closed (6.1); single node only | accepted with the tests of 6.1; replicas to be argued in `105`/`8r3` | keep `opid` for ever |
| D4 | Trim margin | the floor trails by one committed checkpoint | accepted | floor at the newest checkpoint: no recovery from one lost index commit |
| D5 | History digest | hash chain, 32 bytes in the checkpoint record | accepted with the property test | persist the SHA-256 midstate |
| D6 | Budget recheck | by the background pass, not before serving | accepted | full recount at open: restart grows with the catalog |
| D7 | Triggers and limits | cut at 16 MiB, 4096 frames, 1024 files, 16,384 layer keys, 8 MiB of layer, 60 s dirty, close; flush portions of 32 files or 1 MiB; segments of 8 MiB; soft and hard limits of 5.3; everything scaled from the interval size, which follows the volume's byte budget; full pass within 24 h | accepted, changed in revisions 2 to 4; to be tuned by measurement | - |
| D8 | Old packages | `internal/checkpoint` v1 retired by `p55`, not adapted | accepted | adapt its baseline |
| D9 | ZFS record size | 16K for the data dataset, default for the journal; measured in `o55` | new in revision 2 | 4K; separate dataset for the index |
| D10 | E6 digests | requirement only: a canonical collision-resistant hash, never a set digest; no long read transaction; committer not stalled. No capture is designed here | observer's decision for revision 3 | mechanism to be designed in `105`/`8r3` |
| D11 | Index check after an unclean stop | the index part of the pass runs before serving. Cost: about 1 s per 256 MiB of index, which is about **1 s per 32 GiB of stored data** (checksums are 1/128 of the data), more on a cold cache. The duration is logged and exported. `o55` measures it and checks it against `955` and `755` (8.6c) | accepted by the observer as the default | check only catalog, ledger and derived buckets before serving and leave `sum` to the background, which needs a count or digest of an object's groups in `obj`; or background only |
| D12 | Redo | one interval, no cut, one commit at the journal's end; a new log file per attempt; no stored generation; nothing deleted before the following commit | observer's decision for revision 3 | checkpoints during redo |
| D13 | Short of space | growing commands get NO_SPACE; freeing commands pass and have reserves of their own on both datasets | observer's decision for revision 3 | - |

## 11. Known limits

- **Removed names (`tomb`) and retired allocations (`ret`) grow for ever.** One
  small record per name ever removed and per object ever reclaimed. They are
  no longer counted against `Objects` and `Entries`, so they do not stop a
  volume, but the index, the background pass and a later capture grow with them, and
  `n` in the bounds includes them. `Checkpoints.md` l.38-39 asks for a
  specified and proved replacement before such evidence is compacted; this
  design does not attempt one. Accepted for now by the observer.
- **Operation IDs are unique only within the retained window** plus the
  randomness of a UUID (6.1).
- **The index file never shrinks.** Space freed inside it is reused.
- **A truncate costs in proportion to the dropped checksum groups**, and a
  reclaim of a large file likewise.
- **A hard limit makes a write wait** for background work (5.3). The wait is
  bounded by steps C1-C7 of one checkpoint (8.3), but it is not zero.
- **A checkpoint writes the whole freelist**: 8 bytes per free index page,
  most after a mass delete (D1).
- **A truncate is committed in one piece**: the checkpoint that holds it reads
  `d / 64` records. Only reclaims are spread over commits. A write that waits
  at a hard limit can so wait for a time that grows with the size of a
  truncated file. Test 8.6b (`TestTruncateAtTheHardLimit`) measures it; over 1 s
  at canary size it becomes a task that blocks `yr3` and `pv3`. **At 64 MiB it
  is under 1 s** (2026-12-24, ZFS in a VM, five runs): the whole commit took 54
  to 285 ms, without the truncate 58 to 171 ms
  ([numbers](../../lab/results/20261224-truncate-wait-vm/about.txt)). A write to
  a block group waits for a running index commit also below the hard limit.
- **After an unclean stop the restart grows with the index**, about 1 s per
  32 GiB of stored data (D11).
- **Under ZFS snapshots, freeing can use up the reserve** (5.3). The error is
  clear and nothing blocks; measured in `o55`.
- **A redo suffix above 160 MiB is refused** (5.4). It needs two lost index
  commits.
- **More than one lost index commit is not recoverable** and is detected only
  by the set digests (5.6).
- **Freed space returns late**: after two commits, and after the ZFS snapshots
  that hold the blocks are gone (5.3).
- **Byte counts are logical.** What reaches the pool depends on the record size
  (D9), measured in `o55`.

## 12. Changes in revision 2

Review `REVIEW-n55.md` (round 1, blocked) and the observer's decision.

| Input | Addressed in |
|---|---|
| B1 pre-image log name not durable | I3a (5.1); C7 and the cut precondition (5.3); R6; rows "in W6" and "in C8" (5.6); test in 8.6 |
| B2 "redo from K-1" false after `del` unlink | I5 now one checkpoint behind (5.1); `del` carries its epoch (4.1); C7 (5.3); "index commit `K` lost" checked against trim, C7 and C8 (5.6); test in 8.6 |
| B3 S4 breaks the 9p restart | S4 row (9): `SuspendRestart` writes the one image itself; progress root kept (4.1); tests that must stay green (4.2, 8.9); removal moved to `d55` |
| B4 E6 digest weakened | 4.3 and D10: canonical SHA-256 at capture; set digest declared local only (4.1); V5 |
| B5 background pass can stall the worker | no long read transaction, running value shared with the committer, never on the worker (6); commit off the worker (3, 5.3); `InitialMmapSize`, hazard named (5.7) |
| B6 D3 proof | 6.1: correct code references, per-kind table, what is given up, fallback, tests; D3 limited to the single node |
| N1 pre-image naming | convention in 4.1; kept and deleted files in C8 |
| N2 bbolt freelist, `n` grows with history | `FreelistMapType` (2, D1); `n` defined in 8.5; section 11 |
| N3 `Objects` budget grows with history | limits table (4.1) |
| N4 failed commit, full dataset | "Failures" (5.3) |
| N5 checkpoint tail latency; C2 over all history before S6 | checkpoint off the worker (5.3); C2 verifies only uncovered frames; bound in 8.2 |
| N6 "verified" checks no durability | F3 note (5.3); V3 |
| N7 dependencies on trimmed frames | R5, R7 (5.4); "What a retained frame may refer to" with the code S6 changes (5.5) |
| N8 testdata list incomplete | 4.2, each directory named |
| N9 `objects/` directory sync | F2 (5.3) |
| N10 what the model index leaves unproven; switches | list in 5.7; S5 and S6 behind switches until `o55` (9) |
| N11 chain digest | 4.1; S1 row; property test (8.8) |
| N12 journal rolled back past `through` | "Lost fsync", third item (5.6) |
| N13 W6 must wait for W3 | W4 row (5.2); I3 |
| Observer: checkpoint must not stall writes | section 3 item 6 and the three actors; 5.3 |
| Observer: C2 only what tail and background have not covered | C2 (5.3) |
| Observer: trigger on dirty files, sync in small portions | flusher F1-F2, cut trigger of 1024 files (5.3) |
| Observer: read-back spread out or off the worker | F3 (5.3) |
| Observer: upper bound for one write's wait | table in 8.2; hard-limit case in 8.3 |
| Observer: gradual slow-down, no unbounded growth | soft and hard limits (5.3); test 8.3 |
| Observer: I2 and I3 for blocks changed again during the checkpoint | I2 and I3 restated on cuts (5.1); rows "between cut `K` and commit `K`" and "after C4" (5.6); test in 8.6 |
| Observer: acceptance test for one write's wait, checkpoint commands too | 8.2 |
| Observer: ZFS record size | "ZFS record size" (2), D9, `o55` (9) |
| Observer: tombstones and retired IDs grow for ever | section 11 |
| Observer: D3 single node with tests | 6.1 |
| Observer: D5 property test | 4.1, 8.8 |
| Observer: S7 is `o55`, S8 is `p55`; one step, one merge | 9 |

What changed in substance since revision 1: the worker no longer holds a bbolt
write transaction. It keeps one interval's changes in memory; a committer
writes them. Checkpoints no longer end on a SEAL that the checkpoint itself
writes; a cut is any command boundary, and the floor is the last SEAL below the
previous cut. That removes the seal, the payload syncs, the commit, the
verification and the read-back from the command path.

## 13. Changes in revision 3

Review round 2 (`REVIEW-n55.md`, blocked) and the observer's decisions for
revision 3. Section 12 describes revision 2; where it names a step, the step
numbers are today's.

| Input | Addressed in |
|---|---|
| R2-B1 redo deletes logs it needs and appends to original logs | 5.4 rewritten (D12): one redo interval, no cut, one commit at the journal's end, memory bound stated; I7 (5.1); R6 new log file per attempt, nothing appended; R7 (c) redo writes missing pre-images; R8 skips C8 and C9; "A crash during recovery" (5.6); tests in 8.6 |
| Observer: no stored generation if unique names suffice | stated in 4.1 (pre-image log) and 5.4 ("No recovery generation is stored anywhere"), with the reason: matching by content hash, delete rule by interval number |
| Observer: nothing deleted until the commit following the first commit at the journal's end | I7; R8, R9; 5.4 last paragraph |
| R2-B2 false mismatches of the background pass | section 6: slices under the mutex, committer holds it across commit and adjustment, write-sequence recheck after the read, second read before blocking; C4 (5.3); four set digests cover `del`, `opid`, `pinobj` (4.1, 6); tests in 8.6 |
| R2-B3 D10's index copy | taken out: 4.3 and D10 keep three requirements only; 5.7 corrected and true again |
| R2-B4 freelist written on every commit | section 2 (estimate and table), C4 and the note under the table (5.3), 8.3, 8.4 (fragmented index, freelist counted, metric), 8.5, D1, section 11; `NoFreelistSync` confirmed as a later option without format change (section 2) |
| R2-N1 NO_SPACE refuses freeing commands | "Short of space" (5.3): growing and freeing commands, reserves on both datasets with their sizes, snapshots; test 4a in 8.4; D13 |
| R2-N2 layer memory | layer-key and layer-byte trigger and hard limit, range entry for truncate and reclaim, reclaim's `sum` groups deleted in portions (5.3); D7; test in 8.3 |
| R2-N3 wait table; blocks outside the transaction | two rows added in 8.2; payload part of the pass reads outside any transaction (6); 5.7 |
| R2-N4 loss of more than one commit | claim withdrawn in 5.6; index pass before serving after an unclean stop (R8, D11); section 11 |
| R2-N5 holes | W6 (5.2), R7 (a) (5.4) |
| R2-N6 pass-time overrun | alert (6, 5.3) |
| R2-N7 C7 and C8 on the path to the next cut | steps reordered: log creation is C7, unlinks are C8, the next cut needs C1-C7 only (5.3); named in 8.3 |
| R2-N8 controlled restart needs trim off | S6 row (9) |
| Observer: S2 scope unchanged | S2 row untouched |

The journal bound given here in revision 3 (104 MiB) was wrong; see 5.5 and
section 14.

Choices that change the approach, not only detail:

- **D12**: recovery is one interval and one commit; no checkpoints during redo.
- **D11**: after an unclean stop the index is checked before serving, so that
  restart grows with the index. This is my default, not yet seen by the
  observer.
- **D10**: the capture is out of this design.
- **D1**: the freelist stays synced; `NoFreelistSync` is not used.
- **D13**: freeing commands pass on a full volume.

## 14. Changes in revision 4

Review round 3 (`REVIEW-n55.md`; the recovery argument and "no stored
generation" confirmed) and the observer's choices. Round 4 checks only these
points.

| Input | Addressed in |
|---|---|
| R3-B1 redo bound false after a lost redo commit | bound restated as five hard-limit intervals, 160 MiB of journal and 80 MiB of layer (5.4 "Bound", 5.3 memory, RAM and recovery rows of section 2); R5 refuses a larger suffix, preserves everything and says why; section 11; tests in 8.6 |
| R3-B2 F3 and the pass race with a write in progress | sequence lock, odd while writing, and the table of open objects, since revision 4b of open groups (5.2, W6); F3 (5.3); payload part of the pass rewritten, it reads committed state only (6); race tests 8.6a, in S3, with the case "read between `pwrite` and note" |
| R3-B3 journal bound | 5.5 (the peak itself was corrected again in revision 4b, below); segments of 8 MiB as a decision (5.1, 4.1 limits table, D7, S6 row); soft limit of the retained journal raised to 192 MiB and `Gj` kept at two intervals (5.3); sections 7, 8.5 and 13 corrected |
| R3-N1 false sentence in "A crash during recovery" | 5.6, replaced as proposed; test in 8.6 |
| R3-N2 `NoFreelistSync` citation | section 2: each line cited for what it does |
| R3-N3 freeing under snapshots | 5.3 "Known limit", with the clear error; test 4a says "without snapshots"; section 11; `tomb` and `ret` growth stated as intended |
| R3-N4 apply window defaults | 4.1 limits table: 131,072 frames and 512 MiB at S6 |
| R3-N5 R6 table; "unclean stop" | R6: positions, not content; `clean` flag in the record (4.1) and its rule in R8 |
| R3-N6 active-pin total | 4.1 totals; section 6 |
| R3-N7 restart wording in sections 2 and 7 | both corrected, pointing to D11 |
| Review: truncate in one piece conflicts with the rule | kept in one piece (observer); test 8.6b measures the wait; over 1 s at canary size a task blocks `yr3` and `pv3`, with the reviewer's spread-out design as its fix; section 11 |
| Observer, D11 | cost as 1 s per 32 GiB of data, duration logged (R8, D11); check against `955` and `755` named in 8.6c |
| Observer: a volume that acknowledged writes always opens again | acceptance 12 (8); "No budget refuses an open" (5.4); S4 and S6 rows (9) |
| R4-B1 (revision 4b) frames and segments not reserved | journal reserve in bytes, frames and segments, with the table of hard limits for growing commands, and the rule for S4 and S5 (5.3 "Short of space"); "No budget refuses an open" (5.4); acceptance 12 names frames and segments; S4 row |
| R4-B2 journal peak | 5.5: five intervals plus a segment, keeping-up peak 88 MiB, hard-limit peak 168 MiB, 328 MiB after a lost redo commit (corrected at merge from 296, round-5 N1); 4.1 limits table, 5.3 soft-limit row, sections 7 and 8.5 |
| R4-N1 R5 measures bytes only | R5 also refuses above 40,960 frames; R7 bounds the merged layer (5.4) |
| R4-N2 `G` and the redo commit | narrowed in 5.4: `G` covers a clean stop and a kill; a lost commit on a full dataset may refuse, fail closed |
| R4-N3 truncate and the sequence lock | 5.2 (truncate under the odd and even steps, dirty set, F3 and file size); test 8.6a |
| R4-N4 hot files never verified | table of open **groups**, not objects (5.2, 6); metric for the longest unverified time |
| R4-N5 "open" in S3 | 5.2, last sentence of the paragraph; 8.6a |
| R4-N6 reserves and the byte budget | "Small volumes" (5.3): reserves on top of the budget, sizing rule, `o55` measures the page cost |
| R4-N7 one name for the peak | "keeping-up peak" and "hard-limit peak" (5.5), used in 4.1 and 5.3 |
| Observer, reserves on small volumes | "Small volumes" (5.3): everything scales from the interval size, which follows the byte budget; reported at start, never refused; test in 8.6c |

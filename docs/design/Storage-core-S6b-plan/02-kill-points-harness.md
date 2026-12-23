# Storage core step S6b: torn-block exception with a durable L0 (m65), part 2 of 3: Kill points and crash harness cases

> **What:** part 2 of 3 of
> [Storage core step S6b: torn-block exception with a durable L0 (m65)](../Storage-core-S6b-plan.md),
> lines 359-612 of the old single file, moved unchanged except rebased links
> (task v55). **When:** for every kill point (E, U, J, P, F, A, R, T, C, K, D
> rows) and its named harness case, in-process test and mutant. **Sections:**
> 3. Kill points; 4. Crash harness cases. This summary is not normative; the
> text below decides.

<!-- moved text below, unchanged except rebased links (task v55) -->
## 3. Kill points

Each row gives what is on disk after the kill, what the next start does,
and why no lost committed byte can pass. Points marked *new* are registered
in `failpoint.StorageNames()`.

**Entry states (the killed normal run, Trim on, floor set).**

| # | Point | On disk | Next start | Why safe |
|---|---|---|---|---|
| E1 | `storage.payload-written` | new bytes of op j, old sums | pass 1: mismatch; kept bytes below L0 = Lpass → accepted (T) and recorded | Lemma 3 (i) |
| E2 | `storage.sum-updated` | consistent | verified merge | nothing unverified |
| E3 | `storage.truncate-cut` *new*, between `f.Truncate` and `writeGroups`, down and up | down: file shorter, the old sum covers the whole block; up: file longer | down: kept bytes `[start, size)` lie below L0 → T; up: no mismatch in the live run, whose file and sums are not ahead (zero padding hashes the same); in the redo see T2 | Lemma 3 (i) |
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
| U9 | no kill (task 0c5): a journal write, sync or rotation fails, the service blocks, then a normal stop | the guard, record P, maybe complete frames that were answered as failed | S6b continues as after a crash (row 1 of the guard table): the failed command is there whole or absent; S6a refuses | the stop names no journal end, so it keeps the guard |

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
| T1 | `storage.truncate-cut` in pass 1, down to s (op k; s < S_k) | file at s < L0, old sums, also above s | ops i < k: bytes at or above s → D; op k cuts again to s: kept bytes below s ≤ L0, Lpass → T, and every sum above s goes | Lemmas 3 and 4 |
| T2 | `storage.truncate-cut` in pass 1, up in the catalog to s (S_k ≤ s), or the reset before a Write at s > S_k | the file is at s: longer than before, or **shorter** when the killed run also applied later ops. The sums are those ops', for content that is gone | op k cuts to S_k again and extends: the block at S_k may mismatch, its kept bytes are below S_k → T; every sum above S_k goes, so no later op of the suffix meets one | part 1, "Growth and cut in the redo". The first version of this row said "no mismatch, zero padding": wrong when the file or the sums are ahead (round 3, B2) |
| T3 | `storage.sum-updated` after the truncate's `writeGroups` | sums above s dropped | ops i < k: holes; op k cuts again | Lemma 4 |
| T4 | a mismatch at `o ≥ cut_i` in the same pass, where the cut is a Truncate down (`cut_i` = s), or either growth: a Truncate up, or the reset before a Write at s > S_k (both `cut_i` = S_k) | - | refused (T3) unless D, also below L0 and Lpass | this pass dropped those sums, and every sum above the cut is its own; no kill explains it |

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
| U9 | `TestStopSeedsBlocked` (seeded, in-process, no kill); `TestBlockedCloseKeepsGuard`, `TestBlockedCloseWithoutSuffixKeepsGuard`, `TestCloseWithUnselectedTailKeepsGuard` (`fsservice`) | the guard is on after the blocked stop; opens with every acknowledged command; the next clean stop drops it |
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
| T1 | `truncate-cut#1/redo2/truncate` (write, truncate down) | opens; clause D seen; the kill is in the redo of that Truncate (per-op arm) |
| T2 | `truncate-cut#up/redo2/extend`, `truncate-cut#ahead/redo2/extend` (the file and sums ahead of the Truncate up), `truncate-cut#gap/redo2/gap` (the reset before a Write past the end); one kill: `payload-written#last/live/grow`; in-process `TestRedoTruncateUpOverTheKilledRunsState` (also the power-cut states and planted stale sums) | opens. Each `redo2` child is armed for the frame of the op it names, and the payload's length after the kill proves that op |
| T3 | `redo-write#last/redo2/truncate` (entry `truncate-cut#cut`: killed at the redo commit's cut, after the redone Truncate's sums) | opens; clause D record present; the cut block's sum matches and the sums above s are gone |
| T4 | in-process: `TestRedoRefusesMismatchAboveThisPassCut` (Truncate down; an `afterWrite` hook plants it mid-pass) and `TestRedoRefusesMismatchAboveAGrowthsCut` (Truncate up, and a Write past the end; the byte is damaged in a block this pass summed) | refused at this pass's cut |
| C1, C2 | `payload-unlinked#1/redo2` (reap) | opens |
| C3 | `plant/removed-with-sums`, `plant/removed-not-reclaimed` (an all-zero object) | refused |
| K0 | `commit-floor-chosen#redo/redo2` | opens; bucket present |
| K1, K1b | `commit-flushed#1/redo2`, `unverified-reported#1/redo2` | opens; bucket present |
| K2 | `commit-pages#1/redo2` | opens; bucket present |
| K3 | `commit-meta#1/redo2`, `commit-reread#1/redo2`, `layer-dropped#1/redo2`, `redo-committed#1/redo2`, `serving#1/redo2` | opens; no bucket; Meta `redo-unverified` = child 2's total |
| K4 | `trim-before-unlink#1/redo2/serve`, `trim-unlinked#1/redo2/serve` (child 2 serves after P+1 and is killed in T2 of P+2) | opens, model; the record is P+2 with P's next_floor as its floor, guard on, no bucket |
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
  acknowledged. Since task gc5 J0 runs at every start, and the test has the
  same variants with Trim off, and one with an empty workspace.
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
M2a-c (status, log and expvar) must die as well. So must three breaks of a
redone growth (round 4): Me, the reset before a Write past the end notes no
cut; Mf, a Truncate up notes its new size as the cut (T4); Mj, that Write
still reads its block with the length from before the reset (T2, in-process).
`TestCrashSeedsReuse`
draws the new points too: every third seed runs with Trim on and a `redo2`
second kill.


# Review round 3 for task n55 (storage core design, revision 3)

Reviewed: `origin/n55-storage-design` at bf97b50 (revision 3). I checked only
the changes in revision 3, using the map in section 13, against my round-2
findings and the observer's decisions. Merge base with `origin/main`: d51bbda.
Reviewer host: `vm` (cloud container), 2026-12-17. Rounds 1 and 2 are kept
below.

## Checks run

- `git fetch origin n55-storage-design main n55-review-1`;
  `git diff 444f756 bf97b50` (revision 3 only) and
  `git diff origin/main...origin/n55-storage-design`. The diff changes only
  docs: `docs/design/Storage-core.md` and `README.md`. No code, tests, goldens
  or formats changed, and no test that existed at the merge base is gone. The
  README text is true: it says "revision 3 ... awaits review round 3".
- I did not build, lint, test, run `-race`, kill mutants or run CRAP, because
  no code changed. There is no `ask` CLI or `crap-check.sh` in the cloud, and
  neither counts as a blocker.
- I read AGENTS.md, `docs/Direction.md` ("Current direction"),
  `docs/NFS-guest-path.md` and `docs/Performance.md` ("Write cost must not grow
  with stored data"). The diff does not touch `Takeover.md` or takeover code.
- bbolt v1.4.3 source (`go mod download`):
  - `db.go:308`;
  - `db.go:420-422` (`loadFreelist`);
  - `tx.go:219-226`.
- Service defaults: `internal/fsservice/service.go:558-569`. These are
  `apply.MaxFrames` 4096, `apply.MaxBytes` 64 MiB and
  `Segment.MaximumBytes` 16 MiB.

## Round-2 findings: status

| | Status | Note |
|---|---|---|
| R2-B1 | **fixed for correctness**; one bound is false (R3-B1) | See "Recovery: unique names, no generation" below. |
| R2-B2 | **index part fixed**; payload part and F3 still race (R3-B2) | Slices under the mutex, with the committer holding the mutex across commit and adjustment, are correct. Four digests cover every bucket except `meta`. |
| R2-B3 | **fixed** | The capture is gone. 4.3 keeps three requirements. The 5.7 claim "no long read transaction anywhere" is true again. |
| R2-B4 | **fixed** | The freelist cost is in sections 2, 5.3, 8.3, 8.4, 8.5, D1 and 11. The `NoFreelistSync` claim holds; see the citation note in N1 below. |
| R2-N1 | fixed, with a caveat about snapshots (R3-N3) | |
| R2-N2 | fixed for layer memory; truncate cost moved into the commit (see "New defaults") | |
| R2-N3, N5, N6, N8 | fixed | |
| R2-N4 | fixed: the claim is withdrawn and D11 is added | |
| R2-N7 | fixed: the next cut needs C1-C7 only | |
| Journal bound "104 MiB" | **false** (R3-B3) | |

## Recovery: unique names, no generation (focus R2-B1): CONFIRMED

I tried to break D12 and I7 with a crash during recovery and a second crash.
**Unique file names per attempt, matching by content hash and deleting by
interval number are enough. No stored generation is needed.** I checked these
cases:

- **A frame is durable but its pre-image is not (W4 before W3), then two
  crashes during redo.**
  - Attempt 1, R7 (c): the block on disk is still `c0`. Redo appends `c0` to
    `<P+1>-1` and syncs it, then writes the block. Then the first crash.
  - Attempt 2 finds the block torn. R6 has read `<P+1>-1`, whose name R6 of
    attempt 1 synced, so (d) finds `c0`.
  - A torn tail in `<P+1>-1` can only come after records that were already
    synced, so the reader's "stop at the first bad record" loses nothing.
- **Interval numbers of an attempt collide with original numbers.** Example:
  the original `<P+2>-a0` exists while attempt `a` serves interval `P+2` from
  `<P+2>-a`.
  - The collision is harmless. A record is used only if its content hash
    matches, and both files are deleted together by the C8 of commit `P+3`.
  - Neither file is needed after commit `P+2` is durable.
- **Reuse of an attempt number.** The running attempt always owns the logs of
  intervals `K`, `K+1` and `K+2`. C8 never deletes these. So "highest plus
  one" increases from attempt to attempt.
  - A number can repeat only if R6's directory sync did not happen, and then
    redo has written nothing into that file.
  - Exclusive create refuses any collision.
- **The redo commit `P+1` is lost, before or after served commands.**
  - The index opens at `P`. Commit `P+1` skipped C8 and C9, so every file is
    present.
  - The served intervals have their pre-images in `<P+2>-a` and `<P+3>-a`,
    under the normal I3 and I3a.
  - The first deletion is C8 of commit `P+2`. If that commit is durable, the
    redo base is at least `P+1`. If `P+1` is lost and `P+2` is durable, that
    is the multi-commit case the design does not cover.
- **Commit `P+1` is lost and the trim of the original run.** This works as in
  round 2: R2 accepts `next_floor(P)`.

One sentence in the argument is false, but its conclusion holds (R3-N1). The
suffix bound is false (R3-B1).

## BLOCKING

**R3-B1. The redo bound "at most three intervals, 96 MiB of journal, 48 MiB of
layer" is false after a lost redo commit, which the design treats as
recoverable (5.4 "Bound", R7 "the layer limits do not apply", 5.3 "Memory is
bounded").**
- Scenario:
  - R8 commits `P+1` in line, covering a suffix of up to 96 MiB. Its
    `fdatasync` returns, but the device lied.
  - R9 serves. Layer `P+1` counts as committed, and C7 of R8 created the log
    of `P+3`. So cut `P+2` is allowed (5.3).
  - Interval `P+3` then runs while commit `P+2` is in C1-C4. Both intervals
    can reach their hard limit of 32 MiB.
  - Crash before commit `P+2` is durable.
- bbolt reopens at `P`. 5.6 and the 8.6 test ("a lost commit `P+1` ... after
  some served commands") say this is recoverable. The suffix is now
  96 + 32 + 32 = **160 MiB of journal and 80 MiB of layer**.
- R7 lifts the layer limits, so nothing stops this. Every further lost redo
  commit adds up to 64 MiB, until the journal limit.
- The correctness argument still holds. The claim that "the suffix is bounded,
  so memory needs no intermediate commit" is the stated reason for D12, and
  its number is wrong.
- Fix (bounded, fail closed):
  - State the bound as the previous redo suffix plus two hard-limit
    intervals: 160 MiB of journal and 80 MiB of layer for one lost commit.
  - Have R7 refuse a suffix above that bound. Such a suffix needs two lost
    commits, which the design already does not cover.
  - Correct the numbers in 5.3 and 5.4, and the RAM row of section 2.

**R3-B2. The payload part of the pass, and F3, can still block a healthy volume
on a block that is being written (6 "Payload part", 5.3 F3, W6).**
- W6 does the `pwrite` **first** and only then notes the block, checksum and
  write sequence in the dirty set (5.2 W6).
- Scenario for F3: block `B` is hot, for example a database page rewritten
  every few ms.
  - F3 reads `B` after the worker's `pwrite` of a new version, but before W6
    notes it.
  - F3 gets the new bytes, and the entry still holds the old checksum and
    sequence. "A mismatch on an unchanged entry blocks the volume."
  - The window is a few microseconds per write. F3 reads every written block
    about once per second. A hot block hits the window within hours.
- The payload part copies "F3's rule". Its second read lowers the odds but
  removes nothing, because the worker never takes the mutex.
- So the claim "only a block whose checksum and write sequence were the same
  before and after the read can be a mismatch" is false. I wrongly called F3's
  skip correct in round 2.
- Fix: use a seqlock per file, or per block.
  - Before the `pwrite`, the worker sets the sequence to an odd "writing"
    value. After the note, it sets the next even value.
  - F3 and the pass skip when the sequence is odd or has changed.
  - Also state how the pass reads "the worker's view (layers, then index)"
    while the worker never waits on it. Today no mechanism is named. For
    example, use atomics that the worker publishes per object.
  - Add the case "read between `pwrite` and note" to the 8.6 pass tests and to
    the F3 tests.

**R3-B3. The corrected journal bound, "104 MiB at the hard limits" (56 MiB
while keeping up), is still false (5.5, 7, 8.5, 13).**
- Commit `K` trims to `floor(K) = next_floor(K-1)`, the last SEAL at or below
  `T(K-2)`.
- While commit `K+1` runs, before its T2, the journal holds intervals `K-1`,
  `K`, `K+1` and the running interval `K+2`. That is **four** intervals plus
  less than one segment. The text counts the state only after T2 of `K+1`.
- The segments are also 16 MiB, not 8 MiB. The service default is
  `c.Segment.MaximumBytes = 16 << 20` (`fsservice/service.go:568`). 5.1
  ("Segments are at most 8 MiB") and 8.2 ("once per 8 MiB") cite 8 MiB.
- The peak is 4 x 32 + 16 = **144 MiB** at the hard limits, and 4 x 16 + 16 =
  80 MiB while background work keeps up. With 8 MiB segments it would be
  136 MiB and 72 MiB. Revision 2's 72 MiB was the four-interval count at the
  trigger, not a mistake.
- Fix:
  - Correct 5.5, 7, 8.5 and 13.
  - Either set the segment size to 8 MiB as a design decision (D7), or use
    16 MiB in 5.1 and 8.2.
  - Check `Gj` and the "4 intervals" soft limit of the retained journal
    against the corrected peak.

## NON-BLOCKING

- **R3-N1. One sentence in "A crash during recovery" is false; the conclusion
  holds.**
  - The sentence is "every such record lies in a log of interval `P+1` or
    later". R7 (c) skips the append when the table "already has a record with
    that hash". That record can be in `<P>-a0`, for example when another block
    had the same content at `T(P-1)`.
  - Attempt 2 then relies on an interval-`P` log. The conclusion holds,
    because I7 keeps every log present at open until commit `P+2`, and after
    that `c0` is never needed.
  - Fix: write "in a log that existed at open or that an attempt wrote; I7
    keeps all of them until commit `P+2`". Add a test in which the deduplicated
    record belongs to another block in an interval-`P` log. This shows that
    lookup ignores allocation and block number.
- **R3-N2. The `NoFreelistSync` citation is slightly off; the claim is true.**
  - `db.go:420-422` rebuilds a missing freelist (`freelist.Init(db.freepages())`).
  - `tx.go:219-226` writes none when the option is set
    (`SetFreelist(PgidNoFreelist)`).
  - `db.go:308` is the reverse direction: it writes a freelist again when the
    option is switched **off**. That supports "reversible without a format
    change". Say so, rather than citing it for the rebuild.
- **R3-N3. The free-space reserves are sized for two commits, not for a stream
  of freeing commands under snapshots (5.3, test 4a).**
  - On ZFS with snapshots, every index page that is rewritten, every journal
    frame and every pre-image costs new pool space until the snapshot ages
    out. A long `rm -rf` of small files can use up `G` (320 MiB).
  - The text already says the service then blocks. Also say that 4a runs
    without snapshots, and that on the lab "a full volume can be freed" holds
    only for a bounded amount of freeing work.
  - `tomb` and `ret` records grow with every freeing command. They are not
    live records, so the growing/freeing split does not count them. Say this
    is intended.
- **R3-N4. The apply window defaults are below the design's own retained
  journal.**
  - `apply.MaxFrames` defaults to 4096 and `MaxBytes` to 64 MiB
    (`service.go:558-562`). One hard-limit interval already has 8192 frames,
    and the retained journal is 144 MiB.
  - The limits table in 4.1 says these limits now bound the retained journal.
    Give the new defaults, or growing commands hit NO_SPACE long before the
    hard limits of 5.3.
- **R3-N5. The R6 table and "unclean stop" are not specified.**
  - Say that the hash table holds positions (file and offset), not 4 KiB of
    content. Otherwise it is not covered by any memory bound.
  - Say how R8 knows a stop was unclean, for example a clean-close flag in the
    last record. If this is not defined, the safe default is to always run
    D11.
- **R3-N6. The derived-bucket count check needs a total that is not in the
  record.** `pinobj` holds **active** pins. The totals list "pins". Add an
  active-pin total, or define "pins" as active pins. Otherwise the "both sides
  have the same count" check does not close for `pinobj`.
- **R3-N7. Sections 2 and 7 still say restart is "open + redo of at most three
  intervals"**. Since D11 that is only true after a clean stop. Correct them
  and point to D11.

## New defaults (focus): conflict with "writes must not get slower as data grows"?

The rule (`Performance.md`): the work for a write "must not grow with ... the
size of the file, the number of files or the total data", and background work
is acceptable "if it does not hold up writes".

**Truncate committed in one piece: conflicts.**
- C4 deletes `d / 64` `sum` records for each truncate in the interval. A
  truncate of a 1 TiB file deletes about 4.2 million records holding 8 GiB of
  checksums, in one commit.
- At a hard limit, the next cut waits for that commit (8.3 says so). So one
  write's wait grows with the size of a file that someone else truncated. This
  is background work that holds up writes, and it grows with file size.
  `TestWriteWaitBoundedByFileSize` would show it only if the run reaches a hard
  limit.
- Bounded alternative: spread truncate as reclaim already is:
  - C4 puts a durable range record (allocation, first group `g`, epoch `E`)
    and deletes at most 4096 groups per commit, sharing reclaim's budget.
  - Each `sum` value carries the epoch of the commit that wrote it (8 bytes,
    format still new). The deleter removes only groups with an epoch below
    `E`, so a write into the range after the truncate is never deleted.
  - Reads and R7 treat a group in a pending range with an epoch below `E` as a
    hole.
  - The commit then stays within the limits of D7, and 8.3's wait no longer
    has a term that depends on file size. The pass and the set digests see the
    leftover groups as ordinary records until they are deleted, as for
    reclaim.

**D11 (index check before serving after an unclean stop): no conflict with
the letter of the rule, but it breaks the design's own bounded-restart goal,
and it grows with stored data.**
- No single write does more work.
- The index part covers `sum`, which is 1/128 of the stored data (8 GiB per
  TiB). After an unclean stop, every write waits for a time that grows with
  stored data and history: about 32 s per TiB at the stated rate. On a cold
  ZFS cache, reading pages in key order is not sequential, so expect more.
- It applies only after an unclean stop, and it fails closed. I accept it as
  the safe default under AGENTS.md.
- Bounded alternative, if `o55` shows the time matters:
  - Before serving, check only the catalog, ledger and derived buckets. These
    grow with files and history, not with data.
  - Leave `sum` to the background pass. That is safe only if a lost `sum`
    page cannot read as a hole. So `obj` must carry a count, or a digest, of
    the object's `sum` groups, and reads and R7 must compare against it.
    Otherwise a missing group would silently read as zeros.
  - This makes restart grow with the catalog, not with data. Record either
    choice under D11, with the time per GiB of index measured in `o55`.

## Answers to the focus questions

- **R2-B1.** Correct. Unique per-attempt names, content-hash matching, deletion
  by interval number, I7 and the skipped C8 and C9 of commit `P+1` survive
  every crash and second crash I could build, including a lost `P+1`. No
  generation is needed. The memory and journal bound of the redo is false
  (R3-B1). One argument sentence is false (R3-N1).
- **R2-B2.** The index part is correct. The payload part and F3 are not
  (R3-B2).
- **R2-B3.** Fixed.
- **R2-B4.** Fixed. The bbolt claim is verified (R3-N2).
- **N1-N8.**
  - Reserves: the sizes are consistent. 2 x 32,768 x 4 KiB = 256 MiB, and
    2 x 8192 x 4156 B is about 65 MiB, so "about 320 MiB" is right. A
    hard-limit interval has 4096 commands, with at most two partly changed
    blocks each, so 8192 pre-images is right. The limit under snapshots is
    R3-N3.
  - The journal bound is still false (R3-B3).
  - The other items are fixed.
- **D11 and truncate in one piece.** See "New defaults" above. Truncate
  conflicts with the rule, and I give a bounded alternative. D11 is acceptable
  as a fail-closed default, and I give a bounded alternative.

## Verdict

BLOCKED (R3-B1, R3-B2, R3-B3). Each is a false claim with a fix in the design
text. The recovery argument itself, the observer's no-generation question, is
confirmed.

---

# Review round 2 for task n55 (storage core design, revision 2)

Reviewed: `origin/n55-storage-design` at 444f756 (revision 2) against
`origin/main` (merge base d51bbda). Diff: `docs/design/Storage-core.md`
(955 lines) and `README.md`. Reviewer host: `vm` (cloud container),
2026-12-17. Round 1 is kept below.

## Checks run

- `git fetch origin n55-storage-design main n55-review-1`;
  `git diff origin/main...origin/n55-storage-design`: the diff changes only
  docs (the design and README). No code, tests, goldens or formats changed,
  and no test that existed at the merge base is gone. The README claim
  ("design only, nothing implemented, awaits the next review") is true.
- I did not build, lint, test, run `-race`, kill mutants or run CRAP, because
  no code changed. There is no `ask` CLI or `crap-check.sh` in the cloud, and
  neither counts as a blocker.
- I read AGENTS.md, `docs/Direction.md` and `docs/NFS-guest-path.md`. The diff
  does not touch `Takeover.md` or takeover code.
- I checked the citations in 6.1 against the code: `catalog.go:30`, `:70`,
  `:76`, `:84`, `:271`, `:275`, `:302`, `:322-326`, `:335-341`, `:458-463`;
  `apply/operation.go:84`; `fsservice/reservation.go:99`;
  `apply/restart.go:35` (`SuspendRestart`); `fsservice/mutation.go:526-548`
  (`admitPlan`).
- bbolt v1.4.3 source (`go mod download go.etcd.io/bbolt`): `tx.go:219`
  (`commitFreelist` on every commit unless `NoFreelistSync`), and
  `internal/freelist/shared.go:278-300` (`EstimatedWritePageSize`, `Write`).
  Both freelist types write every free and pending page ID on every commit.

## Round-1 findings: status

| | Status | Note |
|---|---|---|
| B1 | **fixed** | I3a and the cut precondition (5.3) mean no interval starts before its log's name is synced. C8 creates `PRE(K+2)` one interval ahead. Rows "in W6" and "in C8" hold. In normal operation I found no interleaving that writes into an unnamed log. During redo, see R2-B1. |
| B2 | **fixed** | I5 now trails by one commit (C7: epoch <= K-1 after commit K). I checked the lost commit K case: every unlinked file is reclaimed in `IDX(K-1)`. A second-order case under redo is in R2-B1. |
| B3 | **fixed** | `SuspendRestart` builds its own image from the store (S4 row). The tests that must stay green are named (4.2, 8.9). `SuspendRestart` reads the full history (`restart.go:39`), so the controlled path needs the trim switch off. That holds, because S6 is off by default. Name it in S6. |
| B4 | **fixed in principle**; the copy mechanism is broken, see R2-B3 | |
| B5 | **partly fixed** | The worker no longer holds a write transaction, and the pass uses short read transactions. The new running-XOR mechanism is racy (R2-B2), and D10 brings back a long read transaction (R2-B3). |
| B6 | **fixed** | The per-kind table matches the code. Create rejects a retired allocation (`:271`) or a non-zero revision (`:275`). Name edits compare the full old state (`:302`). HandlePin requires a new pin (`:322`). HandleRelease requires `old.Active` (`:326`). Reclaim fails with NotFound (`:336`). A no-op Rename returns nil (`:458-463`). What is given up, the fallback and the tests are stated. |
| N1-N13 | fixed or answered | Except that my own N2 advice was wrong (R2-B4). |

## BLOCKING

**R2-B1. Redo deletes pre-image logs it still needs, and it appends to
original logs (observer's check: confirmed).**
- R6 redoes "with the original cuts replaced by cuts at the same triggers".
  A redo cut `K` requires layer `K-1` to be committed (5.3), so any redo with
  two or more cuts commits checkpoints during redo. After each commit, C8
  deletes `PRE(K-1)` and C9 trims.
- The T2 row of 5.6 says that during redo "the index is still at the old
  checkpoint and no pre-image log was deleted". Both cannot hold.

Concrete scenario (lost index commit `K`, the case 5.6 calls recoverable):
- Original interval `K` is 32 MiB, and so is `K+1`. Both are allowed, because
  an interval grows to twice the trigger while the previous one is
  uncommitted. Block B is first changed in part at 40 MiB into the suffix, in
  original interval `K+1`. Its content at `T(K)` is in `PRE(K+1)`. The crash
  tears B on disk.
- Recovery opens `IDX(K-1)` and redoes from `T(K-1)` with cuts every 16 MiB:
  - redo cut `K` at 16 MiB, commit `K`, C8 deletes `PRE(K-1)`;
  - redo cut `K+1` at 32 MiB, commit `K+1`, C8 deletes `PRE(K)`;
  - redo cut `K+2` at 48 MiB. The cut needs `PRE(K+3)`, which C8 of `K+1`
    created. Commit `K+2` runs in the background while redo goes on, and C8
    of `K+2` deletes `PRE(K+1)`.
- Redo reaches the partial change of B at 40 MiB only after the third cut, by
  which time `PRE(K+1)` may already be gone. Two outcomes are then possible:
  - Redo finds B torn and no matching pre-image, and R6 refuses.
  - A second crash happens after commit `K+2`. The index then holds `T(K+2)`,
    the original log is gone, and C9 has trimmed the frames that wrote B's
    old bytes. Those bytes then exist nowhere. This is the same class of loss
    as round-1 B1.
- The 60 s trigger has no meaning during redo, so "the same triggers" is not
  even well defined.

A second defect is in the same row:
- Redo runs the normal W6 path. When it changes B in part after a redo cut,
  I3 appends a pre-image to the current log, and that log has an **original**
  name (`PRE(K)` or `PRE(K+1)`).
- If the original crash tore the tail of that log in W3, redo appends after a
  torn record. A partial record of a few hundred bytes moves every later
  fixed-size record (4,156 bytes) off its grid.
- Unless the reader can resynchronise, redo's own pre-images are unreadable.
  A second crash during redo then hits R6's "no pre-image matches".

The observer's suggested fix. I agree with all five points, with two
additions:
1. *Delete nothing during redo* (no pre-image log, no `del` file, no
   segment). Correct and needed.
2. *Redo may still commit to bound memory.* This is sound if redo's own
   partial changes follow I3 and I3a in redo's own logs. A second crash after
   a mid-redo commit `K'` then needs:
   - for blocks redo already changed after `K'`: redo's logs;
   - for blocks torn by the first crash and not yet reached: the original
     logs.

   Both are kept.

   A simpler alternative: redo uses no intermediate cuts. One layer covers
   the whole suffix, which is at most three intervals of at most 32 MiB each,
   the same order as today's two-layer hard limit. The index then stays at the
   old checkpoint until one commit at the end, and a second crash is the same
   as the first. I recommend this, because it makes the T2 row true as
   written.
3. *Originals go only after redo reaches the end and a checkpoint after that
   is committed.* **Add one more commit** (D4's margin). Call the first commit
   whose `through` is at or after the journal end at open `E`. If commit `E`
   is lost (the case 5.6 treats as recoverable), bbolt reopens at the
   previous checkpoint: the old one, or a mid-redo `K'`. That redo again needs
   the original logs. So delete originals only after the commit that follows
   `E`. This matches the normal C8 rule.
4. *Redo's logs get names that cannot collide with or append to originals.*
   Correct and needed, for the torn-tail reason above. Use, for example,
   `PRE(g, e)`, with a recovery generation `g` that is stored in the
   checkpoint record and raised at every open.
5. *A second crash at any point during redo must work.* The rule must be
   persistent. After a second crash, R5 must know that every log of an older
   generation is still needed. Store the journal end at the first open (or the
   generation from which deletion is allowed again) in the checkpoint record.
   No client command runs during redo, so that end does not move between
   crashes.

   Required tests: a crash at every redo step, and a lost commit of `E`, each
   with a block torn by the first crash whose partial change lies after a redo
   cut.

**R2-B2. The background pass's running XOR gives false mismatches and blocks
healthy volumes (6, "The background pass").**
- The committer adjusts the running value only for keys "at or below the pass
  position".
- Scenario: the pass opens a short read transaction on snapshot `K` and scans
  keys `(p, p+256]`. Meanwhile the committer commits `K+1`, which changes key
  `k` in that slice. Since `k > p`, the committer does not adjust. The slice
  still reads `k`'s **old** value from snapshot `K`, and the pass moves past
  it. At the end, the running value holds `old(k)` and the set digest holds
  `new(k)`. The mismatch blocks the volume.
- Commits come at least every 60 s while dirty, and a pass lasts up to 24 h,
  so this race is near certain on a busy volume.
- A second race, on payload blocks: the pass "skips blocks in a dirty set".
  The pass checks membership, the worker writes the block (which makes it
  dirty), and then the pass reads the new bytes against the old checksum. That
  is a time-of-check to time-of-use race and another false block. F3 already
  has the right pattern: check the write sequence again after the read.
- Fix:
  - Run each slice under the shared mutex: begin the transaction, scan, move
    the position, release.
  - Take the mutex in the committer across C4's commit and the delta.
  - Compare against the digest of the snapshot of the last slice.
  - For blocks, compare the dirty entry or write sequence before and after the
    read, and skip if it changed.
- Also: `del`, `opid` and `pinobj` are in no set digest, so the pass does not
  check them. Either add them or say why not. `pinobj` and `opid` are derived
  indexes whose drift would go unnoticed.

**R2-B3. D10's index copy is consistent but not bounded, and it brings back
round-1 B5 (4.3, 5.7).**
- "One sequential read transaction (about 1 s per 256 MiB)" is one read
  transaction whose length grows with the index. `tomb` and `ret` grow for
  ever (section 11), so it grows with history.
- In bbolt 1.4, while that transaction holds `mmaplock` shared, a committer
  that must grow the file waits on `mmaplock.Lock()`. Go's `RWMutex` then
  blocks every new `RLock`, so the worker's short read transactions stall for
  the rest of the copy.
- The long transaction also pins every page freed meanwhile, which makes
  growth and a remap more likely.
- Where the copy goes is not stated. A copy in RAM is impossible for a large
  index on a 2 GiB guest.
- 5.7 says "the design therefore has no long read transaction". With D10, that
  is false.
- Fix: say where the copy goes (a file on the data dataset, bounded by the
  index size) and do one of these:
  - stop the committer for the copy. The worker then runs into the layer hard
    limit, and the wait is bounded by copy time. State that bound.
  - take a ZFS snapshot of the data dataset right after a commit and hash from
    the snapshot, with no transaction held. On the lab, mind the f3-to-f2
    replication snapshots (`docs/Lab-replication.md`): they are not to be
    reused or owned by this.

  D10 is for `105`/`8r3`, but the claim in 5.7 is part of this design.

**R2-B4. The checkpoint bound is false: bbolt writes the whole freelist on
every commit (2, 8.3, 8.4, 8.5).** This corrects my round-1 N2.
- `FreelistMapType` makes allocation cheap. But `tx.Commit` calls
  `commitFreelist` (`tx.go:219`) whenever `NoFreelistSync` is false.
  `shared.Write` (`freelist/shared.go:287`) then writes every free and pending
  page ID; the hashmap type also copies and sorts them.
- The cost per commit is O(free pages), which grows with the index's
  high-water size and churn, not with the dirty set.
- So these claims are false, although small (8 bytes per free page):
  - "Checkpoint: O(dirty blocks x log n)";
  - "does not depend on the volume" (8.3);
  - test 8.4, "bounded by the dirty set, not by the volume", unless the large
    point happens to have a compact index.
- Fix: put `+ O(free pages)` in the bound and in 2. Either accept it (it is
  bounded by the index size) or set `NoFreelistSync` and accept an O(index)
  scan at open; that is a choice to record under D1. Build test 8.4's large
  point on a fragmented index.

## NON-BLOCKING

- **R2-N1. NO_SPACE first refuses the commands that free space.**
  - At the data-space threshold every mutating command gets NO_SPACE,
    including unlink, rmdir and truncate down, so a full volume cannot be
    freed through NFS.
  - Today `admitPlan` judges the planned state, so a command that shrinks the
    store passes (`mutation.go:537-546`).
  - Keep a small reserve for commands whose plan does not grow logical bytes
    or index records.
  - Freeing space also needs two commits (I5), each with copy-on-write pages.
    State the size of the "index head-room".
  - On the lab, ZFS snapshots (replication every 10 minutes) keep freed blocks
    for a while, so the threshold must count the pool's real free space.
- **R2-N2. Layer memory is not bounded by the listed hard limits.**
  - The limits count frames, journal bytes, files and payload bytes.
  - Truncate and reclaim delete O(d/64) `sum` records per command, and the
    journal frame of such a command is tiny. So one interval of 4,096
    truncates of large files can hold O(n) deleted keys in a layer, and the
    commit cost grows with it.
  - Add a cut trigger and a hard limit on layer keys (or layer bytes).
  - Say whether a reclaim deletes the `sum` records in the layer or at C7.
- **R2-N3. The wait table omits the remap and the pass slice.**
  - A worker read can wait for a committer remap. The remap itself waits for
    every open read transaction, including a pass slice that reads up to
    4 MiB of payload while it holds its transaction.
  - Both waits are bounded, but neither is in 8.2.
  - Better: read payload blocks after the slice's transaction ends, so that a
    pass transaction covers only index records.
- **R2-N4. "A loss of more than one commit ends in a refusal at R2 or R6"
  (5.6) is not shown.**
  - Suppose commit `K` is lost and commit `K+1` reaches the disk. Commit
    `K+1`'s pages build on `K`'s, so its tree may point at lost pages.
  - Those pages may still hold older bbolt pages whose records have valid
    CRCs. bbolt opens at `K+1` and serves stale records.
  - R1 checks only the `meta/state` record. Detection falls to the background
    pass's set digests, not to R2 or R6.
  - Say "detected by the pass, or not at all", or run a full pass before
    serving after an unclean stop while reuse is new.
- **R2-N5. Holes in redo and W6.**
  - The `sum` value for a hole is all zeros, which is not the SHA-256 of a
    zero block.
  - After a crash, a hole block on disk may hold bytes from the lost interval.
  - State that W6 and R6 take zeros for a hole without reading the disk.
    Otherwise R6's "block differs and no pre-image matches" refuses a
    recoverable store. That is fail-closed, but it is a false refusal.
- **R2-N6. Live-only `Objects`/`Entries` limits are sound for the single
  node**, given 4.1 and section 11. Uniqueness of a duplicate Create still
  rests on `ret`, which stays.
  - The old limits also capped memory. Now nothing caps the index except disk
    space (R2-N1) and pass time (reported).
  - Make the pass-time report an alert, not only a metric.
- **R2-N7. The back-pressure numbers are consistent, and they bound memory and
  the wait for one write:**
  - two layers, each at most twice the trigger;
  - two dirty sets, each at most about 8,192 blocks;
  - at most 1,024 unsynced files and 32 MiB unsynced;
  - a delay of 0-20 ms between the soft and the hard limit.

  The wait at a hard limit is "the rest of one checkpoint" only with R2-B4
  (freelist) and R2-N2 (layer keys) added. The critical path to the next cut
  also includes C7's unlinks (one per reclaim in the interval, each with a
  directory sync) and C8, because the cut needs `PRE(K+1)`. Name both in 8.3.
- **R2-N8. S6 and controlled restart.** `SuspendRestart` reads the full
  history (`restart.go:39`). State in S6 that the controlled path requires the
  trim switch off, or that it refuses when the switch is on.

## Answers to the focus questions

- **Crashes between flusher, committer and worker.** In normal operation they
  are correct. The layer hand-off (C6) runs on the worker, so it does not race.
  The flusher's "synced through `s`" gives I2. Lost commit `K` and the C7 and
  C8 crash rows hold. Recovery is broken (R2-B1).
- **Blocks written again during a flush or commit.** I2 and I3 restated on
  cuts are correct. A block changed again in `K+1` has its content at `T(K)`
  in `PRE(K+1)`, checked against the layer-`K` checksum. F3's skip is correct.
  The pass has the same race and no skip (R2-B2).
- **I3a.** Correct in service. R5 creates the logs. Redo appends to original
  logs (R2-B1).
- **B2 (deferred delete).** Correct in service. Redo must defer it too
  (R2-B1, point 1).
- **A checkpoint does not stall writes.** True for the work done on the
  worker. Below the hard limits, the wait for one write is the journal fsync,
  maybe a pre-image fsync, a rotation and a remap (R2-N3). Back-pressure
  bounds memory and the wait, given R2-N2 and R2-B4.
- **D10.** The copy is consistent but not bounded, and it stalls the worker
  (R2-B3).
- **Live-only limits.** Sound (R2-N6). **NO_SPACE first** is not sound for
  commands that free space (R2-N1).
- **Formats and goldens, and `fsapi.Filesystem`.** Unchanged. The list in 4.2
  is now complete.
- **Main usable at each step.** Yes. S5 and S6 are behind switches that are
  off by default.

## Verdict

BLOCKED. R2-B1 (confirmed from the observer's check) and R2-B2 break the
recovery and integrity argument. R2-B3 and R2-B4 are false claims. All four
can be fixed in the design text.

---

# Review round 1 for task n55 (storage core design)

Reviewed: `origin/n55-storage-design` (0ee575a) against `origin/main`
(merge base d51bbda). Diff: `docs/design/Storage-core.md` (new, 579 lines) and
`README.md` (+10). Reviewer host: `vm` (cloud container), 2026-12-17.

This is an adversarial design review of the crash and recovery argument. The
design is mostly sound. The core redo lemma holds, the one-interval redo is
idempotent, acknowledged-write durability is unchanged, and the "stale data
dataset" case works for a crash-consistent ZFS snapshot. Six findings break a
claim or leave a step without a mechanism. All six can be fixed inside the
design document.

## Checks run

- `git fetch origin n55-storage-design main`; `git diff origin/main...origin/n55-storage-design`:
  docs only (design and README). No code, tests, goldens or formats changed.
  No test that existed at the merge base is gone.
- Build, lint, test, `-race`, mutants and CRAP: not applicable, because no code
  changed (reviewer card: skip 2, 4–6). There is no `ask` CLI and no
  `crap-check.sh` in the cloud. Neither counts as a blocker.
- I read AGENTS.md, `docs/Direction.md` ("Current direction") and
  `docs/NFS-guest-path.md` ("Cache domain rule"). The diff does not touch
  `Takeover.md` or takeover code, so the cache-domain check does not apply.
  Later, Takeover L5 "fresh private roots" (`Takeover.md:1850`) must be
  rewritten, as the design already says in 4.2.
- I checked the design's citations against the code: `fsservice/service.go`
  (`journalProtected` :387–455, the `PreviousSeal` refusal :564, the single
  worker queue in `Dispatch` :143–163), `storage/catalog.go` (the receipt checks
  in `Apply` :30–81, `Read` :199), `storage/format.go` (defaults :110,
  `ensureObject` :167), `storage/publication.go:372`, `storage/image.go:388–400`,
  `apply/replay.go` (`Authorization` :29, digest :235), `apply/operation.go:110`,
  `apply/restart.go`, `fsservice/controlled_restart.go`,
  `controlledruntime/restart.go`, `fsservice/mutation.go:526`,
  `vfs/simulator.go:113–116`, `journal/segment/recovery.go:54,220`,
  `writer.go:266`, `Checkpoints.md` l.20–21, 38–39, 640 (E6), and
  `Emergency-format.md` l.866–873.
- Goldens: `find . -type d -name testdata`. I compared the result with the list
  in 4.2 (see N8).
- f55: `origin/claude/commit-cost-journal-history-r16bgk` contains only the root
  cause and the red test (Performance.md and `commit_history_test.go`). It has
  no code that the chain digest would collide with.

## BLOCKING

**B1. A new pre-image log's name is never made durable before the log is used
(5.2 W3, I3).** W3 appends pre-images and `fdatasync`s the log. The only
directory sync for pre-images is the one per checkpoint in C6 / "pre-image
directory (1)". The first partial write of an interval creates `PRE(e)`. Under
the project's own crash model, a name is not durable even after the new file
itself is synced (`vfs/simulator.go:114–116`: "even syncing the new file does
not make its name durable"). POSIX gives the same rule.

Scenario:
- At K, block B of file X holds acknowledged data `c_K(B)` from an earlier
  interval. Its frames are below the floor and trimmed (S6).
- A 100-byte write at offset 0 of B runs. W3 creates `PRE(e)`, appends the old
  B and `fdatasync`s the log. W4 runs. W6 `pwrite`s the merged block.
- Power cut. The simulator keeps the log's data but drops its name, and tears
  B.
- Recovery: R5 finds B ≠ `c_K`, finds no pre-image and refuses.
- Result: bytes 100–4095 of B are acknowledged data that now exists nowhere.
  This is data loss, not just a fail-closed stop.

Fix: create the next interval's log and sync its directory inside the
checkpoint, before C4. Alternatively, sync the directory when the log is created
and before any W6. Add a crash test for this ordering.

**B2. "Redo from K-1 works" after a lost index commit is false once C6 has
removed `del` files (5.5 "Lost fsync … index commit K"; I5; C6).** I5 lets C6
unlink payload files as soon as the commit that records their reclaim has run.
That commit is exactly the one this case assumes was lost.

Scenario:
- Interval K-1→K: op o1 partially writes object X, block 0. A pre-image is
  taken. Op o2 reclaims X, so `del` gets X.
- Commit K's fdatasync is lost (the device lied). C5 passes because it reads
  the page cache.
- C6 unlinks X's payload and syncs the directory. That sync is real.
- Crash. bbolt opens at K-1, where X is live.
- Redo of o1 must `pwrite` into a payload file that does not exist. R5 errors
  and the volume is refused.

This is the case the design names as the reason the floor trails by one
checkpoint. Fix: give `del` the same one-checkpoint lag. Unlink the files that
were recorded in `del` by commit K-1, after commit K. Alternatively, let redo
recreate a missing payload file for an object that redo later reclaims.

**B3. S4 breaks the frozen 9p / controlled restart path, so "each step leaves
main usable" is false (9, S4; 4.1 "Progress root … Removed").** The path is:
- `fsservice.SuspendControlled` (`controlled_restart.go:42–52`) calls
  `apply.Result.SuspendRestart`.
- `SuspendRestart` reads `APPLIED` and the per-commit progress catalog image
  (`apply/restart.go`, `readFile(... "APPLIED" ...)`, `readCatalog`).
- `Reopen` then calls `storage.Open` on that image (`restart.go:102`).
- `controlledruntime/restart.go:38,134` uses this path.

S4 removes `APPLIED` and the images. The design keeps only the catalog image
codec "for the frozen 9p paths". The codec is not enough, because the path needs
the progress root that `publish` writes on every commit. Direction item 2
requires the 9p code to "stay unchanged as the way back". Fix: say which of
these S4 does:
- keeps writing a progress image on the controlled path only;
- makes `SuspendRestart` produce its own image from the index at suspend time;
- moves the removal of the controlled restart to NFS10.

In each case, the controlled-restart tests must stay green at S4.

**B4. The E6 digest mapping weakens an authenticated field (4.2 "Replication
messages: none change"; 4.1 set digest; V5).**
- `Checkpoints.md` l.20–21 says the closure manifest records **authenticated**
  catalog and payload digests. l.640 defines `Catalog, Payload, Ledgers`.
- The design fills these fields from the XOR set digests and itself calls those
  "not proof against a chosen-input attacker".
- File names and file contents are chosen by clients. The XOR of per-record
  SHA-256 values is linear over GF(2): with about 257 records of attacker-chosen
  content, Gaussian elimination finds a subset whose XOR is any target
  (Bellare–Micciancio, XHASH).
- So a catch-up base could match `Catalog` without matching the catalog.

"A text change, not a byte change" is true for the bytes and false for the
safety property. Fix: keep the XOR digests local, for accident detection only.
For E6, compute a canonical SHA-256 or Merkle root over an ordered index read
transaction at capture time, or use a collision-resistant incremental multiset
hash (for example LtHash with vetted parameters). Record this as a decision.

**B5. The background pass can stall the worker for a time that grows with
stored data, so section 8's per-command bounds are false (6, D6, D7, V1/V2/V5
compensating checks).**
- The pass "walks all buckets and all blocks" and recomputes the set digests.
  To compare those with `meta/state`, it needs one consistent view: one bbolt
  read transaction that is held for up to 24 h and "pauses under load".
- In bbolt 1.4, every read transaction holds `mmaplock.RLock()`.
- A write transaction that has to grow the file calls `db.mmap` during
  allocation in `Commit`, and that takes `mmaplock.Lock()`.
- So the checkpoint's C4 on the worker blocks until the pass ends. Every queued
  NFS command waits with it, because `Dispatch` serialises all commands on one
  queue (`service.go:157`).
- A long read transaction also pins every page freed in the meantime, so the
  file grows with churn × pass duration.

Fix:
- Run the pass in short read transactions that resume by key.
- Keep a "scanned-range digest" that W7 updates for keys that fall in the range
  already scanned. With XOR this is cheap.
- Alternatively, run the pass in bounded slices on the worker, inside the write
  transaction.
- Set `InitialMmapSize` with headroom.
- Name this hazard as a fact that D1's model index cannot show.

**B6. D3 (bounded receipt window): not agreed as written. The proof cites the
wrong code, and "can never apply twice" is not shown (6 V4, 10 D3).**
- V4 cites `operation.go:110`. That is `prior()`, the lookup of an *exact prior
  dependency frame* by sequence. It is not the duplicate-operation check.
- The identity check today is in `storage.Apply`: `receipts[slot]` for an exact
  retry (`catalog.go:30–37`, :72–76), and a scan of all receipts for "operation
  identity reused" (:77–81).
- After D3, a receipt below the floor is deleted, so reuse of that operation ID
  is no longer detected.
- In single-node `fsservice`, IDs are server-generated (`newUUID`,
  `mutation.go:36`, `execute.go:283`, :339), so reuse needs a bug or a duplicate
  from replication.
- "Its pin or object state no longer matches" must hold for **every** operation
  kind (`storage.Create … Reclaim`, `HandlePin`, `HandleRelease`, no-op
  `Rename`). The design gives no table for that.

`Checkpoints.md` l.38–39 asks for a "separate specified and proved replacement".
Fix: give a per-kind table that shows which precondition (expected revision,
allocation in `obj` or `ret`, pin generation, or similar) rejects a second apply
once the receipt is gone. Alternatively, keep `opid` permanently (16 bytes per
operation, the same growth class as `ret`) and bound only `op`. Until then D3
stays open, and S6 cannot trim receipts.

## NON-BLOCKING

- **N1. Pre-image file naming is ambiguous.**
  - C6 says "Delete `PRE(epoch-1)`". The row "after C4" says "`PRE(K)` and
    `PRE(K+1)` are both still there". The lost-commit case needs the
    pre-images of interval K-1→K.
  - These agree only if `PRE(e)` holds the pre-images of the interval that ends
    at checkpoint e. They are wrong under the other reading, in which an
    interval's log is named by the checkpoint it starts from.
  - Fix: state the convention and the deletion rule in one place.
- **N2. Hidden growth inside bbolt.**
  - The default array freelist in bbolt 1.4 is written in full on every commit,
    and `allocate` scans it linearly. Neither cost is in the estimates of 2 or
    the bounds of 8.3.
  - Fix: choose `FreelistMapType`. `NoFreelistSync` would make open an O(n)
    scan.
  - `ret` and `tomb` are permanent, so the index (`n`), the background pass and
    a set-digest recount grow with history, not only with stored data.
- **N3. The `Objects` budget still grows with history.** `admitPlan` counts
  `objects + Retired` against `Limits.Objects` (4096 by default,
  `mutation.go:537`). `ret` is permanent. So a volume reaches NoSpace after 4096
  creates in its whole life, whatever it holds now. The limits table in 4.1
  should say what `Objects` (and `Entries` with `tomb`) means after the change.
- **N4. A failed bbolt commit or fsync is not specified.**
  - A failed `Commit` (ENOSPC on growth, EIO) rolls back the whole open
    transaction, which is the whole interval's catalog state in memory.
  - Fix: state that this blocks the service, that the store is reopened
    through R1–R7, and that an fsync is never retried after an error.
  - A full data dataset stops checkpoints, and therefore trim, so the journal
    then fills too. Reserve space or define the order in which they are
    refused.
- **N5. Checkpoints cause tail latency.** A checkpoint runs on the worker:
  - C2 verifies up to 48 MiB;
  - C3 runs up to about 3,400 fsyncs;
  - C5 reads the dirty set back.

  The per-command bounds are amortised. One NFS call can wait seconds, so
  measure p99 against NFS timeouts. Until trim exists (S3–S5), C2 verifies the
  whole journal since genesis on every checkpoint, at least every 60 s when
  dirty. Each checkpoint therefore stalls writes for a time that grows with
  history, until S6.
- **N6. "Verified" in C5 checks no durability.** C5 reads the page cache. It
  catches our own bugs, not a lost fsync. The trim margin is what protects
  against a lost fsync. Say that, so that later readers do not trim at the
  newest checkpoint "because it is verified".
- **N7. Dependencies on trimmed frames are not covered.**
  - Every COMMIT depends on the previous `Through` position (`service.go:398`).
    After a trim, the oldest retained COMMIT always depends on a trimmed frame.
  - `prior()` (`operation.go:110`) indexes `h.entries[n-1]` as if history began
    at sequence 1.
  - T1 lowers the floor only for frames that a pin still needs.
  - Fix: state the rule for validating a retained frame whose dependency is at
    or below the floor (it is covered by the checkpoint record), and list
    `prior()` and the history indexing as code that S6 changes.
- **N8. Golden and testdata list is incomplete.** Not named in 4.2:
  - `internal/metrics/testdata/*.prom` would change if checkpoint or index
    counters are exported;
  - `internal/viewcontrol/testdata/`, `internal/controlledruntime/testdata/`,
    `internal/runtimeprep/testdata/` (`zq3-spec.json`) and
    `tools/lab/{,directlaunch,retained9p}/testdata/`, which look unaffected.

  Say "checked, unaffected" for each.
- **N9. Directory syncs for a new object.** C3's "sync the directories of
  created objects" must also sync `objects/` when a new `<aa>` directory is
  created (two levels: `ensureObject`, `format.go:167`).
- **N10. D1 (in-memory model index) leaves these unproven:**
  - bbolt API use: transaction lifetime across commands, the remap/reader
    interaction (B5), rollback on a failed commit (N4), freelist growth (N2),
    SIGBUS;
  - the real ordering between the bbolt file, payload and journal under power
    loss. The `SIGKILL` tests keep the page cache, so they cannot drop unsynced
    data.

  Only S7 (lab power cut) checks these, and S7 runs beside S6 and gates only
  canaries. Recommend that S5 reuse and S6 trim stay off by default until S7
  passes. That is the spirit of Direction item 4, and the plan does not say
  whether either has a switch.
- **N11. D5 (chain digest): the claim holds.** Only `apply` computes
  `HistorySHA256`. `validationAuthorizer` ignores it. `BarrieredRestart` stores
  `h.sum` and compares it only in-process (`restart.go:34`). No file or message
  carries it. E6 has no history-digest field. f55 has no code yet. Its verified
  tail should adopt the chain directly (S1 before S5), or S5 rewrites it.
- **N12. The stale-checkpoint row holds.** I checked "stale checkpoint +
  untrimmed journal: redo brings the store forward". It holds for a
  crash-consistent ZFS snapshot of the data dataset: the snapshot's payload
  and pre-images are older than, or consistent with, its index. A journal
  rolled back to a point after `through(K)` (an acknowledged tail lost) leaves
  payload blocks that are ahead of the index. They are caught on read, by W3's
  verify and by the pass, not by R3. Say so in 5.5.
- **N13. Durability is unchanged (checked).** The reply comes after the journal
  flush and `Protect`, as in `journalProtected` (`service.go:415–437`). Every
  fsync removed from the command path protects state that the retained journal
  can redo. W6 must also wait for W3's `fdatasync`, not only for W4. The table
  says W3 runs "in parallel" with W4. Make the dependency explicit.

## Answers to the focus questions

- **Durability.** Unchanged. No reply is sent for data that a crash could lose,
  except through B1: data that was acknowledged earlier, in the old part of a
  partially rewritten block.
- **One-interval redo.** Sufficient and idempotent under the lemma, given I3,
  except for the gaps in B1 and B2.
- **Bounds.**
  - History, file size and files: bounded per command, apart from N2, N3, B5
    and N5.
  - Stored data: bounded per command.
  - Checkpoint cost grows with the dirty set, and with history before S6
    (N5).
  - Startup: one interval, plus the bbolt freelist load.
- **`fsapi.Filesystem`.** Unchanged. The design touches nothing above
  `fsservice`.
- **Weaker points V1–V6.** Each has a reason and a compensating check. V4 rests
  on the D3 proof (B6). V1, V2 and V5 rest on the background pass (B5).
- **Step plan.** Main stays usable, except S4 (B3).

## Verdict

BLOCKED (B1–B6). All six fixes are changes to the design text. None needs a
new option.

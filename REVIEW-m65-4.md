# REVIEW m65, round 4: the changed growth rule (B2) and the lockstep harness

Final. The round-5 re-check of the fixes is REVIEW-m65-5.md.

- Reviewed: `origin/claude/m65-s6b-harness-gaps-lcgy7t` at 8d873a8e, then 5b210cd8:
  - 520a9d01 (product: round 3's B2, by a changed rule);
  - 8d873a8e (harness, task db5: lockstep, the per-op arm).
- Round 3 is REVIEW-m65-3.md on `m65-review-3`.
- Report only; nothing was changed on the task branch. `uname -n`: `vm`. No
  lab hosts were used.
- My own tools, in scratch worktrees, not committed:
  - an in-process random byte model of the redo (`TestZZRedoModel`);
  - a random crash generator over the real child processes (`TestZZGen`),
    with a free committer;
  - TestCrashSeedsReuse rerun with the first children free;
  - eleven mutants of the new branches.

The branch moved to 5b210cd8 during the round. It adds one test row and no
product code; see the mutant Mg below.

## BLOCKING

**B3. Missing tests for the changed rule: three of its branches can be
broken and every test of the branch stays green. One such break hides
damage.** I believe the product code is right (sections 1 and 2); what is
missing is the tests that pin it.

The rule's claim is that after each growth, `cut_i = c` holds for the file
and for the sums, and T4 refuses a mismatch at or above `cut_i` in the same
pass. Two mutants break that claim, and a third breaks the Write branch:

- **Me: the reset before a Write past the end does not note its cut.** Line
  `s.noteCut(op.Object, oldSize)` in `applyPayload` is new in 520a9d01.
  Without it, a byte damaged after the redone Write, in a block this pass
  has already summed, is **accepted by T and then summed over**. Its offset
  is below L0 and Lpass, but above `S_i`. So the redo hides damage.
- **Mf: a redone Truncate notes `size` instead of `min(size, S_i)`.** The
  line is older, but 520a9d01 makes the Truncate up a cut at `S_i`, and the
  rule now rests on that cut. The same damage is accepted after a Truncate
  up.
- **Mj: the reset leaves `bound` at the old file length.** The redo then
  refuses consistent volumes: "payload shorter than its size". In my model
  this happens even with no power cut, as soon as the killed run applied a
  Write past the end, e.g. seed ops `[W1653+46 T7489 ...]` with the killed
  run having applied only the first. It fails closed, but it is B2's kind
  of liveness loss, and no worker row has a killed run's Write past the end
  applied whole.

What survives each of them:

| mutant | `go test ./internal/storage` | storagecrash matched cases (14) | my model (1,500 seeds) | my T4 test |
|---|---|---|---|---|
| Me | ok | ok | 0 fail | **fails** (the damage is accepted) |
| Mf | ok | ok | 0 fail | **fails** |
| Mj | ok | ok | 74 fail (refusals) | ok |

The whole storagecrash package under Me and under Mj passes too, so no
test there catches them.

My T4 test (scratch `zz_t4_test.go` in `internal/storage`, on
`tornFixture`):
- the killed run applied a growth from 100, then W4200+10 and W4400+10.
  The growth is either W5000+10 or a Truncate to 9000. So L0 = Lpass >
  4300;
- the redo applies the growth and W4200, so block 1 has this pass's sum;
- a byte at 4300 is damaged;
- the redo of W4400 must be refused "at this pass's cut (100)".

It passes at 8d873a8e. It fails under Me (the Write row) and under Mf (the
Truncate row).

*To resolve.*
- Add T4 rows after a growth: a Truncate up, and a Write past the end, with
  damage in a block this pass summed. For example, extend
  `TestRedoRefusesMismatchAboveThisPassCut`.
- Add a row where the killed run applied a Write past the end in full, with
  the file past the end of that write, which kills Mj.
- Plan part 2, row T4, should name both growth branches.

No product change is needed if these rows pass as they do on my copy.

## 1. The rule: cut_i = min(size, S_i)

*What changed.* In a floored redo:
- a Truncate first cuts to `c = min(size, S_i)` and then extends to `size`;
- a Write at `off > S_i` first does the same with `c = S_i`, and extends to
  `off`;
- the cut verifies and rehashes the block at `c`, and drops every sum of the
  object above it. `groupsFrom` finds those sums in the index, not by a
  length.

Normal applies, and a redo with no floor, keep the old branches.

*Why it is right (my argument).*
- Journal truth after op i: the bytes `[0, c)` are the state before the op,
  and `[c, size)` are zeros or the op's own data. The cut and the extension
  remove nothing the journal keeps. Every byte at or above `c` that the
  killed run or an earlier pass left belongs to a later op, and this pass
  redoes that op (Lemma 4).
- After the op, the file and the index agree at and above `c`. Each byte in
  `[S_P, S_i)` was put by this pass together with its block's sum. So a
  mismatch that a kill explains has kept bytes below `S_P`, or bytes that a
  later Truncate discards.
- C1 synced the file to `S_P`, so L0 ≥ S_P. Lpass and cut_i below S_P only
  come from a Truncate of the suffix, whose discard covers the bytes above
  it (clause D).
- So T and D still accept every state a kill or a power cut leaves, and the
  clauses themselves did not change. A pass that is killed again leaves only
  states of the same kind; the next pass's Lpass may be `c`, but no earlier
  op keeps a byte above its own `S`.
- **S_i** is the catalog size during the redo: the kept record's catalog
  plus the ops redone so far. L0 does not feed it, so neither an L0 merge
  nor L0's stale lengths can change it. A lost index means no floor; that
  is the S6a path, which falls back to the rebuild and is unchanged.
- **Create** drops every sum by an index scan and cuts to 0.
- **Reclaim** drops sums up to the catalog size. Every earlier op of the
  suffix has been redone by then, and each cut dropped everything above its
  `c`. Sums above that size can only come from a later reuse of the
  allocation, and that reuse starts with a redone Create, which scans.
- **Write at off == S_i** (the strict `>`) has no gap. `keptBytes` stops at
  the old size, so no kept byte lies above `S_i`. Mutant Md below checks
  that `>=` changes nothing.

*Checked by a random model, not only by the worker's cases.*
`TestZZRedoModel` (scratch, in `internal/storage`, on the worker's
`tornFixture`):
- x has 100 bytes at P;
- 1 to 6 random ops: a Truncate up or down, up to 9 KB or across groups
  (700 KiB); a Write inside, at the end, or past the end;
- the killed run applies a random prefix with its sums, then maybe a torn
  op: file only, no sums, a write's bytes, a cut, or a cut and an
  extension;
- then maybe a power cut: any length at or above `lo` (the lowest length
  the history allows, at most `S_P`), and random garbage at any offset at
  or above `lo`;
- then maybe a killed pass 1: a random prefix of the redo, a torn op and a
  second power cut;
- then the full pass;
- the read must equal the byte model, and the payload length and the
  digest cache must agree.

No byte below `lo` is lost, so every refusal or difference is a finding.

- 8d873a8e: **20,000 of 20,000 seeds pass**. Markers in the scratch copy
  show what was reached in 300 seeds:
  - 56 cut-block mismatches, 38 of them on growth, all accepted;
  - 9 drops of sums beyond the file length;
  - 175 resets before a Write past the end;
  - 700 floored Truncates, 456 of them up (the file ahead of S_i in 211,
    shorter in 23).
- The same model on `blocks.go` before 520a9d01: **277 of 2,000 seeds
  fail**. They are refusals at pass 1 and pass 2, opens whose read is
  `IO` (unreadable blocks), and nine reads with wrong bytes. The wrong reads
  need garbage in a gap that no op wrote, which a real power cut cannot
  leave, so I do not claim them against the old code. The new code serves
  the journal's bytes even there.

So the model can see this class of bug, and the changed rule passes it. I
found no sequence where the redo drops or zeroes a byte that the journal
keeps, and none where it accepts a sum over damage.

## 2. The two behaviour changes

- *Refused at a redone growth: bytes below S_i lost outside the store.* The
  growth verifies the block at `S_i`, and its kept bytes `[start, S_i)` go
  through T and D.
  - On a consistent volume, the bytes in `[S_P, S_i)` were put by this pass
    with their sums, so they verify. The bytes below `S_P` are below L0 and
    Lpass, or are discarded by D.
  - So this refuses only bytes that are really gone. This is not B2 in
    another place.
  - The model's power cuts reach exactly this branch (38 accepted
    mismatches on growth) with no refusal. The worker's planted rows "file
    cut outside the store" refuse as they should.
- *Repaired: a byte damaged in the gap of a redone write.* The gap
  `[S_i, off)` is zeros by the journal, which is the authority for every
  byte after P. Rewriting it hides nothing the store had to keep.
  - Damage below `S_i` in the cut block is still verified and refused
    unless T or D.
  - Damage in other blocks below `S_i` is not touched by the op. The read
    finds it later through the sums this pass wrote.
  - This change hides no real loss.

## 3. Normal applies, writeGroups, cost

- *Normal applies and a redo with no floor.*
  - The non-floored branch is the old code: `size >= oldSize` extends, and
    the drop range is `cut+1 .. groups(oldSize)`.
  - The reset before a Write needs `s.redo && s.rd.need`.
  - The new loop in `writeGroups` (`d[g] = 0` for a dropped `g < n`) cannot
    fire on the normal path: every drop there is at least `cut+1`, and
    `n = groups(size)` is at most `cut+1`.
  - Unchanged.
- *writeGroups with drops below n.* Only the floored cut that extends
  (`to > size`) has dropped groups below `n`. Their digest entries are then
  zero, which is what `loadSums` gives for a group without a record (an
  all-zero group). The model checks the digest cache against the content
  after every seed.
- *Cost of the index scan.* `groupsFrom` scans the object's whole `Sum`
  prefix from the first key and then filters `g >= first`.
  - The cost is O(all groups of the object) for each redone Truncate and
    each redone Write past the end.
  - A 1 TiB file has about 4.2 million groups.
  - A suffix within the redo bound (40,960 frames) of sparse writes past
    the end of such a file is billions of key visits: the start is slow,
    but nothing is wrong.
  - Starting the scan at `sumKey(id, first)` makes it proportional to the
    sums that go. Non-blocking (N2).

## Mutants of the new branches

For each mutant I ran: the whole `internal/storage` package (the worker's
tests), my model with 1,500 seeds, and the 14 storagecrash table cases that
match `truncate-cut` or the tails `grow`, `extend`, `gap` and `truncate`.

| | mutant | storage | model | cases | result |
|---|---|---|---|---|---|
| Ma | floored cut at `size`, not `min(size, S_i)` | 2 tests fail | 174 | grow fails | killed |
| Mb | drops by length, not by index | 1 fails | 7 | ok | killed |
| Mc | no reset before a Write past the end | 2 fail | 61 | gap fails | killed |
| Md | reset at `off >= S_i` | ok | 0 | ok | equivalent (section 1) |
| Me | reset without `noteCut` | ok | 0 | ok | **survives: B3** |
| Mf | Truncate notes `size` | ok | 0 | ok | **survives: B3** |
| Mg | dropped groups' digests kept | ok | 0 | ok | survives at 8d873a8e; **killed by 5b210cd8's new row** (checked) |
| Mh | no extension after the cut | 4 fail | 467 | 8 fail | killed |
| Mi | `groupsFrom` off by one | 1 fails | 15 | ok | killed |
| Mj | `bound` not moved to the offset | ok | 74 | ok | **survives the worker's tests: B3** |
| Mk | the cut block not verified | 2 fail | 0 | ok | killed (the model loses no bytes outside the store, so it cannot see this one) |

## 4. The harness (8d873a8e)

*Does lockstep still reach what a free committer reaches?* No, by design,
and the doc does not say what that costs.
- In lockstep, an apply never overlaps a commit, and from op `Hold` on,
  commits are held at `commit-flushed`.
- 8d873a8e puts in lockstep:
  - every redo2 and redo3 entry, including TestCrashSeedsReuse's merge
    seeds;
  - the first child of every `armRecover` case (`crash`);
  - every Serve child.
- So **no committed test now runs a multi-pass redo, or a recover case,
  from a kill under a free committer**. Only single-kill live cases,
  TestCrashSeeds and the history bound keep one.
- B2 was found exactly there: under a loaded committer, a scripted Truncate
  up fell into the suffix ("seen once in 17 full runs").

What I ran to cover the gap:
- `TestZZGen` (scratch): a free committer at a random interval (2 or
  4 KiB). The entry is killed at a random apply of a widened seeded script:
  writes up to 9,000 bytes past the end, Truncates up to 12,000 bytes past
  the size. Then redo2 or redo3, with kills at a random redo point and a
  random hit.
  - The points are truncate-cut, sum-updated, payload-written, torn-merged,
    redo-write, l0-committed, payload-recreated, unverified-reported,
    commit-pages, redo-committed and serving.
  - 1,800 cases: 396 reached their kill, **0 failed**. 1,404 were not
    reached: the short suffix of a free entry ends before the Nth hit.
  - Markers in the 1,500 cases of the second run: 564 floored Truncates up
    (371 with the file ahead), 427 resets before a Write past the end, but
    only one cut-block mismatch. The model above is what reaches the
    mismatches.
- TestCrashSeedsReuse with the first children free (the `armRecover` first
  child and the merge seeds' entries), 600 seeds: 499 reached, **0
  failed**.

So I found nothing that lockstep hides today. The family that found B2 is
still gone from the suite: N1.

*Every deleted or weakened check.*
1. `runCase`'s retry loop (`entryTries` = 8) and `errEntryShort` went.
   - Each case is now one deterministic state.
   - `checkEntry` fails it on any misfit: no floor, a short suffix, a tail
     boundary, no next_floor for Serve.
   - Stronger: the floor is now checked, and nothing is retried. Narrower:
     one state per case instead of up to eight.
2. TestCrashSeedsReuse now passes over every `errEntry` (logged), where it
   passed over only a short suffix before.
   - A seed whose entry has no floor used to run on, as a redo with no
     floor, and is now skipped.
   - Small weakening: those seeds no longer reach the no-floor redo in
     this test.
3. `holdWorker` (held arms).
   - Before: every hit of the held point was held in turn, with 300 ms for
     the committer to reach the case's point and a 50 ms sleep at each
     `commit-flushed`.
   - Now: one held op, the first tearing op once a floor is set, with its
     commit released once the worker is held.
   - Deterministic, but one state per case.
4. `plantEntries` (seven entries, up to four tries each) became two fixed
   entries in `xVolume`, which now fails if the entry has no object of X.
   Less variety.
5. `redoPass1At` retried until the bucket held four or more records. Now
   one entry, and TestEntriesAreDeterministic asserts three present L0
   entries for the default entry. Equal or stronger.
6. TestRestartBoundedByHistory dropped `large.l0Entries >
   2*small.l0Entries+1`. The absolute check `1 <= l0Entries <= |X|`
   (`oneByteFiles`, a constant) stays, and it bounds growth with N on its
   own. `measureBound` keeps a free committer. Nothing of substance is
   lost. TestRepeatedRedoBounded now runs in lockstep (held = 10).
7. The per-op arm (`RedoOp`, `AtFrame`, `reached`) replaces the first hit
   of the hook in the whole redo. That is stronger: the payload length
   proves the op, and TestRedoOpArmHitsItsOp shows the first hit was
   another op's.

## NON-BLOCKING

- **N1. Keep one multi-pass family with a free committer.** B2 was found
  that way, and 8d873a8e leaves none. Suggestion:
  - a seeded redo2/redo3 family whose entries run free, with "not reached"
    tolerated, as `TestZZGen` does (wide script, random redo point and
    hit);
  - or TestCrashSeedsReuse with Lockstep off for its first children, as
    rerun above;
  - and a sentence in Storage-crash-harness.md (Lockstep) saying which
    interleavings the lockstep cases give up.
  - Not blocking: no acceptance criterion asks for free timing, and my
    runs of that family are clean.
- **N2. `groupsFrom` scans the whole prefix.** Start at
  `sumKey(id, first)`. See section 3.
- **N4 (predates m65, for the record).** A block whose sum is zero (all
  zeros, or a hole) is never verified: the merge and the cut skip it.
  Bytes damaged there outside the store, after a cut and an extension or in
  any sparse range, are summed over by the next partial write into that
  block. My first T4 test hit this on the Truncate-up row (block 1 had no
  sum yet). It is the store's design for holes, not this round's rule.
- **N3. Lint.** The installed golangci-lint was built with go1.25, and the
  module targets go1.26, so it does not run. I built a current golangci-lint
  with go1.26 in the scratchpad. It reports one staticcheck QF1001 at
  `internal/storage/apply_local_test.go:559`. That file is not changed on
  the branch (last change 9a10ffc7, on main), so the finding predates m65.

## Runs

- Builds linux and freebsd: ok. `go vet ./...`: ok.
- Docs: check_readme_size, check_doc_size, doc_index check: ok.
  `check_links.py --live`: 191 files ok.
- `-race` with TMPDIR on tmpfs: storage, apply, index, journal, failpoint,
  fsservice: ok.
- storagecrash on tmpfs, `-timeout 60m`, at 8d873a8e:
  - plain run 1: **FAIL**, by the harness hang N5 (pre-existing; under my
    parallel mutant load);
  - plain runs 2 and 3: ok (185 s, 192 s);
  - `-race`: ok (667 s).
  - Plain runs 2 and 3 plus the worker's runs (four on the laptop, five on
    tmpfs) make enough clean plain runs. I did not add a fourth.
- Mutants: see the table. Under Me and Mj the whole storagecrash package
  also passes (rc 0), so nothing in the suite caught them. Under Me the
  whole storage package fails only my scratch T4 test.

## NON-BLOCKING (added)

- **N5. Harness hang in `hard-limit-wait#1/live` (SlowCommit); predates
  m65.**
  - The child sat at 0% CPU for 31 minutes.
  - I preserved its volume in my scratchpad (`hung-hardlimit/`), then sent
    it SIGQUIT for a goroutine dump:
    - the commit was held at commit-meta (`holdCommit`);
    - the worker sat in `waitLayer`'s select, after its
      `hook("hard-limit-wait")`;
    - `killInTurn` still waited for its first trigger.
  - Cause: `arm()` enables the SlowCommit hold synchronously but starts
    `go ch.killInTurn()`, which enables the case's hook only once it runs.
    Under load the worker hit the hard limit first. The hit found no
    activation, and nothing ever releases the held commit.
  - Fix: enable the first activation in `arm()` before starting the
    goroutine. `killInTurn` and SlowCommit are unchanged by m65 (on main).

## Verdict

**BLOCKED** on B3 (missing tests). The changed rule holds against my
random model (20,000 seeds) and the free-committer generators. B2 is
resolved.

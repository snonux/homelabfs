# Durability review round 1 for task m65 (S6b plan)

Plan `docs/design/Storage-core-S6b-plan.md` on
`origin/claude/worker-card-task-9eqrd4` at `434cd84c` (docs only: the plan,
one Index.md line, one doc_index.py line). Host: `uname -n` = `vm`. This is
a paper review. The plan was read in full and checked against the code it
relies on (`internal/storage/{blocks,format,reopen,types}.go`,
`internal/index/{index,bolt}.go`, `internal/journal/segment/{recovery,writer}.go`,
`internal/fsservice/service.go`) and against REVIEW-k55s6.md rounds 1-4.

```text
Review round 1 for task m65 (S6b plan, durability)
Checks run:
- Plan read in full (507 lines). Code facts checked:
  - Operation kinds (types.go:153-167): only Write and Truncate have a payload
    effect, plus Create (reset) and Reclaim (unlink).
  - knownBucket refuses unknown buckets (index.go:140, bolt.go:77/100).
  - Journal recovery syncs the open segment only when it truncates a torn
    tail or publishes a sealed "-open" file (recovery.go:111-130, 427-451).
  - The writer syncs the open segment and the directory at NewWriter
    (writer.go:57-63). fsservice.New builds the writer only after the
    replay or redo (service.go:70 vs :111).
- Probes on paper (section 5 and below).
- Kill-point table (section 3) compared with the registered points the redo
  can reach, and with the harness table (section 4).
- No code exists yet, so no tests or mutants were run.
Probes on paper:
- RemovedThenExtended, CutThenExtended, CutExtendedKilledRedo: refused, as
  §5 says. In the killed-redo probe the durable L0 (4106), not the grown
  length (12298), fails T1. Agreed.
- Cut between passes (D3): T2 fails. Agreed. The legitimate twin: accepted
  and counted. Agreed.
- Truncate down in pass 1, then a kill (T1 row): ops before k pass by
  clause D, op k by T. Truncate down, then up, then a write: the bytes at or
  above the cut are discarded later. Truncate up: no mismatch. All hold.
- Reclaim (C1, C2): holes or the tightened 1a. Holds.
- Stale, partial or other-epoch L0: refused by the reader table. A partial
  bucket cannot exist (one transaction). Holds.
- S6a binary meeting a bucket: knownBucket refuses, so it fails closed. But
  see BLOCKING 5 for the layout version itself.
- A merge accepted, then killed after its sum update: BLOCKING 3.
- A suffix Create the killed run never applied, then any kill of pass 1
  after the bucket: BLOCKING 2.
- A power cut during pass 1 with an unsynced journal tail: BLOCKING 1.
BLOCKING:
1. The redo can redo journal frames that are not durable, and a power cut
   then leaves a volume that never opens. This kill point is missing.
   - The killed normal run can leave complete frames of the open segment in
     the page cache without fsync: SIGKILL after the write, before the sync.
     Section 0's precondition covers only "apply after durable". Such a
     frame is not applied, but it is in the journal file.
   - At the next start, segment recovery reads these frames and does not
     sync them (no torn tail, so no truncateTail). The writer that would
     sync the open segment (writer.go:57-63) is built after the redo
     (service.go:70 vs :111).
   - So pass 1 builds the suffix plan through such a frame F. It writes the
     bucket, synced, naming F as the suffix end, and redoes F.
   - A power cut during pass 1, which is o55's scenario, loses F. Pass 2 then
     refuses with "redo suffix changed between attempts". With a floor set,
     that refusal is final.
   - If pass 1 instead finished and committed P+1 through F, the next start's
     R3 does not find F and refuses the same way.
   This breaks §6's "every start after any kill opens", and no row of
   section 3 has it. (S6a has the same root cause, but there a refusal
   without a floor rebuilds.)
   Needed:
   - make "redo only durable frames" a step: sync the open segment and the
     journal directory before R2 reads the suffix (or at least before the
     bucket is written);
   - a kill-point row for it;
   - an in-process case that drops an unsynced tail between pass 1 and
     pass 2 and requires the volume to open.
2. The reader-table row "`absent` for an x that the suffix does not reclaim
   later → refuse" (section 2) refuses a legitimate state.
   - A suffix Create of x that the killed run journaled (durable) but never
     applied leaves no payload. Pass 1 stats L0(x) = absent and seals it into
     the bucket. That is legitimate: the redo's Create makes the file.
   - Any kill of pass 1 after P4 (F1, R1, F4, K1 ...) gives a pass 2 that
     loads the bucket, finds `absent` for an x that is not reclaimed later,
     and refuses. The volume is dead after a plain SIGKILL.
   - Rule 1 already handles `absent` correctly at merge time. A redo Create
     of x cuts to 0 (cut_i = 0), so the merge never needs L0 for x.
   Needed:
   - drop that reader row, or accept `absent` when a suffix Create of x comes
     before every merge read of x;
   - a harness case: a workload whose suffix starts with a Create the killed
     run did not apply, killed at l0-committed and at redo-write in pass 1,
     must open.
3. An acceptance can become invisible, so damage passes silently. Section 1
   rule 4 and Lemma 3 (iv) accept bit rot or an outside write inside every
   length on one condition: it is "counted and shown, never silent".
   - Pass 1 accepts block b by T and rewrites it. The block's fresh sum is
     written straight to the index, synced (F5: "consistent").
   - A kill comes before P+1. Pass 2 finds b consistent: no mismatch, no
     acceptance, RedoUnverified = 0 (Q14 counts per start). The start line
     and status show 0, and only pass 1's process log, if it survived, held
     the acceptance.
   - o55 reads the count, so a residual-(iv) loss accepted this way passes
     unseen.
   Needed:
   - make every acceptance durable in the same index transaction as the
     block's sum update, for example a `redo` entry keyed (object, block)
     with the clause, kept out of digests and deleted with the bucket at P+1;
   - carry the total of all passes into ReuseStatus, the start line and the
     expvar counter;
   - a case `torn-merged` then `sum-updated` in pass 1 (`redo2`) whose parent
     must report the count ≥ 1.
4. Missing kill points and missing harness cases.
   - Kill points the redo reaches but section 3 omits:
     - `storage.object-dir` and `storage.object-identity` during a redo
       Create (F3 lists only `storage.object-payload`);
     - `storage.commit-floor-chosen` and `storage.layer-dropped` in the redo
       commit (the K rows stop at commit-meta and serving);
     - the power cut of BLOCKING 1.
   - Points in section 3 with no named case and outcome in section 4: F1, F5,
     T2, T4, R5, C3 (only the in-process TestRecreateNeedsALaterReclaim) and
     D5 (the residual, which should be pinned as "accepted and counted").
   The observer's condition is that every case exists and passes before
   code review. Each of these needs a named case and an expected outcome in
   the section-4 table.
5. The index format change has no upgrade or rollback rule.
   - "HFSIDX goes from 2.0 to 2.1" (section 2) does not say whether every
     index gets 2.1, whether S6b opens a 2.0 index, or what happens on a
     downgrade.
   - If every index becomes 2.1 at commit 1, then commit 1 changes the
     on-disk format of every reuse volume, contradicting section 7 ("changes
     nothing while no record names a floor").
   - Rolling back to S6a, or reverting any S6b commit, then fails closed on
     every trimmed volume forever. There is no genesis, and Q5 says nothing
     is deleted.
   - If S6b refuses 2.0, every existing trimmed volume dies on upgrade.
   Needed, before code:
   - S6b reads 2.0;
   - the 2.1 marker (or the bucket) exists only while a redo of a floored
     epoch is in flight, and is removed with P+1, so an S6a binary opens a
     volume whose redo finished. Or else state plainly that downgrade after
     the first S6b redo is impossible, and gate it;
   - tests: S6b opens 2.0; S6a opens S6b's index once P+1 is committed; S6a
     refuses only while the bucket exists.
NON-BLOCKING:
- Commit 6 registers `storage.truncate-cut` and `recover.torn-merged`, but
  their cases arrive in commit 7. TestCrashCoverage is then red at commit 6,
  so the commit is not independently green. Squash 6 and 7, or move the
  cases into commit 6, as commit 4 does for its points.
- Clause D relies on every later Truncate or Reclaim in the plan actually
  being applied. State it and pin it: a suffix op is never skipped as a
  duplicate, and a repeated ID refuses the redo, as
  TestDuplicateAfterTheWindowIsRefused shows today.
- Lemma 3 (ii)/(iii) and the residual-risk paragraph rest on the file
  system persisting each data root's writes in order (ZFS transaction
  groups). Say so as an assumption of the crash model, because o55 runs only
  on ZFS.
- The residual (iv) also covers an outside cut followed by an outside
  extension before pass 1 (zeros inside L0). Q16's "an outside write inside
  every length" covers it; name the case.
- Bounded reopen time (section 6): the counters are bounded per pass and
  across k repeated passes, and wall time is reported, not asserted. That is
  enough on paper. "Every start opens" fails today through BLOCKING 1 and 2.
- The off-by-default guards hold: Trim stays off, no daemon key, Q2 gates
  every new rule on a floor, and Q15's conditions decide when Trim may go on.
  Commits 1 and 7 need the fixes above (BLOCKING 5, the first bullet here).
Verdict: BLOCKED
```

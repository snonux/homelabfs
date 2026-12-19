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

```
Review round 2 (m65, S6b plan revision db171a8 on claude/worker-card-task-9eqrd4)

Checks run
- Read db171a8 in full: 599 lines and 37,279 bytes, under the 600-line
  limit. The diff against 434cd84c touches only
  docs/design/Storage-core-S6b-plan.md. The branch tip is still db171a8.
- Tried each round-1 item against the new steps, in code:
  - internal/index/bolt.go: OpenBolt and checkExisting refuse a bucket
    not in Layout.Buckets with ErrVersion.
  - internal/index/digest.go: Recount walks Layout.Buckets, and GroupOf
    skips names it does not know.
  - internal/index/model.go: Model.commit walks only layout.Buckets.
  - internal/index/index.go: the Writer interface is Put and Delete; it has
    no bucket create or delete.
  - No caller iterates the keys of Meta; every reader fetches one key.
  - Rechecked from round 1: the writer syncs at NewWriter
    (writer.go:57-63), and fsservice calls replayOrReuse first
    (service.go:70 before :111).
- Checked every row of section 3 for a row in section 4's table.
- Docs only: no build, test or mutant runs.

Round-1 items, retried
1. J0 (unsynced frames): FIXED.
   - Step 1 syncs every segment holding a frame after P's mark, then the
     directory, before R2.
   - Rows J1-J3 cover the windows. Lemma 0 holds: pass 1's writes come after
     J0, so every pass reads the same suffix.
   - TestRedoAfterUnsyncedTailDropped and M-k make the rule testable, and
     TestRedoSyncsTheJournalFirst pins the order.
   - Ways I tried to break it:
     - A torn tail is cut and synced by segment recovery before J0.
     - A new segment's directory entry is covered by the directory sync.
     - Recovery appends no frame before P+1, because NewWriter runs after
       replayOrReuse.
     None of these breaks Lemma 0.
2. "absent → refuse" for a legitimate Create: FIXED.
   - The plan creates or reclaims x → accepted (rule 1). Row E6 and the
     create-unapplied variants cover it.
   - Tried a read of x before its Create: reads are not in the plan.
   - Tried an op on x after its Reclaim: impossible. A Create resets x and
     a Reclaim discards it (Lemma 4).
   - M-m holds the "refuse when neither" row.
3. Acceptance made invisible by a later kill: FIXED.
   - The record goes in the same Update as the sum (A3), and M-j kills the
     split.
   - Tried a block accepted in pass 1, then a power cut:
     - The sum is synced and the payload lost, so pass 2 mismatches again.
     - Pass 2 accepts it again and overwrites the record.
     - The block stays counted once.
   - Tried a block accepted in pass 1, then consistent in pass 2: the
     record stays.
   - The count is never lowered by a pass, and survives P+1 in Meta.
4. Missing kill points and cases: FIXED for the rows round 1 listed.
   - K0, K1b, F3a and F3b are added, with named cases.
   - T4 is in-process.
   - F1, F5, T2, R5, C3 and D5 have cases; D5 has wantResidual.
   - The power-cut rows: J3, and the Lemma 3 (ii)/(iii) plants on
     vfs.Simulator.
   - New gap: BLOCKING 2 below.
5. Format and rollback: no version bump. Layout.Optional = {redo} in 2.0.
   - Upgrade, S6b opens a 2.0 index without the bucket: holds.
     The bucket is created only by a floored pass 1.
   - Downgrade while the bucket exists: holds, and fails closed.
     checkExisting walks every bucket through knownBucket. An S6a binary
     therefore refuses with ErrVersion ("bucket redo") and changes nothing.
     The same holds for any older 2.0 binary.
   - Downgrade after P+1: holds. The bucket is gone, and the Meta key
     `redo-unverified` is never iterated. Recount and the four digests
     skip both the bucket and the key, so record P+1's digests compare
     equal under either binary.
   - Recovery from a downgrade refusal: one S6b start finishes the redo.
   - Upgrade in the middle of a redo that an older binary began: does not
     hold. See BLOCKING 1.

BLOCKING
1. Lemma 1 and the upgrade rule are false for a redo begun by an S6a
   binary.
   - The claim: Lemma 1 says that "a pass that finds no bucket therefore
     knows that no redo of P has changed anything". Section 2 says that
     "S6b opens every 2.0 index".
   - The counterexample:
     1. An S6a binary with Trim on (tests and lab) holds a floored epoch P.
     2. S6a starts its redo of P and runs part of it: payload writes,
        truncates and synced sums.
     3. S6a is killed before P+1.
     4. S6b starts and finds no bucket. It treats the start as pass 1 and
        stats L0 after S6a's changes.
     L0 is then not "the length the killed normal run left", and every T1
     decision rests on that wrong premise.
   - Under SIGKILL I found no lost byte. S6a only redid suffix ops, so the
     extra length lies inside op ranges that S6b rewrites.
   - Under a power cut, S6a has no J0, so S6a can apply a frame that the
     cut then loses. Lemma 0 does not hold for S6a's writes.
     - If the sum survives (synced) and the payload does not, S6b merges
       the old bytes and counts them. That is correct and visible.
     - If the payload survives and the frame does not, a byte with no
       committed source replaces the committed one. Its sum matches, so it
       passes silently. Q20's ordering excludes this only when the journal
       and the payloads are in one ZFS dataset, and the plan does not state
       that condition.
   - Fix (one of):
     (a) An upgrade precondition in section 2, Q5 and the docs commit
         (commit 9): a floored epoch whose redo began under S6a is not
         upgraded. Its workspace is discarded, or S6a is first run to P+1.
         This holds because floors exist only with Trim on, so only in
         tests and lab volumes.
     (b) A durable marker that S6a cannot write. Not possible
         retroactively, which is why (a) is the default.
   - In both cases, restate Lemma 1 as "no S6b redo of P changed
     anything", and add the dataset condition to Q20.
   - Add a case that pins the rule, for example `upgrade-from-s6a`, or
     record why no case can exist.
2. E2 and E5 have no named case in section 4.
   - Section 3 lists E2 (`storage.sum-updated`, normal run, Trim on) and E5
     (`storage.commit-*`, `cut`, `apply-*`, "as S6a, plus E1 and E3").
   - Section 4's table has no row for either.
   - The observer's condition ("every case below exists and passes before
     any code review") therefore does not cover them.
   - Under S6b these entry states now go through the new rules: E5's
     "plus E1 and E3" depends on the new T1 path. So the existing S6a
     results do not carry over by themselves.
   - Fix: name the existing trim cases that hit these points with a floor
     set, with expected "opens" and, for E5's E1/E3 tails, "count ≥ 1". Add
     the cases that are missing.

NON-BLOCKING
- J2 is a power-cut row ("frames possibly lost"), but its case
  `journal-synced#1/redo2` is SIGKILL, so it never loses a frame. Add a
  Simulator variant of TestRedoAfterUnsyncedTailDropped that crashes before
  `recover.journal-synced`. Expect a shorter suffix, pass 1 again, opens
  and matches the model without those frames.
- Commit 1 needs more than `Layout.Optional`:
  - The Writer interface has no bucket create or delete. Bolt has
    DeleteBucket, but the plan's `DeleteBucket(redo)` needs a Writer method
    on both bolt and the Model.
  - Model.commit walks only `layout.Buckets`. If knownBucket accepts
    Optional names while the Model is unchanged, puts to `redo` on a
    Model-backed store (format.go:165, blocks.go:228) are dropped at commit
    without an error.
  - The L0 reread would catch a dropped header. An acceptance record
    dropped that way would lower the count silently.
  - Add the Model to TestLayoutOptionalRedoBucket, as a fifth fact.
- Acceptance records are outside the header digest, and each has only its
  CRC. A record lost to index damage silently lowers the count, because
  nothing compares the count. This is a double fault, so non-blocking. A
  running count key in the same Update would make the loss detectable.
- Q14 says "the total of every pass". The records are per block and later
  passes overwrite them, so the total counts blocks, not acceptances.
  Reword.
- After a downgrade to S6a, the "last redo" report from the Meta key is no
  longer shown. A later S6b redo commit also overwrites the key. The residual
  of an earlier redo then survives only in the logged
  `recover.unverified-reported` line. Say so in the downgrade rule (commit
  9), or keep the key per epoch.
- Q20 says that ZFS "persists each dataset's writes in order". With the
  ZIL, an fsynced file can survive while earlier unsynced writes to another
  file in the same dataset are lost. The plan already handles that case:
  it is Lemma 3 (ii). Reword Q20 to the property actually used: an
  explicit sync makes that file durable, and the journal, index and
  payloads are on one dataset.
- The commit order (1-9, each green on TestCrashCoverage), off by default
  (Trim off; every new rule gated on a floor, Q2), and the bounded-reopen
  argument (J0 at most the R5-bounded suffix): unchanged and acceptable.

Verdict: BLOCKED
- BLOCKING 1: the upgrade precondition, and Lemma 1 restated.
- BLOCKING 2: E2 and E5 cases named in section 4.
Round-1 items 1-5 are fixed. Both open items are text and table changes.
```

```
Review round 3 (m65, S6b plan: eaa8564, round-2 fixes; 58d4e2b, the split)

Checks run
- Read the index, docs/design/Storage-core-S6b-plan.md, and its three parts:
  01-scope-rule-l0.md (258 lines), 02-kill-points-harness.md (242) and
  03-probes-bounds-commits-questions.md (194).
- Docs checks in a scratchpad worktree at 58d4e2b:
  - `split_doc.py verify`: Storage-core-S6b-plan OK. 35 kept plus 660
    moved lines equal the 695 source lines at eaa85645, in 3 parts. Every
    old anchor resolves, and the links in 8 files resolve. The split lost
    nothing.
  - Nine other FAIL lines come from the Takeover, Replication-protocol and
    Simulation splits. The same nine FAILs show on origin/main (1c0a57ef),
    and this branch touches none of those files. Pre-existing, not
    blocking.
  - `doc_index.py check`, `check_doc_size.py` and `check_links.py --live`:
    OK. The tools/docs unittests: OK.
- Code: checkpoint records are written in one place only,
  internal/storage/committer.go:127 (Put Meta/StateKey). A key put in "every
  commit Update that writes a record" therefore reaches every record.
- Reused from round 2: checkExisting (bolt.go:93-110) refuses any bucket
  the layout does not know with ErrVersion.

Item 2: E2 and E5 named cases: FIXED.
- E2: `sum-updated#4/live/reuse/trim` and `#31` (existing, floor set),
  expected "opens; count 0".
- E5: one case per listed point (the four `commit-floor-chosen` cases, and
  `commit-pages`, `commit-meta`, `commit-reread`, `layer-dropped`, `cut`,
  `apply-overlay-built`, `apply-merged`, `before_apply#13` and
  `after_apply#13` with /live/trim), expected "opens".
- E5's E1 and E3 tails are made certain by the new `held` arm, at five
  commit points held at `payload-written` and two held at `truncate-cut`,
  with "count ≥ 1".
- `held` cannot pass falsely: verdict fails the case unless the held point
  was reached when the kill came.
- Every row in section 3 now has a case in section 4 (U3 aside; see
  item 1).

Item 1: upgrade in the middle of an S6a redo.
- U1 does what it claims. Ways I tried to break it:
  - An S6a record with a suffix: the key is missing or stale, so U1
    refuses.
  - A downgrade, S6a commits, then an upgrade: the key is stale, so U1
    refuses.
  - S6a killed mid-redo of its own record: U1 refuses.
  - A clean S6a stop with an empty suffix: opens, and the next commit
    writes the key (U2).
  - S6b killed mid-redo, then a downgrade: the redo bucket makes S6a refuse
    (ErrVersion).
  - The Meta key lost to damage: U1 refuses (fail closed).
  - S6b's own records always carry the key, because the one writer,
    committer.go:127, puts it in the same Update. The K5 case catches a P+1
    without the key.
  - U1 runs after R5 and before any write.
  - The cases (`plant/upgrade-from-s6a`, `-clean`, in-process
    TestUpgradeFromS6aRedoRefused) and M-n pin U1.
  - Lemma 1 is restated for S6b redos, and Q20 states the fsync and
    one-dataset property with the ZIL caveat. Both are correct now.
- The gap (U3, Q21): S6b writes record P with the key, then a SIGKILL or
  power cut in the normal run leaves a suffix. A downgraded S6a starts a
  redo of P and is killed. Back on S6b: no bucket, the key equals P, and
  the suffix is not empty, so U1 passes. Lemma 1 is false again for this
  state, with the power-cut exposure from round 2.
- Judgement: not acceptable as procedure only. Close it in code.
  - Q21's premise, "No marker that S6a never writes can show it", is
    false. The plan already uses a marker that S6a cannot get past: the
    refusal of an unknown bucket. A marker does not have to be read by
    S6a; S6a only has to be stopped from opening.
  - The fix is cheap and uses the same mechanism as the redo bucket, so it
    is fail closed.

BLOCKING
1. Close U3 in code.
   - The guard: an optional bucket (e.g. `s6b-open`) that is present
     whenever S6b holds a floored epoch whose suffix may be non-empty.
     - It is put in the first floored record commit's Update.
     - It is deleted only in the Update of a commit that leaves the suffix
       empty, at a clean S6b stop.
   - The effect: after any S6b crash the bucket remains, and an S6a binary
     refuses the index (checkExisting, ErrVersion). An S6a redo over an S6b
     record can then never start.
   - After a clean S6b stop the bucket is gone. S6a may open, and anything
     it commits leaves `s6b-epoch` stale, which U1 already catches.
   - Remedy text: "start S6b to a clean stop, then downgrade". This is the
     same remedy the redo bucket uses.
   - The bucket must be deleted only in a commit with an empty suffix.
     Deleting it at Close with a suffix left would reopen the gap.
   - Plan changes:
     - Rewrite U3 as "S6a refuses (ErrVersion), every file kept".
     - Add a case such as `plant/downgrade-after-crash`: after a mid-run
       kill under S6b, the S6a layout refuses and the files are unchanged.
       Add a second case: after a clean stop it opens.
     - Add a mutant: the guard bucket deleted with a suffix left, or never
       written. It must die.
     - Make Q21 a code rule and drop "procedural".
     - Add the bucket to TestLayoutOptionalRedoBucket's list (Optional,
       skipped by Recount).
   - If the worker shows that this cannot be done, the default stays fail
     closed: S6b refuses a floored start when it cannot rule out U3. It
     cannot rule it out, so a procedural-only rule is not the safe default.

NON-BLOCKING
- E2 expects "count 0". That holds only while payload writes are serialized
  on one worker. If a concurrent torn block ever appears at that kill, the
  case fails red, not falsely green. Keep "count 0", but say why it is
  deterministic.
- The pre-existing split_doc.py verify FAILs (Takeover/04,
  Replication-protocol/05, Simulation/02) belong to their owners. They are
  not this task's.

Verdict: BLOCKED. One item: U3 must be closed in code with an
S6a-refused guard bucket, plus its case and mutant. Round-2 item 2 is fixed,
U1 is correct for every other shape, and the split lost nothing.
```

```
Review round 4 (m65, S6b plan: 12cea9d, the source; b55ca52, the re-split):
re-check of the round-3 item only

Checks run
- `split_doc.py verify docs/design/Storage-core-S6b-plan.md` at b55ca52:
  OK. 43 kept plus 705 moved lines equal the 748 source lines at
  12cea9d5, in 3 parts. Every old anchor resolves, and the links in 8
  files resolve.
- `doc_index.py check`, `check_doc_size.py` and `check_links.py --live`:
  OK.
- Read every `s6b-open` passage: 01 §1 Lemma 1 and §2; 02 rows U3-U5, the
  section 4 cases, TestLayoutOptionalRedoBucket and M-p/M-q; 03 commit 1
  and Q5/Q21.
- Reused: checkpoint records are written only at committer.go:127, and
  checkExisting refuses an unknown bucket (bolt.go:93-110).

The four points asked
1. Same transaction as every floored commit: yes.
   - The bucket is put in the Update of every commit whose record names a
     floor (C4 and P+1).
   - TestLayoutOptionalRedoBucket checks this, and M-q dies.
2. Deleted only by a clean stop with an empty suffix: yes, as written.
   - CloseClean(end) runs after the writer is closed. The bucket is deleted
     only when the record's Through equals the journal end.
   - It is never deleted by Close, Abandon, a refused start, P+1 or a
     commit with a suffix left.
   - U4 and U5 have cases, and M-p dies.
3. S6a refuses while the bucket exists: yes.
   - The bucket is not in the S6a layout, and checkExisting refuses it with
     ErrVersion.
   - `plant/downgrade-after-crash` requires a byte-identical index.db and
     payloads.
4. Cases and mutants named:
   - plant/downgrade-after-crash, plant/downgrade-after-clean-stop;
   - close-committed#1/live/trim, commit-pages#close/live/trim;
   - M-p and M-q, both of which make downgrade-after-crash open.

BLOCKING
1. The guard has a hole after a clean stop. The bucket is put only at
   floored commits and never at open (03, commit 1: "No bucket is created
   at open"), and `s6b-epoch` survives a clean stop. Two orders of events
   get round both guards:
   (a) S6b restarts and crashes before its first commit.
       1. S6b stops cleanly. `s6b-open` is deleted, the record is P, and
          `s6b-epoch` = P.
       2. S6b starts again and accepts writes, so the suffix grows. It is
          killed before its first floored commit.
       3. On disk: record P, `s6b-epoch` = P, a suffix, and no guard bucket.
       Either the reader row ("a missing s6b-open is legitimate only after
       a clean stop") refuses this normal crash under S6b: a false refusal
       with no case. Or S6b treats it as pass 1, and a downgrade lets S6a
       open, start a redo of P and be killed. Back on S6b, U1 passes (no
       redo bucket, a fresh key, a suffix) and Lemma 1 is false again:
       U3 is open again.
   (b) S6a writes a suffix after a clean S6b stop.
       1. S6b stops cleanly and the binary is downgraded.
       2. S6a runs, accepts writes and is killed before any commit.
       3. S6a restarts, runs part of the redo of P, and is killed.
       4. S6b starts: record P is S6b's, `s6b-epoch` = P is fresh, there
          are no buckets, and the suffix is not empty.
       U1 passes, and an S6a redo has changed the files: Lemma 1 is false.
       The round-3 argument ("anything S6a then commits leaves s6b-epoch
       stale") covers only an S6a that commits. An S6a that crashes before
       its first commit is not covered.
   - Fix, in commit 1, and the safe default:
     (i) CloseClean's Update deletes both `s6b-open` and `s6b-epoch`.
     (ii) Every S6b start on a floored record puts both, in one synced
          Update, after U1 and the redo checks and before NewWriter.
          Nothing may append a frame before it.
   - Then:
     - for (a), the bucket is present before any new frame;
     - for (b), the key is missing, so U1 refuses any suffix S6a left;
     - for a clean S6a stop with an empty suffix, U2 opens and (ii) puts
       the keys again.
   - Also:
     - Restate the reader row: a missing bucket and a missing key with an
       empty suffix means a clean stop. A missing bucket with a present
       key means corrupt.
     - Add the kill points `storage.guard-put` (new) and a kill after it,
       before the first frame.
     - Add the cases:
       - `before_apply#1/restart-after-clean/trim`: opens under S6b; the
         S6a layout refuses.
       - `plant/s6a-suffix-after-clean-stop`: an S6a-mode store crashes
         with a suffix after a clean S6b stop; S6b refuses with U1, and
         every file is kept.
     - Add the mutants:
       - M-r: the guard is not put at start; restart-after-clean then opens
         under the S6a layout.
       - M-s: `s6b-epoch` is kept at a clean stop; the S6a-suffix plant
         then opens.

NON-BLOCKING
- Say that a clean-stop commit puts neither key, or deletes them after its
  own floored put in the same Update, so that the delete wins.

Verdict: BLOCKED. Round 3's mechanism is correct for a crash while S6b
runs: the four checks asked pass, and verify passes. The window after a
clean stop is still open. Put both keys at every floored S6b start and
delete both at a clean stop, with the two cases and mutants above.
```

```
Review round 5 (m65, S6b plan: c856624, the source; 55ffd67, the re-split):
re-check of the round-4 hole

Checks run
- `split_doc.py verify docs/design/Storage-core-S6b-plan.md` at 55ffd67:
  OK. 57 kept plus 753 moved lines equal the 810 source lines at
  c8566246, in 3 parts. Every old anchor resolves, and the links in 8
  files resolve.
- `doc_index.py check`, `check_doc_size.py` and `check_links.py --live`:
  OK.
- Read 01 §1 (Lemma 1), §2 (the guard, the guard-state table, the Meta
  keys, U1, the write order and the reader), 02 rows U1-U8 with their
  cases and mutants, and 03 (commit 1 and Q21).
- Reused: checkpoint records are written only at committer.go:127, and
  checkExisting refuses an unknown bucket with ErrVersion.

The points asked
1. One guard, always put or deleted in one Update: yes.
   - The guard is `s6b-open` and `s6b-epoch` together. S6b always puts or
     deletes the two in the same Update.
   - Half a guard (either one alone, or an epoch other than P) is refused
     as corrupt, in both the guard table and the reader table.
2. A clean stop deletes both: yes.
   - CloseClean(end) runs after the writer is closed. Only when Through is
     exactly end does its Update put neither key and delete both;
     otherwise it is an ordinary floored commit that puts both.
   - This also settles round 4's non-blocking note: the delete wins.
3. The guard put at every floored start: yes.
   - It is step 2a, one synced Update (`storage.guard-put` after it).
   - It runs after J0, R2-R5, U1 and the reader checks, and before the L0
     write (steps 3-4), NewWriter, any frame and any redo write.
   - With an empty suffix the start goes from here to NewWriter.
   - A power cut inside it (U8) leaves the old meta, which is handled
     as U6.
4. The guard-state table is complete: all five rows are listed, for a set
   floor.

   | open    | epoch    | suffix    | action               |
   |---------|----------|-----------|----------------------|
   | present | P        | any       | continue             |
   | absent  | absent   | empty     | open, then put       |
   | absent  | absent   | not empty | refuse (U1)          |
   | absent  | present  | any       | refuse, corrupt      |
   | present | absent/≠P| any       | refuse, corrupt      |

   A guard present while the record names no floor is refused as well.
   - Order (a), S6b restarts after a clean stop and is killed:
     - Before the guard put, no frame exists, so both binaries open (U6).
     - After it, the guard is on disk: S6b continues, and the S6a layout
       refuses (U6b).
     - The round-4 hole is closed.
   - Order (b), S6a runs after a clean S6b stop and crashes with a
     suffix, committed or not, and with or without part of a redo:
     there is no guard and the suffix is not empty, so S6b refuses (U1)
     and keeps every file (U7). The hole is closed.
5. The new cases exist, with expected outcomes:
   - `guard-put#1/restart-after-clean/trim` and
     `before_apply#1/restart-after-clean/trim` (U6, U6b);
   - `plant/s6a-suffix-after-clean-stop` and its redo variant (U7);
   - in-process TestGuardPutPowerCut (U8);
   - `plant/guard-half` (corrupt);
   - M-r and M-s, each tied to the case that kills it, both in commit 1
     with M-n to M-q.

One more attempt to get round the guard; none worked.
- A frame appended after CloseClean: the writer is closed before `end` is
  read, so CloseClean's empty-suffix test sees every frame.
- A frame appended before the guard put, at start: only NewWriter appends,
  and it comes after step 2a. Segment recovery only cuts a torn tail.
- A refusal after the guard put (a reader or T1 refusal mid-pass): the
  guard stays, so S6a stays refused. This fails closed.
- The first floored record: it is put in the same Update as the guard, so
  no floored record is ever without its guard.
- An S6a commit after a clean S6b stop: the keys stay absent, so a suffix
  refuses and an empty suffix opens. The procedural remedy is now a code
  rule.
- An S6a redo bucket left in flight: none exists. The `redo` bucket is
  S6b's, and S6a refuses it.
- An unfloored epoch: it is outside Lemma 1, and the no-floor path is the
  existing S6a rules plus the K3 rebuild (Q2).

BLOCKING
- None.

NON-BLOCKING
- U6's row says "a kill before or at `storage.guard-put`: no guard". The
  point fires after the guard Update (01 §2), and the case
  `guard-put#1/restart-after-clean/trim` expects the guard present, so the
  S6a layout refuses. The case is right. Reword the row to "before the
  guard put (U8 or earlier): no guard; at the point: as U6b".
- `plant/guard-half` deletes one key at a time, but it does not plant
  `s6b-open` present with `s6b-epoch` ≠ P. A missing epoch compare would
  survive. Add `plant/guard-stale-epoch` (expected: refused as corrupt,
  every file kept). This state is reachable only through corruption.

Verdict: PASS. The round-4 hole is closed: the guard is put at every
floored start before any frame, and a clean stop deletes both keys. The
guard table is complete, orders (a) and (b) refuse or open correctly, and
the cases and mutants are named. Two wording and plant nits remain.
```

```
Review round 1 (m65 S6b implementation): claude/m65-s6b-impl at 2bc414d,
base main

Checks run (scratchpad worktrees, never the repo checkout)
- go build ./... and go vet on storage, fsservice, journal and apply: OK.
- TestCrashCoverage -v (full table, no race): PASS, 174 subtests. Among
  them are 72 S6b cases (redo2, redo3, held, restart-after-clean, close,
  guard-put, journal-synced and the recover/trim rows). I read each
  case's result line.
- Spot runs with -v, all PASS:
  - storagecrash, 40 subtests: TestS6bPlants (6 plants), TestS6bRecreatePlants,
    TestS6bDamagePlants (5), TestS6bL0Plants (D4), TestUpgradeFromS6aRedoRefused,
    TestGuardPutPowerCut, TestRedoAfterUnsyncedTailDropped (before-j0,
    after-j0, after-p1), TestRedoSyncsTheJournalFirst,
    TestLayoutOptionalRedoBucket, TestRedoL0WrittenOnceAndDropped,
    TestRedoAgainAtNextEpoch, TestTrimKillMidRewriteReopens.
  - storage, 46 tests: TestRedoMergeLemma3Plants (ii, iii),
    TestRedoRefusesMismatchAboveThisPassCut (T4), TestRecreateCutThenReopened
    (F2), TestRecreateNeedsALaterReclaim, TestRedoUsesTheDurableL0,
    TestRedoL0Reader, TestRedoMergeRule, TestRedoWriteBeforeSealRefused.
- The kill-point table: every row of plan section 3 was mapped to its
  case in code. Read-only mapping by a helper; I checked each gap it
  reported in the code myself.
- Mutants, each applied by hand in a separate worktree, the tests run,
  then reverted:
  - M-q: s6b-open never written. KILLED by TestS6bPlants (downgrade-after-
    crash, guard-half), TestRedoAfterUnsyncedTailDropped and others.
  - M-p: the guard deleted at every floored commit. KILLED by
    plant/downgrade-after-crash and others.
  - M-r: no guard put at start. KILLED by
    guard-put#1/restart-after-clean and before_apply#1/restart-after-clean
    ("guard not on a floored record"), plant/upgrade-from-s6a-clean,
    TestGuardPutPowerCut and TestLayoutOptionalRedoBucket.
  - M-s: s6b-epoch kept at a clean stop. KILLED by
    plant/s6a-suffix-after-clean-stop, downgrade-after-clean-stop and
    upgrade-from-s6a-clean.
  - M-n: U1 removed. KILLED by plant/upgrade-from-s6a,
    s6a-suffix-after-clean-stop, TestUpgradeFromS6aRedoRefused and
    TestRedoL0Reader.
  - M-k: J0 removed (no SyncAfter). KILLED by
    TestRedoAfterUnsyncedTailDropped/after-j0 and /after-p1, and by
    TestRedoSyncsTheJournalFirst.
  - J0 ordering: J0 moved after replayOrReuse, so it syncs after the redo
    has read the suffix. KILLED by TestRedoSyncsTheJournalFirst,
    TestRedoAfterUnsyncedTailDropped and TestCrashCoverage.
  - M-g: the seal guard off. KILLED by TestRedoWriteBeforeSealRefused.
  - Extra M-epoch: the guard's epoch compare removed (my round-5 nit).
    KILLED by TestRedoL0Reader (unit level).
  - Extra M-p2: the guard deleted at any Close, even with a suffix left.
    SURVIVED. See NON-BLOCKING.
- -race on storage, storagecrash, journal (emergency, record, segment),
  apply and fsservice: all ok. storagecrash failed once, under load from
  the mutant runs: two redo2 cases ran out of their 8 entry tries ("redo
  entry left a suffix outside the bounds the case needs"). Rerun alone
  under -race: ok (699.8s). See NON-BLOCKING.
- HFS_CRASH_SEEDS=60: TestCrashSeeds PASS (49 of 60 seeds reached their
  point); TestCrashSeedsReuse PASS (50 of 60), including S6b points
  (guard-put, close-committed, l0-*, journal-synced, torn-merged,
  unverified-reported, payload-recreated) and the trim points.
- Docs: split_doc.py verify at the split commit e358ea47 is OK for both
  docs.
  - Durability.md: 36 kept plus 558 moved lines equal the 594 source lines.
  - The S6b plan: 57 kept plus 753 moved lines equal its 810 source lines.
  The split lost nothing.
  - At 2bc414d verify FAILs both. The deliberate later edits caused this
    (commit 9b's S6b text in Durability/03, and plan section 9). It is the
    same tool limit as the five pre-existing FAILs on main.
  - doc_index.py check, check_doc_size.py, check_readme_size.py and
    check_links.py --live: OK.
  - tools/docs/oversized-docs.txt: unchanged (Storage-core.md only).
    Durability.md stayed below its limits and was split before it went
    over them.
- Trim off by default: see item 4.
- dd8b610: see item 5.

Item 1: every kill point has its named case, and the case passes
- These rows MATCH, and their cases passed in my runs:
  - E1-E6; J1-J3 (J3 with one unsynced frame, section 9);
  - U1-U7; P1-P3; F1, F3, F3a, F3b, F4, F5;
  - A1-A3; R2, R4, R3, R5; T1, T2, T4; C1, C2;
  - K0-K3; D4, D5; Lemma 3 (ii, iii);
  - F2, in-process (section 9).
- Weaker but acceptable (NON-BLOCKING): P4, R1, K1b, K5, U8, C3, D1-D3.
- K4 has no case, and T3's case does not reach T3 (BLOCKING 1 and 2).

Item 2: mutants
- The 8 named mutants I re-killed: M-q, M-p, M-r, M-s, M-n, M-k, M-g, and
  the J0 ordering mutant. All die, and each by the case the plan names
  for it.

Item 3: the four section 9 decisions
a. layer-dropped held cases cannot be built: CONFIRMED in code.
   - Store.apply (catalog.go:97-98) takes s.mu before the overlay and holds
     it, with a deferred unlock, through applyPayload. Both
     storage.payload-written and storage.sum-updated fire under that lock
     (blocks.go:590-594), and so does the merge.
   - runCommit takes s.mu before job.hook("layer-dropped")
     (committer.go:191-193).
   - A worker held at payload-written therefore keeps the committer out of
     layer-dropped.
   - commitIndexAfter runs outside s.mu, so the other four held cases are
     real. All four passed with seed3.
b. F2 in-process only: ACCEPTED.
   - TestRecreateCutThenReopened and TestRecreateNeedsALaterReclaim pass.
   - The point is also hit by TestCrashSeedsReuse
     (recover.payload-recreated, seeds 523 and 549, PASS).
   - The argument that no killed run leaves a Write and its object's
     Reclaim in one suffix is recorded.
c. removed-then-extended opens with the damage recorded: SAFE under
   Durability's rules, and it need not refuse.
   - An outside removal plus recreation at the same length, all zeros, is
     on disk the same as an outside cut to 0 and extension. That is the
     D5 residual (Lemma 3 iv, Q16), which Durability/03 lists as accepted,
     recorded and shown.
   - Telling the two apart would need a payload identity in L0, which Q10
     declined.
   - wantResidual checks that the volume opens, that RedoUnverified ≥ 1,
     and that it differs from the model only in [0, w.Off).
   - A shorter recreation is still refused (TestS6bRecreatePlants), and a
     plain removal is refused (absent L0).
   - The doc fixes are NON-BLOCKING.
d. Measurement "cut" passes are failed starts, not kills: CONFIRMED.
   - TestRepeatedRedoBounded and TestRestartBoundedByHistory cut a pass
     with failpoint.ReturnError at apply.after_apply (Nth = pass).
   - fsservice.New returns that error before NewWriter. CloseClean is
     called only from Service.Close (service.go:243), so a cut pass never
     deletes the guard.
   - The kill outcomes are the section 4 cases. Acceptable.

Item 4: Trim off by default outside tests: CONFIRMED.
- storage.Config.Trim is false at its zero value.
- No production construction site sets it: daemoncli/nfsbudget.go,
  daemoncli/initialize.go, normalnode/empty_baseline.go and
  nfsdev/volume.go have no Trim reference, and cmd/ has none.
- The only setter is nfsdev.OpenTrimming (budget.go:51). Its only caller
  is internal/nfsfront/reuse_test.go.
- fsservice still refuses Trim without Reuse (service.go:651). It serves a
  trimmed journal only under the validation profile (trim.go:197-199).

Item 5: dd8b610 is test-only: CONFIRMED.
- It changes one file, internal/storage/storagecrash/s6b_j0_test.go:
  ownedSim wraps vfs.Simulator so that Stat reports this process's uid
  and gid.
- No product file changes.

Item 6: -race and seeds: PASS, with the load note above.

Item 7: Durability split: the split lost nothing (verify OK at e358ea47).
The doc checks and the oversized list are OK. The verify FAILs at HEAD
come from deliberate post-split edits, so they are not blocking.

BLOCKING
1. K4 has no case.
   - The plan (02 §4) names `trim-before-unlink#1/recover/trim (existing)`.
     No such case exists. trimCases kills trim-before-unlink, trim-unlinked
     and trim-dir-synced only with armLive, in the first start
     (trim_test.go:34-37). The recover-arm trim cases (:46-48) stop at
     index-opened, anchored, redo-committed and serving.
   - TestCrashSeedsReuse also draws the trim points only live.
   - So no case kills T2 of the first normal commit after a redo commit
     P+1. That is K4's state: the guard on, Meta redo-unverified set, the
     redo bucket just deleted.
   - TestRedoAgainAtNextEpoch passes through that state without killing
     in it.
   - Fix: a redo2 or recover-arm case that serves after P+1 and is killed
     at trim-before-unlink (and trim-unlinked) of the next commit, expected
     "opens and matches the model". Or mark K4 delegated, with a test that
     really kills there.
2. T3's case does not reach T3.
   - T3 is "storage.sum-updated after the truncate's writeGroups". The
     truncate path has no point after its writeGroups: blocks.go:680-681
     ends at storage.truncate-cut and then writeGroups.
   - The named case `sum-updated#1/redo2/reuse/trim/entry-truncate-cut#cut/
     truncate` uses the "truncate" tail (harness_test.go:162: write tr@100,
     then truncate tr to 1000, entry killed at the truncate's cut). In the
     redo, sum-updated#1 is the write's sum update, before the truncate is
     redone.
   - The state "the truncate's sums dropped and its acceptance recorded,
     the next op not yet run" is never killed.
   - Fix: kill at the redo point after the truncate. That is either
     recover.redo-write#last on the truncate tail, which the harness maps
     to the redo commit's first cut (child_test.go:249-259), or a new point
     after the truncate's writeGroups. Expected: "opens, model; clause D
     record present".

NON-BLOCKING
- M-p2 survives. Deleting the guard at any CloseClean, even when the final
  record's Through is not the journal end, is equivalent today: at a clean
  Close the writer is closed and the worker has drained, so the last record
  reaches `end`. U4's "suffix left → guard kept" branch has no case. Add an
  in-process test that calls CloseClean(end) with end beyond Through, or
  state why the branch is unreachable.
- Refusal plants check less than the plan.
  - The plan (02 §4 "plant") wants index.db and every payload unchanged on
    a refusal. startRefusedKept (s6b_recreate_test.go:40-74), used by C3,
    D1, D2 (removed) and D3, checks only that no file was removed and that
    the planted file is unchanged.
  - The reason: a merge refusal comes after the L0 write and some redo ops.
    Record this in section 9, and assert that a second start refuses again
    for the same reason (fail closed and stable).
- Load flake: under -race with other heavy jobs, a redo2 case can run out
  of its 8 entry tries and fail red. This is not a false pass. Under CI
  load, raise entryTries or report "not reached" the way the seeds do.
- K5 (TestRedoAgainAtNextEpoch) reopens and checks only that snapshot()
  works. Add the model diff the other redo cases have.
- Further weak checks:
  - K1b has no per-case check ("bucket present" is not asserted).
  - R1 and P4 check bucketAt only, not "unchanged byte for byte except
    the pass counter". The byte compare is in redo3's onceAcross and in
    TestRedoL0WrittenOnceAndDropped.
  - U8 restores the pre-start index.db instead of a Simulator crash.
    That is fine, given bbolt's atomic commit.
  - E5 has 2 floor-chosen cases, not the plan's 4.
- Doc and plan consistency:
  - Plan 02 §3/§4 still lists D2 removed-then-extended as refused, and K4,
    T3 and E5 as above. Update them to match section 9.
  - Durability/03's residual list should name "a removal and recreation
    from outside".
  - The stale comment at s6b_j0_test.go:25-27 says the redo2 J2 case does
    not exist yet.
  - errCount is labelled "power cut", but it is a returned error
    (s6b_bound_test.go:266).
- split_doc.py cannot verify a split doc that was edited later. Add a mode
  that verifies against the split commit (or a recorded hash). Five live
  docs now fail verify at HEAD for this reason alone.
- The op-ID set NO_SPACE with Trim on is filed separately, as stated, and
  is not judged here.

Verdict: BLOCKED. Two harness gaps: K4 has no case, and T3's case does not
reach its point. The guard, J0, U1, the seal, the merge rule, Trim off by
default, the test-only fix, race, seeds 60 and the Durability split all
hold. Each named mutant I re-ran dies.
```

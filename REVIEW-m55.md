# Review m55 round 1: S4a A1 + A2 (recovery split)

Branch `claude/storage-s4a-homelabfs-mf0o36` at `1778155d`. Base
`origin/main` `50b82217` (merge base `0cfcaa7a`). Commits reviewed:
`8f92647` (A1, tests only) and `1778155` (A2). Host: `uname -n` = `vm`
(cloud container). Plan: `docs/design/Storage-core-S4-plan.md` on main,
sections 2.1, 3, 4.1 and 4.3.

```text
Review round 1 for task m55
Checks run:
- No `ask` CLI and no crap-check.sh in the cloud container: neither was run
  (not a blocker). Read AGENTS.md, docs/Direction.md "Current direction",
  the S4 plan (2.1, 3, 4.1, 4.3) and docs/Test-automation.md (doc checks).
- go build ./... ; go vet apply fsservice nfsfront storage: ok.
- go test -count=1 -race ./internal/{apply,fsservice,nfsfront,storage}:
  all ok (78 s, 129 s, 262 s, 121 s).
- Frozen 9p packages once without -race: controlledruntime ok (314 s),
  viewcontrol ok (236 s), guestbridge ok, runtimeprep ok,
  controlledvalidation ok.
- HFS_NFS11_F1_EVIDENCE=1 TestNFS11F1Evidence -v: PASS. 2000 of 2000
  one-byte writes in 12.7 s, 0 progress images, journal 8010 frames and
  2001 commits verified, reopen ok in 5.9 s, source unchanged. (The
  commit claims 14.3 s and 7.0 s; same order, fine.)
- TestReopenAfterEveryBudget -v: logical-bytes close+kill PASS;
  journal-frames/bytes/segments close+kill SKIP (A5); pins close+kill
  SKIP (count rule out of Apply/replay, A3).
- TestApplyLocalMatchesFull -v: the three seeded differential subtests
  (valid and invalid effects, 15 refusal branches covered) PASS; only the
  parent's work part skips "known failure (S4a A3)". TestApplyWorkBoundedByCatalog
  rmdir/rename/reclaim SKIP (S4b).
- Lost tests: the Test* names in apply, fsservice, nfsfront and storage at
  origin/main are all still there at HEAD (comm: none missing).
- tools/docs: check_readme_size OK (107 lines, 5462 B); check_doc_size OK;
  check_links exit 0; doc_index check exit 0.
- Mutants (in a separate worktree, each reverted):
  M1 per-effect publish restored (advance.go and replay.go from main):
     KILLED. TestSuspendWritesOneImage "42 images", TestSuspendRespects-
     ProgressBudget NO_SPACE, TestExhaustedVolumeReopens "1505 images
     after 500 acknowledged writes".
  M2 SuspendRestart's publishCut dropped: KILLED. 14 controlledruntime
     9p restart tests fail (e.g. TestBarrieredEndpointRestartRealC,
     TestLifecycleRestartReopenFailure).
  M3 half-published image accepted (return nil instead of Stale): KILLED.
     TestSuspendRefusesForeignOrHalfPublishedImage/half-published.
  M5 budget check in publishCut removed: KILLED. TestSuspendRespects-
     ProgressBudget.
  M3b "other bytes" Stale branch disabled: SURVIVED (the request still ends
     in the "without its APPLIED" Stale; same outcome, see NON-BLOCKING).
  M4 Store.Export removed from SuspendRestart: SURVIVED apply, fsservice,
     controlledruntime and viewcontrol (see NON-BLOCKING).
  M6 r.used not advanced after a suspend: SURVIVED apply (see NON-BLOCKING).

BLOCKING:
- internal/nfsbudget/budget.go:65-70: the ProgressBytes comment is now false.
  It says "Each applied operation writes a full image that grows with history,
  so this, not the logical budget, ends a serving lifetime after about 500
  small mutations today". After A2, applying writes no image (the reviewer's
  F1 evidence run: 2000 writes, 0 images). To see it: read the comment and run
  TestNFS11F1Evidence. Fix: say that the bound covers controlled-suspend images
  only (S4a), as in apply.Config.MaxProgressBytes.
- docs/spec/Durability.md:289-292 (safety spec, "What still grows with
  history and has no trim"): it still lists "the catalog image that each
  commit exports and writes to progress". A2 removes exactly that, and this
  merge is meant to stand on its own (A7 comes in a later merge), so the spec
  would be false on main. Fix: drop the clause, or say that since S4a only a
  frozen controlled suspend writes one image.

NON-BLOCKING:
- Durability review of A2:
  * State a restart trusts. The normal start is Replay into fresh roots: it
    reads APPLIED and its image read-only (checkProgress) and needs no data
    from the old workspace. The only reader of a published image is the frozen
    BarrieredRestart.Reopen, and SuspendRestart still gives it Export, then
    one image and APPLIED, then readCatalog, then a byte-for-byte compare with
    the RAM snapshot. Resume still publishes its baseline. Nothing a restart
    trusts stops being written.
  * APPLIED cannot regress. A suspend publishes index len(selected)-1, and
    checkProgress already requires an older APPLIED index below
    len(selected).
  * Fail-closed default: a half-published or foreign image refuses the
    suspend (Stale), never an open. It is recorded in the commit and in
    Apply-engine.md. It is fine, but say in the task that the plan's EEXIST
    path for a leftover APPLIED.tmp is now reached only through the earlier
    Stale.
  * Plan 4.1 crash points are ported. TestEveryApplyBoundaryCrash runs every
    Before/AfterApply occurrence, and the five suspend boundaries with and
    without an earlier cut, under Lose/Keep/Tear x Lose/Keep, and asserts that
    APPLIED is the new cut after AppliedDurable. The seeded VFS oracle now
    asserts that every fault site is reached. The reap and S4b-only points are
    not in A2's scope.
  * MaxProgressBytes is still meaningful: it bounds suspend images plus a
    Resume baseline, cumulative over a result's lifetime (r.used is carried
    through Reopen as progressBytes). It is documented in apply.Config,
    Apply-engine.md and Filesystem-service.md. No test pins the cumulative
    part (M6 survived). Suggestion: two suspends at different cuts whose sum
    is over the budget.
  * M4: no test notices if the Export barrier is removed from SuspendRestart.
    That fits the plan's own argument: the token is in-process, and Reopen
    reads the live files. The plan does require the barrier, though. Pin it,
    for example with a counting FS that asserts the file and directory syncs
    of the data root happen before ImageDurable.
- M3b: the "other-bytes" subtest also passes through the "without its
  APPLIED" branch, so the error message of the other-bytes branch is not
  pinned. Assert the message, or accept the branch as defensive.
- A1 is short of the plan's A1 list (plan 3, 4.3). TestManyRestartsManyFiles
  is missing; plan A3 lists it as red first, so it must exist before A3.
  The objects, names and operations budget cases of TestReopenAfterEveryBudget
  are missing, and so is step 7 (use the freeing reserve up to its hard limit,
  then reopen; due with A5). Performance.md has no table rows for
  rmdir/rename/reclaim, only prose. The tests are named
  TestApplyWorkBoundedByCatalog/*, not TestDeleteWorkBoundedBy{Files,Names}.
  None of these is in this round's A1 focus; they must land before S4a closes.
- Before A3, TestApplyLocalMatchesFull's differential part compares Apply
  with the same algorithm, so it is near-tautological today. It is meaningful
  as a pin for A3. The coverage list of refusal branches is good.
- Docs still in the present tense about per-effect images:
  docs/Performance.md:134-141 (f55 section: "apply.applyNew ... exports and
  encodes the whole catalog image twice per applied effect") and :268
  ("Files (c) still grows with the export after each commit (S4)");
  docs/NFS11-result.md:94-99 ("It is skipped ... it fails today"). The new
  paragraphs below them say it is fixed. Prefix them with "Before S4a" in A7.
- internal/apply/replay.go:51-53: the AfterApply comment says the boundaries
  below are reached "only in SuspendRestart and Resume". Resume never hits
  EffectsDurable. Minor.
- internal/nfsfront/budget_exhaustion_test.go:146-151: the doc comment says
  the reopen reads the source journal "without changing it", but the code
  allows appends (pins and releases). Align the comment.
- Functions over 50 lines. New test helpers: invalidVariants (282 lines),
  randomOperation (130), TestReopenAfterEveryBudget (68), budgetCases (55),
  applyWorkAt (54), TestNFS11F1Evidence (54), TestSuspendWritesOneImage (65),
  and the reworked crash tests (59-79). Production: Replay is 79 lines (down
  from 110) and Reopen is 53 (unchanged); publishCut is under 50.
- Remaining marks, and why: TestReopenAfterEveryBudget journal-frames,
  journal-bytes and journal-segments (A5 journal reserves) and pins (count
  rule out of Apply and replay, A3 per plan; the label says "S4a").
  applyKnownFailures write (A3), rmdir, rename and reclaim (S4b).
  nfsfront knownF3 (NFS11-F3, task 265). The write_scaling "files" mark is
  gone; knownFailures is empty. The t.Skip(knownF1) is gone.
- Scope and rules: the change stays in A1+A2. There is no format, golden or
  v1/E2 change (APPLIED and image bytes are unchanged; the old one-image-per-
  commit progress roots are still read and not deleted). Takeover is not
  touched. This is not new wiring, so Direction item 4's off-by-default rule
  does not apply. The task's acceptance points are met:
  TestExhaustedVolumeReopens runs without the skip and passes; there are
  0 images after 2000 writes; TestNFS11F1Evidence asserts the fix (it fails
  under M1); the "files" mark is gone. Red-first evidence is in A1 (run on
  3188b76b) and in the A2 commit message.

Verdict: BLOCKED
```

Round 2 needs only the two comment and doc fixes above. No code or test
change is required.

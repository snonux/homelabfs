# Durability review round 1 for task k55 part 2 (S6, journal trim)

Branch `origin/claude/worker-card-task-hoikec` at `608f76b5`. The base is S5
part 1 (`f4503164`, reviewed as k55s5) merged with main `c7a63096`
(`3205948b`). S5 is not on main yet, so only the S6 commits on top of
`3205948b` were reviewed (13 commits, 52 files, +2812/-81). Host: `uname -n`
= `vm`. Compared against `docs/design/Storage-core-S5-plan.md` §2, §4, §5
(S6) and §6, the plan's S6 status paragraph, `docs/spec/Durability.md`
"Journal trim", and the worker's commit messages (the report).

```text
Review round 1 for task k55 S6 (durability)
Checks run:
- go build ./... : ok
- golangci-lint 2.5.0 (the installed binary is built with go1.25 and refuses
  this go1.26 module, so it was rebuilt with GOTOOLCHAIN=go1.26.0; default
  linters, no repo config), run with --new-from-rev=3205948b on apply,
  storage, journal, fsservice, nfsfront and failpoint : 0 issues
- go test -count=1 -timeout 60m on apply, storage/..., checkpoint/...,
  journal/..., fsservice and every package importing them (77 packages,
  frozen 9p packages included) : all ok (14m19s)
- go test -race -count=1 -timeout 60m on the same set minus frozen 9p
  (72 packages) : 0 DATA RACE. One failure: storagecrash TestCrashCoverage,
  "hard-limit-wait#0/live/inflight: the child finished without reaching the
  point" (an a65 case from main, not S6), under full-suite load. Rerun alone
  under -race twice : ok, ok. Timing miss, not an S6 regression.
- HFS_CRASH_SEEDS=60 -run 'TestCrashCoverage|TestCrashSeeds' storagecrash :
  ok. TestCrashCoverage passes with every storage.trim-* point covered (2
  cases each), storage.commit-floor-chosen 4, recover.* with Trim on.
  TestCrashSeeds reached 57 of 60 seeds, TestCrashSeedsReuse 60 of 60; its
  trim points and every third seed run with Trim on.
- coverage rule mutant (the trim-dir-synced cases dropped from trimCases) :
  TestCrashCoverage FAILS "crash point storage.trim-dir-synced has no case".
- B8: TestTrimBoundsJournalAndRestart -v : with Trim on, 12 rounds keep 1-2
  journal files (5-19 KB) and a start reads 4-18 frames (restart 11-37 ms).
  S5 alone grows to 41 files / 2.6 MB / 3539 frames (restart 2.9 s) and
  refuses writes (NO_SPACE) from round 10.
- docs: check_readme_size, check_doc_size, check_links --live, doc_index
  check : ok
- mutants (worktree; apply, storage and journal/segment in full, plus
  -run 'Trim|Reuse|Recover' on storagecrash, nfsfront and fsservice):
  KILLED   T01 T2 at the record's next_floor (above the floor)  TestTrimRunsAfterTheRereadOnly
  KILLED   T02 C3 floor not trailing (own next_floor, D4)      TestTrimFloorTrailsByOne, TestTrimLostCommitAndStaleIndex
  SURVIVED T03 TrimClosed without the directory sync after each unlink
  KILLED   T04 TrimClosed accepts a forged floor (no successor-OPEN check)  TestTrimClosedRefusals
  SURVIVED T05 Recover accepts an anchor that is neither floor nor next_floor
  KILLED   T06 startAnchor accepts any journal start (stale index)  TestTrimLostCommitAndStaleIndex
  KILLED   T07 open without the anchor check (OPEN.PreviousSeal unchecked)  TestRetainedSuffixAnchorAndReaderStart
  KILLED   T08 reads not anchored (recovery() without PreviousSeal)  5 trim/reuse tests
  KILLED   T09 T2 after the redo commit (I7)                    TestTrimRunsAfterTheRereadOnly
  KILLED   T10 C3 ignores the holders                           TestChooseFloor, TestTrimFloorTrailsByOne
  SURVIVED T11 T2 before the service is ready (during the start)
  SURVIVED T12 TrimClosed unlinks a segment straddling the floor  (also refused by the T13 and successor checks)
  SURVIVED T13 no "a closed segment ends at the floor" check      (also refused by the successor check)
  SURVIVED T12+T13 together                                     (the successor-OPEN check still refuses)
  SURVIVED T14 retained() accepts a segment straddling the anchor (the OPEN check refuses it)
  KILLED   T15 DropTo without the chain/prefix check            TestDropToRefusals
  SURVIVED T16 T2 after a FAILED commit (C4/C5 error)
  SURVIVED T17 Recover without the "mark at or below the anchor" check
- reviewer probe (code in the appendix): a committed object's payload file is
  removed outside the store; the redo of a partial Write follows.
  Trim off: refused (ErrIntegrity, then the K3 rebuild).
  Trim on: the redo succeeds, RedoUnverified=1, the start serves; block 1 reads
  back without error as zeros plus the new bytes, where committed 'A' bytes
  were; block 0 reads IO.
BLOCKING:
1. internal/storage/blocks.go:434-446 (recreatePayload in applyPayload) with
   blocks.go:399-407 (verifyPreImage). With Trim on, these two turn a real
   payload loss into success. They also serve bytes that were never
   confirmed. The redo recreates any missing payload as empty, on the
   assumption that "only a Reclaim unlinks a payload". It does not check
   that the object's sums are gone, which is the trace a Reclaim of the
   killed run leaves. With Trim on, every partly rewritten block whose old
   bytes no longer match is then merged as "torn", with fresh sums. A lost
   or deleted payload file (operator error, a restored dataset, damage) thus
   yields a reopened volume. In it, the rewritten blocks return zeros under
   valid sums, and only Store.RedoUnverified counts them. See it: the probe
   in the appendix (Trim on: "redo write err=<nil> unverified=1", "block1
   bytes: n=4096 err=<nil> head=\x00..."). The plan's 6.2 trust table ("a
   mismatch blocks") and Durability.md:495 ("redo never merges unverified
   bytes") say otherwise.
   Smallest fix:
   - recreate an empty payload only when the object has no sum records,
     and refuse otherwise;
   - merge a torn block only when the mismatching bytes lie inside the file's
     current length. A torn pwrite never shortens a file, so zeros read
     past EOF are a loss, not a torn write;
   - add a test for each.
2. RedoUnverified is not surfaced. Its only caller is a test
   (internal/storage/reopen.go:223). It is in no TrimStatus or ReuseStatus
   field, no log line and no metric. The torn-block merge is the one place
   where S6 deliberately accepts bytes it cannot verify (commit 6aaafce asks
   the durability reviewer to check exactly this decision). It must be
   visible in status and logged per start, as plan 3 item 9 asks for
   refusals ("logged, exported as a counter and shown in status").
   See it: `grep -rn RedoUnverified internal cmd`.
3. internal/journal/segment/trim.go:90: no test fails when the directory
   sync after each unlink is removed (mutant T03). Plan 4 item 2 and the
   review task require "unlink oldest first, directory sync after each".
   Impact without it: unlinks are not durable in order, and a power cut
   leaves leftover segments at or below the floor. The anchored open skips
   those (retained()), so this is bounded, but the ordering rule is
   unproven. Needed: a test that records the backend calls (unlink, SyncDir,
   unlink, SyncDir ...), or a simulator crash with "lose" after an unlink
   without the sync.
4. internal/storage/committer.go:169: no test fails when T2 also runs after
   a failed commit (mutant T16: `trim := s.config.Trim && ...` without
   `err == nil`). Plan 6.1 item 1 ("reread through a new read transaction
   ... before T2 runs") and 6.1's rule "a test per condition removes it in
   isolation" require one. D4 makes this particular trim survivable (the
   floor is record K's next_floor), but condition 1 is untested. Needed: a
   commit forced to fail at C4 or C5 with Trim on asserts no Trimmer call.
5. B5 is incomplete against plan 4 item 5. The receipt window is built and
   tested (TestReceiptWindow: C4 deletes op/opid at or below the committed
   floor slot; the redo commit deletes none; a repeat below the floor is
   Stale; Export refuses with a receipt floor). But "the duplicate tests of
   design 6.1 for every kind" are missing. Design 6.1 (Storage-core.md
   :1017-1050) rests the safety of a trimmed receipt on a per-kind
   precondition. A client retry journaled again as a new frame with the same
   operation ID after DropTo removed it from `seen` and from `s.ids` (window.go,
   trim.go syncWindow) is not tested for create, unlink, rename, write,
   truncate, setattr, link and reclaim. Only the store-level contiguity check
   for one Write is tested.
NON-BLOCKING:
- Verdicts on the redo changes (part 2 of the review task):
  a. f5262d2: a Reclaim whose payload is already gone succeeds (redo only,
     every redo). Safe. A Reclaim's end state is "no payload", the sums are
     dropped, and no byte is served from it. It cannot hide a loss of data
     the volume still promises.
  b. 6aaafce + 0d05f3b: torn-block merge with Trim on only. Safe for the
     window it targets: a kill between a payload pwrite and its sum update.
     Every unverified byte then comes from a suffix operation that the redo
     rewrites. It cannot tell that window apart from other damage, though:
     see BLOCKING 1 and 2.
     Why only with Trim on: with Trim off a refusal falls back to the K3
     rebuild from genesis, and that is safe. Trim off was confirmed safe:
     TestRedoOverAPayloadAhead/torn_without_trim, and the probe refuses.
     With Trim on but no floor set yet, genesis still exists, yet the merge
     applies anyway. Suggest gating on "a floor is set" rather than on the
     switch.
  c. 608f76b: a Write whose payload a later Reclaim removed is recreated
     empty. With Trim off this is safe (any mismatch refuses, then the
     rebuild); with Trim on it is unsafe as written (BLOCKING 1).
  These three apply to every redo, so they change S5's Reuse-alone redo
  too. That is still fail-closed with Trim off.
- §6.1 checked in code:
  - C3: ChooseFloor raises the floor only to the previous record's
    next_floor and only if every holder agrees. An Unknown or an error
    keeps the floor.
  - next_floor is the SEAL noted at the previous cut (D4); the redo commit
    keeps both marks.
  - T2 runs off the worker after C5 and finish, never for the redo commit,
    one at a time, and only once the service is ready.
  - TrimClosed unlinks only closed segments ending at or below the floor.
    It requires a closed segment ending exactly at the floor, and a
    successor whose OPEN names the floor's full FrameRef (the SHA-256
    included).
  - The anchored open accepts floor or next_floor only (startAnchor, and
    again in Recover via sameMark). It skips leftovers and refuses a
    straddling segment. The first kept OPEN must name the anchor
    (recovery.go:236).
  - DropThrough keeps the tail segment. DropTo requires the SEAL with its
    chain and prefix digests.
  The mutants of the four guards the review task named all die: trim above
  the floor (T01, T02), a forged floor (T04 at trim, T07 at open) and an
  open without the anchor (T07, T08). Missing directory sync: BLOCKING 3.
- Redundant guards that no test isolates: T05 (Recover's sameMark: the
  service derives the anchor from the same record), T12-T14 (TrimClosed /
  retained straddle checks behind the successor-OPEN check) and T17. Each is
  defence in depth; the refusals they back are tested.
- T11 (T2 during the start) is untested. Its effect is liveness: a trim while
  the start's reader holds the segments. Suggest a test.
- K9: Controlled, ControlledJournalInfo and SuspendControlled refuse with
  Trim on (TestTrimRefusesControlledPaths), and the service keeps serving.
  ControlledAdmitted and VerifyControlledSource go through them. Export
  refuses once receipts were trimmed.
- B6 defaults: 8 MiB segments and a 512 MiB window when unset, explicit
  values kept, Trim without Reuse refused in both storage.newStore and
  fsservice.configure (TestTrimDefaults, TestTrimRequiresReuse). No frame
  count limit (stated).
- Off by default everywhere: storage.Config.Trim is false; there is no daemon
  key or flag (grep of cmd/ and daemoncli finds none); nfsdev only through
  OpenTrimming. With Reuse off, startAnchor returns at once and the default
  path is unchanged. With Reuse on and Trim off, a previously trimmed
  volume stays anchored (plan 8 rollback row 2).
- Plan 8 rollback row 3 (reuse off on a trimmed volume: "refused at start,
  with the reason ...") has no explicit refusal or test. Today it fails
  closed through the genesis reader, with a generic error. Suggest the
  named refusal.
- Durability.md is now internally inconsistent: the S5 part (lines 488 and
  495, "Verified on every read, including every block redo reads";
  "redo never merges unverified bytes") contradicts the new "Journal trim"
  section. Scope the S5 text to Trim off.
- Functions over 50 lines that S6 adds or grows: TrimClosed 64, DropTo 69,
  openKept 67, applyPayload 98 (was 72), recoverInto 55, fsservice.New 120,
  configure 91.
- The full-suite -race run needs -timeout 60m on this 4-core container
  (simtest 1781 s, sim 699 s, storagecrash 949 s).
Verdict: BLOCKED
```

## Appendix: reviewer probe (BLOCKING 1)

Place in `internal/storage` (uses the package's test fixtures).

```go
func TestProbeLostPayloadRedo(t *testing.T) {
	for _, trim := range []bool{false, true} {
		f := reuseOSFixture(t)
		x := objectID(30)
		a := bytes.Repeat([]byte("A"), 2*BlockSize)
		f.apply(f.create("x", fsapi.Regular, x))
		f.apply(f.write(x, 0, a))
		f.store.Note(journalMark(f, 3, 2))
		if err := f.store.flushLayer(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		w := f.write(x, 2*BlockSize-10, []byte("BBBBBBBBBB"))
		if err := f.store.Abandon(); err != nil {
			t.Fatal(err)
		}
		// The payload is lost outside the store: no Reclaim in the suffix.
		if err := os.Remove(filepath.Join(f.dataDir, objectPath(x), "payload")); err != nil {
			t.Fatal(err)
		}
		f.config.Trim = trim
		s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
		if err != nil {
			t.Fatal(err)
		}
		err = s.ApplyAt(t.Context(), w, journalMark(f, 4, 3))
		t.Logf("trim=%v redo write err=%v unverified=%d", trim, err, s.RedoUnverified())
		if err != nil {
			_ = s.Abandon()
			continue
		}
		_ = s.RecoverDone(t.Context())
		got := make([]byte, BlockSize)
		n, rerr := s.Read(t.Context(), x, got, BlockSize)
		t.Logf("trim=%v block1: n=%d err=%v head=%q tail=%q", trim, n, rerr, got[:8], got[BlockSize-12:])
		_ = s.Close()
	}
}
```

Output at `608f76b5`:

```text
trim=false redo write err=IO: payload block checksum mismatch: block 1 unverified=0
trim=true redo write err=<nil> unverified=1
trim=true block1: n=4096 err=<nil> head="\x00\x00\x00\x00\x00\x00\x00\x00" tail="\x00\x00BBBBBBBBBB"
```

---

# Durability review round 2 for task k55 part 2 (S6, journal trim)

Branch `origin/claude/worker-card-task-hoikec` at `725ce436`. It merged main
at `080105fa`. The five fix commits were checked one by one: `4609c66`,
`a521efa`, `fb90a54`, `6e92c2d` and `4df1a3a`, plus `725ce436` (plan status).
The review branch `k55s6-review-1` merges `725ce436` (`62ef8d78`). Host:
`uname -n` = `vm`. Mutants ran in separate worktrees under the scratchpad;
the repository checkout was not touched.

```text
Review round 2 for task k55 S6 (durability)
Checks run:
- go build ./... : ok
- golangci-lint 2.5.0 (rebuilt with go1.26) --new-from-rev=origin/main ./... :
  0 issues
- go test -race -count=1 -timeout 60m on apply, storage/..., checkpoint/...,
  journal/..., fsservice and every package importing them, minus the frozen
  9p packages (72 packages) : all ok, 0 DATA RACE (33m18s)
- go test -count=1 -timeout 60m on the same set plus controlledruntime,
  viewcontrol, guestbridge, runtimeprep and controlledvalidation without
  -race (77 packages) : all ok (13m53s)
- HFS_CRASH_SEEDS=60 -run 'TestCrashCoverage|TestCrashSeeds' storagecrash :
  ok. The coverage table has a row with cases for every g65 file point
  (format-marker 2, format-dirs 2, index-created 1, object-dir 3,
  object-identity 3, object-payload 3, payload-unlinked 3), every progress
  leftover (4 rows), commit-floor-chosen 4 and every trim-* point (2 each).
  TestCrashSeeds 53 of 60 seeds reached their point (under the load of the
  mutant runs); TestCrashSeedsReuse 60 of 60.
- Appendix probe from round 1, unchanged, at 725ce436:
  trim=false refused "payload missing while its object has sums";
  trim=true refused the same way, unverified=0. Fixed.
- Two new probes (appendix B): TestProbeRemovedThenExtended and
  TestProbeCutThenExtended. See BLOCKING 1 and 2.
- mutants (worktree; apply, storage and journal/segment in full, plus
  -run 'Trim|Reuse|Recover' on storagecrash, nfsfront and fsservice; the M2
  mutants with -run TestRedoUnverifiedIsReported, the C mutants with
  -run TestCrashCoverage):
  KILLED   T01 T2 at next_floor                     TestTrimRunsAfterTheRereadOnly
  KILLED   T02 floor not trailing                   TestTrimFloorTrailsByOne, TestTrimLostCommitAndStaleIndex
  KILLED   T03 no dir sync after each unlink        TestTrimClosedSyncsAfterEachUnlink   (round 1: SURVIVED)
  KILLED   T04 forged floor, no successor-OPEN check TestTrimClosedRefusals
  SURVIVED T05 Recover sameMark anchor check         (redundant with startAnchor, as round 1)
  KILLED   T06 startAnchor accepts any start        TestTrimLostCommitAndStaleIndex
  KILLED   T07 open without the PreviousSeal check  TestRetainedSuffixAnchorAndReaderStart
  KILLED   T08 recovery without the anchor          TestTrimUnlinksAndReopens and 4 more
  KILLED   T09 trim on the redo commit              TestTrimRunsAfterTheRereadOnly, TestTrimLostCommitAndStaleIndex
  KILLED   T10 holders ignored                      TestChooseFloor, TestTrimFloorTrailsByOne
  SURVIVED T11 T2 before the service is ready       (as round 1)
  SURVIVED T12, T13, T12+T13, T14 straddle checks    (behind the successor-OPEN check, as round 1)
  KILLED   T15 DropTo without the chain check       TestDropToRefusals
  KILLED   T16 T2 after a failed commit             TestNoTrimAfterAFailedCommit   (round 1: SURVIVED)
  SURVIVED T17 Recover "mark above the anchor"       (redundant with checkThrough, as round 1)
  SURVIVED M1a 1a: recreate without the sum-record check (blocks.go:405 `if has` -> false)
  KILLED   M1b 1b: accept bytes past EOF (blocks.go:444 -> false)   TestRedoRefusesALostPayload
  KILLED   M1b2 1b with the file length for the catalog size        TestRedoRefusesALostPayload
  KILLED   M1c Trim off merges a torn block (drop !s.config.Trim)   TestRedoOverAPayloadAhead
  KILLED   M1d Trim on refuses every torn block                     TestRedoOverAPayloadAhead, TestTrimLostCommitAndStaleIndex
  KILLED   M1e never recreate a missing payload                     TestRedoOverAPayloadAhead
  KILLED   M1f a Reclaim with its payload gone refused              TestRecoverRedoesAReclaimItsKilledRunApplied, TestTrimLostCommitAndStaleIndex
  KILLED   M2a no expvar Add                         TestRedoUnverifiedIsReported "counter +0"
  KILLED   M2b no ReuseStatus field                  TestRedoUnverifiedIsReported "RedoUnverified:0 ... counter +1"
  KILLED   M2c no start log line                     TestRedoUnverifiedIsReported "log []"
  KILLED   C1 tableCases without trimCases           TestCrashCoverage "storage.trim-before-unlink has no case"
  KILLED   C2 tableCases without fileCases           TestCrashCoverage "progress step image-empty has no case"
- docs: check_links --live ok; check_readme_size ok. check_doc_size and
  doc_index check fail only on this review file (REVIEW-k55s6.md, not a doc
  of the branch).
Round-1 points:
- Point 1 (4609c66): partly fixed. 1b is built as stated: blocks.go:443-445
  refuses unless the block starts before the file's end and the catalog's
  size, capped at the block's end, does not pass it. M1b and M1b2 die. 1a is
  built as stated (blocks.go:401-407, hasSums blocks.go:307, with Trim on or
  off), but no test pins it: see BLOCKING 1. The rule 1b itself still lets a
  loss through: see BLOCKING 2.
- Point 2 (a521efa): fixed. ReuseStatus.RedoUnverified (reuse.go:98-101),
  the start line "redo_unverified=N" (reuse.go:63-70, deferred at :88) and the
  expvar Int homelabfs_storage_redo_unverified_blocks_total (reuse.go:54-61,
  added at :102) carry the same number. TestRedoUnverifiedIsReported/clean_stop
  requires 0 in all three after a clean stop; the kill cases at
  payload-written (hits 4 and 31, seed 3, Trim on) require the same nonzero
  count in all three. Each of the three removed alone fails it (M2a-c).
- Point 3 (fb90a54): fixed. TestTrimClosedSyncsAfterEachUnlink records the
  backend calls and requires unlink, syncdir, unlink, syncdir, unlink,
  syncdir. T03 dies.
- Point 4 (6e92c2d): fixed. TestNoTrimAfterAFailedCommit forces a C5
  failure while a floor is set and requires no Trimmer call. T16 dies. C4 is
  not forced separately (stated); it fails through the same `err`.
- Point 5 (4df1a3a): fixed. TestDuplicateAfterTheWindowIsRefused covers
  create, unlink, rename, write, truncate, setattr, link and reclaim. Each
  operation is journaled again with the same ID after the window has dropped
  its receipt, opid and seen entry. The store refuses it by the kind's
  precondition (STALE; NOT_FOUND for reclaim), not by "operation identity
  reused". TestTrimDropsOperationIDs checks syncWindow's delete of s.ids. The
  worker's reds (trimReceipts off; delete(s.ids) removed) are plausible.
  Not rerun here.
Trust rows (plan 6.2 and Durability.md "Journal trim"), code line and test:
  Plan 6.2:
  - index at epoch P, R1/D11: reopen.go:61 markers, :87 private, :90 open
    Existing, :103-110 record and mark, :116-121 recount equal to the
    record's totals and set digests. Tests: TestRecoverFallsBackOnMissingStaleCorrupt,
    TestReuseRefusesStaleAndCorrupt, TestTrustedCheckpointMutantsDie. OK.
  - Through mark, R3: recover.go:197-220 checkThrough (frame :204, chain
    digest :207, slots :215). Tests: TestRecoverRefusesAnotherSelectionBeforeTheMark,
    TestRecoverRefusesSlotsThatAreNotReceipts (k55s5 round 2 mutants). OK.
    recover.go:94 is redundant (T17).
  - journal from the anchor, R2: recovery.go:236 (OPEN names the previous
    SEAL), trim.go(segment):134 retained, fsservice/trim.go:170-193
    startAnchor and :208 the recovery anchor. Tests:
    TestRetainedSuffixAnchorAndReaderStart (T07), TestTrimLostCommitAndStaleIndex
    (T06), TestTrimUnlinksAndReopens and others (T08),
    TestTrimLeftoversSkippedWhenAnchored. OK. recover.go:86 is redundant (T05).
  - payload blocks, verify on read: blocks.go:653,
    TestVerifyOnReadRefusesDamage. OK. The torn-block exception:
    blocks.go:437-449. Tests: TestRedoOverAPayloadAhead (M1c, M1d),
    TestRedoRefusesALostPayload (M1b, M1b2), status and log
    TestRedoUnverifiedIsReported (M2a-c). Pinned, but the rule admits a
    loss: BLOCKING 2. "Checked later by F3": F3 is not built (plan status,
    line 25). No code: BLOCKING 3.
  - pre-image records: not built (plan status, line 26). No code, no test:
    BLOCKING 3.
  - budgets and totals, "not recounted (D6)": the code recounts totals and
    set digests at every reuse and refuses a difference (reopen.go:116-121).
    The row is wrong about the code: BLOCKING 3.
  - Not trusted: an object created in the lost suffix. format.go:239-242
    drops its sums. Test: TestRedoCreationDropsLostSums. OK. A log file's
    attempt number: there are no pre-image logs (BLOCKING 3). Files older
    than the anchor: trim.go(segment):134 retained.
    Test: TestTrimLeftoversSkippedWhenAnchored. OK.
  - "A mismatch blocks and preserves every file": fsservice/reuse.go:105
    (trimmedStart: no rebuild) and the preserved workspace. Tests:
    TestTrimLostCommitAndStaleIndex, TestReuseRefusalFailsClosedWithoutFreshWorkspace.
    OK.
  Durability.md "Journal trim":
  - Off by default, needs Reuse: format.go:140, service.go:642. Tests:
    TestTrimRequiresReuse, TestTrimDefaults. OK.
  - Floor trails by one; the redo commit raises nothing: floor.go:54
    ChooseFloor, committer.go:423. Tests: TestChooseFloor, TestTrimFloorTrailsByOne
    (T02, T10), TestTrimRunsAfterTheRereadOnly (T09). OK.
  - T2 rules: committer.go:169, after the C5 reread
    (TestTrimRunsAfterTheRereadOnly, T01), never after a failure
    (TestNoTrimAfterAFailedCommit, T16), never on the redo commit (T09).
    Oldest first with a dir sync after each: trim.go(segment):90,
    TestTrimClosedSyncsAfterEachUnlink (T03). The OPEN must name the floor:
    trim.go(segment):70, TestTrimClosedRefusals (T04). The only other
    unlink: TestSegmentUnlinksAreTrimAndAbandonedOnly. OK. "closed
    segments ending at or below the floor" (trim.go(segment):51) is
    backed only by the OPEN check (T12, T13).
  - Trimmed start: see R2 above. Stale index fails closed with no rebuild:
    reuse.go:105, TestTrimLostCommitAndStaleIndex. Window and duplicates:
    window.go:29 DropTo (TestDropToRefusals, T15), committer.go:258
    trimReceipts (TestReceiptWindow), trim.go syncWindow
    (TestTrimDropsOperationIDs), TestDuplicateAfterTheWindowIsRefused. OK.
  - Redo over a payload ahead: Reclaim with its payload gone, catalog.go:651
    (M1f killed). Recreate only without sums, blocks.go:401-407: no test
    (M1a survives), BLOCKING 1. Torn merge with Trim on only, blocks.go:440
    and :446 (M1c, M1d killed). The EOF rule, blocks.go:443-445 (M1b
    killed), still admits a loss: BLOCKING 2. Status, log and counter: OK
    (M2a-c).
  - Trim-off sentence "redo never merges unverified bytes": blocks.go:440
    `!s.config.Trim` returns the refusal. Test:
    TestRedoOverAPayloadAhead/torn_without_trim (M1c). Both probes refuse
    with trim=false. OK.
  - K9: controlled.go:61, :83, controlled_restart.go:32 refuseTrimmed
    (fsservice/trim.go:141), TestTrimRefusesControlledPaths; Export
    image.go:106, TestReceiptWindow. OK.
  - Defaults 8 MiB / 512 MiB: fsservice/trim.go:132-133, TestTrimDefaults. OK.
BLOCKING:
1. Rule 1a has no test. internal/storage/blocks.go:401-407: recreateReclaimed
   refuses while the object has sums, but with `if has` turned off (M1a)
   every test passes. TestRedoRefusesALostPayload "payload removed" is
   refused by rule 1b instead: the recreated file is empty, so block 1
   starts past its end. Rule 1a does matter on its own.
   TestProbeRemovedThenExtended (appendix B) removes the payload. The
   suffix holds a write that extends the file (offset 3*BlockSize), then a
   partial write into block 1. With 1a: refused with Trim on and off. With
   M1a and Trim on: "w1 err=<nil> w2 err=<nil> unverified=1", so the lost
   'A' bytes of block 1 come back as zeros under fresh sums. Needed: a test
   that 1b cannot refuse, e.g. this probe's shape, or a redo write that
   fully covers a block so that nothing is merged.
2. Rule 1b, as specified and as built, still launders a loss when an
   earlier redo operation extends the file. The rule checks "inside the
   current file length". The file length is the one the redo itself has
   just grown, not the length the killed run left.
   TestProbeCutThenExtended (appendix B): x holds 2*BlockSize of 'A', and
   the checkpoint covers it. The suffix is w1 (10 bytes at 3*BlockSize,
   applied by the killed run) and then w2 (10 'B' at 2*BlockSize-10). The
   payload is cut to BlockSize+10 outside the store, and the volume is
   reopened.
   - Trim off: w2 is refused (block 1 mismatch). Correct.
   - Trim on: w1 err=<nil>, w2 err=<nil>, unverified=1.
     Block 1 reads without error: head "AAAAAAAAAA\x00\x00", then zeros,
     tail "\x00\x00BBBBBBBBBB". 4076 committed bytes are served as zeros
     under valid sums.
   The premise "a torn pwrite never shortens a file" holds for the file the
   killed run left. It stops holding once the redo has extended a file that
   was cut. The same class as round-1 BLOCKING 1, through another path. The
   only trace is the counter (1), and o55 reads that counter as "torn by
   the kill".
   Suggested fix (the worker chooses): bound the torn rule by L0, the
   payload's length when the redo first opened it, lowered by any Truncate
   the redo applies after that. A block whose catalog bytes reach past that
   bound is refused. A test is needed for the cut-then-extended case, with
   Trim on.
3. Plan 6.2 trust table rows that no code enforces, or that misstate the
   code. The observer's rule: a row without both a code line and a test is
   BLOCKING.
   - "pre-image records" (a whole row): pre-image logs are not built (plan
     status, line 26). Nothing is read, nothing checks it, nothing tests it.
   - payload blocks, "Checked later by ... F3": the F3 read-back is not
     built (plan status, line 25).
   - "Not trusted at all: the attempt number of a log file": no log files
     exist.
   - "budgets and totals | not recounted (D6)": wrong about the code. The
     code recounts totals and set digests at every reuse and refuses a
     difference (reopen.go:116-121, TestTrustedCheckpointMutantsDie).
   - R1 cell "after an unclean stop ...": the code does that at every reuse,
     which is stricter but differs from the table.
   Fix (doc only): mark the unbuilt rows and cells "not built (A5, F3); not
   read at S5/S6" and correct the totals and R1 cells. Durability.md's own
   table does not have these rows and needs no change for this.
NON-BLOCKING:
- The merge 080105f is correct. names.go and TestStorageNames have both g65's
  seven file points and the S6 points. tableCases is fileCases, reuseCases
  and trimCases. checkRegistered and the table use c.row(), and progress
  leftovers count as rows. seedCases uses main's startOnly. name() keeps
  /seedN and adds /reuse then /trim. C1 and C2 show that TestCrashCoverage
  fails when either case set is missing.
- Trim stays off by default everywhere. storage.Config.Trim is false. There
  is no daemon key or flag: the grep of cmd/ and internal/daemoncli finds
  only strings.TrimPrefix and TrimSpace. nfsdev turns it on only in
  OpenTrimming (budget.go:45), and nothing outside tests calls that.
  TestTrimDefaults checks Trim off, Trim without Reuse refused, and the
  defaults.
- No endpoint serves the expvar counter. The repository has no /debug/vars
  handler or DefaultServeMux user, and the daemon never turns Reuse on. o55
  can read only ReuseStatus or the start line (through OpenTrimming). The
  worker records this. It needs to be stated in o55's fill.
- The start line is also logged when the reuse is refused and the service
  rebuilds (redo_unverified=0, refused="..."). That is correct, because a
  refused redo serves nothing it merged. o55 should read "reused=true" next
  to the count.
- Survivors that were non-blocking in round 1 and are unchanged: T05, T11,
  T12-T14 and T17.
- The first M2 run used my standard filter, which misses
  TestRedoUnverifiedIsReported, and wrongly reported SURVIVED. The rerun with
  that test kills all three (listed above).
Verdict: BLOCKED
```

## Appendix B: round-2 probes (internal/storage, scratch file, not committed)

Both probes use the fixture of the round-1 probe (`reuseOSFixture`,
`journalMark`, `f.write`). Output at `725ce436`:

```text
TestProbeRemovedThenExtended
  trim=false redo w1 err=IO: ... payload missing while its object has sums
  trim=true  redo w1 err=IO: ... payload missing while its object has sums
  with M1a (the sum check off):
  trim=false redo w1 err=<nil> w2 err=IO: payload block checksum mismatch: block 1 unverified=0
  trim=true  redo w1 err=<nil> w2 err=<nil> unverified=1
TestProbeCutThenExtended
  trim=false redo w1 err=<nil> w2 err=IO: payload block checksum mismatch: block 1 unverified=0
  trim=true  redo w1 err=<nil> w2 err=<nil> unverified=1
  trim=true  block1: n=4096 err=<nil> head="AAAAAAAAAA\x00\x00" mid="\x00\x00\x00\x00\x00\x00\x00\x00" tail="\x00\x00BBBBBBBBBB"
```

```go
// The payload is cut short outside the store; an earlier suffix write
// extends the file again before the merge into block 1.
func TestProbeCutThenExtended(t *testing.T) {
	for _, trim := range []bool{false, true} {
		f := reuseOSFixture(t)
		x := objectID(30)
		f.apply(f.create("x", fsapi.Regular, x))
		f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
		f.store.Note(journalMark(f, 3, 2))
		if err := f.store.flushLayer(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		w1 := f.write(x, 3*BlockSize, []byte("CCCCCCCCCC"))
		f.apply(w1)
		w2 := f.write(x, 2*BlockSize-10, []byte("BBBBBBBBBB"))
		if err := f.store.Abandon(); err != nil {
			t.Fatal(err)
		}
		// Probe RemovedThenExtended: os.Remove(payload) here instead.
		if err := os.Truncate(filepath.Join(f.dataDir, objectPath(x), "payload"), BlockSize+10); err != nil {
			t.Fatal(err)
		}
		f.config.Trim = trim
		s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
		if err != nil {
			t.Fatal(err)
		}
		err1 := s.ApplyAt(t.Context(), w1, journalMark(f, 4, 3))
		err2 := error(nil)
		if err1 == nil {
			err2 = s.ApplyAt(t.Context(), w2, journalMark(f, 5, 4))
		}
		t.Logf("trim=%v redo w1 err=%v w2 err=%v unverified=%d", trim, err1, err2, s.RedoUnverified())
		if err1 == nil && err2 == nil {
			_ = s.RecoverDone(t.Context())
			got := make([]byte, BlockSize)
			n, rerr := s.Read(t.Context(), x, got, BlockSize)
			t.Logf("trim=%v block1: n=%d err=%v head=%q mid=%q tail=%q", trim, n, rerr, got[:12], got[100:108], got[BlockSize-12:])
			_ = s.Close()
			continue
		}
		_ = s.Abandon()
	}
}
```

---

# Durability review round 3 for task k55 part 2 (S6, journal trim)

Branch `origin/claude/worker-card-task-hoikec` at `f6e76f00`. It merged main
at `2c6ab0a`. Checked: `f0af4cc` (L0), `258f329` (the 1a test) and `f6e76f0`
(the plan 6.2 table). The review branch merges `f6e76f00` (`4a5bc621`). Host:
`uname -n` = `vm`. Probes and mutants ran in scratchpad worktrees.

```text
Review round 3 for task k55 S6 (durability)
Checks run:
- go build ./... : ok. golangci-lint 2.5.0 --new-from-rev=origin/main ./... : 0 issues
- go test -race -count=1 -timeout 60m, the same 72 packages (recomputed after
  the main merge: unchanged) : all ok, 0 DATA RACE (20m10s)
- go test -count=1 -timeout 60m, 77 packages with frozen 9p : all ok (7m10s)
- HFS_CRASH_SEEDS=60 TestCrashCoverage|TestCrashSeeds : ok. TestCrashSeeds
  reached 53 of 60 seeds and TestCrashSeedsReuse 60 of 60.
- Probes (appendix B, plus two new ones in appendix C), Trim on unless stated:
  TestProbeLostPayloadRedo (round 1)    refused (both trim)
  TestProbeRemovedThenExtended          refused by 1a (both trim)
  TestProbeCutThenExtended              refused: "block 1 reaches past the payload's
                                        length 4106 at the redo's first open"
  TestProbeCutTruncateThenWrite         Truncate up to 3*BlockSize, or down to
                                        2*BlockSize-100 (above the cut), then a
                                        merge into block 1: refused, both
  TestProbeCutExtendedKilledRedo        NOT refused, see BLOCKING 1
- mutants (worktree; apply, storage and journal/segment in full, plus
  -run 'Trim|Reuse|Recover' on storagecrash, nfsfront and fsservice):
  KILLED   M1a 1a sum check off            TestRedoRefusesARemovedPayloadWithSums  (round 2: SURVIVED)
  KILLED   M1b accept bytes past L0        TestRedoRefusesALossAnEarlierRedoHides, TestRedoRefusesALostPayload
  KILLED   M3a bound = current length      TestRedoRefusesALossAnEarlierRedoHides
  KILLED   M3d L0 = length at each open    TestRedoRefusesALossAnEarlierRedoHides
  SURVIVED M3b no lowering at a redo Truncate   (unreachable, see NON-BLOCKING)
  SURVIVED M3c a redo Reclaim keeps L0          (unreachable, see NON-BLOCKING)
- docs: check_links --live and check_readme_size ok. check_doc_size and
  doc_index check fail only on this review file.
Round-2 points:
- 1 (f0af4cc, L0): fixed within one start. TestRedoRefusesALossAnEarlierRedoHides
  is the round-2 probe as a test, and M3a/M3d die. Truncate up, and Truncate
  down to a size above the cut, keep the bound (probe). Per object, so several
  files do not share a bound. It does not hold across a killed redo:
  BLOCKING 1.
- 2 (258f329): fixed. M1a now fails TestRedoRefusesARemovedPayloadWithSums
  (Trim on and off; a fully covering write, so 1b is never reached).
- 3 (f6e76f0): fixed. The 6.2 table has no rows for unbuilt parts, and it says
  so. R1/D11 is "at every reuse". Totals are "recounted ... refused on a
  difference". Each row names its function and tests, and all 21 named tests
  exist (checked by name).
Trust rows (plan 6.2 after f6e76f0), each with its code line and test:
  - index at epoch P: reopen.go openKept (:61 markers, :87 private, :90
    existing open, :103-110 record and mark, :116-121 recount equal) and
    pass.go:183 passCatalog. Tests: as named in the row. OK.
  - Through mark: recover.go:197-220 checkThrough. Tests: as named. OK.
  - journal from the anchor: recovery.go:236, segment trim.go:134 retained,
    fsservice/trim.go:170 startAnchor. Later: the f55 tail
    (TestCommitTailOpenVerifiesCompletely, TestPrefixCheckRemovedSegmentStillBlocks).
    OK.
  - payload blocks: blocks.go:666 readVerified (TestVerifyOnReadRefusesDamage)
    and the pass (TestPassBlocksOnConfirmedMismatch). The exception:
    blocks.go:455-466 verifyPreImage with L0 (:462), and recreateReclaimed
    :419. Tests: the four named. All have code and tests, but the L0 cell's
    guarantee fails across a killed redo (BLOCKING 1).
  - budgets and totals: reopen.go:119 with TestTrustedCheckpointMutantsDie. OK.
  - Not trusted: the identity of a suffix creation (format.go:239-242,
    TestRedoCreationDropsLostSums); journal files older than the anchor
    (retained, TestTrimLeftoversSkippedWhenAnchored); a mismatch fails closed
    (reuse.go:105, the two named tests). OK.
  Durability.md "Journal trim": every bullet is as in round 2, plus the new L0
  text (Durability.md:555-561): blocks.go:462 with
  TestRedoRefusesALossAnEarlierRedoHides. Its sentence "zeros past L0 are a
  loss and are refused, also after a redo write extended the file again" is
  false when the redo that extended the file was killed (BLOCKING 1). The
  Trim-off sentence holds: blocks.go:458 `!s.config.Trim`, and every probe
  refuses with trim=false.
BLOCKING:
1. L0 lives only in memory (Store.redoLength, types.go; RecoverDone clears
   it). A redo that extends a cut payload and is then killed hands the next
   start a file whose length the redo itself grew. That start's redo takes
   the grown length as L0, and the loss passes as torn.
   TestProbeCutExtendedKilledRedo (appendix C): x holds 2*BlockSize of 'A'
   under the checkpoint. The suffix is w1 (10 bytes at 3*BlockSize) and w2
   (10 'B' at 2*BlockSize-10). The payload is cut to BlockSize+10 outside the
   store. Start 1's redo applies w1, which extends the file to 3*BlockSize+10
   with no refusal, because w1 covers its own block. The store is abandoned
   (the kill). Start 2's redo applies w1 again, then w2.
   - Trim off: w2 refused. Correct.
   - Trim on: "second redo w1 err=<nil> w2 err=<nil> unverified=1". Block 1
     reads without error: head "AAAAAAAAAA\x00\x00", then zeros, tail
     "\x00\x00BBBBBBBBBB". 4076 committed bytes are served as zeros under valid
     sums.
   The window is a kill or power cut during a start's redo. o55 is a
   power-cut test, and a restart after a power cut runs exactly this redo.
   The premise "a torn pwrite never shortens the file the killed run left"
   holds only when the killed run was a normal run. When it was a redo, the
   file it left includes the redo's own extensions.
   Needed: L0 must survive a kill until the redo commit (P+1) is durable. For
   example, write each object's L0 durably (synced, in the index or a
   redo-lengths file tied to the kept record's epoch) before the redo's first
   change to that payload. A later start of the same epoch must use the stored
   L0, not a new stat. Another option is to refuse the torn exception
   whenever a previous redo of the same epoch may have run. The worker
   chooses. Also needed: a test with a redo killed after an extension (this
   probe's shape, or a storagecrash case at recover.redo-write with a cut
   payload), and a corrected Durability.md sentence.
NON-BLOCKING:
- M3b (no lowering at a redo Truncate) and M3c (a redo Reclaim keeps L0)
  survive. As the worker states, neither is reachable. After a redo
  Truncate the sums above the cut are dropped, and the cut block is verified
  first. After a Reclaim every sum is gone, so a later merge reads holes and
  verifies nothing. Defence in depth, untested.
- The L0 rule still cannot tell a torn block from damage inside L0 (for
  example bit rot in a block that a suffix write partly rewrites). That is the
  accepted S6 exception, and it is counted and shown (RedoUnverified).
- The round-2 survivors (T05, T11, T12-T14, T17) are unchanged.
Verdict: BLOCKED
```

## Appendix C: round-3 probes (internal/storage, scratch file, not committed)

```go
// The first restart's redo extends a cut payload (w1) and is killed before
// w2; the second restart's redo takes the grown length as L0.
func TestProbeCutExtendedKilledRedo(t *testing.T) {
	for _, trim := range []bool{false, true} {
		f := reuseOSFixture(t)
		x := objectID(30)
		f.apply(f.create("x", fsapi.Regular, x))
		f.apply(f.write(x, 0, bytes.Repeat([]byte("A"), 2*BlockSize)))
		f.store.Note(journalMark(f, 3, 2))
		if err := f.store.flushLayer(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		w1 := f.write(x, 3*BlockSize, []byte("CCCCCCCCCC"))
		f.apply(w1)
		w2 := f.write(x, 2*BlockSize-10, []byte("BBBBBBBBBB"))
		if err := f.store.Abandon(); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(filepath.Join(f.dataDir, objectPath(x), "payload"), BlockSize+10); err != nil {
			t.Fatal(err)
		}
		f.config.Trim = trim
		s, _, err := Reopen(t.Context(), f.data, f.journal, f.config, f.position())
		if err != nil {
			t.Fatal(err)
		}
		err1 := s.ApplyAt(t.Context(), w1, journalMark(f, 4, 3))
		_ = s.Abandon() // killed after w1's redo
		s, _, err = Reopen(t.Context(), f.data, f.journal, f.config, f.position())
		if err != nil {
			t.Fatal(err)
		}
		err2 := s.ApplyAt(t.Context(), w1, journalMark(f, 4, 3))
		err3 := error(nil)
		if err2 == nil {
			err3 = s.ApplyAt(t.Context(), w2, journalMark(f, 5, 4))
		}
		t.Logf("trim=%v first redo w1 err=%v; second redo w1 err=%v w2 err=%v unverified=%d", trim, err1, err2, err3, s.RedoUnverified())
		// on success: RecoverDone, then read block 1 (as in appendix B)
		_ = s.Abandon()
	}
}
// TestProbeCutTruncateThenWrite: the same setup with the suffix
// f.truncate(x, size) for size 3*BlockSize and 2*BlockSize-100, then
// f.write(x, BlockSize+100, "BBBBBBBBBB"); the payload cut to BlockSize+10.
```

Output at `f6e76f00`:

```text
trim=false first redo w1 err=<nil>; second redo w1 err=<nil> w2 err=IO: payload block checksum mismatch: block 1 unverified=0
trim=true first redo w1 err=<nil>; second redo w1 err=<nil> w2 err=<nil> unverified=1
trim=true block1: n=4096 err=<nil> head="AAAAAAAAAA\x00\x00" mid="\x00\x00\x00\x00\x00\x00\x00\x00" tail="\x00\x00BBBBBBBBBB"
truncate to 12288: tr err=<nil> w2 err=IO: ... block 1 reaches past the payload's length 4106 at the redo's first open (recorded size 12288)
truncate to 8092: tr err=<nil> w2 err=IO: ... block 1 reaches past the payload's length 4106 at the redo's first open (recorded size 8092)
```

---

# Review round 4 (S6a removal)

Branch `origin/claude/worker-card-task-hoikec` at `feb0ecb9`: `4c23f9a`
(code and tests) and `c8297fc` (docs), with merges of main at `687809f` and
`feb0ecb`. The review branch merges `feb0ecb9`. Host: `uname -n` = `vm`.
Old-code reds and mutants ran in a scratchpad worktree.

```text
Review round 4 for task k55 S6a (removal of the torn-block merge)
Checks run:
- go build ./... : ok. golangci-lint --new-from-rev=origin/main ./... : 0 issues
- go test -race -count=1 -timeout 60m, 72 packages (importers of apply, storage,
  checkpoint, journal and fsservice, minus frozen 9p; recomputed) : all ok,
  0 DATA RACE (19m36s)
- go test -count=1 -timeout 60m, 77 packages with frozen 9p : one failure,
  viewcontrol TestRemovedDirectoriesStillFillSourceBytes ("pair 23 grew the
  source cut by 2418 bytes, pair 2 by 2400"), under full-suite load. Rerun
  alone 3 times : ok, ok, ok. The branch does not touch viewcontrol (no diff
  to main). A load flake in frozen 9p, not S6a.
- nfsfront TestStalledConnectionsReleaseSlots : did not recur (race and plain
  both ok).
- HFS_CRASH_SEEDS=60 TestCrashCoverage|TestCrashSeeds : ok. TestCrashSeeds
  reached 53 of 60 seeds and TestCrashSeedsReuse 60 of 60.
- Old-code reds (687809f with 4c23f9a's test files):
  TestRedoRefusesATornBlock FAILS (torn/trim=true and applied_then_torn/trim=true:
  "redo err=<nil>, want a refusal"); TestRedoRefusesALossAnEarlierRedoHides
  FAILS (cut,_extended,_redo_killed/trim=true); TestTrimKillMidRewriteFailsClosed
  FAILS (hit=4 and hit=31: "a volume killed mid-rewrite with Trim on opened").
  All pass at feb0ecb9.
- mutants (worktree at feb0ecb9):
  KILLED M1a sum check off          TestRedoRefusesARemovedPayloadWithSums
  KILLED M1e never recreate          TestRedoOverAPayloadAhead
  KILLED M4  merge put back (a merge-read mismatch ignored when redo && Trim)
             TestRedoRefusesATornBlock, TestRedoRefusesALostPayload,
             TestRedoRefusesALossAnEarlierRedoHides, TestTrimKillMidRewriteFailsClosed
- docs: check_links --live and check_readme_size ok. check_doc_size and
  doc_index check fail only on this review file.
Items:
1. Fully removed, confirmed. In internal/ and cmd/ there is no
   verifyPreImage, firstLength, redoLength, redoUnverified, RedoUnverified,
   redo_unverified, unverified_blocks or expvar left. The only "torn" or "L0"
   left in storage, fsservice and nfsdev is help text (types.go:68,
   reuse.go:49) and the unrelated reservation code. Both merge reads now call
   verifyBlocks directly (blocks.go applyPayload and truncatePayload), the
   same with Trim on or off. The only redo-specific payload behaviour left is
   S5's: blocks are verified with the file's own length, a missing payload is
   recreated under rule 1a, and a Reclaim of a gone payload succeeds. None of
   them merges a byte that fails its sum. Durability.md:496-497 "Redo never
   merges unverified bytes, with Trim on or off" is true as written. The
   start line keeps reused, refused and fallbacks, and it now also names
   the reason when a trimmed start fails closed.
2. Confirmed. TestRedoRefusesALossAnEarlierRedoHides covers all three probes
   ("removed then extended", "cut then extended", "cut, extended, redo
   killed"), each requiring ErrIntegrity with Trim on and off.
   TestRedoRefusesATornBlock and TestTrimKillMidRewriteFailsClosed are red on
   687809f (above). TestTrimKillMidRewriteFailsClosed also requires no
   service, no new workspace, the killed workspace preserved and the reason in
   the start line.
3. Rule 1a is independent of the merge, confirmed.
   - No sums: the recreated file is empty. Every block then has a zero sum and
     reads as a hole (blocks.go, the `recs[...] == blockSum{}` skip in
     applyPayload). No byte is read or verified, and the bytes merged are the
     zeros the sums record.
   - Sums present: refused (ErrIntegrity), whether Trim is on or not.
   - With 1a removed and no merge, a removed payload under a fully covering
     write would reopen and fail only at read time. 1a makes that fail closed
     at start.
   The recreate path came from 608f76b (a Reclaim in the suffix), not from the
   merge. M1a and M1e die. Keep it.
4. Stated plainly in four places:
   - the plan status (lines 52-59): "a kill in the middle of a rewrite can
     leave a volume that refuses to open ... Trim must not be turned on
     outside tests until S6b ... reopen time stays bounded stays open until
     S6b";
   - Durability.md "Consequence (S6a)" (lines 553-558), with the same three
     facts;
   - storage.Config.Trim (types.go:65-69), with all three;
   - nfsdev.OpenTrimming (budget.go:44-45): "can leave a volume that refuses
     to open; not for use outside tests until S6b is merged".
   OpenTrimming does not repeat the reopen-time sentence (NON-BLOCKING).
5. A fair correction, not a weakening. The old test copied index.db at C3 and
   let writes continue, then restored the copy. That rolled sum records back
   under newer payload bytes. With Reuse on the index syncs every
   transaction (types.go:51, plan K18), so a real kill cannot leave sums
   older than the payload bytes they cover; the restored copy simulated
   damage, not a lost commit. The worker's numbers confirm it: before, 3 of 30
   runs passed with files missing (the old merge accepted the rolled-back
   blocks), and with the merge gone 10 of 30 refused. The test's subject is
   still exercised: record P+1 lost after a trim, the start anchored at
   P's next_floor (D4), and the stale index failing closed. The suffix now
   holds catalog-only creates. Payload writes over a lost commit with Trim on
   stay covered by real kills in trimCases (commit-floor-chosen and trim-*
   at hits 1 and 3, sum-updated at 4 and 31, all live with Reuse and Trim).
6. Partly refuted. The plan does promise catalog image 3.0 for S6: §4 item 5
   (B5, "catalog image 3.0 (receipts in (receipt_floor, sequence])"), and §5
   lists B5 in the S6 merge. Nothing assigns it to S6a or S6b. The S6a status
   (line 59) does say "Not built: catalog image 3.0 (Export refuses below a
   receipt floor)". The code fails closed: image.go:106 refuses Export once
   receipts were trimmed (TestReceiptWindow), and every controlled caller is
   refused while Trim is on (K9, TestTrimRefusesControlledPaths). So this is
   no safety gap and no false claim about the current state, but §4/§5 still
   read as part of this merge (NON-BLOCKING).
BLOCKING:
(none)
NON-BLOCKING:
- Plan §4 item 5 and §5: mark catalog image 3.0 as deferred (not S6a) and
  name the task that owns it, so the change list matches the status line.
- nfsdev.OpenTrimming's help does not say that bounded reopen time stays open
  until S6b (types.go and the docs do).
- An object whose content is all zeros has no sum records, so 1a recreates
  its lost payload empty. A later read past the rewritten range then fails
  with IO ("payload shorter than its size"), not silently, and no non-zero
  byte was ever lost. (Reasoned from readRange; not probed.)
- The plain run's viewcontrol flake (above), in a frozen 9p package.
- Round-2/3 survivors T05, T11, T12-T14 and T17 are unchanged (redundant guards).
  M3b and M3c are gone with L0.
Verdict: PASS
```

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

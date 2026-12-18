```text
Review round 1 for task b65
Checks run:
- Reviewed host: uname -n = vm (cloud). No `ask` CLI and no crap-check
  script here (reviewer card steps 1 and 6 not run; not a blocker).
- Branch origin/claude/journal-segment-corruption-dwfy2e, one commit
  c6b9d72b on top of origin/main's merge base 6d5f196c (a65 merge). Read
  AGENTS.md, docs/Direction.md "Current direction", the a65/b65 doc parts.
- go build ./... ; go vet (segment, storagecrash): OK. gofmt -l: clean.
- go test -count=1 on all 53 packages whose test deps include
  internal/journal/segment (go list -deps -test), frozen 9p packages
  (controlledruntime, viewcontrol, guestbridge, runtimeprep,
  controlledvalidation) included without -race: all ok.
- go test -race -count=1 on the other 48: 41 ok, 5 no test files;
  fsservice and replication/simtest hit the default 10m timeout, rerun
  with -timeout 55m (docs/Test-automation.md): both ok (759 s, 686 s).
- Red first, reproduced in a worktree with recovery.go/writer.go at
  6d5f196c and the new tests: TestReopenAfterSealAddsNoFrame and
  TestAbandonedNextSegmentIsTornTail FAIL; TestCrashCoverage FAILs with
  "reopen refused: verified journal prefix changed: frame 12/186 differs"
  (commit-reread#6, segment.before-rename#1/#3, segment.before-create#1/#3).
- Mutants killed: W1 NewWriter falls through to create() on a sealed stream
  (TestReopenAfterSealAddsNoFrame/1,/2 FAIL); M9 abandonedOpen returns true
  on a mismatched torn frame (TestCorruptRotationStillRefused/torn record
  instead of OPEN FAIL); pre-fix code (above). Survivors: see NON-BLOCKING.
- No test removed (no "-func Test" in the diff; the harness's F1/F2
  tolerances are removed on purpose, as the task asks). No golden, testdata
  or wire format changed. No Takeover.md or takeover code touched.
- tools/docs: check_readme_size, check_doc_size --base 6d5f196c,
  doc_index check, check_links on the 4 changed docs: all OK.
BLOCKING: none
NON-BLOCKING:
- Untested guards in abandonedOpen (internal/journal/segment/recovery.go:
  316-331), each survived as a single mutant against the b65 tests:
  M8 `frameErr.Kind != record.Torn` -> accept any record.Error: a newest
  segment whose complete first frame is corrupt (bit rot in its OPEN) would
  be unlinked, including acknowledged records behind it. The real code
  refuses it, but no test pins that; add a "corrupt complete OPEN + records
  in the newest segment" mutant case. Also untested alone: the kind check
  (`kind != 67`), the stream match, and the sequence check (`h.Sequence !=
  next`); the "torn OPEN at the wrong sequence" case names the file next+1,
  so it hits the gap check, not this guard. M5 (drop `i > 0`): an empty
  first segment after a PreviousSeal anchor would be removed; the commit
  records this as a refused gap, but no test pins the refusal.
  M2 (drop `previous != nil`) and M3 (drop `err == nil ||`) are equivalent
  mutants (an interior unsealed segment is refused before; errors.As(nil)
  is false).
- The "Removal is durable: it survives a crash" assertion in
  TestAbandonedNextSegmentIsTornTail (rotation_cut_test.go:150-154) passes
  with the directory sync in removeAbandoned removed (M4 survived under
  vfs.Config{}); it does not show what it claims. Harmless (a lost unlink is
  redone by the next recovery), but the comment or the simulator setup should
  be corrected.
- The new failpoints segment.before-remove / after-remove have no
  storagecrash case; the harness table does not list them.
- The torn OPEN is removed without RecoveryOptions.Repair, unlike every
  other torn tail. Justified in Durability ("No record is removed, so no
  repair authority is needed") and Journal-segments; recorded as the default
  taken. Fine, but it is a policy exception a later reviewer should know.
- abandonedOpen re-decodes header offsets and the literals 67/144 a second
  time (same as validateTail); a shared helper would keep them in one place.
- Function length: recoverStream 74 -> 88 lines, NewWriter 51 -> 57,
  new TestCorruptRotationStillRefused 52 (table). The F2 branch in the loop
  could move into a helper.
Verdict: PASS
```

Scope and claims: the diff stays in b65 (journal open/rotation, harness, the
four named docs). The NewWriter change is a bug fix on the default path, not
new wiring; on-disk frames are unchanged, only the OPEN is written at the
first Append instead of at open, the same state Seal() already leaves. The
doc claims match the code: Seal syncs before publish and create
(writer.go seal/create), recovery still publishes a sealed open-named file,
an empty first segment is still refused (TestEmptyFirstSegmentStillRefused),
and the Durability anchor resolves.

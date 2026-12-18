```text
Review round 1 for task f65
Branch: origin/claude/worker-card-task-pta5v7 (commit 5ccef78) against origin/main
Host: vm (uname -n)

Checks run:
- No `ask` CLI and no crap-check script in the cloud: not run (not blockers).
- go build ./... OK; go vet (fsservice, failpoint, storagecrash) OK; gofmt -l internal/ clean.
- go test -count=1 on the 34 packages whose deps/tests import fsservice or failpoint
  (go list -deps -test), frozen 9p packages without -race included
  (controlledruntime, viewcontrol, guestbridge, runtimeprep, controlledvalidation): all ok.
- go test -race -count=1: failpoint ok, storagecrash ok; fsservice ok in 821 s with
  -timeout 40m. A first run hit the default 10 min timeout in the pre-existing
  TestManyRestartsManyFiles while every core was busy; 0 DATA RACE reports.
- Red first, reproduced on origin/main with the branch's reservation_test.go:
  TestTornReservationReopens/0 and /50 fail "reopen with a torn reservation file: INVALID";
  TestTornReservationSeed (HFS_F3_RUNS=20) fails 1, 3, 1 of 20 in three batches with
  "layer-dropped#3/live/seed236: the index reset point was not reached at start: INVALID".
  Branch: 0 of 60 (three batches of 20), each run a real child process (~0.1 s).
- TestCrashCoverage -count=50 under load (a CPU burner on every core, the -race run
  partly alongside): ok, 683 s, no INVALID.
- Mutants (in fsservice/reservation.go, run against f65's tests plus i65's tests):
  M1 skip journal-citation check   -> killed (TornReservationCitedByJournalRefuses; i65 "journaled allocation emptied")
  M2 drop the directory sync       -> killed (TornReservationIsRemovedDurably, all 8 shapes)
  M3 accept any bad short/zero file-> killed (BadReservationStillRefuses, 7 cases)
  M4 keep the file (no unlink)     -> killed (TornReservationIsRemovedDurably, RemovalStages, i65 Abandoned*Reopens adapted)
  M6 drop the op.Valid() check     -> killed (BadReservationStillRefuses/zero-operation-zero-tail)
  M5 drop "written == reservationSize" and M7 drop "reservationName(id) != name": equivalent
     (a full-length match already passes completeReservation; ParseUUID accepts only
     canonical lowercase), so no test can kill them.
- No test at the merge base removed. No v1/E2 golden or format touched; Takeover not touched.
- Docs: check_links on both changed docs OK; doc_index.py check OK; check_doc_size.py
  --base origin/main OK; Durability.md 491 lines / 31,881 B (summary block updated),
  Storage-crash-harness.md 140 lines / 8,244 B.
- Acceptance criteria: short or zero-tailed record + uncited -> removed with staged,
  directory-synced unlink (tested on sim with crash and on the os backend);
  complete-but-wrong, cited, misnamed, over-long -> refused and kept (tested);
  the three required mutants are killed; Durability and the harness table are updated.
  Doc claims checked against the code (discover marks VOLUME_INIT root and
  MUTATION/PREPARED creates; reserve is the only writer of reservation files).

BLOCKING: none

NON-BLOCKING:
- i65 comparison (orchestrator addition), see below. Of i65's tests on f65:
  TestAbandonedEmptyReservationReopens fails only at its "allocation held" assertion,
  because f65 removes the file instead of holding it. With that assertion replaced by
  "file removed", os and sim both pass, including acked data, a new create and a second
  reopen. TestDamagedReservationStillRefused: 3 of 4 pass (journaled allocation emptied,
  empty with bad name, empty with nil allocation). "torn reservation" (50 zero bytes,
  uncited allocation) is admitted and removed by f65. That is not a miss: the f65 task
  defines "shorter than a complete reservation record ... and not referenced by the
  journal" as abandoned, and f65's own short-50/all-zero-104 tests assert it. Porting
  that case would contradict f65's acceptance criteria, so do not port it. i65's three
  mutants adapted to f65 (skip journal check = M1, not holding/not removing = M4,
  accept any short size = M3) are all killed by f65's own tests.
- Forward risk for both branches: "no journal record cites it" proves the write was
  abandoned only while the journal is read from sequence 1. checkpoint.go can already
  trim sealed segments, but nothing in fsservice/cmd imports internal/checkpoint today.
  Once trim is wired in, the citation check must also consult the checkpointed state,
  because f65's unlink cannot be undone. A line in Durability's new section would help.
- Function length: scanReservations is 57 lines (was 62 on main, so it shrank);
  TestBadReservationStillRefuses is 54 lines (table). Both over 50, not grown.
- fsservice -race needs more than Go's default 10 min under load
  (TestManyRestartsManyFiles); not caused by this change.

Verdict: PASS
```

## f65 vs i65: which to merge

Merge **f65**. Drop i65's code. Port only i65's two reopen assertions, adapted (file
removed, data and new creates work on os and sim), if extra os-backend coverage is
wanted. f65's TestTornReservationReopens already covers the empty file on os.

| Question | f65 (remove) | i65 (keep and hold) |
|---|---|---|
| Shapes that reopen | empty, short, zero-tailed (exact prefix of reserve's bytes) | empty only. A short or partly written file still refuses: d65 reports "empty or short", so the rule "a volume that confirmed saves must always reopen" is not met for those shapes. |
| Journal-cited file | refused, kept | refused, kept |
| Crash during the fix-up | staged unlink between two failpoints, then one directory sync before replay. Crash before the sync brings the file back, and the next start removes it again (idempotent). Tested at both points with a simulator crash; the drop-sync mutant dies. | no write at start, so nothing to crash |
| Long-run effect | slot freed | the empty file stays forever and counts against Limits.Reservations in scanReservations. Each such crash leaks a slot, and enough of them make the start refuse with NO_SPACE. |
| Evidence kept | file gone (shape recorded in tests and docs only) | file kept |

f65's removal is at least as safe as keep-and-hold under a crash. The unlink is fenced
by the citation check, staged and directory-synced, and safe to repeat. i65 avoids a
start-time write, but covers fewer torn shapes and leaks reservation slots.

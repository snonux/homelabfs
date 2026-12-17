```text
Review round 1 for task 765
Host: vm (uname -n). Branch reviewed: claude/worker-card-task-p6yofp at 943b696,
one commit on origin/main 3f2fb2b (merge base 3f20c93).
Checks run:
- No `ask` CLI and no crap-check script in the cloud; neither counts as a blocker.
  Criteria taken from the task text and REVIEW-565.md (origin/565-review-1).
- go build ./...: OK. go vet nfsfront, daemoncli, cmd/hfs-nfs1-dev: OK.
- Importers of nfsfront (go list -deps -test): daemoncli, retained9plab,
  controlledruntime, runtimeprep, cmd/{homelabfs,hfs-nfs1-dev,
  hfs-controlled-runtime,hfs-retained9p-operator,hfs-runtime-prep}.
- go test -count=1 -race nfsfront daemoncli retained9plab cmd/hfs-nfs1-dev
  (+ the cmd packages without tests): all ok (nfsfront 223s).
- go test -count=1 (no -race) frozen 9p: controlledruntime, viewcontrol,
  guestbridge, runtimeprep, controlledvalidation: all ok.
- go test -count=1 compat/simtest, replication/simtest: ok.
- No test removed: no `-func Test|Fuzz|Benchmark` lines in the diff.
- No v1/E2 golden, testdata or format file touched. Takeover.md and takeover
  code not touched (Cache domain rule check not triggered).
- tools/docs/check_doc_size.py: OK (NFS-guest-path.md 208 lines, 13374 B).
- Mutants (in a worktree, 11 run, 11 killed):
  M5 drop Write from writes(): KILLED (TestSpaceBlockedSetattrSizeAndCommit, TestFinalStatusByCommand)
  M6 drop Truncate: KILLED (same two)
  M7 Sync never a write: KILLED (same two)
  M7b Sync always a write (old COMMIT->NOSPC): KILLED (same two)
  M7c Sync ignores Handle (COMMIT of a file -> NOSPC): KILLED (same two)
  M8 ignore Quota: KILLED (same two)
  M10 completion path skips final(): KILLED (TestAdmittedCommandFinishedUnavailableAfterBlock)
  M12 New without the fail-closed check: KILLED (TestNewRefusesWithoutFinalRefusal)
  M13 back to type assertion on Service: KILLED (TestWrappedService..., TestAdmitted..., TestFinalStatusByCommand)
  M14 Open for writing not a write: KILLED (TestFinalStatusByCommand, TestSpaceBlockedVolumeAnswersNoSpaceForWrites)
  M15 nfsFrontConfig drops FinalRefusal: KILLED (TestNFSServeFrontEndSeesFinalRefusal)
- testing in production code: homelabfs +11,979 B (30,159,454 -> 30,171,433),
  hfs-nfs1-dev +31,486 B (7,510,444 -> 7,541,930); `testing` was not a dep of
  either binary on main. No test.* flags appear in either binary's help
  (flags are registered by testing.Init, which only test mains call).
- RFC 1813 error lists checked: COMMIT {IO, STALE, BADHANDLE, SERVERFAULT}
  and REMOVE {NOENT, IO, ACCES, NOTDIR, NAMETOOLONG, ROFS, STALE, BADHANDLE,
  SERVERFAULT} have no NOSPC; WRITE and SETATTR list NOSPC (and DQUOT).
BLOCKING: none
NON-BLOCKING:
1. Fail-closed escape hatch (focus question). Production cannot set
   finalRefusalOptional (unexported; the only writer is
   TestNewRefusesWithoutFinalRefusal), testing.Testing() is false in every
   non-test binary, and the size and init cost is small (numbers above), so
   it is safe as built. But it switches the check off for every test binary:
   internal/nfsfront/authority_test.go:377, crash_test.go:70 and
   revoke_race_test.go:128 build the front end on the real *fsservice.Service
   without FinalRefusal and so run with the pre-565 JUKEBOX behaviour, and a
   daemoncli test that forgot the field would not fail in New (only the
   explicit assertion in TestNFSServeFrontEndSeesFinalRefusal catches it,
   M15). An explicit opt-out field set only by stub test helpers (or passing
   v.Service in those three rigs) would make tests match production and
   drop the testing import from the daemon. Suggest as a follow-up.
2. SETATTR size: NOSPC holds when the Truncate itself is refused; if the
   space block lands between Truncate and the commitObject Sync
   (setattr.go:104-106, Sync by Object), the answer is IO. That is
   consistent with the recorded rule (commits answer IO), but the
   NFS-guest-path.md row "NOSPC ... for the data of ... a SETATTR size"
   could say "when the size change itself is refused".
3. Quota maps to NFS3ERR_NOSPC, not NFS3ERR_DQUOT, although RFC 1813 lists
   DQUOT for WRITE and SETATTR. Choice inherited from 565, outside 765's
   scope; record it or revisit with the quota work.
4. M10 is pinned with a wrapper that completes Unavailable after
   BlockAdmission (a model of run()), not a real command queued behind the
   one that blocked the volume. Disclosed by the worker; adequate for the
   mutant, a real-queue test would be stronger.
5. Linux client side (from memory of fs/nfs/write.c, not re-read here): a
   failed COMMIT sets the mapping error and fsync/close return it, so IO
   surfaces as EIO rather than ENOSPC for space lost at commit time. That
   matches RFC 1813 and the recorded choice; no change needed.
Verdict: PASS
```

Answers to the focus questions:
- FinalRefusal as a Config field, fail closed via testing.Testing(): safe in
  production (see NON-BLOCKING 1 for the test-side weakness and the
  suggested explicit opt-out).
- Construction sites: cmd/hfs-nfs1-dev main.go:123 and daemoncli
  nfsFrontConfig pass the real service; the rig in client_test.go passes the
  real service or the wrapper's own reporter; three other nfsfront test rigs
  pass none (NON-BLOCKING 1).
- NOSPC only for WRITE data and SETATTR size; COMMIT and directory/metadata
  commits answer IO: correct against RFC 1813.
- M10 and M5-M8 are killed by the new tests (verified by running each mutant).

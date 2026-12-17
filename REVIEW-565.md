# Review round 1 for task 565

Branch reviewed: `claude/task-565-homelabfs-p8a13s` at `3eb6972`, one commit on
the merge base `50b8221` (`git diff origin/main...`). Reviewed on host `vm`
(cloud container): there is no `ask` CLI and no crap-check script here, so
neither was run. Neither counts as a blocker.

```text
Review round 1 for task 565
Checks run:
- go build ./... : ok; go vet nfsfront fsservice cmd/hfs-nfs1-dev : clean; gofmt -l : clean
- go test -count=1 -race ./internal/nfsfront ./internal/fsservice ./internal/nfsfront/nfsdev ./cmd/hfs-nfs1-dev : ok (64s, 88s, -, 1s)
- go test -count=1 (no -race) frozen 9p: controlledruntime, viewcontrol, guestbridge, runtimeprep, controlledvalidation : all ok
- go test -count=1 ./internal/compat/simtest : ok
- Red first replayed: production nfs3.go/status.go reverted to main, new tests kept:
  TestBlockedVolumeWriteEndsWithError fails "still answers JUKEBOX after 195 retries";
  TestSpaceBlockedVolumeAnswersNoSpaceForWrites fails "10008, want NFS3ERR_NOSPC". Matches the commit's claim.
- Lost tests: no `func Test` removed; only two new test files added.
- Real allowance path (scratch test, not committed): nfsbudget.Default(), exhaustSmallWrites
  -> NOSPC after 500 writes; then State=Blocked, FinalRefusal()=(NO_SPACE,true);
  WRITE on a pre-created file -> 28 (NFS3ERR_NOSPC); LOOKUP -> 5 (NFS3ERR_IO). The 065 scenario ends, no JUKEBOX.
- Mutants (11): killed 7, survived 4 (see NON-BLOCKING 1-2):
  M1 FinalRefusal always false: KILLED (3 tests). M2 always true: KILLED (TestFinalRefusalAfterSpaceBlock).
  M3 no blockCause CAS: KILLED. M4 NOSPC for every op: KILLED. M9 Dispatch path skips final: KILLED.
  M11 final always IO: KILLED. Survived: M5 drop Write from writes(), M6 drop Truncate,
  M7 drop Sync, M8 ignore Quota, M10 completion path skips final.
- Docs: doc_index.py check OK; check_links.py docs/NFS-guest-path.md OK; check_doc_size.py OK
  (NFS-guest-path.md 180 lines, 11,429 bytes, has summary block).
- Not available: ask CLI, crap-check.sh, golangci-lint for go1.26.
BLOCKING: none
NON-BLOCKING:
1. internal/nfsfront/nfs3.go:140 (completion path): mutant M10 survives. No test covers a
   command admitted while Serving and finished Unavailable by run() after the block
   (fsservice/service.go run(): "State() != Serving -> Unavailable"). Effect is bounded:
   one JUKEBOX, the retry goes through Dispatch and gets the final error. A test with a
   queued command behind a blocking one would pin it.
2. internal/nfsfront/nfs3.go writes(): M5-M8 survive. Write is never reached through WRITE
   (the stateless Open for writing at nfs3.go:203 answers first); Truncate (SETATTR size),
   Sync (COMMIT) and the Quota cause have no test.
3. writes() treats every Sync as a data write, so on a space-blocked volume COMMIT and the
   directory/metadata commits (commitDir after REMOVE/RENAME/MKDIR, commitObject after
   SETATTR; durability.go:29,47) answer NFS3ERR_NOSPC. RFC 1813 lists NOSPC for neither
   COMMIT nor REMOVE; Linux maps it to ENOSPC anyway, and it is only reachable when the
   block lands between the operation and its commit. Consider NOSPC only for
   FileDurability Sync, or record the choice. CREATE/MKDIR on a space-blocked volume
   answer IO, not NOSPC: within the task's wording ("for writes"), noted only.
4. FinalRefuser is found by type assertion on Config.Service. Any wrapper that embeds
   fsapi.Filesystem drops it silently and falls back to JUKEBOX forever (the test rigs
   already do, e.g. the recorder in TestJukeboxRepliesAreNotCached). Today hfs-nfs1-dev
   passes *fsservice.Service directly (nfsdev/volume.go:48; cmd/hfs-nfs1-dev/main.go:123),
   so production is covered. Suggest `var _ nfsfront.FinalRefuser = (*fsservice.Service)(nil)`
   and a note for future wrappers (distributed core).
5. Blocked via "authority-check-failed" (service.go:288, a fenced Protocol.Check) now answers
   IO. Correct while one front end binds one fixed Service (no state leaves Blocked: the only
   setState(Serving) is in New). When the distributed core puts a successor service behind
   the same front end, revisit this; handover through the front-end Authority gate
   (authority.go:196) still answers JUKEBOX and is untouched. Takeover.md is not touched.
6. namespace.go:60-79 settle(): on a blocked volume a failed Release/Forget after a completed
   CREATE now answers NFS3_OK (counted as leaked) instead of JUKEBOX. The object exists, so it
   is truthful; the comment there still describes only the JUKEBOX case.
7. status.go FinalRefusal comment "or IO when no code is known": cause can also be
   Unavailable, Permission or Stale (block(fsapi.Permission), block(fsapi.Stale)); it only
   steers NOSPC vs IO, so harmless. Nit.
8. TestTransientUnavailableStillAnswersJukebox uses a stub reporter over a really blocked
   service, so it tests that the front end trusts the reporter, not that the real service
   reports non-final while Serving. That side is pinned only by the fsservice unit test.
Verdict: PASS
```

## Answers to the focus questions

- **Is "final" exactly right?** Yes. `FinalRefusal` is true only for `State() == Blocked`.
  Within one `Service`, Blocked never ends: `setState(Serving)` is called only in `New`
  (service.go:118), and `BlockAdmission` sets `stopReason` with no reset. Recovering is never
  visible to the front end (New returns only after Serving). Authority handover is answered
  by the front-end gate before the service and stays JUKEBOX. A cut not yet applied and other
  transient `Unavailable` while Serving stay JUKEBOX. The daemon shutdown closes the NFS server
  before the volume (main.go: `s.Close()` before the deferred `v.Close()`), so a clean restart
  does not answer IO. No permanent state still answering JUKEBOX was found on the client path;
  the completion path gives at most one (item 1).
- **Race.** `block()` stores the cause before `setState(Blocked)`; `FinalRefusal` reads state
  first. A read in between gives one transient JUKEBOX, then final. Transient -> IO happens only
  if the volume really became Blocked, which cannot end, so IO is correct. Final -> transient
  cannot happen (Blocked is monotonic).
- **NOSPC op list.** WRITE (via Open for writing, Write, FileDurability Sync), SETATTR size
  (Truncate) and COMMIT (Sync) are covered; CREATE answers IO. See items 2-3.
- **Duplicate-request cache.** Final IO/NOSPC replies are cached (drc.go:148 skips only
  JUKEBOX). Right: the state is permanent for that server, the cache is per epoch and empty
  after a restart (drc.go:21), so a retried XID after restart runs again.
- **Every call through Server.do.** Yes: the only `Service.Dispatch` in nfsfront is
  nfs3.go:132. `cmd/hfs-nfs1-dev` `logicalBytes` dispatches directly once at startup, not on
  a client path.
- **Default path.** No new wiring or configuration; `final` acts only on `Unavailable` and
  changes the answer only when the service is Blocked. No v1/E2 golden or format changed.

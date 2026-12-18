# Review round 1 for task s4b2 (m55, storage step S4b part 2, B4-B8)

Reviewer host: `vm` (`uname -n`), cloud session. Branch
`claude/worker-card-task-tfvrv6` at 0240106 (B4 9eabd77, B5 9eece03,
B6 b9921e2, B7 ebdbc0e, B8 9bbc84e, a merge of 896c4ae and a test-only
refactor). Merge base with `origin/main`: 896c4ae, which already holds 265.
Reviewed as a durability and format reviewer against
`docs/design/Storage-core-S4-plan.md` (2.2, 3 S4b, 4.2, 4.3, 6, 8) and
`docs/spec/Durability.md`.

```text
Review round 1 for task s4b2
Checks run:
- No `ask` CLI and no crap-check script in the cloud: not run (not blockers).
- go build ./... ; go vet on storage, index, fsservice, compat/..., daemoncli: OK.
- go test -count=1 -race -timeout 30m on the changed packages and all 18
  importers with tests (go list -deps -test; frozen 9p and simtest left out):
  apply 78s, checkpoint 40s, compat/inventory, daemoncli 20s, fsservice 741s,
  fuseadapter, logicalview, nfsbudget, nfsfront 168s, normalnode, replication
  allorigin/delivery/sequencer/verify, retained9plab, sim 267s, storage 158s,
  cmd/hfs-nfs1-dev: all ok. internal/index -race: ok.
- Without -race: replication/simtest 388s, controlledruntime 337s,
  viewcontrol 253s, guestbridge, runtimeprep, controlledvalidation: all ok.
- nfsbudget tests: ok (with and without -race).
- TestReopenAfterEveryBudget, TestManyRestartsManyFiles: unchanged since the
  merge base (git diff empty) and pass in the fsservice run.
- TestApplyWorkBoundedByCatalog -count=3 -v: rmdir 13.3 -> 13.3 KiB,
  rename 12.8 -> 12.8 KiB, reclaim 6.0 -> 5.4 KiB; times rmdir 39-64 ->
  58-70 us, rename 45-49 -> 38-54 us, reclaim 23-24 -> 57-76 us. All within
  the bound (2x+64 KiB, 4x+50 us), no mark.
- Cross-version check: a test of my own (not committed) at d89e561 (main
  before S4b) runs nfsdev.Init/Open and writes: a directory with 40 files
  (7 B to 39 KiB), a 900 KB file truncated to 500,001 B, 14 unlinks, a
  rename across directories, mkdir+rmdir, a re-created removed name, an
  orphan (open, unlinked, never released) and 27 handles left open (active
  pins at close). It records every name, size and SHA-256 and STATFS. The
  branch then opened the volume twice. Both reads equal main's model
  byte for byte, STATFS included.
- Mutants (each applied alone in a second worktree, storage or fsservice
  tests run):
  M1  C5 compares bytes only (`if false && !bytes.Equal`): SURVIVED
  M1b skip the reread (back = raw): KILLED (TestCommitRereadMismatchBlocks)
  M2  never remove index.db at start: KILLED (TestDamagedIndexAtStartIsRebuilt x4,
      TestCrashBetweenCutAndCommit)
  M3  count retired objects in admitPlan: KILLED (TestStatfsCountsLiveObjects)
  M4  B7 blocks on the first mismatch, no second recount: SURVIVED
  M5  hard-limit wait never wakes: KILLED (timeout, 10 min hang)
  M6  hard-limit wait never waits: KILLED (timeout, 10 min hang)
- Lost tests (merge base vs branch): TestLayerMatchesMaps renamed to
  TestLayerMatchesModel; TestStatfsCountsRetiredObjects to
  TestStatfsCountsLiveObjects (the limits table changed by design);
  TestNoLayerByDefault removed (B3's off-by-default layer is now the
  catalog). All three follow from the change.
- Merge with today's origin/main (d0dfcba: 365 parallel simtest, a55): no
  conflict; go build, go vet and TestEveryTestIsParallel ok.
- tools/docs: check_doc_size.py, doc_index.py check, check_readme_size.py: OK.
- No v1/E2 golden, testdata or Takeover.md change in the diff.
BLOCKING:
- internal/storage/pass.go:268-291 (passCatalog): the rule "a mismatch blocks
  only after a second recount of the same epoch confirms it" (plan section 6;
  B7's commit; Durability S4b) has no test. Mutant M4 (block at the first
  mismatch) passes the whole storage suite. TestPassChecksCatalogAgainstRecord
  checks only a mismatch that persists. To see it: in pass.go put
  `return s.blockStore(...)` before `again, err := s.checkCommitted(o)` and
  run go test ./internal/storage: green. Fix: add a case where the first
  recount sees a mismatch that is gone at the second recount of the same
  epoch. For example, duringCatalog on call 1 writes a record behind the
  checkpoint record (behindRecord) and on call 2 restores it. Expect no
  block and CatalogEpoch set. A second case: the second recount meets a
  commit (errIndexMoved): no block.
- docs/spec/Durability.md:356-360 ("An index mismatch stops serving"): two
  parts of this safety-spec bullet are false.
  (a) It groups `VerifyIndex` at open with "differs from the record twice
  for the same epoch". VerifyIndex (storage/index.go:130-162) refuses at the
  first mismatch, and the open fails (fsservice/service.go:76). The service
  never starts, so it does not stop.
  (b) "the service stops with `index-check-failed`" holds only for a block
  by the background pass (fsservice/background_pass.go:55-60, the
  "index record" prefix). A failed index read or a C5 mismatch
  (committer.go:128-133) closes the store. The service then fails the next
  operation through Service.block, which reports
  `operation-failed-preserve-state` (service.go:563-566).
  Fix: say which trigger leads to which outcome. The pass blocks after a
  confirmed second recount (index-check-failed). VerifyIndex at open
  refuses the open. A failed read or commit closes the store, and the
  service blocks on its next operation.
NON-BLOCKING:
- Crash safety (4.2): holds by construction. Every start removes index.db
  unread (blocks.go:207-214). The nfsdev/daemon path also replays from the
  journal into a fresh workspace and never opens the crashed workspace's
  index (in my cross-version run, the three workspaces each kept their own
  index.db). An acknowledged write depends only on the journal fsync, so
  NoSync on the index cannot lose one. The rows are tested with gates:
  index.db is copied at "cut" and "commit-pages" (K-1 read back), C5
  corruption blocks, the hard-limit wait is cancelled before it is
  acknowledged. Gaps: the 4.4 harness (internal/storage/storagecrash,
  named hooks, SIGKILL at a hook, coverage table) does not exist. It is
  not on main either; S4a merged without it. "commit-meta" and
  "layer-dropped" are not in the copy loop. No test kills a child process
  at a named 4.2 hook; the SIGKILL subtests of TestReopenAfterEveryBudget
  only hit commits at random. "After the record, before the journal mark"
  does not apply at S4: the record carries no journal mark until S5. The
  harness should be its own follow-up task, not a late part of S4b.
- C5 compare branch (committer.go:120): mutant M1 survives. The only test
  corrupts the record so that the CRC fails, and the View error catches
  that. Add a case where the hook puts back a valid, sealed record of
  epoch K-1, so that only the byte compare can catch it.
- C5 in a running service (plan 4.2 row "service blocks"): tested only in
  storage (TestCommitRereadMismatchBlocks). No fsservice test shows that
  the service state changes, and the commit hook cannot be reached from
  fsservice. Until the next operation, reads get Unavailable while the
  status still says Serving.
- B7 skip under steady commits: a recount that meets a commit 3 times is
  skipped until the next pass (default 24 h). If commits come faster than
  one recount of the index, the catalog check never completes, and an
  index fault outside the CRC-sealed values (a lost or extra key) is not
  found while the volume runs. A restart rebuilds the index, so such a
  fault cannot outlive a restart. The skip shows only as
  Status.Pass.Last.CatalogSkipped for the last pass. There is no count of
  skipped passes, it does not set Overdue, and the admin status output
  does not show it. Suggestion: count consecutive skips and raise the
  overdue alert after N; or on the last attempt, read the record and
  recount while the committer is held.
- B7 byte-flip coverage: the pass tests corrupt `ent` (storage) and `obj`
  (daemoncli, one byte of the root's key). The VerifyIndex table also
  covers tomb, op, opid and the record. In the committed index, no
  corruption of `pin`, `pinobj`, `ret` or `orph` is tested. The recount is
  generic over catalogBuckets, so the risk is low. A table over every
  bucket would pin it.
- Hard-limit wait: no deadlock found. waitLayer and flushLayer hold no lock
  while they wait. The committer takes s.mu only in finish, after its
  Update. Lock order pass.mu -> s.mu -> pass.status, and blockStore drops
  status before it takes s.mu. The -race runs are clean. One latency
  point: the worker writes `sum` in its own index Update, and bbolt has a
  single writer, so a payload write waits behind the committer's
  transaction. metadataOps' comment notes this for the tests. In the hard-
  limit test, mutants M5 and M6 hang until the 10-minute timeout instead
  of failing: put a timeout on `<-waited` and `<-g.reached`.
- B6: retired objects hold no bytes, because Reclaim removes the payload in
  Apply (catalog.go:114). Logical bytes sum `obj` only, orphans included
  (fail closed). STATFS objects free is the limit minus live objects. A
  reclaim by 265 moves an orphan from obj to ret, which frees both
  counters. That matches 265's reclaim. The S4a reap, orphan and PinsOf
  APIs keep their signatures, so 265's callers need no change.
- Carry-over from s4b1: met. The cut takes a snapshot of totals and digests
  (cut converts at the cut; TestCheckpointHoldsValuesAtCut). The S5 note
  on the verified epoch is in B7's commit. Storage-core 4.1 is reconciled
  (pinobj, the 0x00 separator, orph).
- Upgrade (P6): TestIndexV1FromBeforeS4bIsRebuilt writes the 1.0 file with
  index.OpenBolt's default layout, the 1.0 writer kept in the index
  package, not with main's binary. My cross-version run covers a real
  volume written by main.
- Doc size: the Storage-core.md margin line (+5 lines / +772 bytes) is a
  necessary correction. Review s4b1 asked for design 4.1 to match the code,
  and the added text is that reconciliation (pinobj meaning, hash
  separator, orph, the HFSIDX 2 row). The Durability summary block lists
  the new section correctly; for its text see BLOCKING above.
- Functions over 50 lines that were already over before and grew slightly:
  Store.Apply 103 -> 104, Allocate 70 -> 75, applyPayload 66 -> 67,
  projectOperation 62 -> 64, randomOperation 130 -> 132,
  TestPlanPassesCountVisited 71 -> 72. Every new function is under 50
  lines.
- Commit messages: B4 does not say that TestNoLayerByDefault is removed, or
  why.
- Direction item 4: S4b is storage-core work on the default path by plan,
  not new wiring. The default path's behaviour is shown unchanged by the
  unchanged acceptance-12 tests and the cross-version read equality.
- Takeover.md and takeover code are untouched, so the NFS Cache domain rule
  check does not apply.
Verdict: BLOCKED
```

# Review round 2 for task s4b2

Reviewer host: `vm` (`uname -n`). Branch `claude/worker-card-task-tfvrv6` at
2386510: e288f54 (B1 and note (a)), 6fa3fd3 (note (b)), 2386510 (B2), on top
of a merge of main (9b9f226; h55, q55, a55, 365). Round 2 checks only the
round-1 fixes and the two required notes.

```text
Review round 2 for task s4b2
Checks run:
- go build ./... ; go vet on storage, fsservice, admin, daemoncli, index: OK.
- go test -count=1 -race -timeout 30m on the changed packages (storage,
  index, fsservice, admin, daemoncli) and every package that imports them,
  tests included (go list -deps -test; 47 packages, frozen 9p and simtest
  left out): all ok (fsservice 783s, storage 147s, nfsfront 157s, sim 262s,
  admin, daemoncli, index, nfsbudget, emergency/*, recovery/*, snapshot/*,
  labrunner, metrics, ...). EXIT 0.
- Without -race: replication/simtest 211s, controlledruntime 361s,
  viewcontrol 311s, guestbridge 31s, runtimeprep, controlledvalidation: all
  ok.
- Round-1 mutants re-run on 2386510:
  M1  C5 byte compare off: KILLED (TestCommitRereadMismatchBlocks/older_record_true)
  M1b no reread: KILLED
  M2  never remove index.db at start: KILLED (TestDamagedIndexAtStartIsRebuilt x4,
      TestCrashBetweenCutAndCommit)
  M3  retired objects counted in admitPlan: KILLED (TestStatfsCountsLiveObjects)
  M4  block at the first mismatch: KILLED (TestPassCatalogConfirmsBeforeBlocking,
      both subtests)
  M5  hard-limit wait never wakes: KILLED, but only by the 10 min test timeout
  M6  hard-limit wait never waits: KILLED in 10 s (TestHardLimitWait)
  New mutants on the fixes:
  M4b errIndexMoved at the confirming recount taken as a mismatch: KILLED
      (.../second_recount_meets_a_commit)
  M7  skipped passes not counted: KILLED (TestPassCatalogSkipsRaiseOverdue)
  M8  overdue not raised at MaxCatalogSkips: KILLED (same)
  M9  count not reset by a completed check: KILLED (same)
  M10 admin catalog_checks_skipped not filled: KILLED (TestAdminStatusShowsCatalogSkips)
- B1: both new cases are present and catch the bug. "gone at the second
  recount": the ghost name is removed after the first recount; there is no
  block and CatalogEpoch is set. "second recount meets a commit": a commit
  lands during the confirming recount (errIndexMoved); there is no block,
  and the third recount matches the new epoch.
- B2: Durability.md 358-373 now gives each trigger its outcome. I checked
  each one against the code:
  - pass: a confirmed second recount blocks with index-check-failed; a
    commit in between means try again, then skip; repeated skips set
    overdue (pass.go passCatalog, VerifyPass; fsservice/background_pass.go).
  - VerifyIndex at open: refuses the open at the first mismatch
    (storage/index.go VerifyIndex, fsservice/service.go:76).
  - A failed read or a C5 mismatch: the store answers Unavailable, and the
    service blocks with operation-failed-preserve-state on its next command.
    Every command calls storePlan, and storePlan blocks the service on a
    store error (execute.go:73-76, Service.block).
  The summary block (lines 12-15) says the same.
- (a): M1 dies (above).
- (b): PassStatus.CatalogSkips counts consecutive skipped passes, and a
  completed check resets it. PassOptions.MaxCatalogSkips (default 3) sets
  Overdue. fsservice Status.Pass carries both. The admin volume status has
  pass_overdue and catalog_checks_skipped, documented in
  Administration.md. M7-M10 all die.
- Lost tests since the merge base (04763d0): only the three explained in
  round 1 (two renames, TestNoLayerByDefault).
- tools/docs: check_doc_size.py, doc_index.py check, check_readme_size.py,
  check_links.py (Durability, Administration): OK. The margin line is
  unchanged.
- Every function in the fix commits is under 50 lines.
- Merge with today's origin/main (058fe50): no conflict; go build ok.
- No golden, format or Takeover.md change in the fix commits.
BLOCKING: none
NON-BLOCKING:
- committer_test.go:193-195 (TestHardLimitWait): e288f54 says a broken
  wait now fails instead of hanging. That holds for a wait that never
  waits (M6: 10 s). For a wait that never wakes (M5), the last `<-done`
  after close(g.open) has no timeout, so the test still hangs until the
  go test timeout. Use within() or a select with a timeout there as well.
- execute.go:58-62: a Write through an append handle reads Stat before
  storePlan. If the store is closed, it returns Unavailable without
  blocking the service, so the block comes one command later. This matches
  "its next operation that reaches the store" loosely; one more command
  closes the gap.
- admin VolumeStatus: the two fields sit between backing_slots and
  sync_position, so the field order of the JSON output changes. No strict
  decoder or golden exists in the repository (commit gap note), and admin
  protocol 1 still holds, since only fields were added.
- The round-1 NON-BLOCKING items not covered by the fixes still stand: the
  4.4 harness, a C5 test at the fsservice level, and pass corruption tests
  for pin, pinobj, ret and orph.
Verdict: PASS
```

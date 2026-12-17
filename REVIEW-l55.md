# Review round 1 for task l55 part 1 (7z4, storage design step S2)

Branch reviewed: `claude/homelabfs-storage-lazy-plan-si3g44` at `08f9ff8`,
against its merge base `0bbb681` with `origin/main`. Reviewer host
(`uname -n`): `vm`. Cloud session: there is no `ask` CLI and no `crap-check.sh`
script here, so neither ran. Neither counts as a blocker.

```text
Review round 1 for task l55 (part 1, 7z4)
Checks run:
- go build ./... ; go vet ./internal/storage ./internal/fsservice: ok
- go mod tidy -diff: clean (google/btree v1.1.3 moves from indirect to direct; already in go.sum)
- go test -count=1 ./internal/storage ./internal/fsservice: ok (1.6 s, 21.1 s)
- go test -count=1 -race ./internal/storage ./internal/fsservice: ok (10.9 s, 184.8 s)
- the same two packages as non-root (uid 65534, test binaries via setpriv): PASS, PASS
- go test -count=1 -timeout 240s ./...: all ok except controlledruntime,
  replication/simtest and viewcontrol, which hit the 4 min timeout. Rerun with
  -timeout 40m, merge base vs branch, in parallel: controlledruntime 352 s / 326 s ok,
  replication/simtest 458 s / 455 s ok, viewcontrol 295 s / 293 s ok. They are
  slow at the merge base too, not a regression.
- tests lost: none. Every `func Test*` from the merge base is still present; 9 new.
- goldens/format: no testdata, golden, codec or wire file changed. Takeover: untouched.
- mutants (each one run against storage and/or fsservice, then reverted): 10 of 11 killed
    M1 advanceIndex drops Receipts++            KILLED (fixture VerifyIndex, TestDirectoryLinkAccounting...)
    M2 advanceIndex drops Bytes.Sub             KILLED (TestIndexTotalsFollowAppliesAndSurviveReopen, ...)
    M3 advanceIndex drops Retired delta         KILLED (TestReclaimFormerlyPopulatedDirectory, ...)
    M4 advanceIndex never deletes from names    KILLED (fixture VerifyIndex)
    M5 admitPlan ignores newNames               KILLED (TestStorePlanMatchesFullImagePlan)
    M6 admitPlan ignores original size          KILLED (TestStorePlanMatchesFullImagePlan, D45 logical test)
    M7 admitPlan ignores created objects        KILLED (TestStorePlanMatchesFullImagePlan)
    M8 empty() asks for len(removed) names      KILLED (TestPlanEmptyCountsOwnRemovals, TestNamespaceAndDataThroughFSAPI)
    M9 ReadDir cursor made inclusive            KILLED (TestReadDirPageWorkBoundedByDirectorySize, TestPrimitiveContract)
    M10 STATFS ObjectsFree ignores Retired      SURVIVED (see NON-BLOCKING)
    M11 alterName marks every name as new       KILLED (TestStorePlanMatchesFullImagePlan)
- trial merge with origin/main (c8ddf0f, i55 included), in a scratch worktree, not pushed:
  conflicts in internal/fsservice/plan.go, internal/fsservice/mutation.go and
  docs/Performance.md. Resolved by taking the branch's code and adding
  workstats.Visited next to every planVisits.Add. Results:
    TestWriteWorkCountersAllCounted: PASS
    TestPlanPassesCountVisited: FAIL "admitPlan visited 0, want 7" (expected, the worker names it under Gaps)
    TestWriteWorkBoundedByHistory   SKIP (f55)   visited 6->6,   payload 64->64 KiB,       syncs 16->16
    TestWriteWorkBoundedByFileSize  SKIP (g55)   visited 6->6,   payload 64 KiB->4 MiB,    syncs 16->16
    TestWriteWorkBoundedByFiles     SKIP (new)   visited 8->106, payload 64->64 KiB,       syncs 22->316
    TestWriteWorkBoundedByStoredData SKIP (new)  visited 8->14,  payload 128 KiB->16.1 MiB, syncs 22->40
  These are the "after" numbers in the commit message and docs/Performance.md.
- doc checks on the trial merge (tools/docs/doc_index.py check, check_doc_size.py): OK
- reviewer probe, not committed: random command sequences (12 seeds x 120 steps;
  create, mkdir, unlink, rmdir, rename, link, truncate, symlink, setattr) with tight
  object, name, operation and byte budgets (2-15 NoSpace refusals per seed). After
  every step it compared the lazy plan with the full-image plan (same error or
  same mutation), ran VerifyIndex (recount equals the running totals and the name
  order), and checked READDIR pages of 2 against the sorted export for every
  directory. No divergence; the service stayed Serving.
  Sketch: REVIEW-l55-probe_test.go.txt (next to this file).
- ask info / crap-check.sh: not available in the cloud session.

BLOCKING:
- internal/fsservice/plan_totals_test.go (missing test): the observer made a
  property test BLOCKING if it is missing, and it is missing. The test runs random
  command sequences and, after every step, compares the totals, the budget
  decisions and the READDIR pages with a full recount and with the old plan. The
  branch has none.
  TestStorePlanMatchesFullImagePlan runs 24 fixed commands x 5 budgets from one
  fixed state and never applies them in sequence. The storage fixture's
  VerifyIndex runs after each storage apply but not at the service level, after
  failed commands, or after sync. TestRestartRecountsCatalogTotals covers one
  crash, after commits only, not between plan and commit.
  To see it: grep -n "rand\|quick" internal/fsservice/plan_*_test.go
  internal/storage/readdir_order_test.go finds nothing.
  The reviewer probe above found no bug, so this is a missing proof, not a
  known defect. Adopting a test of that shape fixes it. It should also cover
  sync, a write with data, a refused command whose store IO is injected, and a
  restart in the middle of the sequence.

NON-BLOCKING:
1. Merge with main (i55) needs work.
   - Conflicts: plan.go, mutation.go, Performance.md.
   - Every planning hook must call workstats.Visited, as the i55 review found
     for f55's path. Exactly:
     - storeSource.object and storeSource.entry: 1 per read.
     - storeSource.names: 1 + len(names).
     - newPlan: len(Objects)+len(Entries).
     - countImage: len(Objects).
     - admitPlan: len(p.objects).
     - The whole-catalog passes this change adds: fullIndex/rebuildIndex at
       load, and VerifyIndex at open. Each is len(objects)+len(entries).
     - Store.ReadDir: per name visited, in place of readDirVisits.
   - Then drop the two private counters (planVisits, readDirVisits) in favour
     of workstats.
   - TestPlanPassesCountVisited must be rewritten: admitPlan on a fresh plan
     now visits 0. That counts as an edit of a pinning test, so it needs a
     note at the merge.
2. TestPlanWorkBoundedByCatalogSize and TestReadDirPageWorkBoundedByDirectorySize
   only check large <= small. If the counters stopped counting (all 0), both
   would pass. Add a lower bound (small > 0 for every command) so the test cannot
   pass on a dead counter.
3. M10 survived. No test pins STATFS ObjectsFree with Retired > 0. Statfs now
   reads totals.Objects + totals.Retired. A test with a retired object would
   pin it.
4. Stale handling. A Stale from a lazy read (the store moved during a plan) is
   wrapped in sourceError, so it blocks the service (operation-failed-preserve-state).
   It never becomes a budget decision, because Totals and every read share one
   position under the store lock.
   - It is unreachable today: plans and commits are serialized on the
     service's queue, and reserve() does not advance the store.
   - Only the storage level tests it (TestLazyReadsRefuseAnAdvancedCatalog).
     No service-level test pins "Stale during a plan -> Blocked, not a decision".
   - Watch f55: it adds a background prefix check (startPrefixCheck). If
     anything there ever advances the applied store off the queue, this becomes
     a service block.
5. The open-time check runs right after loadImage has rebuilt the index from
   the maps. It therefore catches drift only in advanceIndex during journal
   replay, plus the export comparison. That is the intended scope, but the doc
   table's "full recount against the running totals" overstates what open catches
   for a checkpoint-only open.
6. docs/Performance.md claims Export has left "the planning paths of every
   command executed by the service". That is true for planning. Still, reap()
   (internal/fsservice/lifetimes.go:57) does a full Export after every Unlink,
   Rmdir and Rename when Reclamation is configured. The doc lists only the
   apply/advance.go export as remaining; name reap's export too.
7. docs/Performance.md grows to 169 lines on the branch, and about 240 after the
   merge with main's i55 text. Main's AGENTS.md (r55/s55) requires a summary
   block for a changed doc over 150 lines; it has none. The branch's own
   AGENTS.md predates the rule, so add the block at merge.
8. Functions: every new function is under 50 lines. checkPermissions grows from
   about 45 to 52 lines. The long ones (prepareMutation, executePlanned,
   planControlled, Apply, ...) were already long at the base.
9. Store.Apply still copies the whole catalog per apply (copyCatalog), so create
   cost in a large directory still grows (NFS2's 290 creates). The commit's
   Gaps section says so; it is S3/S4 scope.
10. Overlaps:
    - f55 (claude/commit-cost-journal-history-r16bgk) touches
      internal/fsservice/service.go (New: the l55 hunk is at the open-time
      admitPlan, f55's after s.writer; likely auto-merges) and
      docs/Performance.md (both add sections: textual conflict).
    - f55 avoids plan.go, mutation.go, execute.go and storage/.
    - No g55 (S3) branch exists on origin, so its overlap cannot be listed. By
      design S3 touches the post-commit export (apply/advance.go) and storage
      image/catalog code: expect conflicts in internal/storage/catalog.go,
      image.go and index.go.
11. The frozen controlled and logical paths still plan over images
    (imageSource). Their tests pass unchanged, and Statfs keeps the wrapping
    uint64 sum (Bytes.Lo).
    - "Byte-identical" is shown only indirectly: the old newPlan code is gone.
      TestStorePlanMatchesFullImagePlan compares the new image plan with the
      new store plan. formerAdmitPlan reconstructs only the budget arithmetic.
    - imageSource.names returns names in image order, not sorted. empty() does
      not depend on the order, so this is fine.

Verdict: BLOCKED
```

## Observer questions, answered

- **Totals and name order equal a full recount after every command kind,
  failure and restart?**
  - By construction, mostly. Apply calls advanceIndex only after every fallible
    step, then installs next's maps, and every wholesale load rebuilds the index.
  - Tested only in part: the storage fixture checks every storage apply, and
    there is one restart. The random-sequence property test is missing:
    BLOCKING.
- **Stale race tested? Can Stale become a wrong budget decision?** Storage-level
  test only. It cannot become a decision: it blocks the service. See
  NON-BLOCKING 4.
- **Open-time mismatch refuses with IO, tested?** Yes:
  - TestVerifyIndexRefusesMismatch: 8 corruptions; the store closes.
  - TestRestartRecountsCatalogTotals: an injected recount mismatch makes New
    fail with IO.
- **google/btree direct:** fine. It was already in go.sum and in the build via
  etcd, and `go mod tidy -diff` is clean.
- **Frozen paths byte-identical:** their tests pass unchanged. See
  NON-BLOCKING 11.
- **Red-first tests:** present, and both named in the commit message
  (TestPlanWorkBoundedByCatalogSize, TestReadDirPageWorkBoundedByDirectorySize).
  Weakness: NON-BLOCKING 2.
- **i55 trial merge:** see Checks. The counters the plan path must call are in
  NON-BLOCKING 1.
- **f55/g55 overlaps:** NON-BLOCKING 10.

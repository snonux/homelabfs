# Review round 1 for task m55 (S4a part 2, A3 to A7)

Reviewer card round 1, task m55 = s4a2-review-1 of the recovery split.
Branch `claude/worker-card-task-8ch9ym` at `d83d27e`. Merge base with
`origin/main` is `2a5d6b6`. Reviewed in a cloud container (`uname -n`: `vm`),
2026-12-17. There is no `ask` CLI and no `crap-check.sh` in the cloud, so
neither was run (not a blocker).

```text
Review round 1 for task m55
Checks run:
- go build ./... ; go vet ./... : ok. gofmt -l on changed files: clean.
- Lost tests (Test/Fuzz/Benchmark/Example names, merge base 2a5d6b6 vs
  branch): none missing; 8 added.
- go test -count=1 -race on the 52 packages that are changed or import a
  changed package (go list -deps -test), less the 5 frozen 9p packages
  and simtest, so 46 packages:
  all ok, NO data race anywhere. fsservice FAILS: see B1. Under -race,
  TestManyRestartsManyFiles alone took 743 s and the first fsservice run hit
  the default 10 min timeout (see NON-BLOCKING).
- Without -race (frozen 9p packages and simtest): controlledruntime,
  controlledvalidation, guestbridge, runtimeprep, viewcontrol and
  replication/simtest ok. controlledruntime and simtest needed -timeout 45m under the
  reviewer's load.
- fsservice, full package, 5 runs each, both trees under the same load:
  main 5/5 ok; branch 1/5 ok (B1).
- Stress of the commit-tail tests (6 parallel runs x10 of
  CommitTailAppendAndSync|CommitTailDamageFound, 120 iterations):
  2a5d6b6 0, A3 8ecae23 0, A4 30ca310 0, A5 2875745 0,
  A6 b8d320f 10, HEAD 10, HEAD without s.startPass() 0,
  HEAD with the pass goroutine reduced to <-ctx.Done() 9,
  main plus one idle goroutine in New 6 (B1).
- Mutants, applied by the reviewer one at a time:
  KILLED: M3b publishCut other-bytes case disabled; M4 Export moved after
  EffectsDurable; M6 r.used not advanced (all three from the A1+A2
  review, now killed); overlay objects leaked into the catalog on a
  validateTouched refusal; overlay pins and names leaked on a
  validatePrimitive refusal; validateTouched without the old references'
  names; view.liveChildren not skipping changed keys; merge not deleting
  a reclaimed orphan; merge not recording objectPins; mutationTier always
  growing; mutationTier always freeing; reap with no candidates after
  unlink; discover not filling s.releases; pass interval not passed by
  openLocal; passFailed without stop reason; New without startPass.
  SURVIVED: pinRoom removed from newLifetime (B2); startFrames/startBytes
  margin of the service tier set to 0 (NON-BLOCKING); validateTouched
  without objects[k.parent] (equivalent: installEntries refuses a name
  edit whose parent is not in op.Objects); Pin() result masked with
  Active in apply.operation (equivalent: the next line refuses !Active).
- Reviewer tests (not committed; scratch only):
  lookups alone with Limits.Pins=4 -> [OK OK OK OK NO_SPACE NO_SPACE]
  on the branch, all OK with newLifetime's pinRoom removed;
  worst case per journal budget: fill to growing refusal, exhaust the
  freeing reserve, then six close+reopen+read-back cycles: every
  reopen ok; journal-frames read-back gets NO_SPACE from reopen 3 on (B3).
- Trial merge of origin/main (855, 565, 3f20c935): conflicts in
  internal/daemoncli/{behavior_test.go, config.go, lifecycle.go}.
  Resolved locally, it builds; storage, apply, nfsfront, nfsbudget and
  cmd pass, and fsservice passes 3 of 5 runs (B1). daemoncli fails
  TestNFSKeysAbsentChangeNothing (the pinned key list now ends in
  pass_period_ms); see NON-BLOCKING for the merger.
- Docs: check_readme_size, check_doc_size (138 live docs), doc_index
  check, check_links on the 7 changed docs: all OK.
- Red first: present on A3, A4, A5, A6 and the mutant commit.
- Functions over 50 lines (new or grown): see NON-BLOCKING.

BLOCKING:
B1. internal/fsservice/background_pass.go:31 with commit_tail.go:378
    (checkSegment), internal/fsservice/service.go:121. Since A6 the
    fsservice suite fails intermittently under load. The service blocks a
    healthy volume with WaitReason journal-prefix-check-failed, cause
    "verified journal prefix changed: .../00000000000000000001-open.hfj
    missing", and the next write gets UNAVAILABLE ("op 6: UNAVAILABLE" in
    TestCommitTailAppendAndSyncErrorsFailClosed, TestCommitTailDamageFound,
    TestPrefixCheckIdleAndUnderLoad, TestPrefixCheckUnderSteadyLoad and
    TestCommitTailCrashBetweenStages). Bisected to b8d320f; 0/120 without
    s.startPass(). The cause is not the pass itself: a goroutine that only
    waits on ctx fails too (9/120), and main with one idle goroutine added
    fails 6/120. So it is a latent race in f55's prefix check (a SEAL
    rename of the open segment while the tail cursor still holds the old
    name) that A6's extra goroutine exposes. In the daemon the same false
    block stops a healthy volume until restart. See it:
      go test -c -o /tmp/f.test ./internal/fsservice; cd internal/fsservice
      for j in 1 2 3 4 5 6; do /tmp/f.test -test.run \
        'CommitTailAppendAndSync|CommitTailDamageFound' -test.count=10 & done; wait
    Fix: close the rename window in checkSegment (for example, retry after
    the tail has caught up instead of failing on attempt 1), with a test
    that forces a seal rename between the snapshot and the read. Do not
    weaken the tests. It must pass the stress loop above.
B2. internal/fsservice/execute.go:310 (pinRoom in newLifetime). The plan's
    acceptance 12 pins case (Storage-core-S4-plan.md 4.3: "many lookups
    and opens across serving generations until active pins reach
    Limits.Pins") is not tested on that path. The pins case reaches the
    limit only through Create (mutation.go:33). Removing the newLifetime
    check passes every branch test, and lookups then run past Limits.Pins.
    The code is right: the reviewer's lookup test gets NO_SPACE at the
    5th held lookup with Pins=4. Fix: add such a test (lookups and opens,
    no creates, held until NO_SPACE, then reopen and read back) so that
    the mutant dies.
B3. docs/spec/Durability.md, "Known limits of storage step S4a", journal
    reserves bullet: "A full volume therefore still serves reads, deletes
    and a restart". That is true for a restart (always reopens, checked
    with 6 reopens per journal budget), but reads end once the
    service share is used. Every serving generation journals a new pin
    and a release per file it reads, and nothing trims before S6. In the
    journal-frames case (MaxFrames 200), after the freeing reserve is used
    the read-back of the 3rd and later reopens gets NO_SPACE on open. Fix
    the text, for example: "still reopens; reads continue until the
    service share (pins and releases of every later generation) is used,
    then a lookup or open gets NO_SPACE". It is a safety spec, so the
    summary block must agree with the text.

NON-BLOCKING:
- A3 refusal paths: verified. After a refused effect the catalog maps
  match the pre-state exactly (TestApplyLocalMatchesFull's differential),
  and VerifyIndex checks totals (receipts included), name order, opids,
  orphans and objectPins against a full recount; position and receipts are
  written only in merge. The leak mutants die. The merge is atomic for
  readers: Apply holds s.mu from stage to merge, and Export, Read, Totals,
  Pin, PinsOf and Orphans take s.mu. Two limits remain: the oracle shares
  install and validatePrimitive with Apply, so only validateTouched is
  differential (install refusals are caught by "invalid variant
  accepted"); and the required-branch list covers 17 of 35 variants.
- A5: a service frame (pin, release, reclaim) can be refused at the limit
  (NO_SPACE before any append, under sourceCut, so nothing is
  half-written). A refused release leaves the pin active and a refused
  reclaim leaves the orphan, and the volume reopens. Writer.Close does
  not seal, so a clean stop leaves the journal as a kill after the last
  fsync would. The kill subtests still cover only the fill phase, not a
  kill after the freeing or service tiers are used, and the start margin
  (startFrames/startBytes) has no test (its mutant survives).
- A4: no orphan is lost (it stays in the orphan index) or freed twice
  (Stat NotFound skips it, and Apply refuses a second reclaim). One
  behaviour change: an orphan whose reclaim was Busy/WouldBlock, or one
  left by an earlier generation, is no longer retried by the next
  unrelated unlink or release. It waits for an explicit Reap (sweep), and
  nothing issues one outside tests. No production ReclamationPolicy
  exists, so this is test wiring today; worth one line in the plan.
- A6: the first pass runs one period after the start (default 24 h), so
  a daemon restarted more often than daily never runs a pass. RunPass
  returns on any error other than ErrBlocked (a persistent read error),
  and the goroutine then ends without a status change other than
  Overdue. The pass is on by default (P10 records the observer's
  decision against Direction item 4).
- A7: no default restart path calls Export (New uses storePlan and
  VerifyIndex); only SuspendRestart, Capture and the frozen controlled
  paths do.
- Merge with main: place `fc.Pass.Interval = ...` in openLocalWith,
  after `fc, err := config(v)`, not in openLocalMode's closure, or
  nfs-serve ignores pass_period_ms. Add "pass_period_ms" to the key list
  in TestNFSKeysAbsentChangeNothing. behavior_test.go: take main's
  version (same intent).
- Under -race, TestManyRestartsManyFiles (800 x 5) alone takes 743 s
  under the reviewer's load, and `go test -race ./internal/fsservice`
  with the default timeout timed out. Consider a smaller size under
  -race or -short in the race check.
- Functions over 50 lines, new or grown: storage merge 53,
  validateTouched 64, checkDirectory 51; fsservice discover 55 -> 72,
  journalProtected 70 -> 80, mutate 64 -> 75. validatePrimitive shrank
  from 150 to 69 and the old installCatalog and validateCatalog are gone.
- Doc sizes: within limits (Storage-core.md 1415 lines and 104,597 bytes,
  smaller than its listed entry; S4 plan 581 lines and 41,215 bytes).
- No v1/E2 golden or format changed; Takeover.md and takeover code not
  touched; scope stays within the S4a plan.

Verdict: BLOCKED
```

# Review round 2 for task m55 (blocking fixes only)

Branch `claude/worker-card-task-8ch9ym` at `1a2cc70`: B1 = `aa9eb18`,
B2 = `feb5274`, B3 = `e0947e5`, plus merges of origin/main (`a1b2029`,
`1a2cc70`; merge base now `609cd25`). Cloud container, `uname -n`: `vm`,
2026-12-18. B1 gets its own verdict so that it can merge alone.

```text
Review round 2 for task m55
Checks run:
- go build ./... ; go vet ./... : ok. gofmt on changed files: clean.
- go test -count=1 -race -timeout 60m on the 46 packages that are changed
  (apply, daemoncli, fsservice, journal/segment, nfsfront, storage) or import
  one (go list -deps -test), less the frozen ones: all ok, no data race
  (fsservice 694 s, so it still needs more than the default 10 min).
- Without -race: controlledruntime, controlledvalidation, guestbridge,
  runtimeprep, viewcontrol, replication/simtest: all ok.
- Stress loop (6 parallel runs x20 of CommitTailAppendAndSync|
  CommitTailDamageFound|PrefixCheckIdleAndUnderLoad, 360 iterations):
  branch 1a2cc70: 0 failures; origin/main 8156e3f + aa9eb18 cherry-picked
  (clean, builds): 0 failures. Round 1: 10 of 120 on the old head.
- B1 red check: aa9eb18 with the RLock/RUnlock removed fails
  TestPrefixCheckWaitsForSealRename ("...-open.hfj missing").
- B1 a missing segment still blocks: the reviewer's test (unlink the sealed
  first segment, then checkSegment) returns ErrPrefixChanged on both trees.
- B2 mutant (pinRoom removed from newLifetime): KILLED by
  TestPinsLimitThroughLookupsAndOpens ("held lookups [OK x8]: lookup 5 of
  8 ... want NO_SPACE past Limits.Pins=4").
- Lost tests vs merge base 609cd25: none. Five 765 tests (nfsfront
  final_config_test.go) are on main but not on the branch: 765 landed on main
  after 1a2cc70. A trial merge of current origin/main is clean; nfsfront,
  daemoncli and fsservice pass on it.
- The merges: pass_period_ms sits in openLocalWith (nfs-serve gets it) and
  is in TestNFSKeysAbsentChangeNothing's key list. Nothing they broke was
  found in the runs above.
- Docs: check_readme_size, check_doc_size (163 live docs), doc_index check,
  check_links on the changed docs: all OK.

B1 (aa9eb18, to merge alone):
  Code: correct, and I found no deadlock. Every append, rotation (seal
  rename), flush and cursor advance runs under sourceCut's write lock
  (journalProtected, flushSource, the controlled paths). checkSegment takes
  the read lock only after a file is missing. It holds no other lock at
  that point (it releases t.mu first), and it takes sourceCut and then t.mu,
  the same order as the commit path. Nothing that holds sourceCut waits
  for the prefix-check goroutine: Close stops the check before it takes
  sourceCut, and VerifyControlledSource uses TryRLock. A really missing
  file with an unchanged cursor name still fails closed.
  BLOCKING:
  B1-doc. docs/spec/Durability.md:250 ("Background check"): "It holds no
    lock that a commit needs." That is false after aa9eb18: on a missing
    file the check takes sourceCut's read lock, which a commit's Lock waits
    for, and the check itself waits for the commit in flight. The hold is
    short and rare, but this is the safety spec. Fix it in the same
    commit, for example: "It holds no lock that a commit needs, except that
    it decides a missing file under sourceCut's read lock, after any commit
    in flight (a SEAL rename), for the time of one cursor read." Check the
    summary block too (it has no claim about locks today).
  NON-BLOCKING: no branch test pins the "missing" refusal itself: a mutant
    that returns nil there passes every CommitTail and PrefixCheck test. The
    reviewer's TestReviewRemovedSegmentStillBlocks (unlink the sealed first
    segment, expect ErrPrefixChanged) would kill it. Worth adding with B1.
  Verdict B1: BLOCKED (one-sentence doc fix; the code is ready).

B2 (feb5274): fixed. Lookups and opens alone reach Limits.Pins and get
  NO_SPACE, a forget makes room, and a reopen with pins held reads back.
  The mutant dies.
B3 (e0947e5): fixed. The text (reopen always; deletes until the freeing
  share; reads until the service share, then NO_SPACE) matches the round 1
  measurements, and the summary block says the same ("a full volume always
  reopens; reads end with NO_SPACE once the journal's service share is
  used").

BLOCKING: B1-doc above (Durability.md:250).
NON-BLOCKING: the missing-segment test above; the fsservice -race run needs
  -timeout over 10 min (694 s); merge 765 from main before merging (clean).
Verdict: BLOCKED (only B1-doc; B2 and B3 PASS)
```

# Review round 3 for task m55

Branch `claude/worker-card-task-8ch9ym` at `57b2c25`; B1 is `aa9eb18` plus
`5f6aec4` (whose parent is `aa9eb18`). origin/main was `a8ff699`. Cloud
container, `uname -n`: `vm`, 2026-12-18.

```text
Review round 3 for task m55
Checks run:
(1) B1 alone: aa9eb18 + 5f6aec4 cherry-picked onto origin/main a8ff699:
  clean, builds, go vet fsservice ok.
  - go test -count=1 on fsservice and all 22 packages that import it
    (including the frozen 9p packages and simtest): all ok.
    fsservice -race: ok (102 s).
  - Stress loop (6 parallel runs x20 of CommitTailAppendAndSync|
    CommitTailDamageFound|PrefixCheckIdleAndUnderLoad, 360 iterations):
    0 failures.
  - The mutant that returns nil on "missing" is now KILLED by
    TestPrefixCheckRemovedSegmentStillBlocks (unlink the sealed first
    segment; the recheck must give ErrPrefixChanged).
  - Doc: Durability.md "Background check" now says "It holds no lock that
    a commit needs, except that it decides a missing file under
    sourceCut's read lock, after any commit in flight (a SEAL rename),
    for the time of one cursor read." That is true of the code: RLock only
    after ErrNotExist, released after one cursor read, no other lock
    held. The summary block makes no claim about locks.
(2) Head 57b2c25 (merges 765 and 465):
  - go build ./... ; go vet ./... : ok; gofmt on changed files: clean.
  - go test -count=1 -race -timeout 60m on 46 packages (changed packages
    apply, daemoncli, fsservice, journal/segment, nfsfront, storage plus all
    their importers, less the frozen ones): all ok, no data race (fsservice
    984 s under load).
  - Without -race: controlledruntime, controlledvalidation, guestbridge,
    runtimeprep, viewcontrol, replication/simtest: all ok.
  - Lost tests vs merge base ea02557: none. Eight 865 tests (nfs-serve
    fail-for-good, --refuse-all) are on main only: 865 landed after the
    head. A trial merge of current main into the head is clean (one
    auto-merge, Configuration.md); build, vet ok; daemoncli, nfsfront
    and cmd pass.
  - Docs: check_doc_size, doc_index check, check_readme_size, check_links
    on the changed docs: all OK.

BLOCKING: none
NON-BLOCKING:
  - fsservice under -race needs a timeout above the default 10 min
    (694 s in round 2, 984 s here under parallel load).
  - Merge 865 from main before or at the merge (clean in the trial).
  - The round 1 non-blocking items stand (start margin untested, kill only
    in the fill phase, A4 retry waits for an explicit Reap, A6 first pass
    after one period, long functions).

Verdict B1 (aa9eb18 + 5f6aec4, alone on main): PASS
Verdict S4a part 2 (whole branch at 57b2c25): PASS
```

Review round 1 for task 965
Reviewed: origin/claude/mutant-n2-n3-tests-0d9piv (9cf1db1) against origin/main
(04763d02, also the merge base). Host: vm (cloud). No `ask` CLI and no
crap-check script in the cloud: neither was run, and neither is a blocker.

Checks run:
- git diff origin/main...origin/claude/mutant-n2-n3-tests-0d9piv: 2 files,
  +122/-0. New internal/nfsfront/opencache_review_test.go (3 tests, 1
  helper) and a 5-line comment in internal/nfsfront/refs.go unlinked(). No
  code line changed, no test removed, no doc, golden, v1/E2 format or
  takeover file touched. Scope: test-only plus the N2 comment, as the
  task allows.
- go build ./... ; go vet ./internal/nfsfront ; gofmt -l internal/nfsfront: clean.
- Importers of nfsfront (go list -test -deps): cmd/hfs-controlled-runtime,
  cmd/hfs-nfs1-dev, cmd/hfs-retained9p-operator, cmd/hfs-runtime-prep,
  cmd/homelabfs, internal/controlledruntime, internal/daemoncli,
  internal/nfsfront, internal/retained9plab, internal/runtimeprep.
- go test -count=1 -race on them: nfsfront ok (130 s), daemoncli ok,
  retained9plab ok, runtimeprep ok, cmd/hfs-nfs1-dev ok, other cmd
  packages have no tests. controlledruntime under -race hit the 600 s
  test timeout. That run was my mistake: it is a frozen 9p package, which
  docs/Test-automation.md ("Frozen 9p packages") says to run without -race.
- go test -count=1 (no -race) on the frozen packages: controlledruntime ok
  (243 s), viewcontrol ok, guestbridge ok, runtimeprep ok,
  controlledvalidation ok.
- Mutants, each applied alone in a scratch worktree, then reverted
  (go test -run 'TestOpenCache|TestRefs' ./internal/nfsfront):
  - baseline: ok.
  - M1 opencache.go putOpen: drop `|| r.opens[key] != nil`: KILLED,
    TestOpenCacheDuplicatePutReleasesExtra "second put with the same key
    cached, extra handle not handed back false []".
  - M2 refs.go unlinked(): `!r.held && len(r.opens) == 0` -> `!r.held`:
    KILLED, TestRefsUnlinkedDropsCachedHandleWithoutLookup "cached handle of
    an unlinked object without lookup not released []".
  - M3 opencache.go putOpen: drop `|| o.epoch != t.epoch`: KILLED,
    TestOpenCachePutAfterEpochChange "handle of an earlier epoch cached
    false []".
  These match the commit's "Red first" annotation.
- Coverage of REVIEW-h55.md (origin/h55-review-1):
  - N1: two in-flight calls with the same key; the second putOpen returns
    own=true, and opens == releases after end + drain (Close). Covered.
  - N2: term kept, with a comment naming the guarded case. Checked against
    the code: named() only finds held entries, but expire() (idleLoop) or
    LRU eviction in keep() can drop that entry between learnName/named and
    unlinked(); begin + putOpen + end then leaves an entry with opens and
    no held reference (end() keeps it because len(r.opens) > 0). The
    comment is true. It now has a test (M2 dies). Covered.
  - N3: refTable unit test with setEpoch(2) between takeOpen and putOpen.
    Covered.
- Functions under 50 lines (longest test is about 38 lines); comments true.

BLOCKING: none

NON-BLOCKING:
- opencache_review_test.go:51: in N1, the test adds handle 8 to `released`
  itself after own=true, so the final "opens == releases" check partly
  restates the own check. With M1 the test fails at the own check first,
  so the leak the review describes (overwritten map entry whose list entry
  drain never releases) is not seen on its own. Optional: also check
  tab.opens.Len() == len of the refs' opens maps before drain. The mutant
  dies either way.
- N2 is shown only at refTable level, and only for inflight == 0. The
  race that makes the term reachable is not driven through the server.
  The worker lists this under Gaps. The inflight > 0 path (mark unlinked,
  then drop in end()) is not covered for an entry with no lookup reference.
- Not a defect of this task: controlledruntime under -race went past
  600 s here, so a combined -race run over every nfsfront importer needs
  the frozen-package exception to finish.

Verdict: PASS

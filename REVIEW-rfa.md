# Review round 1 for task rfa (fix-refuse-all-final)

Reviewer host: `vm` (cloud container), 2026-12-18.

Branch reviewed: `origin/fix-refuse-all-final` (a94ac6f), one commit on
`origin/main` (6395ef1, merge base). The branch path in the review card was
a local scratchpad file path, not a ref, so I reviewed the remote branch
`fix-refuse-all-final`, which matches the task name. The card's "task as given
to the worker" section was empty, and there is no `ask` CLI here, so I reviewed
against the goal stated in the commit message: make `nfs-serve --refuse-all`
start in a real binary and stop the regression from coming back.
`crap-check.sh` is not available in the cloud (exit 1: not run). Neither of
these counts as a blocker.

```text
Review round 1 for task rfa
Checks run:
  go build ./...                                             ok
  go vet ./internal/daemoncli ./cmd/homelabfs; gofmt -l      ok, clean
  go test -count=1 internal/daemoncli internal/nfsfront internal/retained9plab
    cmd/{homelabfs,hfs-controlled-runtime,hfs-retained9p-operator,hfs-runtime-prep}
    (daemoncli plus every package that imports it, from go list -test -deps)  ok
  go test -race -count=1 internal/daemoncli internal/retained9plab            ok
  frozen 9p packages, no -race: controlledruntime, viewcontrol, guestbridge,
    runtimeprep, controlledvalidation                                         ok
  ask info / crap-check.sh: not available in the cloud (not run)
  Mutants (internal/daemoncli/nfsserve.go, go test ./internal/daemoncli):
    M1 drop `FinalRefusal: refusedVolume{}` (the fix)   KILLED  TestNFSServeRefuseAll
       ("no ready line: ... front end without a final refusal reporter"),
       which reproduces the Red first claim
    M2 drop the fix and the guard (= main's behaviour)  SURVIVED  this confirms the
       commit's diagnosis: without the guard the bug cannot be seen in tests
    M3 drop the guard only (`if false`)                 SURVIVED  (see NON-BLOCKING 1)
    M4 normal path `FinalRefusal: nil`                  KILLED  TestNFSServeReadyDeclaresFailControls,
       TestNFSServeFailForGood, TestNFSServeHoldThenFail (through the new guard)
    M5 refusedVolume.FinalRefusal returns final=false   KILLED  TestNFSServeRefuseAll
BLOCKING: none
NON-BLOCKING:
  1. internal/daemoncli/nfsserve.go:276 - no test targets newNFSFront's nil check
     directly, so mutant M3 (guard removed) survives. If someone later deletes
     or bypasses the guard, the refuse-all regression is hidden from tests
     again, because nfsfront.New skips the check in test binaries
     (internal/nfsfront/nfs3.go:731). Suggestion: a three-line unit test,
     `newNFSFront(nfsfront.Config{Enabled: true, ...no FinalRefusal})` returns
     errNoFinalRefusal. Optionally also a test that no non-test code in
     daemoncli calls nfsfront.New except newNFSFront (today the only other
     production caller is cmd/hfs-nfs1-dev/main.go:123, which passes
     FinalRefusal).
  2. Commit message: "internal/daemoncli and cmd/homelabfs pass under -race".
     cmd/homelabfs has no test files, so that half of the claim is empty. True,
     but the wording overstates the coverage.
  3. Commit message: "The rehearsal rerun on the fixed binary: RESULT ALL STEPS
     PASS (W6.4 and W6.5 included, all 18 W8 workloads)." There is no evidence
     file in the change (docs/lab/results or similar), so this review cannot
     check the claim. If the rehearsal log is kept, cite or add it.
  4. internal/daemoncli/nfsserve.go:215-264 - runNFSRefuseAll is exactly 50
     lines, so not "under 50". This is pre-existing: the diff changes one line
     inside it and does not change its length.
  5. errNoFinalRefusal's text ("a blocked volume would answer JUKEBOX forever")
     does not quite fit the refuse-all path. There, failedForGood
     (internal/nfsfront/authority.go:207) finds the reporter through
     Service anyway, so the gated calls would not get JUKEBOX. The message is
     correct for the normal path. A cosmetic issue only.
Verdict: PASS
```

## Scope and rule checks

- Scope: one file, `internal/daemoncli/nfsserve.go` (+21/-3). It fixes the
  refuse-all front-end config and adds a nil guard in front of every nfs-serve
  front end. Everything is inside the task.
- Off by default / default path: no new wiring. `nfs-serve` and
  `--refuse-all` are explicit subcommands and flags. The normal path's config
  (`nfsFrontConfig`) is unchanged and already set FinalRefusal (task 765,
  pinned by TestNFSServeFrontEndSeesFinalRefusal). The new guard only refuses
  configs that `nfsfront.New` already refuses in a production binary, so a
  production binary behaves the same on the normal path.
- No tests lost: the diff touches no test file.
- Takeover.md / takeover code: not touched, so the Cache domain rule check
  does not apply.
- No v1/E2 golden or format changes.
- Claims checked against code: 765 made `nfsfront.New` require FinalRefusal
  outside tests (`internal/nfsfront/server.go:137`, `nfs3.go:731`
  `finalRefusalOptional = testing.Testing`). `refusedVolume` implements
  FinalRefusal (`nfsserve.go:206`). Before the fix, refuse-all did not set it.
  Red first was reproduced (M1 fails, M2 shows main's state passes). The new
  comments are true.
- Docs: none changed, so no index or size impact.

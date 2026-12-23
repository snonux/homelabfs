# Review of d55-remove-9p (95dec0f3)

> **What:** Independent review of the removal of the frozen 9p code: seven commits on
> `98e6a0f8`, tip `95dec0f3`. The decision to remove it was not reviewed.
> **When:** before merging d55, or when removing the leftover `controlled*` code.
> **Sections:** Verdict, Findings, 1 Mutations, 2 Changed live code, 3 Leftovers,
> 4 Lab drivers, 5 Code left behind, 6 Test lists, Limits.

## Verdict: PASS with conditions

No live behaviour lost its only assertion. The removed tests alone caught 4 of 41
mutations; three of those sit in code without a production caller, the fourth changes a
field that no live caller reads.

Conditions, both at the merge:

- **C1.** Set and push the tag `last-9p` on a commit that still has the code.
- **C2.** Resolve the three conflicts with `main` and rerun the documentation checks.

## Findings

| # | Weight | Finding | Reproduce |
|---|---|---|---|
| C1 | condition | README, Direction and about 50 other files send the reader to the tag `last-9p`. It does not exist on origin. Commit 1 of 7 says it is set at the merge. `98e6a0f8`, or `main` just before the merge, is a right target; the merge commit is not | `git ls-remote --tags origin` (empty); `git grep -c last-9p 95dec0f3` |
| C2 | condition | The merge with `main` (`f995d4ca`) conflicts in `README.md`, `docs/Index.md`, `tools/docs/doc_index.py`. The branch's README still says "NFS guest gate: not run yet"; main's text (gate passed) is right | `git merge-tree --write-tree --name-only 95dec0f3 f995d4ca` |
| F1 | minor, older than d55 | Three live properties have no assertion that my runs reached, before or after d55: `O_TRUNC` at open (m12), Sync's durability kind against the object kind (m05b), the authority check after an executed command (m18). m18 matters only for the distributed core: the local profile skips that check | section 1 |
| F2 | minor | Texts still call 9p and zq3 "frozen" instead of removed: `AGENTS.md:12` and `:63` and its zq3 lab-run line, `docs/Architecture.md:94`, headers of Canary-volumes, Deployment-tests, Lab-operations, Live-smoke-tests, Packaging-and-rollout, Security, Kernel-policy, Acceptance-profiles; comments in `apply/suspend_test.go:51`, `fsservice/trim.go:153`, `nfsbudget/budget.go:68` | `git grep -n frozen 95dec0f3 -- AGENTS.md docs internal` |
| F3 | minor | Open plans still ask for removed packages: `docs/design/Emergency-EW1b-plan.md:289` ("frozen 9p packages as separate commands"), `docs/design/Storage-core-S4-plan.md:287` and `:291`. `docs/spec/Replication-protocol-formation-recovery.md:208` cites a heading of Test-automation that is gone | `git grep -n "rozen 9p packages" 95dec0f3 -- docs` |
| F4 | minor | 241 new broken relative links in 100 Markdown files, nearly all history (`docs/lab`, results, status-log, Retained-9p specs). The live-docs check passes; the history notes name the tag, so C1 also decides whether these can be followed | run `tools/docs/check_links.py` over `git ls-files "*.md"` on both commits and compare |
| F5 | information | Newly without a production caller: see section 5. Safe to leave | `deadcode` on both commits |

## 1. Mutations

One break in live code at a time with `go test -overlay`, tree untouched, `-short`, no
race detector. "Head" is the remaining tests on `95dec0f3`. "Base" is the removed tests
on `98e6a0f8`, run for every head survivor: is the gap new?

**Killed on head: 20**

| Id | Broken property | Place | Killed by (examples) |
|---|---|---|---|
| m01 | no write through a read-only handle | fsservice/execute.go | TestUnixNamespaceAndHandleDenials |
| m02 | append writes at the end of file | fsservice/execute.go | TestAppendCausalObservation… (3) |
| m03 | journal flush before the acknowledgement | fsservice/service.go:641 | TestApplyAfterDurable… (20) |
| m04 | a handle serves only its own object | fsservice/execute.go | TestTruncateTimesRejectBeforeEffect |
| m06 | chmod only by the owner | fsservice/permissions.go | TestUnixMetadataPrivileges |
| m07 | chown only by root | fsservice/permissions.go | TestUnixMetadataPrivileges |
| m08 | setgid directory passes its group on | fsservice/mutation.go | TestUnixCreationInheritanceAndSpecialBits… (2) |
| m09 | logical quota | fsservice/mutation.go | TestD45Diagnostic… (6) |
| m10 | an open handle keeps an unlinked file | fsservice/lifetimes.go | TestUnlinkedLifetime…, TestLookupStillPins… (3) |
| m11 | process exit drops its POSIX locks | fsservice/locks.go | TestLockNegativeAdmissionAndSessionRetirement (2) |
| m14 | a write by another user clears setuid | fsservice/mutation.go | TestCreationGroupsSetIDAndCombinedSetattr (2) |
| m15 | delegated write stays below its bound | fsservice/logical.go:140 | TestDelegatedWriteCapturedEnd |
| m19 | a failed operation stops serving | fsservice/service.go | 17 tests |
| s01 | reserve for the release of every pin | storage/source_size.go | TestSourceSizeReservesEveryActivePinsRelease |
| s03 | observable catalog keeps the entries | storage/observable.go | TestObservableCatalogDropsOnlyLifetimeState |
| d01 | controlled open forces controlled views | daemoncli/lifecycle.go | TestOpenControlledRealVolumeLifecycle |
| d03 | one daemon per volume (exclusive lock) | daemoncli/lifecycle.go | TestReplayExclusiveWriterKeepsIdentities |
| ad01 | admin peer has the kernel's UID | admin/peer_linux.go | TestBackupReleaseServed… (50) |
| j01 | the seal's digest is compared at recovery | journal/segment/recovery.go | TestClosedTruncationsAndSealIntegrity |
| j02 | flush really syncs the file | journal/segment/writer.go | TestCrashAtEveryWriterFailpoint (4) |

**Survived on head: 21**

| Id | Broken property (place) | Removed tests on base | Meaning |
|---|---|---|---|
| m13b | READDIR returns the directory's attributes (fsservice/observation.go:84) | **killed**: TestReaddirPageCarriesDirectoryAttributes | lost, harmless: only the 9p guest needed it. nfsfront, fuseadapter and the sequencer read the revision and entries, never `Attr` |
| c06 | controlled dispatch needs an admission (service.go:193) | **killed**: TestBelowFloorSourcesRefusalIsTerminal | lost, no production caller; still refuses in `evaluate` and `checkProtect` |
| c08 | append bound of a controlled plan (controlled.go) | **killed**: TestAppendBoundUsesRealSerializedSize | lost, no production caller |
| ad02 | wrapper `PeerCredentials` (admin/peer.go:13) | **killed**: TestLifecycleEndpointRealC9RestartAndEvidence… (9) | lost, no production caller; what it wraps is held by ad01 |
| m05b | Sync kind fits the object (execute.go:184) | survived | older gap, live |
| m12 | `O_TRUNC` at open truncates (execute.go:159) | survived | older gap, live through native FUSE; nfsfront never opens with it |
| m18 | authority check after execution (service.go:364) | survived | older gap, distributed path only |
| m16, m17b | policy and generation of a delegation (logical.go:365, :377) | survived | older gap, no production caller |
| c01b, c02b, c03 | recovery needs evidence, compares the mutation; stale plan (controlled.go) | survived | older gap, no production caller |
| c04, c05b | suspend refuses live handles; reopen compares the inventory (controlled_restart.go) | survived | as above |
| c07, c09 | unadmitted cut; read-only handle in a cut | survived | as above |
| s02 | observable catalog drops retired objects (storage/observable.go) | survived | as above |
| a01, a02b | restart compares history and payload (apply/restart.go:112) | survived | as above |
| d02, d04 | owner and handoff paths are apart; no test hooks (daemoncli/controlled.go:69, :33) | survived | as above |

m05, m13, m17, c01, c02, c05 and a02 of the first round did not compile or had no effect;
they are replaced by the "b" forms and not counted.

**To repeat one:** write a changed copy of the file, map it in
`{"Replace": {"<absolute path>": "<copy>"}}`, run
`go test -short -overlay o.json ./internal/<package>`. The exact changes for the live gaps
and the lost assertions:

| Id | Old | New |
|---|---|---|
| m05b | `if (c.Durability == fsapi.DirectoryDurability) != (o.Attr.Kind == fsapi.Directory) {` | `if _ = o; false {` |
| m12 | `if c.Flags.Truncate {` (execute.go) | `if false {` |
| m13b | `result.Attr = &o.Attr` (after the READDIR comment) | line removed |
| m18 | `if err = s.check(ctx); err != nil {` before `"authority-check-failed"` | `if false {` |
| c06 | `if admission == nil {` (service.go) | `if false {` |
| c08 | `if command.Offset >= *maxEnd {` (controlled.go) | `if false {` |
| ad02 | `return credentials(c)` | `p, err := credentials(c); p.UID++; return p, err` |

## 2. Changed live code: neutral

| File | Change | Judgement |
|---|---|---|
| internal/nfsbudget/budget.go | comment only | neutral |
| internal/fuseadapter | five source files deleted whole, no line changed in a kept source file | neutral |
| tools/lab/native-test-guard.py | text, and the fallback import looks in its own directory; `runner_process.py` moved there byte for byte | neutral; when staged on a host both files go together, as before |
| tools/quickset.py | two removed packages leave the slow list | neutral |
| tools/docs/doc_index.py, split_doc.py | entries of removed files | neutral; `doc_index.py check` passes |

Reproduce: `git diff 98e6a0f8 95dec0f3 -- <file>`.

## 3. Leftovers

- **Configuration:** no key was removed and none is left without effect. An unknown key is
  refused. A config with `"retained_9p": true` gives rc 1 and
  `homelabfs: configuration: unknown JSON key "retained_9p"; field names are case-sensitive`.
- **Commands:** `homelabfs controlled-runtime` gives `unknown command`, rc 1.
- **Clean:** `go vet ./...`, `go mod tidy -diff`, CI workflows, `deploy/`, `tools/ci`,
  magefile. No build tag, unit or rc file, admin endpoint or metric left.
- `.gitleaksignore` still lists removed files. Right: it is bound to old commits, which the
  history scan reads.
- Docs: F2, F3, F4.

## 4. Lab drivers: untouched and whole

- guestgate, nfs7-*, fence-*, power-cut-*, guest-vm-*, vms.sh and rocky-iormesh-check.sh:
  none sources, calls or hashes a removed file. I read all 128 kept tools. Name matches are
  f3's own `/zroot/bhyve/rocky/rocky.conf` and `nfs7_fixtures.py`.
- Plans and pin lists on `main` (2,320 files, with the power-cut window of 2026-12-23,
  whose cut rounds are still open): **no plan of an open run names a removed file.**
- Removed files are pinned in closed 9p plans only: zq3 r3 to r40 (superseded), and d45
  (`docs/lab/results/20261217-d45-recall-timing-filled-plan/pins.json`, 14 files), which ran
  and was closed on 2026-12-17. They can be repeated only from the tag (C1).
- `tools/lab/native-txn-plan.md` (not run) uses `native-test-guard.py`, which stays. Its
  line 18 still waits for the zq3 gate, which will never pass: an older leftover.
- Ran: test_native_test_guard (14), test_runner_process (4), test_rocky_iormesh_check
  (17, 1 skipped), all OK.

## 5. Code left behind: safe

`RequireControlledViews` is set only by `daemoncli.OpenControlled`, which has no production
caller. While it is false every hook in the write path is skipped; if it were true without an
admission, each command is refused (`Unavailable`), so it fails closed.

- **fsservice `controlled*`:** delete `controlled*.go`, the `RequireControlledViews`
  branches, `cmd.controlled` and `activePermit` in service.go, with
  `apply.SuspendRestart`/`Reopen`, the refusal in trim.go, `storage/observable.go` and their
  tests, but keep the `journal_index` tests that only use a controlled cut as a probe.
- **`daemoncli/controlled.go`:** delete it with the `controlled` parameter of
  `openLocalMode` and its tests, after moving the check of the exclusive lock (d03) out of
  TestOpenControlledRealVolumeLifecycle.
- **`admin.PeerCredentials`:** delete the one-line exported wrapper in peer.go; `credentials`
  stays, the live admin server uses it.
- Also without a caller: `LogicalPlanner.PlanDelegatedWrite` and `DelegatedGeneration`. Decide
  with the distributed core whether they are wanted.

## 6. Test lists

**[REVIEW-d55-tests.txt](REVIEW-d55-tests.txt) names each removed test in a directory that
stays.** I count 2,181 removed tests; the author says 2,256. Mine counts a name once per
directory and only in files named as tests, so the difference is one of counting.

**Whole directories, 1,651:** controlledruntime 184, controlledvalidation 137, guestbridge
152, guestviewmodel 2, retained9plab 3, runtimeprep 26, viewcontrol 274,
tools/integration/artifacts 66, linux9p 68 + 34 + 2, tools/lab/directlaunch 26,
tools/lab/retained9p 677.

**Changed in a directory that stays:**

| Test | Reason |
|---|---|
| csihost TestWhichCommandsLinkTheHostSide | three removed commands leave its list |
| storage TestSnapshotBytesMatchesCanonicalEncodingAtExactBoundary | stronger: now tries every smaller limit |
| fsservice d45 budget helper | reads its input from a new path; file moved byte for byte |

**Added:** daemoncli TestCLINodeInitOutputConfiguresVolumeInit; test_runner_process.py (4).

**Removed in fuseadapter, 5:** TestPrivateControlCallbacksIdentityVisibilityAndPositionalReceipt,
TestShellSwitchRequiresFundedSameNativePredecessor, TestUnboundShellRefusesPrivateWorkloadAndReadiness,
TestShellAtomicBindingDispatchAndNoRebind, TestNativeRequestObservationIsExactAndPrivate.
Reason: guestbridge.go, shell*.go and native_request.go are gone.

**Removed in tools/lab, 525,** each with the tool it tested:

| Test file(s) | Tests | Removed tool |
|---|---|---|
| test_build_fdescfs_window_artifacts, test_fdescfs_window, _plan | 14, 28, 16 | build-fdescfs-window-artifacts.sh, fdescfs-window.py, fdescfs-window-plan.py |
| test_check_lock_report, test_check_lock_stream | 26, 22 | check-lock-report.py |
| test_guest_lock_probe, _faults, _report, _sheet | 24, 35, 37, 22 | guest-lock-probe.py |
| test_csh_lint | 14 | f3-csh-lint.py |
| test_evidence_archive | 15 | archive-check.py |
| test_fill_delta, test_fill_helper_pins | 27, 41 | fill-delta.py, fill-helper-pins.py |
| test_guard_budget, test_p10_dryrun | 45, 23 | guard-budget.py, p10-dryrun.py |
| test_guest_tick_rate | 8 | guest-tick-rate.sh |
| test_native_test_drive | 8 | native-test-drive.py; its GuardTests moved unchanged to test_native_test_guard.py |
| test_runtime_guard, test_runtime_volume_init | 32, 8 | runtime-guard.py, runtime-volume-init.py |
| test_sheet_pass, _lines, _step8 | 19, 45, 16 | sheet-pass.py |

## Limits

- Ten slow fsservice tests (history limits, restarts, full volume, blocked stop) were left out
  of the survivor runs; each needs over 40 s. They could kill a survivor on head, which would
  only narrow F1.
- FUSE kernel tests that need `HOMELABFS_FUSE_INTEGRATION=1` were not run; they are the likely
  place for an `O_TRUNC` assertion, but I found none in their sources.
- "Survived" on base covers the removed packages that import the broken code, for some
  mutations by a `-run` selection, not all 1,651 tests.
- No lab host, no race suite, and the author's runs were not repeated.

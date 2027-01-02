# HomelabFS handoff, 27 December 2026

> **Summary (not normative; the text below decides).** What: the state of the code at the
> handoff to the cloud, and the suite runs since then. When: before looking for the cause of
> a red test, or for work on an old branch. Sections: start here, suite runs since the handoff,
> merges since the last green suite, failures and gaps, unmerged origin work, superseded branches.

The code on main is `97f4a3a4e174a6e6368cbb1b53cb648eb4175642`.
The commit adding this note changes documentation and its index only.
The last complete green suite was **43ebcad4**, finished at 11:35 Sofia time today.
It passed the Go race suite, 3,087 lab tool tests and the namespace mount checks.
The EC2 builder and its disk are gone. Its old start and test scripts no longer work.

## Start here

Read [AGENTS.md](../AGENTS.md) and [the M1 plan](design/Core-client-io.md#m1-for-one-disposable-volume).
Use disposable data only. Keep the distributed path off by default. Keep off f0 through f3.
Leave the 24-hour canary until the end. No production migration or NFS retirement is authorized.

**Since the handoff:** M1 is reached, on one Linux host and in three FreeBSD VMs; what is
open is in [TODO.md](../TODO.md) under `9d5`. The rest of this page is the state at the handoff.

**Race run of `internal/normalnode` and `internal/daemoncli` only**, 2 January, on the one commit `58d2b3a36`, main
after PR 225 (4 CPUs, two machines, `HFS_CL5_LONG=1 HFS_ALL_KILLS=1`): of 4,628 tests 4,486 passed, 110 were skipped
and 32 were red. None showed a lost write or a wrong answer. The product was at fault three times:
- Clients were told NO_SPACE while C came back, because A took a partner that checked a new start for more than a minute
  for one that does not answer (`TestMountsAtAAndBGoOnWithoutC`, `TestClientsGoOnBesideTransactions`; PR 241).
- The plan of a takeover beside a trim: `TestTheDaemonsTrimBelowTheirStarts` (PR 232).
- A node without replication that asks for its checkpoints stopped with a nil pointer, since PR 218
  (`TestCheckpointsAreOffByDefault`); no daemon asks that.

The other red tests had faults of their own. All are repaired, in the pull request of this record where none is named:
- Limits too short for the race detector on a loaded machine: the plans of takeovers, `TestReviewTxBrim`, `TestReviewTxLedger`,
  `TestReviewCb5FullViewBehindAnAbortedSet`, `TestARollbackByItsCommands`, `TestReviewReturnWhenFull`,
  `TestReviewSecondDiskWithSessionsThatEnd`, `TestEtcdGateReservationMeanwhile`, `TestTransactionsGoOnWithoutC`,
  `TestTransactionsGoOnOverAgreedStarts` (PR 233), `TestAColdStartBehindARollback` and
  `TestReviewCb5SetAtASuccessorBeforeItsFirstWrite` (PR 240).
  The case `long` of `TestTransactionsGoOnWithoutC` takes 5 minutes without the race detector and over 50 with it, as
  each change in a full view waits for a start: run it alone, not beside its other cases (the limit of a run is 110 minutes).
- A snapshot set with transactions waits until each node has the start at its last slot. A node that was far behind
  needed more than the 30 s that a request can name at most, and the set ended whole, as INCOMPLETE (`cut-timeout`).
  `TestRvTxnASecondRollback` and `TestRvTxnSetsUnderLoad` ask for another set now, as an operator does.
- Tests that a later merge had made wrong: lists that became slices in PR 202 (`TestProofCheckpointsBehindATakeover`,
  `TestProofTheFirstSequencerLeadsAgain`, `TestProofASecondTakeover`), settings that are refused since PR 210 (two
  `TestReviewLineage...`), `TestReviewNamelessAnotherIDIsDenied`, `TestNoNewLaunchOfTheLostNodeJoinsBehindThePromise`.
- Tests that looked at the wrong moment or place: `TestAnEndThatACopyHasIsNoCut`, `TestReviewA2ForgetBehindTheAnswer`,
  `TestW1TheReplyBesideAStop`, `TestReviewA1ToldIsWhatTheSuccessorHas` and
  `TestWhatACallInDoubtIsToldBehindATakeoverWithTransactions` (PR 230).
- Races of the tests themselves: `TestReleasesAmongCheckpoints`, `TestAReleaseThatEndsSessionsIsLeftOut`.
  `TestReview2ListenerFailsWhileServing` stood still for 65 minutes: it put a second end where there is room for one.

The runs before it: `7cfdb707b` (after PR 189) had 20 red tests of 4,433, none through a fault of the product, though one led to a
shorter pause of a trim (PR 211, 213, 216, 217, 222 and 225). `44136171c` (after PR 174) had 5 red tests of 4,349, one of them because C caught up in steps that
took needlessly long (PR 180, 181 and 182). `987329680` (after PR 150) had 18 red tests of 4,238, none through a fault of the product (PR 160,
163, 165, 166, 170, 171 and 172). `1f64d883e` (after PR 127) had 21 of 4,023, none through a fault of the product, though one
was found beside them (PR 140). `858a9545d` (after PR 107) had 22 of 3,801, one through a fault of the product (PR 122).
All are repaired.

The other packages: "Suite runs since the handoff" below.

M1 is incomplete. No three normal programs have served a distributed NFS client yet.
A is the sequencer. Route both endpoints' writes to C before admission, since
A would need B to commit an owner-origin write. Stopping B must leave A and C usable.
The first target is a clean empty volume, one uncached client and no rejoin.
The proposed `all_origin_nfs_lab` option has no parser or daemon caller.
Finish the A-side exchange, connect both listeners to the common gate at C,
check all three first lifetimes and real startup promises, and test shutdown.
Review the carrier, listener and driver before use. Then prove both directions
before and after a clean B stop, first on Linux, then on three disposable VMs.

## Suite runs since the handoff

**2 January, `58d2b3a36`** (after PR 225), with the race detector and the same settings as below: all 133 Go packages
with tests other than `internal/normalnode` and `internal/daemoncli`: 7,684 tests passed, 78 were skipped, four were red.
One showed a gap of the product: the version gate did not know a mark of PR 209 (`TestEveryMarkIsKnown`, PR 227). The
others were limits of tests: `TestALookThatHangsIsAWaitAndHasNoSecondBesideIt`, `TestARefusalOverASlowCarrier` (PR 233)
and `TestKnock` (PR 237). The 70 mount tests: green. The 28 modules of the tools' tests: 1,051 tests, one red, a limit (PR 237).

**1 January, `7cfdb707b`** (after PR 189), with the race detector and the same settings as below: all 132 Go packages
with tests other than `internal/normalnode` and `internal/daemoncli`: 7,581 tests passed, 78 were skipped, one was red:
`TestFreeBSDPackageInventory` of the root package, whose list of the package's files lacked one that PR 175 had added
(PR 217). The mount tests and eight modules of the tools' tests that the changes can affect: all green.

**1 January, `44136171c`** (after PR 174), with the race detector and the same settings as below: all 130 Go packages
with tests other than `internal/normalnode` and `internal/daemoncli`: 7,481 tests passed, 77 were skipped, four were red.
The mount tests: all green. Seven modules of the tools' tests that the changes can affect: green. No fault of the
product was found.

| Red | Cause | State |
|---|---|---|
| four tests of `internal/fencebroker/brokerrun`: `TestAnotherOperationIsEndedFirst`, `TestReviewAQuestionBehindAnExitWithoutApprovalsEnds`, `TestReviewAStoreThatTakesNoWriteDoesNotHoldTheLockForGood`, `TestReviewASwappedApprovalOverKills` | the test bench gave a call 5 ms, which were over before the question was written, and did not ask again | it asks again, PR 180 |

**31 December, `987329680`** (after PR 150), with the race detector and the same settings as below: all 126 Go packages
with tests other than `internal/normalnode` and `internal/daemoncli`: 7,393 tests passed, 77 were skipped, three were red.
The mount tests: all green. Eight modules of the tools' tests that the changes can affect: green. No fault in what the
product does was found.

| Red | Cause | State |
|---|---|---|
| `internal/fencebroker/filestore` `TestOnlyTestsOpenUnprivileged` | the broker's inventory (PR 148) had a constructor for tests that skips the check of the files' owner, open to product code, which did not use it | the tests hand over their reader, and the check finds such a call too, PR 160 |
| `internal/fsservice` `TestPrefixCheckTrimOffMovesNothing` | a data race in the test only: it exchanged the source of a running service | repaired, PR 160 |
| `internal/transport` `TestReview2PingBesideFrames` | the test called a loop that was just ending one that is left | it waits for the loops, PR 160 |

**31 December, `1f64d883e`** (after PR 127), with the race detector and the same settings as below: the 108 Go packages
that the changes since `858a9545d` touch or that depend on them, without `internal/normalnode` and
`internal/daemoncli`: all green, 7,083 tests passed and 70 were skipped. The 39 slow tests of whole takeovers in
`internal/daemoncli`: all green. The mount tests: all green. Three modules of the lab tools' tests that the changes
can affect: green.

**31 December, `858a9545d`** (after PR 107), with the race detector and the same settings as below: the 123 Go packages
that the changes since `7c24ddaf1` touch or that depend on them, without `internal/normalnode` and
`internal/daemoncli`: 6,928 of 6,999 tests passed, 70 were skipped, one is red. The mount tests: all green. The four
modules of the lab tools' tests that the changes touch are green. No fault of the product was found.

| Red | Cause | State |
|---|---|---|
| `internal/replication/origin` `TestWhoChoosesAndWhoTells` | the list of all places that learn what became of a write lacked the three of `lab_mount_takeover.go` (PR 97) | the places are right and on the list, PR 115 |

One test of `internal/replication/sequencer` needs 66 minutes here with the race detector, beside others:
`TestReview6bNextAnotherValueInAFrame`.

**30 December, `7c24ddaf1`** (after PR 86), with the race detector and the same settings as below: the 111 Go packages
that the changes since `c3bde9261` touch or that depend on them, without `internal/normalnode` and
`internal/daemoncli` (those: above). 108 are green. The mount tests: all green. No fault of the product was found.

| Red | Cause | State |
|---|---|---|
| `internal/smokeadapter` `TestFormVolumeStops/C_never_has_an_export` | its 10 s were over before the nodes were asked who they are, at a load of 25 | such a try is repeated with twice the time, PR 93 |
| `internal/apply` `TestReviewDuplicateBetweenSealAndMark` | a commit in the background decided whether the test came to the state it tests: red in 102 of 200 repeats | only the stop commits now, 300 of 300 green, PR 93 |
| `internal/recovery/takeover` `TestReviewT9eCommandsAtOnce` | a data race in the test only: it looked at the list of clients while a client that its command had left was still being opened | repaired, PR 91 |

Two new tests of `internal/replication/sequencer` need 45 minutes each here with the race detector, beside others:
`TestTheNextStartInsideTheSameAuthority` and `TestAStartInsideAnAuthorityReadsTheHistoryOfTheFullReplay`.

**30 December, `c3bde9261`** (after PR 70), with the race detector, 4 CPUs, `HFS_CL5_LONG=1 HFS_ALL_KILLS=1`: of 136
Go packages without `internal/normalnode` and `internal/daemoncli` (those: above) 135 are green.
The mount tests: one red. The lab tools' tests (all 123 modules, 3,223 tests): four red. No fault of the product was
found, one of a lab tool.

| Red | Cause | State |
|---|---|---|
| three tests of `internal/smokeadapter` | fixed limits of 5 to 12 s, on a busy machine | the limits follow the machine's speed, PR 77 and PR 85 |
| `TestReviewNoByteLeft/C` of `internal/daemoncli` (mount tests) | the test did not know a write that ends in doubt before it has a slot | repaired, PR 78 |
| `test_nfs6_client.KillAndRestart` | `nfs6-profile.sh` could take the last start's ready line for the new one | repaired, PR 77 |
| `test_canary_kind.OldNames` | its record had a lock warning from before the native suite (PR 32) | repaired, PR 77 |
| `test_zk5_final_review.HandOverBound`, one of its tests | the machine's load: the test allowed 2 s where the tool allows 10 s; alone 8 of 8 green | the test uses the tool's 10 s, PR 85 |
| `test_tk5_review_6`, the cleanup of a refuse-all server | a fault of `canary-watch.sh`: if the dead-man ended the volume first, the watcher tried two minutes long to signal the refuse-all server, longer than its `stop` waits | repaired and reviewed, PR 85 |

`internal/replication/sequencer` needs about two hours in one piece here; `suite.sh` runs it in parts now.

**29 December, `a017c5062`: every Go package but `internal/normalnode` and `internal/daemoncli`**,
with the race detector, 4 CPUs, `HFS_CL5_LONG=1 HFS_ALL_KILLS=1`: 134 of 135 green, one red
test, repaired since. The mount tests (`nsmount.sh`) ran on it too: one red, repaired (above).
The lab tools' tests ran once each, on several commits of 27 to 29 December. No fault of the product was found.

| Red | Cause | State |
|---|---|---|
| `internal/powercut` `TestTheJudgeSaysFail`, once | the harness sent SIGTERM to a daemon that had just ended | repaired, PR 59; then green on `77995be78`, but for the next line |
| `internal/powercut` `TestStartsKilled/start-5`, on `77995be78` | the name of the test's folder made a socket path of 108 bytes; 107 is the limit | green in a shorter folder; `parts.sh` makes shorter names |
| `test_nfs7_tools.Static.test_parse_and_lint` | the distribution's shellcheck 0.9.0 | `setup.sh` installs 0.11.0, PR 33 |
| ten tests of `test_power_cut.py` | seen in one of them: the `pwait` probe of `fence-host.sh facts` lost its child on a busy host | repaired, PR 33 |
| `test_canary_watch_review4.Dead.test_no_proof_for_long_and_then_one_signal` | it allowed 6 s for twelve tries | repaired, PR 59 |
| three tests of `internal/smokeadapter` (27 December), three of the lab tools | not found; the machine had too much to do | green when repeated |
| `test_nfs7_way_out.Sweep` | the limit of 600 s per test, beside other tests | green alone in 11 minutes; with 4 CPUs set `LIMIT=1800` for `labtests.sh` |

`internal/labrunner`, red in the lost run of `eb747de5` (below), was green on `6913dc09` and on `a017c5062`.
`internal/fsservice` did not end within 2 hours in one piece, beside other packages; alone,
`tools/cloud/parts.sh internal/fsservice 3 -race` took an hour: 474 tests, 466 passed, 8 skipped.

## Merges since the last green suite

These are the first-parent merges on main. The hashes in parentheses identify
the changes or nested merges when several went in together.

### Through eb747de5

- `e5f66b6d` sends real internal requests on fresh ordered replicas.
- `3e927542` seals and admits C's first fully published prefix with dispatch drained.
- `c44ea8a4` continues publication after C rejoins in the private fixture.
- `d6c34f8e` verifies archive prefixes from multiple original nodes within one budget.
- `8e6ab973` adds file writes to the internal path and checks cross-block bytes.
- `416649ca` synchronizes the CSI lost-claim test with the end of the first turn.
- `e7632fda` checks wire reads against earlier and current publication cuts.
- `a5cad260` records the limits of the ordered proof.
- `f782a1f6` handles a clean disconnect before the first status on a draining session.
- `eb747de5` requires the existing synced plan on readback.

The stack ending at `eb747de5` passed 50 focused cases and 11 selected race tests 200 times each.
The unchanged quick set, mount checks, docs, scan and reverse dependencies passed
on the exact commit. All 959 daemoncli and 1,595 normalnode names were accounted for.

### Final handoff stack

- `345aebd3` includes the ten staged merges ending at `3a9f3123` listed below.
  - `ef22dd88` checks plan, report and prefix on both sides of activation.
  - `f676f9fe` tests C with B offline, while A's owner origin stays closed.
  - `b50e3bba` reads bounded mixed archives from the open store for full replay.
  - `ee2fb130` checks a staged checkpoint's file reference and payload digest.
  - `92a8db0f` tests consecutive coordinated captures after delivered writes.
  - `acb0c013` checks refusal at both origins while the barrier is held.
  - `a5ed9b08` verifies complete mixed B and C histories and exact dependencies.
  - `eeb1a0b5` checks retained B coverage through C's seal and activation.
  - `29a8c295` records the rejoin limits and capture evidence.
  - `3a9f3123` accounts for five reviewed partner reads in the test inventory.
- `6d3189b6` records the M1 plan.
- `880dee7b` adds the local three-process authority builder and its review tests.
- `39cc12f8` adds object-based NFS operations and their review tests.
- `b4396b43` joins C's numbered writes, remote Sync and the feature 67 carrier.
- `e74ddaa4` adds the origin review tests, including replacement during dispatch.
- `e333e455` adds independent wire format and reply binding tests.
- `aaabff30` adds the opt-in lab handshake and receipt listener.
- `b30e60d2` adds the standalone loopback client `cmd/hfs-m1-client`.
- `97f4a3a4` updates the generated design index.

Paul authorized this last stack with lighter checks for handoff. On that exact code,
`go build ./...`, `go vet ./...` and 88 focused tests passed with an 8 GiB cap,
two Go workers and no race detector. The tests covered every changed library package,
including activation, both histories, archives, holds, first authority, C's numbered
operations, object RPCs, feature negotiation, codecs and review cases.
The standalone client has no tests. The new receipt listener has no direct test.
No full suite, 200-run race check or usual premerge and reverse dependency runs
completed on this stack. Repeat those checks in the new environment.

## Failures and gaps

- On `eb747de5`, `TestReviewGl5bTrimWithTheFlagThenAKill/kill_false_first_true`
  once failed on the second clean reopen at `gl5_review_2_test.go:118`.
  The exclusive volume lock was temporarily unavailable with 11,216 KiB free.
  A concurrent child briefly inheriting the descriptor is possible but unproven.
  Paired namespace race runs passed on both `43ebcad4` and `eb747de5`.
  Unchanged premerge passed on rerun. The fl5 evidence log was a passing test.
- The full run on `eb747de5` was interrupted by instance deletion. Before that,
  `TestNativeNetworkAppliesBothFlowRolesAndCleansWithEvidence` and
  `TestFaultSupervisorOwnedSignals` reported failures in `internal/labrunner`.
  The logs were lost. Repeat under equal load on both commits before attributing a cause.
  If reproducible, bisect the first-parent merges. Never count that run as green.
- The initial partner inventory failure at `29a8c295` passed after `788a83c2`.
  The replacement-session issue in `693822be` is addressed by `1523aa1f`.
  `TestReviewLabOriginDispatchBinding` passed. The new profile refuses A–C reconnect.
- Before enabling data restarts, recheck coordination after slow plan and prefix reads.
  Done on 2026-12-27: the hb5 slot-prefix check binds a journal to each node lifetime.

- On the handover commit the quick set passed on a laptop at a load of 100. Of the mount
  tests two parts of `internal/daemoncli` were red there: one ran out of its 280 s, and
  `TestReviewSmallDiskKeepsTheFloor` passed when repeated with `TMPDIR` in memory.

## Unmerged origin work worth retaining

- `205-native-suite` at `b018fdff` needs the rest of the native driver, rehearsal and review on a disposable lab.
- `mc5-kill-inside` at `9d1106c8` is parked K2 work. Reconcile the exclusive-create fix and review conditions C1–C4 before use.
- `mc5-kill-inside-review` holds the earlier K2 review. Check it against the later fixes.
- `mc5-kill-inside-review-tests` holds the independent K2 cases. Compare with the final driver before porting them.
- `claude/a45-lab-tests-parallel-lsaixp` needs another review of timing-sensitive module isolation before adoption.
- `claude/a45-review-1-052svd` records the earlier blocking review. Compare with `916b51b8`.
- `hb5-design` holds earlier lease-holder design and simulations. Compare with current retention before reusing any part.
- `bb5-model` preserves an independent snapshot fault model. Check it against current book rules before reuse.
- `bb5-room-probe` preserves a no-space reproducer. Confirm relevance before promoting it to a regression.
- `probe-close-any-step-before` preserves the old trim reproducer for comparison only.
- `probe-close-any-step` preserves the later version. Recheck against current retention before use.
- `probe-logs-1` holds the corresponding historical failure notes. Reproduce before relying on them.
- `ib5-probes` holds journal and replication fixtures. Check current coverage first.
- `vb5-probes` holds storage fixtures. Check current coverage first.

## Superseded branches and local state

Later on 27 December the observer deleted all branches not listed above. Each is on
main or in the history of `archive/branches-20261227`; `docs/todo-notes/branches.md`
names every one with its commit.

The 418 origin tips outside this code's ancestry include 364 with review in the name.
Keep historical reviews and their tests as evidence. Many changes landed under
other hashes. Reports, task audits, old reproductions and plan reports are archival.
- `merge/ordered75`, `merge/replica77`, `merge/proof81`, `merge/proof90`, `merge/proof90b` were superseded by later integrations.
- `integration/canary-f2fb`, `9b5-proof-index`, `9d5-reply-timeout`, `review/9d5-restart-sync` and `review/9d5-serial-seal` have counterparts on main.
- `r15-unique-source`, `r15-v1-ordinary` and `r15-5c-independent` are represented by later code or tests on main.
- `ad5-t5-steps-draft`, `mc5-design`, `b55-stack` and `2c5-remove-when-full` predate later implementations.
- `mb5-5c-on` is permanently parked. Keep the launch guard off.
- The old 9p observer, transport timing and T5 branches under `claude/` belong to the retired path. See tag `last-9p`.
- The old S4a, reservation and NFS6 worker branches predate the integrated storage and NFS work.

All handoff code and review branches are pushed. Older local worktrees still
contain original fence, guest-gate, restart and power-cut evidence, an old staged
documentation change and retired 9p trials. Leave these untouched. The observer
owns the separate cloud export. No project task was closed for this handoff.

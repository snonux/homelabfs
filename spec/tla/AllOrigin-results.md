# All-origin bounded model verification (`dz3`)

> **What:** The recorded runs of the all-origin TLA+ model (dz3), its RC06
> rerun, the X restarts with an unstaged grant and the return above a floor. **When:** When citing or
> rerunning the all-origin model checks. **Sections:** return above a floor and X restart twice (2026-12-30), X restart with an unstaged
> grant (2026-12-29) and RC06 rerun (kz4, 2026-12-12), both unpinned TLC,
> development evidence; dz3 record (31 October 2026). This summary is not
> normative; the text below decides.

This file records the finite scopes in
[the model README](README.md#successor-all-origin-commitment-model-dz3), including
its atomic complete-fragment/cache/dependency assumptions and explicitly seeded
recovery component graphs. It does not prove full ordinary-to-recovery
composition, runtime refinement, arbitrary bounds or distributed readiness.

## Return above a floor (2026-12-30): unpinned TLC, development evidence

[Scope and limits](models/06-transport-and-all-origin.md#return-above-a-floor-returnfloortla-2026-12-30).
Another module, `ReturnFloor.tla`, SHA-256
`078d8dd3773d5ad6ec6533ca02c60e03f2f70ed8ddd5b0a3679ef443dd81fee0`; same jar and settings as the section below.
**Verdict: no violation in this finite scope; each rule that a mutation leaves out is needed.**

| Profile | Result | Generated | Distinct | Queued | Depth |
| --- | --- | ---: | ---: | ---: | ---: |
| ReturnFloorFault | complete, no violation | 7,922 | 4,865 | 0 | 29 |
| ReturnFloorTwice | complete, no violation | 785,669 | 318,930 | 0 | 46 |
| ReturnFloorTwiceFault | complete, no violation | 994,200 | 550,080 | 0 | 41 |
| ReturnFloorNegativeCopyEnd | `CopyFits` broken, as expected | 253 | 198 | 94 | 8 |
| ReturnFloorNegativeDigest | `NothingLost` broken, as expected | 26,229 | 18,494 | 3,354 | 20 |
| ReturnFloorNegativeFloorOfC | `NothingLost` broken, as expected | 27,987 | 18,494 | 3,354 | 20 |
| ReturnFloorNegativeNoCopy | `FloorHeld` broken, as expected | 343 | 214 | 57 | 11 |
| ReturnFloorNegativeStated | `NothingLost` broken, as expected | 213 | 151 | 59 | 8 |
| ReturnFloorNegativeStatedAbove | `NoFalseRefusal` broken, as expected | 6,935 | 3,683 | 593 | 19 |
| ReturnFloorNegativeThaw | `NothingLost` broken, as expected | 26,303 | 18,559 | 3,401 | 20 |
| ReturnFloorWitnessAgain, Floor, Open, Refused | reached, as expected | 20,627 to 25,349 | 15,143 to 18,493 | 3,041 to 3,354 | 19 to 20 |

An earlier form of the module let C write one slot again and again before A heard of its result. It had no end, so
its runs of 50 minutes proved nothing. It also took what a return wrote for something that C had called durable,
which hid the fault that `StatedAbove` shows now; the independent review found that one in the code.

## X restart twice (2026-12-30): unpinned TLC, development evidence

[Scope and limits](models/06-transport-and-all-origin.md#x-restart-twice-2026-12-30).
**Verdict: the route with a second return after a completed one is safe in this finite module.**
Same jar and settings as the section below. Module SHA-256:
`c80e84433aa1342793d5dd4bcbd80bf037c40fb7eb3aa3ec5c87c3f3fdcf0ca4`.

| Profile | Result | Generated | Distinct | Queued | Depth | Seconds |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| AllOriginTwice | complete, no violation | 103,138,395 | 13,246,224 | 0 | 58 | 2,680.114 |
| AllOriginTwiceSetBack | complete, no violation | 5,708,145 | 890,504 | 0 | 43 | 182.462 |
| AllOriginWitnessTwice | `WitnessAbsent` broken, as expected | 32,025,765 | 4,740,399 | 767,846 | 39 | 1,464.34 |
| AllOriginWitnessTwiceLate | `WitnessAbsent` broken, as expected | 32,018,986 | 4,739,658 | 767,900 | 39 | 847.993 |

**Regression.** `AllOriginUnstagedSetBack`, the six `NegativeUnstaged*` and the four
`WitnessUnstaged*` profiles gave exactly the counts of the section below. They and `AllOriginWitnessTwice` ran on
this module with one more mutation, switched off, which was then removed
(SHA-256 `c62fad3e6e5a813b7b214a474e624470a2c4a0a1c86cea5da1c930c9467233fb`).
`AllOriginUnstaged` and the profiles without the route were not run again.

## X restart with an unstaged grant (2026-12-29): unpinned TLC, development evidence

[Scope, mutations and limits](models/06-transport-and-all-origin.md#x-restart-with-an-unstaged-grant-2026-12-29).
**Verdict: the stage-then-DECLINE route, with one return of X, is safe in this finite
scope.** The upstream `v1.8.0` asset is a rolling build and not the pinned jar: `TLC2
Version 2026.12.27.014309`, rev `52a6ba2`, SHA-256
`660e7b331afbf57249801377f8352d12d953c838bf94e1dedd6b4c42bc6766c8`. Every receipt says
`pinned: false`. One worker and a 1 GiB heap per check, at most two checks at a time,
no state or depth cutoffs. The runs ended on 2026-12-30.

Module SHA-256: `c6d8771cd77725da0f66dd903b0aeb375927bf0b7d35a65b052eced3d7a03bc0`.
Evidence sets (cloud container, not retained in git): `AllOrigin-arxhumlf`, `AllOrigin-dtxfdr5x`, `AllOrigin-e9cdsjgw`, `AllOrigin-n65af07h`.

Completed graphs (exit 0, empty queue; `Safety` and `RouteStrict`):

| Profile | Generated | Distinct | Depth | Seconds | Wall cap |
| --- | ---: | ---: | ---: | ---: | ---: |
| AllOriginUnstaged | 37,264,349 | 4,874,824 | 51 | 905.888 | 2400 |
| AllOriginUnstagedSetBack | 3,306,477 | 514,496 | 35 | 94.125 | 2400 |

Expected counterexamples (exit 12):

| Profile | Expected invariant | Generated | Distinct | Queued at counterexample | Depth |
| --- | --- | ---: | ---: | ---: | ---: |
| AllOriginNegativeUnstagedCommit | Safety | 49,447 | 10,430 | 3,662 | 13 |
| AllOriginNegativeUnstagedExclusion | Safety | 109,674 | 23,692 | 8,726 | 14 |
| AllOriginNegativeUnstagedHidden | Safety | 94,465 | 18,851 | 5,817 | 15 |
| AllOriginNegativeUnstagedLate | Safety | 327,366 | 66,419 | 22,064 | 17 |
| AllOriginNegativeUnstagedRestage | RouteStrict | 11,321 | 2,617 | 1,008 | 10 |
| AllOriginNegativeUnstagedShortSeal | Safety | 312,277 | 65,349 | 22,139 | 17 |
| AllOriginWitnessUnstaged | WitnessAbsent | 5,222,892 | 874,594 | 219,293 | 32 |
| AllOriginWitnessUnstagedAccepted | WitnessAbsent | 840,758 | 144,121 | 28,071 | 22 |
| AllOriginWitnessUnstagedLost | WitnessAbsent | 30,917 | 6,809 | 2,533 | 12 |
| AllOriginWitnessUnstagedShort | WitnessAbsent | 47,695 | 11,030 | 4,374 | 13 |

The negative traces were read by hand. In `Exclusion`, `Hidden`, `ShortSeal` and `Late`
the last step is the successor's DECLINE of a grant with a durable COMMIT in its
history. `Commit` only writes the forbidden state. `Restage` breaks `RouteStrict` at the
second fragment; with `Safety` as the only invariant its whole graph (235,200 distinct
states) completes without a violation, so the strict invariant adds something.

**Regression on the same module.** Restart, Reboot, OwnerLoss and PartnerReplace gave
exactly the generated and distinct counts of the RC06 rerun again, and all 17 older
negatives found their counterexample. The other older profiles were not rerun on this
module; on its first version (commit `c8bd14d3f`), whose non-route actions are the same,
19 more of them gave the RC06 counts.

## RC06 rerun (`kz4`, 2026-12-12): unpinned TLC, development evidence

Task `kz4` extended the model ([README](README.md#rc06-extension-kz4-pair-choice-partner-replacement-return-cold-boot-loss)).
After review round 1 every profile was rerun on one source.
**These runs used an unpinned TLC jar.** The pinned 1.8.0 jar could not be
fetched in the cloud, because the upstream `v1.8.0` asset URL now serves a rolling build
(`TLC2 Version 2026.12.11.044615`, rev `308bdb6`, SHA-256
`f2f243b0a8207e164e7291ef14d0c1fae7be9c7ff00f3b613a72fc407ac4e22a`). Every
receipt records `pinned: false`. The rows below are development evidence
until they are repeated with the pinned jar. The runner command was
`check_all_origin.py --unpinned-jar <jar>` with one worker, one active processor and a
1 GiB heap, with no state or depth cutoffs.

Module SHA-256: `45605f961880d4b8975ffaeb0a451131ddd395eaeb3aae2acbbfb322900a61eb`.
Evidence sets (cloud container, not retained in git): `.cache/tla/AllOrigin-3ln4nylw`,
`AllOrigin-_zwfo79l`, `AllOrigin-4wopos4d`, `AllOrigin-9p3umdn1`,
`AllOrigin-n4ikds6l`. The first RC06 run (module `182e88d1…`, evidence
`AllOrigin-a52nntw4`, `-ktdyk_fm`, `-uw8p4wyk`, `-c2er2hvn`, `-ndvewew0`,
`-oieug37h`) gave identical counts for every profile the two runs share.

**Regression.** All 21 pre-existing positive profiles completed with exactly
the generated and distinct counts of the dz3 record below, so
`PairA = "atomic"`, `After = "none"` leaves their graphs unchanged. Expected
counterexamples were found again for all 11 old mutations and 19 old
witnesses. Two mutation stop points moved slightly: `NegativeFence` stopped at
5,841 distinct states instead of 5,834, and `NegativeStaleRead` at 323 instead
of 322, both at the same depth. Successor order differs, not the graph: the
full Fence fixture without an invariant has 484,897 generated and 50,472
distinct states on both the old and the new module.

### Completed safety graphs (exit 0, empty queue)

| Profile | Generated | Distinct | Depth | Seconds | Wall cap |
| --- | ---: | ---: | ---: | ---: | ---: |
| AllOriginAppend | 376,800 | 36,414 | 38 | 7.329 | 3600 |
| AllOriginBlockedRecovery | 3,444,145 | 410,040 | 23 | 46.386 | 3600 |
| AllOriginChmod | 376,800 | 36,414 | 38 | 5.936 | 3600 |
| AllOriginCreate | 376,800 | 36,414 | 38 | 6.352 | 3600 |
| AllOriginEquivalent | 558,769 | 69,984 | 22 | 10.214 | 3600 |
| AllOriginHandoff | 167,953 | 20,736 | 20 | 4.648 | 3600 |
| AllOriginLossGeneration (new) | 3,998,905 | 469,368 | 25 | 64.799 | 3600 |
| AllOriginOutsideLoss | 12,859,057 | 1,469,256 | 45 | 149.476 | 3600 |
| AllOriginOverwrite | 376,800 | 36,414 | 38 | 6.394 | 3600 |
| AllOriginOwner | 959,192 | 88,154 | 44 | 12.37 | 3600 |
| AllOriginOwnerLoss | 2,144,578 | 254,598 | 46 | 25.979 | 3600 |
| AllOriginPairChoice (new) | 1,005,505 | 125,424 | 23 | 13.11 | 3600 |
| AllOriginPartnerReplace (new) | 2,644,399 | 236,472 | 47 | 29.064 | 3600 |
| AllOriginReboot (new) | 256,945 | 39,780 | 22 | 4.743 | 3600 |
| AllOriginRecovery | 925,873 | 110,808 | 21 | 12.394 | 3600 |
| AllOriginRecoveryDecline | 8,351,334 | 992,480 | 29 | 96.652 | 3600 |
| AllOriginRecoveryPending | 8,351,334 | 992,480 | 29 | 95.259 | 3600 |
| AllOriginRecoveryReplied | 225,421 | 27,702 | 19 | 4.184 | 3600 |
| AllOriginRecoveryResult | 2,752,921 | 332,280 | 24 | 33.386 | 3600 |
| AllOriginRecoveryStaged | 34,119,575 | 4,024,264 | 31 | 380.785 | 3600 |
| AllOriginRename | 376,800 | 36,414 | 38 | 5.494 | 3600 |
| AllOriginRestart | 10,945,820 | 942,730 | 46 | 117.438 | 3600 |
| AllOriginThird | 48,438,489 | 3,550,148 | 56 | 651.984 | 3600 |
| AllOriginTransaction | 376,885 | 36,428 | 39 | 5.54 | 3600 |
| AllOriginTruncate | 8,075,391 | 592,012 | 56 | 96.376 | 3600 |

### Incomplete: stopped at the time cap

These two new graphs are **incomplete, time cap: not passes.** The counts are
from the last TLC progress line, and both graphs were still growing. The fresh
owner-origin crash pipeline has far more interleavings than the seeded
fixtures. A smaller fixture or a long local run is still open.

| Profile | Source | Exit | Generated | Distinct | Queued | Depth reached | Seconds |
| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |
| AllOriginRecoveryOwnerOrigin | current `45605f96…`, 600 s cap | 124 | 46,096,423 | 6,955,490 | 1,324,578 | 34 | 600.033 |
| AllOriginReturn | current `45605f96…`, 600 s cap | 124 | 49,738,921 | 7,703,549 | 1,448,942 | 34 | 600.044 |
| AllOriginRecoveryOwnerOrigin | first run `182e88d1…`, stopped by orchestrator | 143 | 214,879,063 | 29,321,791 | 2,135,927 | 44 | 2563.756 |
| AllOriginReturn | first run `182e88d1…`, stopped by orchestrator | 143 | 160,736,957 | 23,161,243 | 3,185,792 | 40 | 1820.5 |

The round-1 changes touch only PromoteMax and AcceptLoss, both disabled in
these two fixtures (Bug "none", After "none" or "return"). No invariant
violation was reported in any explored prefix. The reachability witness
`AllOriginWitnessReturn` completed; `AllOriginRecoveryOwnerOrigin` has no
separate witness.

### Expected counterexamples (exit 12)

| Profile | Expected invariant | Generated | Distinct | Queued at counterexample | Depth |
| --- | --- | ---: | ---: | ---: | ---: |
| AllOriginNegativeBarrier | Safety | 504 | 123 | 49 | 9 |
| AllOriginNegativeDependencies | Safety | 155 | 43 | 18 | 6 |
| AllOriginNegativeFailback (new) | Safety | 27,803 | 7,186 | 3,103 | 10 |
| AllOriginNegativeFence | Safety | 29,887 | 5,841 | 3,595 | 7 |
| AllOriginNegativeHole | Safety | 8 | 6 | 3 | 3 |
| AllOriginNegativeLaggingServe (new) | Safety | 188,949 | 30,804 | 12,519 | 10 |
| AllOriginNegativeLossPastCut (new) | Safety | 183,758 | 33,678 | 17,525 | 9 |
| AllOriginNegativeLossUnexcluded (new) | Safety | 144 | 57 | 46 | 3 |
| AllOriginNegativeMajority | Safety | 183,743 | 33,667 | 17,514 | 9 |
| AllOriginNegativeMaxSequence (new) | Safety | 13,892 | 3,372 | 1,587 | 9 |
| AllOriginNegativeOldID (new) | Safety | 368,539 | 62,479 | 28,726 | 10 |
| AllOriginNegativePrepare | Safety | 47 | 15 | 5 | 5 |
| AllOriginNegativeResult | Safety | 1,252 | 281 | 122 | 10 |
| AllOriginNegativeSelf | Safety | 127 | 34 | 12 | 6 |
| AllOriginNegativeSpeculative | Safety | 8 | 6 | 3 | 3 |
| AllOriginNegativeStalePlan | Safety | 3,415 | 616 | 163 | 13 |
| AllOriginNegativeStaleRead | Safety | 1,533 | 323 | 115 | 11 |
| AllOriginWitnessAbsence | WitnessAbsent | 1,503,336 | 245,524 | 101,141 | 13 |
| AllOriginWitnessAppend | WitnessAbsent | 409,189 | 47,018 | 8,190 | 29 |
| AllOriginWitnessBlocked | WitnessAbsent | 30,621 | 6,829 | 4,339 | 7 |
| AllOriginWitnessDecline | WitnessAbsent | 62,898 | 8,515 | 2,218 | 25 |
| AllOriginWitnessDurableDecline | WitnessAbsent | 606,210 | 100,087 | 41,425 | 12 |
| AllOriginWitnessEquivalent | WitnessAbsent | 164,377 | 25,634 | 9,270 | 10 |
| AllOriginWitnessHandoff | WitnessAbsent | 127,212 | 18,938 | 6,117 | 10 |
| AllOriginWitnessLate | WitnessAbsent | 40,149 | 5,363 | 709 | 20 |
| AllOriginWitnessLoss | WitnessAbsent | 8,952 | 1,887 | 659 | 13 |
| AllOriginWitnessLossGeneration (new) | WitnessAbsent | 1,050,631 | 158,514 | 54,363 | 12 |
| AllOriginWitnessPairChoice (new) | WitnessAbsent | 713,514 | 94,848 | 14,528 | 14 |
| AllOriginWitnessPartner (new) | WitnessAbsent | 527,247 | 62,518 | 14,294 | 31 |
| AllOriginWitnessPending | WitnessAbsent | 606,210 | 100,087 | 41,425 | 12 |
| AllOriginWitnessPermission | WitnessAbsent | 161,753 | 19,421 | 4,011 | 28 |
| AllOriginWitnessReboot (new) | WitnessAbsent | 251,288 | 39,398 | 671 | 20 |
| AllOriginWitnessRecovery | WitnessAbsent | 443,024 | 63,579 | 17,101 | 12 |
| AllOriginWitnessReplied | WitnessAbsent | 141,760 | 20,143 | 4,204 | 12 |
| AllOriginWitnessRestart | WitnessAbsent | 880,077 | 109,410 | 32,064 | 27 |
| AllOriginWitnessResult | WitnessAbsent | 836,833 | 128,397 | 41,442 | 12 |
| AllOriginWitnessReturn (new) | WitnessAbsent | 1,181,193 | 251,829 | 72,698 | 19 |
| AllOriginWitnessServed | WitnessAbsent | 2,436,459 | 243,744 | 7,194 | 36 |
| AllOriginWitnessStaged | WitnessAbsent | 4,648 | 791 | 174 | 14 |
| AllOriginWitnessTruncate | WitnessAbsent | 7,012,292 | 617,309 | 110,461 | 42 |
| AllOriginWitnessUnknown | WitnessAbsent | 729 | 195 | 83 | 8 |

New counterexample traces (checked by hand):

- `NegativeLaggingServe`: crash, survey, `Activate` with A' = C at backing 0, then a read at C → `readOK` false.
- `NegativeFailback`: crash, `Activate`, `ReturnA`, `Failback` → the old A serves (`ExtSafety`). Smoke test: the mutation writes the forbidden state.
- `NegativeMaxSequence`: `RebootAll`, B and C restart and report, `PromoteMax` with B. In the last state serving = "B", selected = ⟨1⟩, visible = 1, replied = {1, 2}, and `readOK`, `recoveryOK`, `extOK` are TRUE. Only the replied clause of `Safety` fails.
- `NegativeOldID`: A RAM and X disk loss, exclusions, `AcceptLoss`, `RestoreRegistry`, `OldRequest(1)` admitted → `extOK` false. Smoke test.
- `NegativeLossUnexcluded`: `AcceptLoss` before every old launch is excluded → the L4 oracle in `extOK` fails.
- `NegativeLossPastCut`: `AcceptLoss` selects an unrecoverable slot → the L5 oracle in `extOK` fails.

### Review round 1 controls for `PromoteMax`

Each control used the profile `AllOriginNegativeMaxSequence` (cfg unchanged) on a copy of the module
above with one line changed, run with the same TLC and one worker. The cut
alone decides the outcome:

| Control | Change to PromoteMax | Module SHA-256 | Exit | Generated | Distinct | Result |
| --- | --- | --- | ---: | ---: | ---: | --- |
| Negative as committed | max-sequence cut, `serving' = n` (n ≠ A) | `45605f96…` | 12 | 13,892 | 3,372 | Safety violated (replied slot dropped) |
| M1 | full cut `LET cut == GrantOrder`, `serving' = n` | `f98d804e…` | 0 | 437,845 | 65,160 | No error; queue empty |
| M1c | max-sequence cut, `serving' = "C"` | `d79eda05…` | 12 | 13,892 | 3,372 | Safety violated |

Before the fix (module `182e88d1…`, `PairA = "C"`), the reviewer's M1 still
exited 12. PromoteMax left `serving = "A"`, so `activated => serving#"A"`
failed whatever the cut. With the ordered pair, the promoted B would also
read its own unapplied tree, so the negative now uses `PairA = "atomic"`.

The dz3 record below is unchanged history for the earlier module bytes.

## dz3 record (31 October 2026)

Completed local TLC checks on 31 October 2026 with the pinned jar.

Module SHA-256: `d6a0a69097953d62b7401bb118610a7e892dabea3a251b23ee56d698717c3414`.
Runner SHA-256: `d3cdcaa6a7f098a234f9c32701caa0cded484e465d249ffa189f1c23eb623d51`.

TLC 1.8.0 jar SHA-256:
`fc6878c603f0fdc18b9fe3e5bf51860cb90ab5b1154e3c371660c036d6bdd63e`.
Each checker used one worker, one active processor and a 1 GiB maximum heap.
Each row has exact snapshotted source/config bytes, hashes, command, log, elapsed
wall time and process exit in the listed local evidence directory. There are no
state/depth cutoffs. Per-profile wall limits fail incomplete runs; they cannot
produce a passing positive result. Exhaustion is conditional on no TLC
fingerprint collision hiding a distinct state. Logs retain the estimates.

Evidence sets: `.cache/tla/AllOrigin-vvi75tfo`, `.cache/tla/AllOrigin-k83wd8nr`, `.cache/tla/AllOrigin-b1yhxpk_`, `.cache/tla/AllOrigin-eeh8agoc`, `.cache/tla/AllOrigin-9ov2fxm_`, `.cache/tla/AllOrigin-1z4w8pm2`, `.cache/tla/AllOrigin-wex5et1g`.

### Complete finite safety checks

Every row completed with actual exit zero and zero queued states.

| Profile | Generated | Distinct | Depth | Seconds | Wall cap |
| --- | ---: | ---: | ---: | ---: | ---: |
| AllOriginAppend | 376,800 | 36,414 | 38 | 4.375 | 180 |
| AllOriginBlockedRecovery | 3,444,145 | 410,040 | 23 | 57.606 | 180 |
| AllOriginChmod | 376,800 | 36,414 | 38 | 4.726 | 180 |
| AllOriginCreate | 376,800 | 36,414 | 38 | 4.776 | 180 |
| AllOriginEquivalent | 558,769 | 69,984 | 22 | 7.834 | 180 |
| AllOriginHandoff | 167,953 | 20,736 | 20 | 3.572 | 180 |
| AllOriginOutsideLoss | 12,859,057 | 1,469,256 | 45 | 137.696 | 180 |
| AllOriginOverwrite | 376,800 | 36,414 | 38 | 5.779 | 180 |
| AllOriginOwner | 959,192 | 88,154 | 44 | 12.045 | 180 |
| AllOriginOwnerLoss | 2,144,578 | 254,598 | 46 | 23.471 | 180 |
| AllOriginRecovery | 925,873 | 110,808 | 21 | 12.547 | 180 |
| AllOriginRecoveryDecline | 8,351,334 | 992,480 | 29 | 98.546 | 180 |
| AllOriginRecoveryPending | 8,351,334 | 992,480 | 29 | 95.821 | 180 |
| AllOriginRecoveryReplied | 225,421 | 27,702 | 19 | 4.174 | 180 |
| AllOriginRecoveryResult | 2,752,921 | 332,280 | 24 | 34.806 | 180 |
| AllOriginRecoveryStaged | 34,119,575 | 4,024,264 | 31 | 394.339 | 600 |
| AllOriginRename | 376,800 | 36,414 | 38 | 4.726 | 180 |
| AllOriginRestart | 10,945,820 | 942,730 | 46 | 109.736 | 180 |
| AllOriginThird | 48,438,489 | 3,550,148 | 56 | 685.650 | 1200 |
| AllOriginTransaction | 376,885 | 36,428 | 39 | 7.132 | 180 |
| AllOriginTruncate | 8,075,391 | 592,012 | 56 | 160.403 | 180 |

The same-source incomplete attempts retained in these evidence sets were:

- AllOriginRecoveryStaged: actual exit 124 at a 180-second wall cap; incomplete, not a pass.
- AllOriginThird: actual exit 124 at a 180-second wall cap; incomplete, not a pass.
- AllOriginThird: actual exit 124 at a 600-second wall cap; incomplete, not a pass.

### Expected counterexamples

Each row has actual exit 12 and the named invariant violation. `Safety` rows
are genuine deliberately broken policies. `WitnessAbsent` rows establish only
one reachable execution of the unmutated protocol; their state graphs were not
exhausted and these rows are not positive safety or liveness proofs.

| Profile | Expected invariant | Generated | Distinct | Queued at counterexample | Depth |
| --- | --- | ---: | ---: | ---: | ---: |
| AllOriginNegativeBarrier | Safety | 504 | 123 | 49 | 9 |
| AllOriginNegativeDependencies | Safety | 155 | 43 | 18 | 6 |
| AllOriginNegativeFence | Safety | 29,863 | 5,834 | 3,591 | 7 |
| AllOriginNegativeHole | Safety | 8 | 6 | 3 | 3 |
| AllOriginNegativeMajority | Safety | 183,743 | 33,667 | 17,514 | 9 |
| AllOriginNegativePrepare | Safety | 47 | 15 | 5 | 5 |
| AllOriginNegativeResult | Safety | 1,252 | 281 | 122 | 10 |
| AllOriginNegativeSelf | Safety | 127 | 34 | 12 | 6 |
| AllOriginNegativeSpeculative | Safety | 8 | 6 | 3 | 3 |
| AllOriginNegativeStalePlan | Safety | 3,415 | 616 | 163 | 13 |
| AllOriginNegativeStaleRead | Safety | 1,525 | 322 | 115 | 11 |
| AllOriginWitnessAbsence | WitnessAbsent | 1,503,336 | 245,524 | 101,141 | 13 |
| AllOriginWitnessAppend | WitnessAbsent | 409,189 | 47,018 | 8,190 | 29 |
| AllOriginWitnessBlocked | WitnessAbsent | 30,621 | 6,829 | 4,339 | 7 |
| AllOriginWitnessDecline | WitnessAbsent | 62,898 | 8,515 | 2,218 | 25 |
| AllOriginWitnessDurableDecline | WitnessAbsent | 606,210 | 100,087 | 41,425 | 12 |
| AllOriginWitnessEquivalent | WitnessAbsent | 164,384 | 25,634 | 9,269 | 10 |
| AllOriginWitnessHandoff | WitnessAbsent | 127,212 | 18,938 | 6,117 | 10 |
| AllOriginWitnessLate | WitnessAbsent | 40,149 | 5,363 | 709 | 20 |
| AllOriginWitnessLoss | WitnessAbsent | 8,952 | 1,887 | 659 | 13 |
| AllOriginWitnessPending | WitnessAbsent | 606,210 | 100,087 | 41,425 | 12 |
| AllOriginWitnessPermission | WitnessAbsent | 161,753 | 19,421 | 4,011 | 28 |
| AllOriginWitnessRecovery | WitnessAbsent | 443,024 | 63,579 | 17,101 | 12 |
| AllOriginWitnessReplied | WitnessAbsent | 141,760 | 20,143 | 4,204 | 12 |
| AllOriginWitnessRestart | WitnessAbsent | 880,077 | 109,410 | 32,064 | 27 |
| AllOriginWitnessResult | WitnessAbsent | 836,833 | 128,397 | 41,442 | 12 |
| AllOriginWitnessServed | WitnessAbsent | 2,436,459 | 243,744 | 7,194 | 36 |
| AllOriginWitnessStaged | WitnessAbsent | 4,648 | 791 | 174 | 14 |
| AllOriginWitnessTruncate | WitnessAbsent | 7,012,292 | 617,309 | 110,461 | 42 |
| AllOriginWitnessUnknown | WitnessAbsent | 729 | 195 | 83 | 8 |

### Retained nonfinal attempts

Earlier snapshots are development history, not the final result set. They
include incomplete 180-second runs, and early positive graphs before `Publish`
was wired into `Next`; the missing service witness and vacuous barrier mutation
detected that model error. Those attempts were not treated as service evidence.
`AllOrigin-h1jy9a4w`, `AllOrigin-d8eueiye`, `AllOrigin-admvlr7v`,
`AllOrigin-j9h2tjec`, `AllOrigin-diagnostic-w2mwuxzo`, `AllOrigin-aafjkyd1`,
`AllOrigin-587eb6_j`, `AllOrigin-3p06vi50` and `AllOrigin-cs6iuixl` remain under
`.cache/tla/`. The last set is a successful targeted cost check after Boolean
guard normalization; final rows above use the consistent source listed here.
Normalization replaces a pure-state Boolean guard `p` by `p = TRUE` so TLC does
not enumerate multiple satisfying proof branches as duplicate action successors.
It does not remove transitions, introduce constraints or shorten histories.

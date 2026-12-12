# All-origin bounded model verification (`dz3`)

This file records the finite scopes in
[the model README](README.md#successor-all-origin-commitment-model-dz3), including
its atomic complete-fragment/cache/dependency assumptions and explicitly seeded
recovery component graphs. It does not prove full ordinary-to-recovery
composition, runtime refinement, arbitrary bounds or distributed readiness.

## RC06 rerun (`kz4`, 2026-12-12): unpinned TLC, development evidence

Task `kz4` extended the model ([README](README.md#rc06-extension-kz4-pair-choice-partner-replacement-return-cold-boot-loss))
and reran every profile on one source.
**These runs used an unpinned TLC jar.** The pinned 1.8.0 jar could not be
fetched in the cloud, because the upstream `v1.8.0` asset URL now serves a rolling build
(`TLC2 Version 2026.12.11.044615`, rev `308bdb6`, SHA-256
`f2f243b0a8207e164e7291ef14d0c1fae7be9c7ff00f3b613a72fc407ac4e22a`). Every
receipt records `pinned: false`. The rows below are development evidence
until they are repeated with the pinned jar. The runner command was
`check_all_origin.py --unpinned-jar <jar>` with one worker, one active processor and a
1 GiB heap, with no state or depth cutoffs.

Module SHA-256: `182e88d17c2d714de6b59c6c3ee7ba2762a6d1f36b193a69430f672bb5a760ac`.
Evidence sets (cloud container, not retained in git): `.cache/tla/AllOrigin-a52nntw4`,
`AllOrigin-ktdyk_fm`, `AllOrigin-uw8p4wyk`, `AllOrigin-c2er2hvn`,
`AllOrigin-ndvewew0`, `AllOrigin-oieug37h`.

**Regression.** All 21 pre-existing positive profiles completed with exactly
the generated and distinct counts recorded below for the dz3 source, so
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
| AllOriginAppend | 376,800 | 36,414 | 38 | 8.234 | 3600 |
| AllOriginBlockedRecovery | 3,444,145 | 410,040 | 23 | 51.39 | 3600 |
| AllOriginChmod | 376,800 | 36,414 | 38 | 8.623 | 3600 |
| AllOriginCreate | 376,800 | 36,414 | 38 | 7.045 | 3600 |
| AllOriginEquivalent | 558,769 | 69,984 | 22 | 11.386 | 3600 |
| AllOriginHandoff | 167,953 | 20,736 | 20 | 4.743 | 3600 |
| AllOriginLossGeneration (new) | 3,998,905 | 469,368 | 25 | 58.848 | 3600 |
| AllOriginOutsideLoss | 12,859,057 | 1,469,256 | 45 | 159.853 | 3600 |
| AllOriginOverwrite | 376,800 | 36,414 | 38 | 6.092 | 3600 |
| AllOriginOwner | 959,192 | 88,154 | 44 | 12.734 | 3600 |
| AllOriginOwnerLoss | 2,144,578 | 254,598 | 46 | 26.377 | 3600 |
| AllOriginPairChoice (new) | 1,005,505 | 125,424 | 23 | 16.149 | 3600 |
| AllOriginPartnerReplace (new) | 2,644,399 | 236,472 | 47 | 37.691 | 3600 |
| AllOriginReboot (new) | 256,945 | 39,780 | 22 | 5.896 | 3600 |
| AllOriginRecovery | 925,873 | 110,808 | 21 | 13.427 | 3600 |
| AllOriginRecoveryDecline | 8,351,334 | 992,480 | 29 | 94.851 | 3600 |
| AllOriginRecoveryPending | 8,351,334 | 992,480 | 29 | 96.693 | 3600 |
| AllOriginRecoveryReplied | 225,421 | 27,702 | 19 | 4.243 | 3600 |
| AllOriginRecoveryResult | 2,752,921 | 332,280 | 24 | 33.831 | 3600 |
| AllOriginRecoveryStaged | 34,119,575 | 4,024,264 | 31 | 386.097 | 3600 |
| AllOriginRename | 376,800 | 36,414 | 38 | 5.458 | 3600 |
| AllOriginRestart | 10,945,820 | 942,730 | 46 | 115.718 | 3600 |
| AllOriginThird | 48,438,489 | 3,550,148 | 56 | 662.036 | 3600 |
| AllOriginTransaction | 376,885 | 36,428 | 39 | 5.652 | 3600 |
| AllOriginTruncate | 8,075,391 | 592,012 | 56 | 96.82 | 3600 |

### Incomplete: stopped at the time cap

The orchestrator stopped these at 19:04 UTC (a 10-minute final allowance), so they are
**incomplete, time cap: not passes.** The process exit was 143 (SIGTERM).
The counts are from the last TLC progress line. Both graphs were still
growing: the fresh owner-origin crash pipeline has far more interleavings than
the seeded fixtures.

| Profile | Generated | Distinct | Queued | Depth reached | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: |
| AllOriginRecoveryOwnerOrigin (new) | 214,879,063 | 29,321,791 | 2,135,927 | 44 | 2563.756 |
| AllOriginReturn (new) | 160,736,957 | 23,161,243 | 3,185,792 | 40 | 1820.5 |

No invariant violation was reported in either explored prefix. Their
reachability witness `AllOriginWitnessReturn` did complete. `AllOriginRecoveryOwnerOrigin`
has no separate witness.

### Expected counterexamples (exit 12)

| Profile | Expected invariant | Generated | Distinct | Queued at counterexample | Depth |
| --- | --- | ---: | ---: | ---: | ---: |
| AllOriginNegativeBarrier | Safety | 504 | 123 | 49 | 9 |
| AllOriginNegativeDependencies | Safety | 155 | 43 | 18 | 6 |
| AllOriginNegativeFailback (new) | Safety | 27,803 | 7,186 | 3,103 | 10 |
| AllOriginNegativeFence | Safety | 29,887 | 5,841 | 3,595 | 7 |
| AllOriginNegativeHole | Safety | 8 | 6 | 3 | 3 |
| AllOriginNegativeLaggingServe (new) | Safety | 188,949 | 30,804 | 12,519 | 10 |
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
- `NegativeFailback`: crash, `Activate`, `ReturnA`, `Failback` → the old A serves (`ExtSafety`).
- `NegativeMaxSequence`: `RebootAll`, C and B restart and report, `PromoteMax` serves B's prefix → replied slot 2 dropped.
- `NegativeOldID`: A RAM and X disk loss, exclusions, `AcceptLoss`, `RestoreRegistry`, `OldRequest(1)` admitted → `extOK` false.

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

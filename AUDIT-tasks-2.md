# Audit of 16 tasks, 2026-12-26

> **What:** what is still missing before each of 16 tasks can be closed, checked against `origin/main` 15e5d582b.
> **When:** before you close one of them or plan the night. Drop this file at a merge.
> **Sections:** Evidence per task (the summary and the order for the night come with the last push).

## Evidence per task

### uk5: CLOSE NOW

Conditions: the description and the row CN6 of `docs/design/Canary-plan.md:233`.

| Condition | State |
|---|---|
| Evaluator, list of files, `SHA256SUMS` | MET: `tools/lab/canary_eval.py` (`evaluate`, `files`, `sums`; the list `FILES` at :102) |
| A missing, cut or changed file is INCONCLUSIVE | MET: `test_canary_eval.py`, `test_each_file_missing_is_inconclusive`, `test_each_file_cut_is_inconclusive`, `test_each_file_changed_is_inconclusive` |
| A lost entry is FAIL | MET: `test_a_lost_acknowledged_file_is_fail`, `test_a_lost_ledger_entry_is_fail`, `test_a_lost_entry_is_fail_whatever_else_is_missing` |
| The same result twice | MET: `test_the_same_twice_byte_for_byte` |

E8 to E15 are all on **main**, not only on the branches. No `expectedFailure` is left in `test_canary_eval_review2.py`.
The first seven are proven by the reviewer's own tests there; `REVIEW-vk5.md` ("E8 to E15") confirms them.

| # | On main | Proof |
|---|---|---|
| E8 doubled, cut, unknown files | MET, 1357c2814 | `test_one_lifetime_s_output_twice`, `test_an_output_that_lost_its_beginning`, `test_a_file_that_nobody_knows_tells_a_loss`, `test_the_driver_s_own_result_is_bad`; the rest (W11) `test_the_drivers_log_is_of_this_run_alone` |
| E9 smoke and states of an older run | MET, 1c84a83c7 | `taken.list`; `test_the_smoke_of_an_older_run` |
| E10 hours without a round | MET, fa07473c7 | `test_hours_without_a_round_between_two_lifetimes`, `test_a_long_skip_after_a_round_that_a_failure_only_touched` |
| E11 one value not read | MET, 70079d141 | `test_memory_over_the_limit_and_no_answer`, `test_a_field_more`; all together (W15) `test_lines_with_a_value_that_was_not_read_have_a_limit` |
| E12 a hidden FAIL | MET, 1357c2814 | `test_the_daemon_died_before_any_planned_failure` and four more of `HiddenFail` |
| E13 one operation, one failure | MET, fa07473c7 | `test_a_read_of_a_quarter_of_an_hour` |
| E14 memory per daemon | MET, 70079d141 | class `Memory`; inside a failure (W10) `test_the_daemons_that_begin_in_a_planned_failure` |
| E15 when F1 and F2 begin | MET for uk5: a written rule | `docs/design/Canary-plan/05-evidence.md:174` (D45). CN8 (`wk5`) has to follow it |
| "Crash", small things | MET | exit status 5, 20 reasons, `REFUSED`: `test_no_verdict_has_a_status_of_its_own`, `test_a_part_shows_twenty_reasons_of_a_kind` |

- **On the branches:** `vk5-alive`, `vk5-gaps` and `wk5-cures` do not change `canary_eval.py`. `canary-load-steps` changes 6 lines of it (below).
- **Run here:** the four evaluator modules pass on main (136 tests) and on `canary-load-steps`.
- **Carry over to `tk5`:** on main no run that keeps `canary_eval.py` among its reviewed copies can pass. The file has the words that it
  looks for as a sign of a key, and the binary is asked for as a reviewed copy. That blocks a pass and never gives a wrong one. The cure is on `canary-load-steps` (8e16faf2b).
- **Local VMs:** not needed. The first real files come from CN9.

### tg5: CLOSE NOW

Conditions: its description, and section 3 of `REPORT-r15-g09.md`.

| Condition | State |
|---|---|
| First step: A compares and denies before the grant, `Unavailable` | MET: `internal/replication/sequencer/frames.go:80` (`sameIntent`), called in `machine.go:277,296`; `TestRtg5StagedIsNeverDenied`, `TestRtg5NoComparisonNoDenial` |
| All eight operations, both ways | MET: `internal/normalnode/client_intent.go:206` (`commandOf`), `client_names.go`; over three daemons on sockets `TestClientIOOperations` |
| O looks at A and names the objects it saw | MET: `client_names.go`; `TestClientLooksAgain`, `TestRtg5bEveryTryIsFinal` |
| Refused by name: foreign homes, append, non-exclusive CREATE, "now", class 1, O is A | MET: `TestClientOperationErrors`, `TestClientIORefusals`, `planningOf` (class 2 only) |
| Every errno of the planner | MET: `TestClientOperationErrors`, `TestClientNameErrors` |
| RENAME and UNLINK race: no open slot, no `IO` | MET: `TestClientNameRaces` |
| Seeded histories with `CheckConcurrentHistory` | MET: `TestClientOperationHistories`, `TestClientNameHistories` |
| Key absent changes nothing | MET: `TestClientIOKeyAbsentChangesNothing` |
| Two durability reviews | MET: `tg5-review-1` (PASS), `tg5-review-2` (PASS, one text condition; its cure is the next row) |
| The space of files without a name | MET: key `all_origin_nameless_end`, off; `TestClientNameHistoriesNamelessEnd`; review `tg5-orphans-build-review` PASS |

- **"The remaining slices" are in `docs/design/Core-client-io.md:534`, not in Core-client-receipts.** They belong to `9d5`: row 2b there has only READDIR left,
  which is not a mutation and not in `tg5`'s text. Move READDIR to `9d5` in words when you close `tg5`.
- **Hand over:** the setting of the key at a takeover is `ad5` (T7 and decision 15 in `docs/design/Takeover-in-the-daemon.md:256,337`). `MaxClaimBytes` 96 KiB is a proposal without a
  task (`docs/design/Core-client-ledger.md:96`): decide or drop it. The one unexplained red, `TestRtg5NoSmallerFileAfterTheAnswer`, is no condition: put it on the list of rare reds (`zl5`).
- **Local VMs:** nothing in it is about a host.

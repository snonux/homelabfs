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

### mc5: LARGER (one small code step, then one run with a kernel client)

| Condition | State |
|---|---|
| Decide with facts, exclusivity first | MET: `docs/design/Restart-after-kill.md`, "Exclusivity" |
| Pods can be unpublished before SIGHUP | MET by `7c5`: `docs/spec/CSI-supervisor.md`, "The host API while it refuses" |
| The default stays as it is, documented | MET: key `nfs_restart_after_kill` off, `internal/daemoncli/nfskeys.go` |
| Slice 1 (verdict) and slice 2 (one restart) | MET: `supervise_verdict.go`, `supervise_restart.go`; `mc5-review-2` PASS; N2 cured (2d882c4c) |
| Slice 3: alarm rule `HomelabFSDaemonKilled` and its test | OPEN: the name is in no file but the design. `docs/ops/alerts/homelabfs.rules.yml` has five supervisor rules, none for a restart that worked. `internal/metrics/supervisor.go:14` has no state for "spent", so the rule needs a series first |
| N1: the look at the program is bounded | OPEN: `supervise_serve.go:92` (`child.sameProgram`) calls `os.Stat` in the supervisor's loop. Signals and the deadline wait with it if the disk hangs |
| N3: `killed.json` names SIGUSR1 | OPEN: `supervise_verdict.go:73-79` answers "it was never ready" and "this supervisor was ending it" before it looks at `e.failed` |
| M1 to M8 on Rocky | OPEN: `docs/lab/Guest-gate-run.md:318`, "not run"; no fill |

- **Small step:** slice 3, N1 (put the look into `within`, or the wait for one byte) and N3 in one branch with one review. That does not close the task.
- **Local VMs:** they prove M1 to M6 and M4a, since these are about the NFS client of kernel 5.14 and a FreeBSD server. They do not prove: how much a second volume slows down
  on f3's disks (M6's number), kubelet (M7 is INCONCLUSIVE without k3s on Rocky too), and a shutdown under bhyve (M8: the guest's own part yes). The memory peaks on f3 stay unknown.

### fl5: ONE SMALL STEP

| Condition | State |
|---|---|
| Old workspaces that no start needs are removed; the replacing one is proven and synced first | MET with the key: `internal/daemoncli/oldworkspaces.go`, `oldremoval.go`; rule in `docs/spec/Durability/06-old-workspaces.md:55`; `oldworkspaces_test.go` |
| In small steps | MET: "When, and how" there |
| Never the evidence of a failed start | MET: `oldevidence_test.go`; copies without `progress` are named in the text |
| A full volume opens again and again | MET with the key: `TestZFSFullDatasets`, `small_files_zfs_test.go:290` (`opensOnAndOn`), on FreeBSD 15.1, sectors of 512 bytes and 4 KiB |
| J1, J2 of the fourth look (text) | MET: cee0d3e75; `06-old-workspaces.md`, "Run on ZFS" and "An older build after this one" |
| D6: one lab window with the key on | OPEN: `06-old-workspaces.md`, "Not done", first point. Due before the key is on by default |

- **The step:** one window with the key on in the local pair: `nfs-serve` in a jail under its supervisor on a small dataset, a Rocky client that fills it, then clean stop and start
  at least three times, one SIGKILL, one snapshot; evidence under `docs/lab/results`. The key stays off after it. `nfs7-serve.sh` writes no such key today: the run needs a configuration of its own.
- **Local VMs:** they prove the same, for the question is about ZFS, a restart and the time limits of the tool. They do not prove how fast f3's disks give the space back (a start waits 10 s for it).
- **One word is needed:** D6 says "lab window". Its reviewer, or the owner, has to accept the pair in its place. Without that word: BLOCKED by f3.
- With the key off, every start still leaves its workspace. If the owner reads the title as "by default", the change of the default is a second small step after D6.

### hb5: LARGER

| Condition | State |
|---|---|
| Resync in the daemon ("Not done" 3) | OPEN: `docs/spec/Checkpoints-W3-daemon-retention.md`, "Not done" 3. `AdvanceResync` (`internal/replication/receiver/resync.go:142`) has no caller outside tests; there is no transport for it and no `ReplicaPolicy` chain |
| Bootstrap from baseline plus suffix ("Not done" 4) | OPEN: the same list, 4; no code in `internal/fsservice` |
| Denials, archive with a limit, limit by size | MET: `docs/spec/Checkpoints-W3-daemon-wiring.md:176,224`; hb5-denials, hb5-archive, hb5-archive-2 on main |
| Write floor | MET, by `8l5`: the same document, :374 |
| Before the first trim: F2, F3, F4 of the archive's review, the dropping rule, S1's command | F3 MET (floor for copies and receiver checkpoints). The others: see "Before any lease holder" 1, 3 and 14 there, OPEN |
| Before `AdvanceResync` is wired: `installRoot` syncs its directory | OPEN: the same document, "Before any lease holder" 16 |

- **Left:** three slices with a durability review each: `installRoot`, transport and driver, bootstrap. Several days. Its first piece (`installRoot`) is small, about an hour, but closes nothing.
- **Local VMs:** the lab run of the wiring (15 there: a real disk, a real crash) needs three FreeBSD guests, so a pair is not enough.

### 8l5: CLOSE NOW

Its text has a "Done when".

| Condition | State |
|---|---|
| Every node keeps a write floor | MET: `internal/normalnode/write_floor.go`; `docs/spec/Checkpoints-W3-daemon-wiring.md:374` |
| It refuses with `NO_SPACE` before it asks for a grant | MET: the table there; `TestWriteFloor` checks that no slot waits |
| Tested with a full A, B and C | MET: `internal/daemoncli/write_floor_test.go`, `TestWriteFloor` (each role, at the floor and with no byte left, real small disks), and `TestReviewThreeDisksAtTheFloor` |
| `Configuration.md` says what is true | MET: `docs/spec/Configuration.md:232-239` |

- **R2:** the text half is MET (`Checkpoints-W3-daemon-wiring.md`, "L3", names what the rule rests on). The code half (a round counts only if no pass ended as blocked) is due only before
  a journal goes on over a restart. No daemon does that: each lifetime has a new journal. `TestReviewShowsAFailedFirstRoundCountsAsALook` holds the present behaviour.
- **Restart with three low nodes:** not cured, by decision. The text says so ("With three low nodes that is not enough"): nothing is lost, no slot stays open, and more disk ends it. It matters only once trims are on.
- **The smaller rule** (one PROGRESS alone) waits for the next wire version, also by decision.
- **Before you close it,** move these three into the task that turns on the first trim (`hb5`, "before the first trim"). They are conditions of trims, not of `8l5`.
- **Run here:** `TestWriteFloor`, `TestWriteFloorWithoutAnAnswer`, `TestReviewThreeDisksAtTheFloor`, `TestTwoLowNodesFreeEachOther`, `TestReviewARestartBetweenTwoLowNodes`: pass.
- **Local VMs:** ZFS's answers near its limit were measured in one (0.12 MiB late). A pair adds nothing.

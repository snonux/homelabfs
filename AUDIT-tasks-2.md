# Audit of 16 tasks, 2026-12-26

> **What:** what is still missing before each of 16 tasks can be closed, checked against `origin/main` 15e5d582b.
> **When:** before you close one of them or plan the night. Drop this file at a merge.
> **Sections:** Result; Table; Order for the night; Evidence per task; Stale text; Limits of this audit.

## Result

- **Three can be closed now:** `uk5`, `tg5`, `8l5`. First carry over the points named in their sections.
- **One more can be closed tonight:** `fl5`, after one run in the local VM pair, if its reviewer or the owner accepts the pair as D6's "lab window".
- **The other twelve cannot.** Eight are LARGER, four are BLOCKED. Small pieces of `mc5` and `rc5` fit into the night, but they close nothing.
- **Do not clean the dataset of the power-cut run r6 on f3:** its 12 `daemon.log` have not been read (`rc5`, point 3).

## Table

"VM pair": would the two local VMs prove what the task's host step asks for?

| Task | Verdict | What is left | VM pair |
|---|---|---|---|
| uk5 | **CLOSE NOW** | Nothing. One hint goes to `tk5` | not needed |
| tg5 | **CLOSE NOW** | Nothing. READDIR goes to `9d5` | not needed |
| 8l5 | **CLOSE NOW** | Nothing. Three conditions of trims go to `hb5` | not needed |
| fl5 | **ONE SMALL STEP** | One run with `remove_old_workspaces` on, and a word that the pair counts | yes, but not f3's speed |
| mc5 | LARGER | Alarm, N1, N3 (small), then M1 to M8 with a kernel client | M1 to M6 yes; M7 and part of M8 no |
| hb5 | LARGER | Resync transport and driver, bootstrap, what comes before the first trim; days | no, three nodes |
| 9d5 | LARGER | Six slices up to NFS and FUSE; weeks | slice 5 only |
| cw3 | LARGER | A6 waits for `9d5`; then the baseline on f3 | A1 to A5 only |
| tr3 | LARGER | Package, target, boot order (about a day); publication needs the owner's word | all but publication and f3's boot |
| nv3 | LARGER | Snapshot tool, bundle, tested restore; 1 to 2 days, then `tr3` | ZFS part yes; zrepl and keys no |
| zb5 | LARGER | Four features, each with a design | mounts only |
| 9b5 | LARGER | No configuration gives a daemon a producer; seven points of the producer | no, three nodes |
| rc5 | BLOCKED by f3 | r6's logs, f3's disk, cuts on the canary's build; also small steps | point 1 yes; 3 and 4 no |
| aw3 | BLOCKED by `r15`, `205`, `ad5`, `jr3`, then f3 | The native run on three guests | no |
| o15 | BLOCKED by `205`, then f3 | Event sink, recovery client, four SEC checks | SEC09 in part |
| ov3 | BLOCKED by `cw3`, `nv3`, `ad5`, f3 | All exercises | scripts and a restore only |

## Order for the night

**First, about 15 minutes:** close `uk5`, `tg5` and `8l5` and write their carry-overs into `tk5`, `9d5`, `ad5`, `zl5` and `hb5`.

**Then side by side.** One file is shared: a new README under `docs/lab/results` needs its line in `tools/docs/doc_index.py`, so A and C both add one there.
The second of them to merge keeps both lines and runs `doc_index.py write` again. All other files are apart.

| Step | Closes | Files | Needs |
|---|---|---|---|
| A `fl5` window | `fl5` | `docs/lab/results/<new>`, `docs/spec/Durability/06-old-workspaces.md` | the VM pair; the word on D6 |
| B `mc5` slice 3, N1, N3 | nothing | `docs/ops/alerts/*`, `internal/metrics/supervisor.go`, `internal/daemoncli/supervise*.go`, `docs/spec/CSI-supervisor.md`, `docs/design/Restart-after-kill.md` | `promtool` |
| C `rc5` power-offs on a full dataset | nothing | `docs/lab/results/<new>`, `docs/lab/Power-cut.md`, `docs/lab/Power-cut-trim-window.md`, `docs/Trim-runbook.md` | a FreeBSD VM that is not A's |
| D `rc5` reasons in the judge | nothing | `internal/powercut/daemon.go` and its test | nothing |

- **VMs:** C switches its VM off six times, so it must not be A's. If the laptop has no room for a third VM, or the canary's day runs on the pair, do A and C one after the other.
- **Branches on their way to main:** the eleven that looked active to me (among them `next-stack-4`, `cl5-traces`, `canary-load-steps`) change no file of A to D. Of 57 unmerged branches with a commit since
  2026-12-24, some review branches touch C's `Power-cut*.md` (`tk5-review-2`, `rc5-r6-review`), as does `mb5-5c-on`; `fl5-review-2-tests` touches A's spec page. 142 more could not be compared here (short history). Look again at the merge.
- **If agents are left over** (closes nothing): READDIR for `9d5`, the tool with fake tests for `nv3`, the package target for `tr3`. I would leave o15's event sink: it waits for `205`, and `cl5` changes the same file (`replserve.go`).

### Prompt A: fl5

```text
Task fl5, last condition D6 (docs/spec/Durability/06-old-workspaces.md, "Not done"). Branch fl5-pair-window from origin/main.
Only the local VM pair (FreeBSD 15.1 with ZFS, Rocky 9.9); no f3, no production. Write the short run sheet first and have it reviewed.
Set up nfs-serve in a jail under nfs-supervise, on a new disposable dataset with a small quota, with "remove_old_workspaces": true.
nfs7-serve.sh does not write that key, so use a configuration of your own.
From Rocky, fill the volume to NO_SPACE with files whose SHA-256 you keep. Then three clean stops and starts, one SIGKILL and start, one ZFS snapshot and start.
After each start record: boot or pid, workspaces before and after, free bytes, seconds until it serves, what the log says it removed, and all SHA-256 again.
PASS: every start serves within the tool's limits, no acknowledged file is lost, old workspaces go, the evidence of the kill stays as the spec says.
Put the evidence into docs/lab/results with a README that says "local pair, not f3", and what it does not show (f3's disk speed). The key stays off by default.
Run the docs checks and the quick set, push, ask for an independent review. The reviewer says whether the pair counts as D6's window. Keep failed resources.
```

### Prompt B: mc5

```text
Task mc5: slice 3, N1 and N3. Branch mc5-slice-3 from origin/main. Read docs/design/Restart-after-kill.md and REVIEW of branch mc5-review-2. No lab.
N1: supervise_serve.go, child.sameProgram calls os.Stat in the supervisor's loop. Bound it (`within`, or another way that keeps signals and the deadline alive). Test: a look that hangs, and a SIGTERM that still works.
N3: supervise_verdict.go, against(): after SIGUSR1 killed.json must name SIGUSR1, also if the daemon was never ready or was being ended. One table test for each case.
Slice 3: the supervisor's textfile gets a series that says "killed, and the one automatic restart is used"; it stays until an operator's SIGHUP. No daemon reply may carry it.
Add the rule HomelabFSDaemonKilled (page) and its promtool test: it fires after a restart that worked, and not after a clean stop. Run promtool; if it is missing, say so and do not call it passed.
Update docs/spec/CSI-supervisor.md ("Alarms") and Restart-after-kill.md. The key nfs_restart_after_kill stays off.
Own tests plus `python3 tools/quickset.py origin/main`, at most 5 minutes. Push and ask for one independent review. mc5 stays open for M1 to M8.
```

### Prompt C: rc5, power-offs on a full dataset

```text
Task rc5, point 1 of "Before the key is set" (docs/lab/Power-cut-trim-window.md). Branch rc5-zfsfull from origin/main.
Read docs/lab/Power-cut.md, the part on the undo of half a frame, and the head of tools/lab/power-cut-vm.sh.
Use a disposable FreeBSD VM with ZFS of its own, not the pair of fl5. No f3. The VM's disk must honour flushes; write down how it is attached.
Build segment.test for FreeBSD from the commit under test and note the commit. That document asks for the same commit as the lab runs: say if it differs.
Run power-cut-vm.sh with --last 3 and the case zfsfull: 3 power-offs at "undone" and 3 at "failed", each on a new dataset.
Each round needs both boots (they differ) and the acknowledged count N. A round without one of them does not count.
"undone" must pass. "failed" may only say "incomplete journal tail", with all N records in front of it. Anything else is a FAIL: keep it and stop.
Evidence into docs/lab/results with a README; update the three texts, also the stale lines 22-27 of docs/Trim-runbook.md. The key stays off.
Docs checks, push, ask for an independent review. rc5 stays open.
```

### Prompt D: rc5, reasons in the judge

```text
Task rc5, a finding of the r6 review (REVIEW-rc5-r6.md on rc5-r6-review, F2). Branch rc5-daemon-reasons from origin/main. No lab.
internal/powercut/daemon.go, checkDaemon never fills Reused, Fallback, Block and Unverified; verify.go:166 does it for rounds without a daemon.
At its start the daemon logs "reuse reused=… refused=… redo_unverified=…" (internal/fsservice/reuse.go:70): fill the fields from daemon.log. Do not open the volume a second time, and do not change the daemon.
What the daemon does not say stays unknown and is named as unmeasured, never as harmless.
Tests: a reused store, a refused one with its reason, and a log that says nothing. The judge must not become milder: run the judge over the r6 evidence before and after and compare.
Change only daemon.go and its test. If the judge needs more, stop and describe it.
Own tests plus `python3 tools/quickset.py origin/main`, at most 5 minutes. Push and ask for an independent review. rc5 stays open.
```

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
- **Carry over to `tk5`** (by reading, not run): `canary_eval.py:401` takes any file with the words of a private key for a key, and the evaluator's own source has
  these words. So a run that keeps the evaluator among its reviewed copies comes out INCONCLUSIVE. On main the driver does not copy it yet (`TOOLS`, `canary-window.sh:81`).
  It can only block a pass, never give a wrong one. The cure is on `canary-load-steps` (8e16faf2b), marked there as work in progress.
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
| Before the first trim: F2, F3, F4 of the archive's review, the dropping rule, S1's command | F3 MET (floor for copies and receiver checkpoints). F2, the append through a spool: OPEN, "Proposal, not built" (:317). S1's command: OPEN, "Not built" (:354-372). The dropping rule: OPEN, step 5 of the order at :354. F4 (a `statfs` that hangs): not checked, take it as OPEN |
| Before `AdvanceResync` is wired: `installRoot` syncs its directory | MET in the code: `internal/replication/receiver/resync.go:594-598` syncs it for an artifact that is already there. The text ("Before any lease holder" 16) still says "not fixed", and I found no test that cuts the power there: OPEN as proof |

- **Left:** the resync's transport and driver, the bootstrap, and the points before the first trim, each with a durability review. Several days.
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

### 9d5: LARGER

| Condition | State |
|---|---|
| Path A, B, C behind a key that is off | MET: `all_origin_client_io`; `TestClientIOOperations`, `TestClientIOWriteIsHeldByAllThree` |
| A client of the daemon can use it | OPEN: `docs/spec/Configuration.md` (about :193) "Nothing in the daemon calls it yet: no mount, no NFS, no socket"; `internal/daemoncli/nfskeys.go:86` excludes the NFS keys with it |
| The slices of `docs/design/Core-client-io.md:534` | OPEN: READDIR of 2b, 3 (O is A), 4 (`Sync`), 6c to 6e (6e with `ad5`), 5 (NFS), 7 (FUSE) |
| "Still open" 1 to 9 there | OPEN: among them a client's own request ID and a write that waits for ever |
| Ways to end a loss | way 1 MET; ways 2 to 4 only proposed (`docs/design/Core-client-release.md:373`). C1 of its review is `cl5`, not on main yet |

- **Left:** six slices, weeks. READDIR is the only piece of about 2 h; it closes nothing.
- **Local VMs:** a kernel client in front of slice 5, yes. The path itself needs three nodes.

### cw3: LARGER

| Condition | State |
|---|---|
| Adapter A1 to A5 | Built, off: `internal/smokeadapter`, `cmd/hfs-smoke-adapter`. Never used on a real host: OPEN as proof (`docs/Live-smoke-runner.md:553-575`) |
| A6: `replicas-ready`, L07, L08 | OPEN, waits for `9d5`: a volume behind NFS has no replicas, and these checks are mandatory, so the baseline cannot pass |
| `health-before` | OPEN: the same document, :250-256 |
| Findings S1 to S5, N1, N2 | MET: 3a3c12a4 |
| The baseline run on f3 | BLOCKED by f3 and by A6 |

- **Local VMs:** a pair proves A1 to A5 over SSH on real FreeBSD and Rocky (preflight, create, L01 to L06, L09, L10). It does not prove A6, f3's free memory or bhyve. A useful rehearsal, not a small step.

### rc5: BLOCKED (by f3)

| Condition | State |
|---|---|
| Refusal together with replication | MET: `docs/spec/Configuration.md:338`; `TestTrimRefusesReplication` (`internal/daemoncli/trim_test.go:420`) |
| Daemon key, off | MET: `docs/spec/Configuration.md:330` |
| Runbook | MET: `docs/Trim-runbook.md`; its lines 22-27 are stale (they say that the window has not run) |
| Tests of `4d5` | MET: `internal/storage/redo_identity_faults_test.go` |
| D45-1 | OPEN: `docs/NFS-guest-path.md:125` |
| The background pass compares `identity.json` with the index | OPEN: I found no such look in `internal/fsservice/background_pass.go` |
| Mutants of `d55` | Not checked; take it as OPEN |
| Power-cut window with trims | MET: `docs/lab/results/20261225-power-cut-r6`, reviewed (`REVIEW-rc5-r6.md` on `rc5-r6-review`) |

Before the key is set on a canary (`docs/lab/Power-cut-trim-window.md`, "Not shown"):

| # | Point | State |
|---|---|---|
| 1 | Undo of half a frame on a full dataset, 3 + 3 power-offs | OPEN. "A VM is enough": `power-cut-vm.sh ... zfsfull` |
| 2 | The cuts again on the canary's build | BLOCKED by f3, unless the canary is built from `8853cefe` |
| 3 | The 12 `daemon.log` of r6, read before the dataset is cleaned | BLOCKED by f3: they are in the guest. **Do not clean that dataset before** |
| 4 | f3's disk honours a flush | BLOCKED by f3 (hardware) |
| 5 | Plan, driver and evaluator of a canary with `trim` | OPEN, after the first canary |

- `1m5` (PASS) is on main; its finding is `2m5`, on `next-stack-4`.
- The judge gets no reason from the daemon's rounds: `internal/powercut/daemon.go` never fills `Reused`, `Fallback`, `Block` or `Unverified`; `verify.go:166` does for the others. OPEN, small.
- **Local VMs:** one FreeBSD VM closes point 1 and rehearses 2. It says nothing about 3 and 4.

### aw3: BLOCKED (by other tasks, then by f3)

| Condition | State |
|---|---|
| Plan, driver and conformance suite | MET: `tools/lab/native-txn-plan.md`, `native-txn-plan.py`, `internal/txconformance` |
| Transactions in the daemon | OPEN, `r15`: `NewTransactionService` is reached only through `internal/normalnode/run_service.go:125`, without a daemon behind it |
| The core on three guests | BLOCKED by `205`, `ad5`, `jr3` |
| The native run on hfs-test0 to 2 | BLOCKED by f3 |

- **Local VMs:** no. It needs three FreeBSD guests with several mounts at once.

### tr3: LARGER

| Condition | State |
|---|---|
| Package of the daemon and its build target | OPEN: `docs/Packaging-and-rollout.md:78` "Packaging is planning only"; no target in `magefile.go`, no `+MANIFEST` |
| rc.d script | Part: `deploy/nfs-supervise/homelabfs_supervise` is an example that nothing installs |
| Boot order against ZFS, network and mounts | OPEN: never tested |
| Publication | BLOCKED by the owner's word: the package repository lies on production infrastructure |
| After `aw3` | BLOCKED by `aw3`, if the order in the task still holds |

- **Local VMs:** a FreeBSD VM proves build, install, start, stop, removal and boot order. It does not prove publication or f3's own boot. About a day in all; the first piece closes nothing.

### nv3: LARGER

| Condition | State |
|---|---|
| Tool: snapshot, hold, transfer | OPEN: no such tool; `zfs snapshot` is only in `tools/lab/power-cut-guest.sh:140` and in tests |
| Bundle of the artifacts with checksums | OPEN |
| Restore into separate datasets, tested | OPEN: `docs/spec/Backup-policy/01-policy.md` "No canary restore has passed"; `restore.Validate` (`internal/snapshot`) has no production caller |
| Negative tests with a false executor | OPEN |
| Rollback with a real release | BLOCKED by `tr3` |

- **Local VMs:** a pair proves snapshot, hold, send and restore with ZFS. It does not prove f3's zrepl, its keys or the received side. The tool with its fake tests can be written now, 1 to 2 days.

### zb5: LARGER

| Condition | State |
|---|---|
| Read-only views | MET: `docs/spec/CSI-views.md`, `TestK05ReadOnlyView` |
| Several volumes | MET by `lc5`: `internal/csidriver/hosts.go` |
| Subtree views | OPEN: refused, `internal/csidriver/controller.go:103` "not served yet (D8)" |
| Several views of one volume in one daemon | OPEN: `docs/spec/CSI.md`, the list from about :245 |
| Read-only on several workers | OPEN: needs a new form of the claim |
| Certificates | OPEN: nothing checks that each daemon has its own CA (`docs/spec/CSI.md:263`); issue and renewal are not designed |

- **Left:** four features, each with a design and a review. Better: one task each.
- **Local VMs:** they prove the mounts. They do not prove kubelet or several workers.

### 9b5: LARGER

| Condition | State |
|---|---|
| Holder behind a key that is off | MET: `TestSnapshotHolderKey`, `TestSnapshotKeyAbsent` (`internal/daemoncli/snapshotserve_test.go`) |
| Closure gate; R2, R3, R4; transition and new authority end the barrier | MET: `internal/normalnode/snapshot_gate.go`; `barrier/review_9b5_test.go:53-122`, `barrier/transition_test.go:19`; `TestSnapshotInstallEndsTheBarrier`, `TestSnapshotNextSequencerEndsTheSet` |
| The producer is connected | Part: `TestCheckpointCapturerServesTheBarrier` |
| A daemon can make a snapshot | OPEN: **no configuration gives it a producer**. `all_origin_checkpoints` needs `all_origin_client_io`, which excludes the holder (`internal/daemoncli/w1keys.go:86-89`). Every barrier is refused (`TestSnapshotRefusedWithoutAProducer`) |
| Rest of the producer | OPEN: `docs/spec/Checkpoints-W3-producer.md`, "Not done" 2, 7, 10, 12, 14, 15, 16 |

- **For the owner:** if the title means only the holder, move the last two rows to a new task and close this one. As it is written, it is not done.
- **Local VMs:** no; `cb5` is its lab step and needs three nodes.

### o15: BLOCKED (by 205, then f3)

| Condition | State |
|---|---|
| Order | BLOCKED: `docs/Direction.md:77` lets e65, m15, n15 and o15 wait for `205` |
| Events of a daemon with replication reach a sink | OPEN: `transport.Config.SecurityEvents` and `authz.SetEventHook` have no caller there (`docs/Security.md`, "EW4"); only the CSI host API has a sink |
| A client for the recovery level | OPEN: `docs/spec/Administration.md:500-540` |
| SEC01, 03, 09, 10 on the real topology | BLOCKED by f3: `docs/Security.md:243-252` |

- **Local VMs:** they show SEC09 in part (key of the dataset absent, encrypted restore). They do not show WireGuard or the hosts' real topology.

### ov3: BLOCKED (by cw3, nv3, ad5 and f3)

| Condition | State |
|---|---|
| Baseline smoke first | BLOCKED by `cw3` |
| Backup and restore exercise | BLOCKED by `nv3` |
| Takeover and fencing exercise | BLOCKED by `ad5` and by fencing on real hosts |
| Loss of a host or of power | BLOCKED by f3 and hardware |

- CN1 to CN12 of the canary do not cover it. **Local VMs:** they rehearse the scripts and a restore; power, fencing and takeover stay unproven.

## Stale text

- `docs/Trim-runbook.md:22-27`: the power-cut window "is prepared and has not run". r6 ran and passed.
- `docs/spec/Checkpoints-W3-daemon-wiring.md`, "Before any lease holder" 16: `installRoot` is "not fixed". The code syncs the directory now.

## Limits of this audit

- **Not run:** the full suite, race runs, `promtool` (not installed here), and anything on FreeBSD, ZFS or a host. For evidence of such runs I read the files on main.
- **Run on main, all passed:** the four evaluator modules (136 tests); the client tests of `tg5` in `normalnode` and `sequencer`; the write-floor tests of `8l5`. Without `-race`.
- **One failure on a branch:** `test_canary_loadsteps` on `canary-load-steps` fails or runs out of time in this container (status 90, "RESULT STOP load"). I did not find the cause. It belongs to `tk5`.
- **Not finished:** the reviewer's tests on `vk5-gaps` and `wk5-cures`; one of the two runs was cut off by my time limit. `uk5` does not rest on them.
- **Docs checks:** links and sizes pass. `doc_index.py check` fails because this file is not in the index; I changed nothing else, and the file is dropped at a merge.
- Points marked "not checked" count as OPEN. Sizes are estimates.

# Canary plan, part 3: evidence and verdict (CN6, task uk5)

What was built for step 6 of [the canary plan](../Canary-plan.md): what a run's evidence directory holds, the form of
every file, also of those whose writers do not exist yet, and how the verdict is computed. Off the lab, 2026-12-25.

| File | What |
|---|---|
| `tools/lab/canary_eval.py` | `evaluate DIR [--json]`: the verdict. `files`: the list below. `sums DIR`: writes `SHA256SUMS`, once |
| `tools/lab/test_canary_eval.py` | A whole run made with the real workload on a local directory, then every file missing, cut and changed |

Tests: `python3 -B -m unittest discover -s tools/lab -p 'test_canary_eval.py'` (25 s); the quick set does not run it.

The evaluator reads the files of one directory and nothing else: no host, no program, no clock. Its output holds no
path and no time of its own, and no list is taken in the order the directory gives it: the same files give the same
bytes on any machine. Exit status: 0 `PASS`, 1 `FAIL`, 3 `INCONCLUSIVE`, 2 usage.

## The verdict

| | When |
|---|---|
| `FAIL` | A whole file shows it, whatever else is missing: an acknowledged entry or file lost or changed (in a lifetime's RESULT, in the check after a planned failure, in the last check, or as `FAILED` or `BAD` in the log); a smoke workload failed or the smoke used more than 2,000 operations; the daemon ran another binary than the plan's; a limit of the watcher was broken; a round took more than 60 s, or the client said "not responding", outside a planned failure; a planned failure was not survived or one of its facts is bad |
| `INCONCLUSIVE` | Nothing of that kind, but a file is missing, cut, changed or not named in `SHA256SUMS`; a step has no result or another than `rc=0`; anything is `unknown`; a value was not recorded; the state after is not the state before |
| `PASS` | Every file is there and whole, and every value is good |

- **A file that is not the one `SHA256SUMS` names is not read.** What it says is not known, so it is `INCONCLUSIVE`. Damage
  can therefore turn a `FAIL` into `INCONCLUSIVE`, never anything into `PASS`. Without a whole `SHA256SUMS` the files are
  read, a `FAIL` in them counts, and the run is `INCONCLUSIVE` at best.
- **Damage of the log is not a loss.** The workload's check calls a damaged log line `fail`, because on the client the
  log is its only witness. In the evidence that is a changed file: `INCONCLUSIVE`. `FAILED` and `BAD` lines stay `FAIL`.
- **Unknown for good.** A line of the log torn between two rounds, and a `CHECK` that no result follows
  ([part 2](02-workload.md)), are `INCONCLUSIVE` whatever the last check says: a failure may have been seen and lost.
  Every reason is printed; none is taken for "only a cut round".
- `sums` refuses a second call and a link; `README.md`, the report, is written after the verdict and is not in the sums.
- A file ending in `.bin`, or holding a private key's first line, makes the run `INCONCLUSIVE`: it does not belong there.

## The files

NN counts the workload's lifetimes from 01; `Fn` is F1, F2, F3. Times are `YYYY-MM-DDTHH:MM:SSZ`. Every text file ends
with a line end, or it counts as cut. JSON files are one object.

| File | Written by | Form, and what is good |
|---|---|---|
| `SHA256SUMS` | CN6, `sums`, when the run has ended | `HASH  NAME` for every other file but `README.md`, names relative with `/` |
| `plan.json`, `plan.sha256` | CN5 | `run` (`canary-YYYYMMDD-rN`), `binary_sha256`, `min_rounds` (1 to 300), `artifacts` (name to hash); `HASH  plan.json` |
| `reviewed/NAME` | CN5 | The reviewed copy of every artifact, with the plan's hash |
| `nfs-status.json` | CN5 | `serving` true, `binary_sha256` as the plan, `logical_bytes` 67108864 |
| `journal` | CN5 | `TIME intent STEP`, then `TIME result STEP rc=N`, for `check prepare smoke-before restart smoke-after watch F1 F2 F3 stop-workload remount final-check cleanup`, in this order, each once, every `rc=0`. `watch` ends when the watcher was started |
| `state-before.json`, `state-after.json` | CN5 | The lists `vms`, `datasets`, `listeners`, `pf_rules`: equal |
| `smoke/NAME.out`, `smoke/use.json` | CN5 | The nine outputs of `canary_smoke.py`'s list; `before`, `after`: the history's operations around the smoke |
| `workload/acks.log`, `acks.log.run` | CN4 | The log, begun with the plan's `run` as `--seed`; it ends with a `STOP`; the identity beside it |
| `workload/paced-NN.out` | CN5 | The output of every lifetime, as many as the log has `START`s; each `pass`, `direct`, with `skipped_rounds`; the last one saw every round of the log; not more than one round skipped for ten that ran |
| `workload/check-final.out` | CN5 | The last check, on a fresh mount: `pass`, `direct`, as many rounds as the log, none cut, at least `min_rounds` complete |
| `watcher/minutes.jsonl` | CN7 | See below |
| `failures/Fn.json`, `failures/Fn-check.out` | CN8 | See below; the output of `check` after each failure: `pass`, `direct` |
| `client/kernel.log` | CN5 | The guest's kernel log, each line begun with its time; the last line is `END`. "not responding" only inside a planned failure's time in the journal |
| `driver.log`, `daemon.log`, `metrics.prom` | CN5, CN7 | Kept and summed; not judged |

**The watcher's minutes (CN7).** One JSON line a minute with exactly `at`, `rss_bytes`, `swap_bytes`,
`history_operations`, `dataset_used_bytes` (whole numbers), `serving`, `heartbeat` (true or false). The last line is
`{"end": TIME, "minutes": N}` with the number of lines before it; without it the file is cut. `FAIL`: memory at or over
512 MiB, any swap, history at or over 80% of 16,384, dataset over 2.5 GiB, or not serving or no heartbeat outside a
planned failure. `INCONCLUSIVE`: more than 180 s without a line, counted without the seconds a planned failure covers
(in F3 the watcher pauses), from the journal's `watch` to the result of `stop-workload`; or memory that rises: the mean
of the last full hour more than 32 MiB over the mean of the second hour. Inside a planned failure the numbers may be
`null`. The plan's "watch" at 256 MiB and 60% is the watcher's own business and not judged here.

**A planned failure (CN8).** `{"failure": "F1", "ok": true, "began": TIME, "ended": TIME, "facts": {...}}`. A fact of
the wrong type counts as not recorded. 900 s of watching lie between the end of one and the start of the next.

| | Facts, and what is good |
|---|---|
| F1 | `daemon_status` 137, `daemons_ended` 1, `ready_seconds` at most 100, `writes_resumed_seconds` at most 120 |
| F2 | `link_down_seconds` 55 to 90, `link_up` true, `daemon_restarted` false, `io_errors` 0, `writes_resumed_seconds` at most 120 |
| F3 | `pin_clear`, `same_kernel`, `mounted`: true |

The time in which a round may wait and the client may say "not responding" is the step's time in the **journal**, from
its intent to its result; a failure without a result excuses nothing after its start.

## Not checked

No file of a real run exists: every form above is a definition that CN5, CN7 and CN8 build to, and CN9's rehearsal is
the first to produce them. Whether the watcher can keep to one line a minute in F3, and what Rocky's kernel log looks
like with times, is not known. The tests ran on ext4 and on a real btrfs (a loop device in a mount namespace of its own).

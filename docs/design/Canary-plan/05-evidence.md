# Canary plan, part 5: evidence and verdict (CN6, task uk5)

> **What:** what a canary's evidence directory holds, the form of every file, and how `canary_eval.py` computes the verdict.
> **When:** before writing a tool that produces one of the files (CN5, CN7, CN8), before reading a verdict, before changing a limit.
> **Sections:** the verdict; the files (numbers and clocks, the journal, the workload, the watcher's minutes, f3's swap, a planned failure, the excuse); not checked.

What was built for step 6 of [the canary plan](../Canary-plan.md): what a run's evidence directory holds, the form of
every file, also of those whose writers do not exist yet, and how the verdict is computed. Off the lab, 2026-12-25.

| File | What |
|---|---|
| `tools/lab/canary_eval.py` | `evaluate DIR [--json]`: the verdict. `files`: the list below. `sums DIR`: writes `SHA256SUMS`, once |
| `tools/lab/test_canary_eval.py` | A whole run made with the real workload on a local directory, then every file missing, cut and changed |

Tests: `python3 -B -m unittest discover -s tools/lab -p 'test_canary_eval.py'` (25 s); the quick set does not run it.

The evaluator reads the files of one directory and nothing else: no host, no program, no clock. Its output holds no
path and no time of its own, and no list is taken in the order the directory gives it: the same files give the same
bytes on any machine, in plain ASCII: a reason that holds another byte or a line break is written as Python's
`ascii()` writes it. Exit status: 0 `PASS`, 1 `FAIL`, 3 `INCONCLUSIVE`, 2 usage, 4 the evaluator itself crashed, 5 it
could not run or could not write its output (a module missing, a full disk, a reader that is gone): 4 and 5 are no
verdict, and never 1. Content that a part cannot judge (a file over 64 MiB, JSON nested too deep, a name that is no text) is a gap
of that part.

A part shows the same reason once with its number, and at most 20 of a kind with the number of the others (review
vk5, W12): a file of rubbish makes no output of its size. Beside the verdicts the output has `NOTE` lines, also on `PASS`: how long the run was watched against the plan's
`watch_hours`, and for memory the two hours compared and the bytes an hour, or that it was not judged.

## The verdict

| | When |
|---|---|
| `FAIL` | A whole file shows it, whatever else is missing: an acknowledged entry or file lost or changed (in a lifetime's RESULT, in the check after a planned failure, in the last check, or as `FAILED` or `BAD` in the log); a smoke workload failed or the smoke used more than 2,000 operations; the daemon ran another binary than the plan's; a limit of the watcher was broken; a round took more than 60 s, or the client said "not responding", outside a planned failure; a planned failure was not survived or one of its facts is bad |
| `INCONCLUSIVE` | Nothing of that kind, but a file is missing, cut, changed or not named in `SHA256SUMS`; a record or output is of another run or another time; a step has no result or another than `rc=0`; anything is `unknown`; a value was not recorded; the state after is not the state before |
| `PASS` | Every file is there and whole, and every value is good |

- **A file that is not the one `SHA256SUMS` names is not taken.** What it says is not known, so it is `INCONCLUSIVE`. Damage
  can therefore turn a `FAIL` into `INCONCLUSIVE`, never anything into `PASS`. Without a whole `SHA256SUMS` the files are
  read, a `FAIL` in them counts, and the run is `INCONCLUSIVE` at best.
- **Such a file is still looked at, apart** (review uk5, E3). If it tells a loss as it is, the output says
  `NOT TAKEN: a file that was changed after the sums tells a loss: ...`, and one line before `RESULT` names every
  file that was not taken. The verdict does not change.
- **Every whole line counts first.** A limit broken in a line of the watcher is `FAIL` also if the file has no end
  line or the journal is gone; a `FAILED` in a log whose last line is torn is `FAIL`. A value that was only not
  recorded (the binary's hash) is `INCONCLUSIVE`, not `FAIL`.
- **Damage of the log is not a loss.** The workload's check calls a damaged log line `fail`, because on the client the
  log is its only witness. In the evidence that is a changed file: `INCONCLUSIVE`. `FAILED` and `BAD` lines stay `FAIL`.
- **Unknown for good.** A line of the log torn between two rounds, and a `CHECK` that no result follows
  ([part 2](02-workload.md)), are `INCONCLUSIVE` whatever the last check says: a failure may have been seen and lost.
  Every reason is printed; none is taken for "only a cut round".
- `sums` refuses a second call and a link; `README.md`, the report, is written after the verdict and is not in the sums.
- A file ending in `.bin`, or holding a private key's first line, makes the run `INCONCLUSIVE`: it does not belong there.

## The files

NN counts the workload's lifetimes from 01; `Fn` is F1, F2, F3. Times are `YYYY-MM-DDTHH:MM:SSZ`. Every text file ends
with a line end, or it counts as cut. JSON files are one object. **Every file of the table is required** (review uk5,
E1): one that was never there is `INCONCLUSIVE`, although `SHA256SUMS` does not name it either.

**Numbers and clocks** (review uk5, E2 and the forms):

- Every number of seconds or bytes is a whole number. A time span is rounded up; `4.2` counts as not recorded.
- Each time is written by the clock of the machine that writes the file:

| Clock | Files |
|---|---|
| Workstation | `journal`, `clocks.json` |
| f3 | `watcher/minutes.jsonl`, `failures/Fn.json` |
| Rocky | `workload/acks.log`, `began` and `ended` in every RESULT of the workload, `client/kernel.log` |

- `check` compares the three once and writes `clocks.json`: `{"run": RUN, "f3_seconds": N, "rocky_seconds": N}`, that
  machine's clock less the workstation's. More than 5 s either way is `INCONCLUSIVE`. Every comparison across two clocks
  allows these 5 s (`CLOCK`); the differences themselves are not applied.
- **Every record names its run**: `run` in `clocks.json`, `smoke/use.json`, `failures/Fn.json` and the end line of the
  watcher; `seed` (the plan's run) and `ident` (the identity in the first line of `acks.log`) in every RESULT of
  `paced` and `check`, with `began` and `ended` in seconds since 1970. An output with another seed or identity is
  not taken. The smoke outputs are the existing workloads' and stay as they are.

| File | Written by | Form, and what is good |
|---|---|---|
| `SHA256SUMS` | CN6, `sums`, when the run has ended | `HASH  NAME` for every other file but `README.md`, names relative with `/` |
| `plan.json`, `plan.sha256` | CN5 | `run` (`canary-YYYYMMDD-rN`), `binary_sha256`, `min_rounds` (1 to 300), `pace_seconds` (1 to 3,600), `watch_hours` (1 to 48; 24 for the canary, less for a rehearsal: from the intent of `watch` to the result of `stop-workload`), `artifacts` (name to hash); `HASH  plan.json` |
| `reviewed/NAME` | CN5 | The reviewed copy of every artifact, with the plan's hash; a file there that the plan does not name is `INCONCLUSIVE` (W11) |
| `nfs-status.json` | CN5 | `serving` true, `binary_sha256` as the plan, `logical_bytes` 67108864 |
| `journal` | CN5 | `TIME intent STEP`, then `TIME result STEP rc=N`, for `check prepare smoke-before restart smoke-after watch F1 F2 F3 stop-workload remount final-check cleanup`, in this order, each once, every `rc=0`. `watch` begins before the workload and the watcher are started and ends when both run; a step `Fn` holds the failure and the check after it; 900 s lie between the result of one and the intent of the next |
| `clocks.json` | CN5 | See above |
| `taken.list` | CN5 | See below (E9) |
| `state-before.json`, `state-after.json` | CN5 | The lists `vms`, `datasets`, `listeners`, `pf_rules`: the same entries, in any order |
| `smoke/NAME.out`, `smoke/use.json` | CN5 | The nine outputs of `canary_smoke.py`'s list; `before`, `after`: the history's operations around the smoke |
| `workload/acks.log`, `acks.log.run` | CN4 | The log, begun with the plan's `run` as `--seed`; it ends with a `STOP`; the identity beside it |
| `workload/paced-NN.out` | CN5 | The output of every lifetime, as many as the log has `START`s; each `pass`, `direct`, with `skipped_rounds`, made between the intent of `watch` and the result of `stop-workload`, as every round of the log; the last one saw every round of the log. Skipped rounds: see below |
| `workload/check-final.out` | CN5 | The last check, on a fresh mount, made inside the step `final-check`: `pass`, `direct`, as many rounds as the log, none cut, at least `min_rounds` complete |
| `watcher/minutes.jsonl` | CN7 | See below |
| `failures/Fn.json`, `failures/Fn-check.out` | CN8 | See below; the output of `check` after each failure: `pass`, `direct` |
| `client/kernel.log` | CN5 | See below |
| `driver.log`, `daemon.log`, `metrics.prom` | CN5, CN7 | Kept and summed. The last line of `driver.log` begins with `RESULT PASS` and names the run, and no line names another run; anything else is `INCONCLUSIVE` (review uk5, E8; vk5, W11); `daemon.log` has a line and no crash or dump of the Go program (`INCONCLUSIVE`); `metrics.prom` holds `homelabfs_history_use` of the operations with its number |

**What the dead-man said (`watchdog.log`, CN5; D103).** `nfs7-serve.sh` makes it with its first line, so none on f3 is an empty file here.
More than 3 words in a row that it has no reading (a `ps` without an answer, `NOT KNOWN`, `NO SIG... was sent`), each at most
600 s after the one before, are `INCONCLUSIVE`; so are a line without its time and a cut one. A line that a full disk did not take is not seen.

**The guest's kernel log (CN5).** `journalctl -k --utc -o short-iso` (or `short-iso-precise`) from before the step
`watch` to after `stop-workload`, then a line `END`. A line's time is read as `YYYY-MM-DDTHH:MM:SS`, an optional
fraction, and `Z`, `+0000` or `+00:00`; any other offset counts as no time. The driver writes two marks into the
guest's kernel log (`/dev/kmsg`): `hfs-canary-mark RUN watch` inside the step `watch` and `hfs-canary-mark RUN
stop-workload` inside that step. journald names such a line `unknown` (seen on a stock Rocky 9.9) or `kernel`; a mark
under any other name does not count. Each must be there once, at its step's time: a log without them says nothing of what
the client saw (`INCONCLUSIVE`). "not responding" outside a planned failure's time is `FAIL`.

**The longest wait** (review uk5, E6). A round from `INTENT` to `END` takes at most 60 s outside a planned failure.
A check lies between two rounds, so every `PROGRESS` and `ERROR` line of a lifetime's output is judged too: its last
field is the operation's milliseconds. Such a line has no time of its own; an operation may take 60 s and the seconds
that **one** planned failure, the longest, covers of its lifetime (`began` to `ended` of the RESULT): 900 s lie
between two failures, so no operation spans two (review uk5, E13).

**Skipped rounds** (Paul, 2026-12-25). A round whose time has passed is not run late; the log notes `SKIP N`. Of
those after a round that a planned failure held, as many are explained as the failure's own seconds make at the
plan's pace, and one more (review uk5, E10). Of the others at most one for fifty rounds that ran, and never three in a
row; more is `INCONCLUSIVE`. For a rehearsal of one hour (12 rounds) that is: no skipped round without its reason. The
outputs' `skipped_rounds` must add up to the log's.

**The pace** (E10). `plan.json` names `pace_seconds` (1 to 3,600; 300 for the canary), the workload's `--pace`.
Between two lifetimes nothing counts as skipped, so the time itself is judged: from the intent of `watch` to the
result of `stop-workload` no stretch without the begin of a round, outside the planned failures, is as long as three
rounds at that pace.

**The watcher's minutes ([CN7](06-watcher.md)).** One JSON line a minute with exactly `at` and `boot_at` (below); of the daemon `daemon_pid`,
`daemon_started` (its start time as `ps` prints it, a text), `rss_bytes`, `history_operations`, `dataset_used_bytes`,
`serving`; of f3 itself `swap_bytes`, `swap_total_bytes`, `swap_out_pages` (since the last reading), `free_bytes`,
`inactive_bytes`, `laundry_bytes`; `heartbeat`; and `guard`: true when the watcher's own readings were there (the
time since boot, the process behind the PID, the dead-man), `null` when one was not, so that a healthy run with one
failed reading is "not read" and no `FAIL` (review vk5, X5). Whole numbers, but `serving` and `heartbeat` true or false. More
lines than one a minute are allowed (the watcher writes one whenever its heartbeat changes); the times go on. The last
line is `{"end": TIME, "minutes": N, "run": RUN}` with the number of lines before it; without it the file is cut.

**f3's clock** (D99; review of 3m5, V1). `boot_at` is `kern.boottime` in seconds since 1970, which FreeBSD moves with every
step of the clock and only then, so a step shows in the next line, also after the watcher's pause in F3. From one line to
the next over 5 s is `INCONCLUSIVE`. The planned failures' records then lie at another time than the journal's steps, so
where a record cannot be used, its step may excuse as many seconds more, both ways: what happened near a failure is
`INCONCLUSIVE`, far from each it stays `FAIL`.

**Each value is judged by itself** (review uk5, E11); nothing in a line hides another value of it.

- `FAIL`, at any time, also inside a planned failure and beside values that were not read: memory at or over 512 MiB,
  history at or over 80% of 16,384, dataset over 2.5 GiB. Outside a planned failure also `serving` false, and
  `heartbeat` false in a line where every value was read.
- **Not read** is `null` (also `serving` when `nfs-status` gave no answer), and its line has no heartbeat. Such lines
  are counted **together, whatever value it was** (D40; the operator, 2026-12-25; review vk5, W15): at most **one line of
  fifty**, and **never two in a row**; more is `INCONCLUSIVE`, never `FAIL`. What only the daemon can say is not
  counted while a planned failure holds it; the host's six are. `heartbeat` is never `null`.
- A field that is missing or that the evaluator does not know (a watcher of another version), and a value of another
  kind: `INCONCLUSIVE`, said once for each field; the other values of those lines are judged.
- **A new daemon** (review uk5, E14) is a line whose `daemon_pid` or `daemon_started` differs from the line before
  that had them. Anywhere outside the planned failures it is `FAIL`: the daemon died and came back by itself. Inside
  them the plan says how many begin (review vk5, W10): **one in F1, none in F2, one in F3**. More is `FAIL`; fewer is
  `INCONCLUSIVE`: the failure was not made. A step of f3's clock makes no new daemon: the watcher writes
  `daemon_started` as it read it first in a lifetime.
- `INCONCLUSIVE`: more than 180 s without a line, counted without the seconds a planned failure covers, from the
  journal's `watch` to the result of `stop-workload`; or memory that rises: the mean of the last full hour more than
  32 MiB over the mean of the second hour, **for each daemon by itself** (E5, E14); one with fewer than four hours is
  not judged, and the output says so. The plan's "watch" at 256 MiB and 60% is the watcher's own business.

**f3's swap and memory** (the operator, 2026-12-25) are the host's, not HomelabFS's: `INCONCLUSIVE`, unless something else
failed. That is: `swap_bytes` at 75% of `swap_total_bytes` or more in a line, or five lines a minute apart (240 s) that
each have `swap_out_pages` over 0 and `free_bytes` under 1 GiB. At 50% a NOTE says so. A NOTE always gives the swap at
the first and the last line, **the growth in bytes an hour**, and the most. `watcher/ended` is there only if the
watcher ended the volume: never `PASS`; `FAIL` if its reason is memory, dataset or history, else `INCONCLUSIVE`.
The look that ends a run writes a line with every value and no heartbeat: in **the last line**, if it is from 5 s
before the time in `watcher/ended` on, a missing heartbeat is the end's own and that reason decides (review vk5, W13,
X6); in any line before it, and `serving` false in any line, it stays `FAIL`.

**A planned failure (CN8).** `{"run": RUN, "failure": "F1", "ok": true, "began": TIME, "ended": TIME, "facts": {...}}`,
written on f3 with f3's clock. `began` is taken right before the first disturbing command; `ended` when the first
round after it was acknowledged (for F3: the first acknowledged write after the mount, not the mount). Both lie inside
the journal's step `Fn`. A fact of the wrong type counts as not recorded. 900 s of watching lie between the end of one
and the start of the next. The check after it, `Fn-check.out`, is made after `ended` and before the step's result,
and it saw the rounds the log had then: at least those begun before the check began, never fewer than the check before it.

| | Facts, and what is good |
|---|---|
| F1 | `daemon_status` 137, `daemons_ended` 1, `ready_seconds` at most 100, `writes_resumed_seconds` at most 120 |
| F2 | `link_down_seconds` 55 to 90, `link_up` true, `daemon_restarted` false, `io_errors` 0, `writes_resumed_seconds` at most 120 |
| F3 | `pin_clear`, `same_kernel`, `mounted`: true |

**When F1 and F2 begin** (review uk5, E15; chosen: D45). A round is due every 300 s, and `ended` is the first round
acknowledged after the failure, so a failure that begins right after a round would be "over" only 300 s later: past
the limit of its excuse and past the 120 s of `writes_resumed_seconds`, though all went well. So **CN8 begins F1 and
F2 in the last 60 s before a round is due** (300 s after the last `INTENT` of the log, which the driver reads on
Rocky right before); it does not write by itself, so that the ledger stays the workload's alone. With that a good F1
ends within about 100 s and a good F2 within about 95 s. The evaluator does not judge when a failure began against
the rounds: a failure begun at another time shows as a broken limit. F3 has 1,800 s and needs no such rule.

**`taken.list`** (review uk5, E9; a line whose file is not in the evidence is `INCONCLUSIVE`, W11). The smoke outputs, `nfs-status.json`, both states, `daemon.log`, `watchdog.log` and `metrics.prom`
name neither their run nor their time. So when the driver takes one of them, it appends a line
`TIME RUN SHA256  NAME` (the workstation's clock; two spaces before the name, as `sha256sum`): 15 lines, each name
once. The file is the one that was taken (its hash), in the plan's run, between the intent of `check` and the result
of `cleanup`; `state-before.json` inside `check`, `state-after.json` inside `cleanup`. Anything else is
`INCONCLUSIVE`. The other files name their run themselves or are bound by the plan's hashes.

**The excuse** (review uk5, E4). The time in which a round may wait, the watcher may see no daemon and the client may
say "not responding" is `began` to `ended` of `Fn.json`, and at most **300 s for F1 and F2, 1,800 s for F3**. A record
that is longer is `INCONCLUSIVE`, and the time after the limit is judged as any other. The journal's step excuses
nothing: a workstation that sleeps in a step makes the step long, not the excuse. A limit of memory, history or dataset
is `FAIL` at any time.

**A record that cannot be used** (missing, of another time, or its step has no result; review uk5, E12) can excuse
only its own step of the journal, from the intent to the result and at most the failure's limit: what only it could
excuse there is `INCONCLUSIVE`, everywhere else it is `FAIL`. A failure whose step has no intent in a journal that can
be read never began and excuses nothing: a daemon that dies before F1 is a `FAIL`, though the driver stopped there. Only
with a journal that cannot be read is the time of the failures not known at all.

**Nothing beside the run** (review uk5, E8 and E12). A name that the list (`canary_eval.py files`) does not have is
`INCONCLUSIVE`: a check that failed and was made again must not lie unseen beside the good one. An output of the
workload holds as many `PROGRESS` and `ERROR` lines as its RESULT's `operations`. `paced-NN.out` begins and ends
beside the `START` and `STOP` of lifetime NN in the log (within 1 s, the client's clock) and tells of the rounds the
log has there. A log whose first line does not give its identity is compared with no output, as if it were missing;
what the outputs tell still counts. An output of another identity is not taken, and the reason says what it tells.
The kernel log's whole lines count also when the file is cut.

## Not checked

No file of a real run exists ([part 8](08-load.md) has the writers): every form above is a definition that CN5, CN7 and CN8 build to, and CN9's rehearsal is
the first to produce them. Whether the watcher can keep to one line a minute in F3, and what Rocky's kernel log looks
like with times, is not known. The tests ran on ext4 and on a real btrfs (a loop device in a mount namespace of its own).

# Review of uk5 (CN6): the canary's evidence and its verdict

> **What:** independent review, report only, of `d25a1551` (`uk5-canary-verdict`): `tools/lab/canary_eval.py` and
> `docs/design/Canary-plan/03-evidence.md`. **Read it** before CN5, CN7 and CN8 build to the forms, and before the rehearsal
> (CN9). **Sections:** verdict, conditions, thresholds, the questions, the forms, what ran.

## Verdict: PASS with conditions

Nothing blocks the merge: no run exists yet, and nothing calls the tool. The basis is good. A file that was cut or changed after the sums never passes,
and a loss told by any RESULT is `FAIL`, whatever else is missing.

But **today a `PASS` does not prove a good run**. Files that nothing ties to the run, an excuse without a limit, and a leak that a restart
hides all end in `PASS`. E1, E2 and E4 change the forms, so they come before the authors of the other parts start.

`d25a1551` conflicts with `origin/main` `df012df4` in `docs/design/Canary-plan.md` and `tools/lab/test_canary_client.py`.

## Conditions

| # | What | Due |
|---|---|---|
| E1 | Every file of the list is required, and the kernel log has to say something | before CN5 and CN7 build to the forms |
| E2 | Every file is tied to the run and to its time | before CN5, CN7 and CN8 build to the forms |
| E3 | A `FAIL` is not hidden silently | before the rehearsal (CN9) |
| E4 | The excuse for a planned failure has a limit | before CN8 builds to the forms |
| E5 | Memory is judged before the first restart, and `PASS` says how long | before the 24 hours |
| E6 | The longest wait is judged for every operation | before the 24 hours |
| E7 | No crash, and output that cannot be faked | before the rehearsal (CN9) |

### E1. Incomplete, and still `PASS`

- **`daemon.log`, `driver.log` or `metrics.prom` was never there.** `SHA256SUMS` is made from what is there, so nobody misses it.
  "PASS: every file is there" is then not true. *Cure:* require every name of `FILES`.
- **A `client/kernel.log` with only `END`** passes. A driver whose `journalctl` failed writes just that. *Cure:* the
  driver writes a mark with its time into the guest's kernel log at `watch` and at `stop-workload`; both must be there.

### E2. From another run, and still `PASS`

- **`Fn.json` of another day.** `began` and `ended` are compared with each other only, not with the journal.
- **The outputs of another run.** `check-final.out`, `paced-NN.out` and `Fn-check.out` name no run. As many rounds are enough. Also a check from
  **before** the failure passes as the check after it.
- **The rounds at another time.** The author's own good run has its rounds on the day of the test and its journal on 2026-12-24. So the rule of
  60 s per round never meets a planned failure there.

*Cure:* `canary-client.py` puts the run's identity and its begin and end time into each RESULT. The evaluator compares the identity with
`acks.log`, `Fn.json` and the check after it with the journal's step, and the rounds with `watch` to `stop-workload`. The rounds seen by F1, F2, F3 and the last check
must not go down. All clocks (workstation, f3, Rocky) should be compared once at `check` and the difference kept.

### E3. A `FAIL` that becomes `INCONCLUSIVE`

| Case | Today |
|---|---|
| Memory passes its limit and the watcher dies with it: no end line | The limit is not told at all |
| A limit is broken and the journal is missing | The same; the text says "whatever else is missing" |
| `acks.log` ends in a torn line, as the host's death leaves it, and holds `FAILED` | "is cut"; `FAILED` is not told |
| A file was changed after the sums and tells a loss | "was cut or changed". It does not say that the content was not taken, nor that a loss stands in it |
| The other way round: `nfs-status.json` without `binary_sha256` | `FAIL`, though the value was only not recorded |

*Cure:* first take every `FAIL` from the whole lines, then judge the rest. For a changed file, look at it all the same and print loudly: "NOT TAKEN: this
file tells a loss: ...". One line before `RESULT` lists all files that were not taken.

### E4. An excuse as long as the driver likes

What a planned failure excuses is its time in the **journal**, which the workstation writes. If that sleeps in F1 (D8 of the plan expects it), the
step takes five hours. Tried: the server is away for four of them, `PASS`. The 15 minutes between two failures are counted
from `Fn.json` instead, so in the journal two may follow each other within 10 s. *Cure:* the excuse is `began` to `ended` of `Fn.json`,
recorded on f3, inside the journal's step, with a limit for each: I would take 5 min for F1 and F2 and 30 min for F3. Count the pause from the same times.

### E5. Memory

The rule compares the second hour with the last full one. But F1 **kills the daemon** in the last hours, so the last hour is that of a
new daemon. Tried: 15 MiB more every hour for 21 hours, then F1: `PASS`. *Cure:* judge from the second hour to the start of F1; a later
part by itself.

With fewer than four hours nothing is compared, and nobody is told. And a `PASS` of the 1-hour rehearsal looks like that of the 24 hours. *Cure:* the plan
names the hours, the evaluator compares them with the journal, and the output prints hours, rounds and what was not judged.

### E6. The longest wait

The 60 s hold for a round, from `INTENT` to `END`. A check lies between two rounds: a read of an hour there passes. The
`PROGRESS` lines in `paced-NN.out` have the time of each operation. *Cure:* judge those.

### E7. The operator's laptop

- **A crash ends with exit status 1, which means `FAIL`.** Tried: a sparse file of 4 GiB with 1 GiB of memory (every file is read whole), JSON
  nested 200,000 deep, a file name that is not UTF-8. *Cure:* hash in pieces, a limit for each size, one
  catch around each part (a gap), and another status for a crash.
- **The output is not the same everywhere.** With a letter such as é in a reason it depends on the encoding of the terminal, and with ASCII the tool crashes.
- **A reason with a line break** can print a line `RESULT PASS` in the middle of a `FAIL`. *Cure for both:* write reasons with `ascii()`.

Links, pipes and devices are handled: nothing outside gets into the output, and nothing hangs. Time zone and the locales C and POSIX change nothing.

## The thresholds

| | My view |
|---|---|
| 32 MiB of rising memory | Fine for one day, once E5 is cured. It lets 1.4 MiB an hour through, which reaches 512 MiB after about 12 days. So print the number, also on `PASS` |
| One skipped round for ten | **Too lax.** Of 288 it allows 28, that is 2 h 20 min without a write, at any time. The planned failures explain about five. Count what the failures' times explain, plus one for each; more is `INCONCLUSIVE`. Due with E6 |
| 60 s a round, 180 s between two minutes | Good |

## The questions

| Question | Answer |
|---|---|
| Incomplete, from another run or changed, and `PASS`? | Incomplete: yes (E1). Another run: yes (E2). Cut or changed after the sums: no. Changed with new sums: yes, no tool can see that from the files alone. Print the hash of `SHA256SUMS` in the output and commit it with the report |
| A real loss as `INCONCLUSIVE`? | Not from a whole file with a RESULT. Else yes, and not loudly (E3) |
| Order, time zone, locale | The same, but for the encoding (E7). The author has the order |
| The excuse | E4 |
| Hostile files | E7 |

## Are the forms enough for CN7 and CN8?

Almost. Missing, besides E1, E2 and E4:

- **Whole numbers.** `ready_seconds: 4.2` counts as not recorded; the text does not say that seconds are whole.
- **Whose clock** writes each time: `Fn.json` and the watcher on f3, the journal on the workstation, the kernel log on Rocky.
- **The kernel log's times.** `journalctl` writes an offset such as `+0000`, not `Z`. Name the command and the conversion.
- **Sorted lists** in `state-*.json`: the same listeners in another order are `INCONCLUSIVE`.
- **CN7:** what the watcher writes when `nfs-status` does not answer outside a failure. `null` there is a gap; `serving: false` with numbers is the `FAIL`.
- **CN8:** when F3's `ended` is: after the mount, or after the first write.

## What ran

- `uk5-review-1-tests`, on top of `d25a1551`: `tools/lab/test_canary_eval_review.py`, 24 tests, 20 marked `expectedFailure` (E1 to E7), and
  `test_canary_review5.py` for sk5. On ext4 and on a real btrfs.
- `python3 tools/quickset.py origin/main`: PASS, 92 s (it runs no Python test of `tools/lab`).
- Not run: the author's tests by themselves, the full suite, a lab host. No product code changed.

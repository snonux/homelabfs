# Review of uk5 (CN6): the canary's evidence and its verdict

> **What:** independent review, report only, of `d25a1551` (`uk5-canary-verdict`): `tools/lab/canary_eval.py` and
> `docs/design/Canary-plan/03-evidence.md`. **Read it** before CN5, CN7 and CN8 build to the forms, and before the rehearsal
> (CN9). **Sections:** verdict, conditions, thresholds, the questions, the forms, what ran; then the **second look** at `514ce53a`
> (part 05 of the plan now), which has the conditions that are open: E8 to E15.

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

# Second look: `514ce53a` (`uk5-cures`)

## Verdict: PASS with conditions

The cures are real: all my red tests of the first look are green, and the two bodies that were changed with them are right.
It never crashed on what stands in a file, and never said `PASS` after a crash. Nothing calls the tool yet, so nothing blocks the merge.

But the attacks on what is new found **ways to a wrong `PASS`** and **a `FAIL` that is hidden just when the daemon is dying**.
E11, E12 and E14 are the ones to do first.

## The first conditions

| # | Closed? |
|---|---|
| E1 every file | Yes |
| E2 the same run and time | For the workload, the checks and the failures: yes. The smoke, `nfs-status.json` and the states: no (E9) |
| E3 no hidden `FAIL` | My cases: yes. Others are open (E11, E12) |
| E4 the excuse | Yes. A new trap for CN8: E15 |
| E5 memory | Over F1: yes. Over F3 or any other restart: no (E14). The length is printed |
| E6 the longest wait | Yes, but with too much excuse (E13) |
| E7 no crash | Yes for all content. Left: see "Crash" |
| D11 of sk5 | **Yes.** A full disk at every byte, and again in the first bytes of the next start: never a `fail` |

## New conditions

| # | What | Result today | Due |
|---|---|---|---|
| E8 | Doubled, cut and unknown files | `PASS` | before the rehearsal (CN9) |
| E9 | The smoke and the states of an older run | `PASS` | before CN5 builds to the forms |
| E10 | Hours without a round | `PASS` | before the 24 hours |
| E11 | One value that was not read hides the others | `PASS` or `INCONCLUSIVE` | before vk5 merges |
| E12 | A `FAIL` hidden by a file that is missing or damaged | `INCONCLUSIVE` | before the rehearsal (CN9) |
| E13 | One operation is excused by all failures together | `PASS` | before the 24 hours |
| E14 | Memory is not judged per daemon | `PASS` | the form before vk5 merges, the rule before the 24 hours |
| E15 | A good F1 or F2 cannot always pass | `FAIL` or `INCONCLUSIVE` | before CN8 builds to the forms |

**E8.** Four cases, each `PASS`:

- `paced-01.out` is a copy of `paced-02.out`. What the first lifetime told is lost. *Cure:* each output begins and ends beside its own `START` and `STOP`
  in the log, and its `lifetime_rounds` are those of that lifetime.
- `paced-01.out` has only its last line, so no wait is judged. *Cure:* the RESULT has `operations`; compare it with the lines.
- `check-final-1.out` tells a loss and nobody knows the file: a check that failed and was made again. *Cure:* a name that is not in `FILES` is a gap.
- `driver.log` ends with `RESULT FAIL ...`. *Cure:* only the good word is good.

**E9.** The nine smoke outputs, `nfs-status.json`, both `state-*.json`, `daemon.log` and `metrics.prom` name no run and no time. I took
all of them from another run: `PASS`. *Cure:* `run` and `at` in the JSON files. For the outputs, the driver writes name, SHA-256 and time of
each file into the journal's step or one list when it takes the file.

**E10.** Your rule (one in 50, never three in a row) is right and kept as written. Two ways lead around it:

- Between the `STOP` of a lifetime and the next `START` nothing counts as skipped. 24 hours with 7 rounds and one gap of about 20 hours: `PASS`; only `min_rounds` of the plan holds it.
  *Cure:* judge the time between two rounds in the log, outside the failures, by the pace. The pace then has to be in the plan.
- A round that ended at once but lay in a failure's time explains any number after it. Tried: 30 skipped, F1 of 3 minutes. *Cure:* excuse as many as
  the failure's own seconds explain, plus one.

For a rehearsal of one hour (12 rounds) one in 50 means none at all. That is fine if you want it so.

**E11.** One `null` ends the look at the whole line:

- In a planned failure: swap 100 MiB and `history_operations` null is **`PASS`**. The text says that a limit is `FAIL` at any time.
- Outside: 900 MiB of memory and no answer from the daemon is `INCONCLUSIVE`. That is how a daemon looks when its memory runs out.
- **One field more**, and no line is judged at all. That will happen when vk5 adds the host's swap: a watcher and an evaluator of different
  versions hide every broken limit.

*Cure:* judge each value by itself, then name what is missing or unknown.

**E12.**

- **The daemon dies before F1.** The driver stops there, so F1 to F3 have no record. Then "the time of a planned failure is not known", and an outage of two
  hours is `INCONCLUSIVE`. This is the most likely bad end of a real run. *Cure:* a failure whose step has no intent in a whole journal excuses nothing;
  one without its record can excuse only its own step.
- **The first line of `acks.log` is damaged.** The last check tells a loss, but its identity is compared with none, and the loss is not even
  printed. Without `acks.log` at all it is `FAIL`. *Cure:* no identity in the log is "not known", as if the file were missing.
- **`client/kernel.log` is cut.** "not responding" in a whole line is not counted.
- **An output with a foreign or null identity tells a loss.** Not taken, rightly, but the output does not say what it tells. *Cure:* the `NOT TAKEN` line for it too.

**E13.** An operation in a lifetime over F1, F2 and F3 may take 60 s plus the sum of all three. Tried: a read of 950 s, longer than any of them: `PASS`.
By the limits the sum goes up to 41 minutes. *Cure:* 60 s and the longest single one, since 900 s lie between two.

**E14.** The rule cuts at F1 only. But by the plan **F3 also stops the daemon and starts a new one**. Tried: 20 MiB more every hour for 18 hours, then F3 four hours
before the end: `PASS`. The same for a daemon that dies by itself every five hours at 350 MiB and is back within a minute; no file shows that it did. *Cure:* the
watcher writes the daemon's process number or its start time into each line (`daemon_started`). Every new value starts a new series, and one that no
planned failure explains is a `FAIL`. As vk5 changes the form now, this is the time for it.

**E15.** The pace is one round in 5 minutes. `ended` is the first round acknowledged after the failure. If F1 begins right after a round, that is
about 300 s later: over the limit of 300 s, and `writes_resumed_seconds` over 120 is a `FAIL`. By reading, not tried. *Cure:* the form says that CN8
begins F1 and F2 at most 60 s before a round is due, or that it writes by itself.

## Your questions

| Question | Answer |
|---|---|
| Missing, foreign, older or doubled, and `PASS`? | Missing: no. Foreign or older: only E9. Doubled: yes, a lifetime's output (E8); a copied check after a failure is refused by its time |
| A `FAIL` behind `INCONCLUSIVE`, an excuse or a torn last line? | Yes: E11, E12, E13. A torn last line of the watcher or of `acks.log` hides nothing; one of the kernel log does |
| Memory per daemon over a restart? | F1 yes, F3 and others no (E14) |
| Crash? | See below |
| 24 hours of minutes | 0.1 s and 26 MiB with 288 rounds and 1,440 lines; a line every 10 s: 0.2 s |

**Crash.** Several hundred records with a value of another kind, rubbish in every file, log lines with a right seal and odd fields: always a verdict, and a loss beside
them stays `FAIL` (but for E12). Small things, due with CN9, best in one change:

- If the output cannot be written (full disk, closed pipe) or a module is missing, Python ends with **1, which reads as `FAIL`**. Never 0.
- 8 MiB of rubbish as `minutes.jsonl` take 13 s and 1.2 GiB and print 270 MB of reasons. *Cure:* print 20 reasons of a part and the number of the others.
- `sums` on a directory that cannot be written ends with a traceback and 1, not with `REFUSED`.

## What ran

- `uk5-review-2-tests`, on top of `514ce53a`: `test_canary_eval_review2.py`, 23 tests, 18 marked `expectedFailure` (E8 to E14), and
  `test_canary_review6.py` for D11. I looked at the reason of each red one.
- On a real btrfs: these two, and my six files of the earlier looks: green. The two new ones on ext4 also.
- `python3 tools/quickset.py origin/main`: PASS, 128 s. No conflict with `origin/main` `4f535756`.
- Not run: the author's tests by themselves, the full suite, a lab host. No product code changed.

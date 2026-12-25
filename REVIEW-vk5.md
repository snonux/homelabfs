# Review of vk5 (CN7): the canary's watcher

> **What:** independent review, report only, of `fa07473c` (`vk5-canary-watcher`) against `cadde787`: `canary-watch.sh`,
> `06-watcher.md`, the heartbeat in `nfs7-serve.sh`, and the cures of E8 to E15 in `canary_eval.py`. **Read it** before the driver
> starts the watcher and before the rehearsal (CN9). **Sections:** verdict, conditions, details, the author's list, E8 to E15, what ran.

## Verdict: PASS with conditions

Nothing blocks the merge: nothing calls the watcher yet, and the new heartbeat is better than the old one. No way to harm Rocky's bhyve
or anything else of f3 was found: the only signal goes through `nfs7-serve.sh fail`, which checks the PID and its command line itself.

But **the watcher must not guard a canary before W1 to W5 are cured**. A small step of the clock or one failed `sysctl` ends a healthy
run, and with a dead dead-man or a held lock a run goes on beyond its limit.

## Conditions

| # | What | Due |
|---|---|---|
| W1 | A step of the clock by a second makes the daemon and the watcher strangers | before the driver starts the watcher |
| W2 | A clock set back while no watcher runs gives the run more time | before the rehearsal (CN9) |
| W3 | One failed reading of the time since boot ends a healthy run | before the driver starts the watcher |
| W4 | The heartbeat can rest on an answer 84 s old | before the rehearsal |
| W5 | A good, slow F1 is ended although the driver gave heartbeats | before CN8 is built |
| W6 | Swap is read once a minute, and the end frees no memory | before the 24 hours |
| W7 | Nobody notices that the dead-man is dead | before the driver starts the watcher |
| W8 | Lock held or directory not writable: neither the watcher nor the dead-man ends the volume | before the driver starts the watcher |
| W9 | Two writers of the heartbeat put an empty one in place | before the next lab window (it is in the shared script) |
| W10 | New daemons in a planned failure are not compared with the plan | before CN8 is built |
| W11 | Three files that tell something wrong, and `PASS` | before CN5 builds `cleanup` |
| W12 | The evaluator's output has no bound | before the 24 hours |
| W13 | A run that the host ended is judged `FAIL` | before the rehearsal |
| W14 | `start` works after `finish` | before the rehearsal |
| W15 | One in fifty counts each value alone | before the 24 hours |

Each has at least one test marked `expectedFailure` that states what should hold.

## Details

**W1.** FreeBSD keeps a process's start as time since boot and adds the boot time when asked (`kern_proc.c`, `ki_start`); `ps -o lstart`
prints the sum. A step of the clock moves the boot time, so it moves `lstart` of every living process. The fake `ps` of the author's tests
is constant. With one that moves:
- 7 s forward: the daemon is a stranger for good, no heartbeat, the healthy volume is failed after 120 s.
- 900 s back: the watcher ends, as written, but **sends no signal** ("not the process seen first"). The dead-man then waits 900 s longer.
- `start` takes the lock of a watcher that lives for a dead one's and removes it: two watchers. `stop` and `finish` use the same check.

This is from the source (main and 14.2), not seen on a FreeBSD: let `canary-watch-vm.sh` ask it. Cure: compare `lstart` minus
`kern.boottime`, with a second of tolerance. The evaluator's `daemon_started` needs the same value, or it sees a new daemon.

**W2.** `run` computes `M_END` anew from the wall clock. End 600 s after the start, the clock set back 900 s between two watchers (F3 has
such a pause): the run had 1500 s. Cure: `start` writes the end in time since boot too, with the boot time, once.

**W3.** `run` uses 0 for a time since boot that it could not read (`M_BEAT`, `M_END`), and `beat` stores an empty `M_BEAT` after a good
heartbeat. The next look finds "no heartbeat for 5010 s" and ends the volume. Of the first 8 readings, a failure of the 1st, 3rd,
5th or 7th does it. Every other command (`ps`, `status`, `metrics`, `zfs`, `swapinfo`, `vm.stats`) may fail once: tried, no harm.

**W4.** `status` is asked first, then `metrics`, `zfs` and `swapinfo` with up to 30 s each. With 28 s each the heartbeat came 84 s after
the answer. A daemon that hangs right after its answer then lives up to about 200 s. Cure: ask `status` last, or give no heartbeat on
an answer older than 30 s.

**W5.** F1 may take 100 s to be ready. The driver's `start` gives heartbeats, but the watcher counts only its own: daemon away for 125 s,
heartbeat on the disk fresh, run ended. Cure: read the age from `$VOL/heartbeat`, or let the driver stop the watcher in F1 as in F3.

**W6.** From 70% to 99% ten seconds after a reading: seen 50 s later. `swapinfo` costs nothing; read it at every look. More important:
**the end frees nothing**. `fail` leaves the daemon running with its memory until the driver's cleanup. At the growth that was seen
(about 53 MiB an hour), 75% leaves some 10 hours until the swap is full, so 75% is early enough **if** the cleanup follows within hours,
also when nobody looks. The plan must say who does that. A run that starts at 0 stays under 75% for 24 hours at that growth. Two
smaller points, by reading: `start` does not refuse on a host that is over 75% already; and memory that was swapped out is not in the RSS,
so with swap in use the 512 MiB limit and the "rising" rule see less than the daemon has.

**W7.** With the dead-man killed the watcher goes on giving heartbeats that nobody reads. If it hangs then, nothing ends the canary.
Cure: `start` refuses without a living dead-man, and a look without one gives a reason and ends the volume.

**W8.** Two cases. (a) A call of `nfs7-serve.sh` hangs with the volume's lock, or died before it wrote its PID there: dataset
over its limit, `fail` gives up, the watcher leaves with "the dead-man acts", and the dead-man skips every tick while the lock is there. (b) The dataset is
full, so `mkdir` fails: the dead-man cannot take the lock either. (b) is unlikely with 2.5 GiB of a 4 GiB quota. Cure: after a
refused `fail` the watcher stays and tries again until the volume is failed, the dead-man has fired or the daemon is gone.

**W9.** Every writer uses `heartbeat.new`. While one is between write and rename, a second empties the same file; the first renames it
empty into place, and the second's `mv` fails. An empty heartbeat counts as 0: a healthy volume is failed. The driver and the watcher both
write it. Cure: `heartbeat.new.$$`. The old way had the same moment for each writer, so this is no step back.

**W10.** Three cases, each `PASS`: a new daemon in F2, whose record says `daemon_restarted: false`; two new daemons in F1, where exactly
one is planned; F1 and no new daemon in any line. Cure: F1 and F3 exactly one change each, F2 none.

**W11.** Three cases, each `PASS`: a loss told by `reviewed/check-final-1.out`, a name that the plan does not have; a `driver.log` of
another run; a file with a line in `taken.list` that is not in the evidence.

**W12.** 2 MiB of broken lines give 68 MB of output. Cure: the first few of a kind and a count.

**W13.** The last line before a host's end has every value, `serving` true and `heartbeat` false. The evaluator reads that as "not serving,
or no heartbeat", a `FAIL` of HomelabFS; D37 and the table in part 06 say `INCONCLUSIVE`. By reading, the same holds for the end time and the clock.
Cure: a field with the reason, or excuse the lines from `watcher/ended` on.

**W14.** `start` after `finish` is accepted; its lines would come behind the end line.

**W15.** Every value may be missing in its own fiftieth: in a run of 171 lines about 36 had no heartbeat, and it is a `PASS`. Count lines with any
unread value together. The rule for one value (never 120 s, one in fifty) is right.

## The author's list

| Question | Answer |
|---|---|
| Heartbeat's rename | Right for one writer; two writers: W9. By reading, the dead-man's other files are written under the volume's lock, which its tick holds too |
| Full disk | W8. No heartbeat without a line, right |
| Clock | Back or forward by a step: W1; over a restart: W2. By reading: a step of 120 s forward lets the dead-man fail a healthy volume before the watcher's next heartbeat, so "a jump forward ends nothing" holds only below that |
| Hung child under `timeout` | Better than you feared: FreeBSD's `timeout` (14.2 and main, by the source) makes itself the reaper and signals **all** descendants. Open: a child that ignores `TERM`; add `-k 5`. `heartbeat` and `fail` have no limit. The dead-man covers a watcher that hangs, but see W7 |
| PID reuse before `fail` | Safe: `fail` checks the command line. By reading: a new lifetime of the same volume in that moment would be failed; name the lifetime in the call |
| Started twice, killed, started while ending | The lock holds but for W1 and W14. Killed between making and signing the lock: refused until a person looks, right |
| Swap and memory | W6, W13. The paging rule was not tried against real figures; read them in the rehearsal before you trust it |
| `minutes.jsonl` on a full disk | A cut line joined with the next one is no `PASS`. Good |

## E8 to E15

My earlier 47 tests of the evaluator pass without a mark. With new cases:

| # | State |
|---|---|
| E8 | Closed: two exchanged outputs are found. The rest is W11 |
| E9 | Closed by `taken.list`, but for a file left out and `driver.log` (W11) |
| E10 | Closed |
| E11 | Closed for one value; all together: W15 |
| E12 | Closed. The new excuse rule holds: 290 s after an intent without a record are excused, 600 s are not |
| E13 | Closed |
| E14 | Closed outside planned failures; inside them: W10 |
| E15 | A written rule (D45); CN8 has to follow it |

A file swapped between being taken and the sums: `INCONCLUSIVE` by its hash, right; the author's test covers each name, so I did not repeat it.

## What ran

- `vk5-review-1-tests` on top of `fa07473c`: `tools/lab/test_canary_watch_review.py`, 28 tests, 22 marked `expectedFailure`. With the
  marks off, each fails for the reason given here. No product file changed.
- On btrfs and as a user that is not root: that file, and my eight earlier files of the canary: green.
- Quick set with the new file: `PASS`, 61 s. It compared with `514ce53a`, where the branch begins; there is no conflict with `origin/main`.
- Not run: the full suite, a real FreeBSD, `canary-watch-vm.sh`, any lab host. The marks "by reading" have no test.

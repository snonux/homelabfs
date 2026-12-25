# Review of vk5 (CN7): the canary's watcher

> **What:** independent review, report only, of `fa07473c` (`vk5-canary-watcher`) against `cadde787`: `canary-watch.sh`,
> `06-watcher.md`, the heartbeat in `nfs7-serve.sh`, and the cures of E8 to E15 in `canary_eval.py`. **Read it** before the driver
> starts the watcher and before the rehearsal (CN9). **Sections:** verdict, conditions, details, the author's list, E8 to E15, what ran;
> then the **second look** at `d7a67067`, which has the conditions that are open: X1 to X10.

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

# Second look: the cures, `d7a67067`

## Verdict: PASS with conditions

It can merge. W1 to W7 and W9 to W15 are cured in the cases I reported, and my 28 tests pass without marks. W8 is cured but for the edge of the
quota (X9). **Before the first run on the real f3: X1, X2, X7, X8 and X10.** Each is a line or two.

| # | What | Due |
|---|---|---|
| X1 | `own_signal` does not look at the command line | before the first run on f3 |
| X2 | A heartbeat of a time to come counts as fresh | before the first run on f3 |
| X3 | A dead-man that hangs with its own lock is not seen | before the 24 hours |
| X4 | `status` of the watcher does not say that nobody guards the volume | before the rehearsal (CN9) |
| X5 | One failed reading without a `null` in the line is a `FAIL` | before the rehearsal |
| X6 | `watcher/ended` excuses every later line | before the 24 hours |
| X7 | The dead-man without the lock ignores `deadman.stop` | before `nfs7-serve.sh` is used on f3 again |
| X8 | On a full disk `current` names no lifetime, and the dead-man can die | before `nfs7-serve.sh` is used on f3 again |
| X9 | The dead-man blinds itself at the edge of the quota | before the 24 hours |
| X10 | `ps` cuts the command line at a terminal's width | before the first run on f3 |

X1 to X9 have tests marked `expectedFailure`.

## What you asked to attack first

**`own_signal` (X1).** Tried and safe: the daemon replaced while `fail` waits, its PID gone, its PID used again by a later process, a
refuse-all server in its place. Only the run's own new daemon gets the signal. By reading: the PID is the host's, the same in and
outside the jail. **One way is open:** the PID is used again and the clock went back by just the difference. Then `lstart` is equal to the
second and that alone is enough. With a fake `bhyve` in that place the signal went out. It is very unlikely, but this is the only signal that does not read the command line first,
and what must never be hit is Rocky. Cure: `ps -ww -o command=` must hold `nfs-serve --config` and this run's config, as `alive` does.
The moment between proof and signal stays, some milliseconds; `nfs7-serve.sh` has the same.

**`same_start`.** Two seconds since boot are right; a PID used again within two seconds of the first start is not real. The equal `lstart` is
the weak half (X1). If your VM shows that `lstart` moves and the seconds since boot do not, drop that half.

**W13's excuse (X6).** It never makes a `PASS`: `watcher/ended` alone prevents that. But it has no end: with a time an hour early, 60 lines without a
heartbeat are no `FAIL` any more, only `INCONCLUSIVE`. Cure: excuse only the last line, as D54 says; a line after it is a gap.

**W5 (X2).** A stale heartbeat of the driver works: the end came 120 s after it. One **900 s in the future** does not: the watcher died, the clock went back, a new
watcher starts, the daemon does not answer. The dead-man waits 1020 s, and the watcher now takes the file for fresh too. Before the cure of W5 it ended
the run after 120 s. Cure: a time more than 5 s ahead counts as not readable. By reading: a driver that gives heartbeats in a loop
would hide a daemon without an answer from both; it must give them only in `start`.

**W10.** A second daemon does not slip through. For F1, F2 and F3, with the record missing or empty: never `PASS`. None in F1 and two in F3: no `PASS`.

## The two changes to `nfs7-serve.sh`

**The temporary file:** right. A killed writer leaves a small file, which `cleanup` removes.

**The dead-man without the lock.** With a fresh heartbeat it never ends a healthy daemon, and it does nothing while somebody holds the lock: both tried.
But it can now end a healthy one that it had to leave alone:
- **X7:** `release` or `stop` wrote `deadman.stop`, and the disk is full before the next tick. The tick without the lock does not look for that
  file: 120 s later it signals the released daemon. Before the change it did nothing. The same way it may start refuse-all in F3. Cure: look for
  `deadman.stop` first there too.
- **X8:** with no daemon left it calls `launch`, which goes on after its `mkdir` failed, because `set -e` does not hold behind `||`. `current` then says 2,
  and there is only `life-1`: `status`, `stop` and `fail` do not find the lifetime any more. Cure: `mkdir ... || return 1` before `current` is written.
- **X8, second case:** `: >"$VOL/jail-gone"` that fails ends the shell, `|| true` or not. You changed `deadman.fired` to `touch` for that reason;
  `jail-gone` is still the old way. The dead-man died in the test.

By design, and new for the NFS windows too: a full disk stops the heartbeat, so a healthy volume is failed after 120 s. That is the safe side. Say it in the
window's plan.

**X9.** W8's full dataset has two more forms, and in both the dead-man skips every tick:
- `mkdir` passes, but no byte can be written: its own lock has no PID, so `unlock` does not know it and leaves it. A living watcher ends the
  run after 300 s; a dead one does not.
- The lock of a killed action is there, and `lock.break` cannot be made.

Cure: in `lock_try`, remove the lock again if the PID cannot be written; `unlock` goes by `LOCKED`, not by the file.

## What is left open: the lock held for good, and the watcher dead

- **Does the driver's end find it?** Yes. `stop` waits, then says "not removed: inspect it", exit 1, and does not touch the daemon. So nothing is
  lost, but the canary may have run up to the end of the day without a guard.
- **How does a person see it?** Today only by one line in `watchdog.log` on f3, and a growing age in `nfs7-serve.sh status`. The watcher's `status` says "died" and
  nothing of the lock (X4). Cure: a line for the lock (holder, since when) and one for the dead-man; and the driver, or whoever looks
  at the run, asks `status` every few minutes and says loudly when the watcher does not live or the heartbeat is older than 120 s.
- With that, I accept it as open for the rehearsal. For the 24 hours the lock needs its own change, X9 with it.
- **X3**, close to it: the dead-man hangs in a tick, holding the lock. The watcher leaves its lock out and `ps` shows it alive, so nobody
  says anything. No good tick takes 300 s: count its lock too.

## Two more

**X5.** The time since boot, or `ps` for the dead-man, fails once: no heartbeat at that look, right, and no end, right. But the line has `heartbeat` false
and no `null`, and the evaluator says `FAIL`, "not serving, or no heartbeat". So one failed reading in 24 hours makes a healthy run a `FAIL`. Cure: a field for the
reason, or `null` in it.

**X10, by reading the source (14.2):** if any of stdin, stdout and stderr is a terminal, `ps` cuts the last column at its width. The
dead-man's command line is longer than 80 characters. So `start` by hand in a terminal may say "no dead-man is seen", and `nfs7-serve.sh
status` "ALIVE no". Under `daemon(8)` and by `ssh` without a terminal it is whole. Cure: `ps -ww` in both tools. If your VM run fails at "watcher-starts",
look here first: try it with `</dev/null`.

Still so: a step of the clock forward by 120 s or more lets the dead-man fail a healthy volume. I accept it, with the clocks compared at `check`.

## What ran

- `vk5-review-2-tests` on top of `d7a67067`: `tools/lab/test_canary_watch_review2.py`, 22 tests, 12 marked `expectedFailure`; with the marks off each fails
  for the reason given here. No product file changed.
- On btrfs, as root and as nobody: that file, the 28 tests of the first look, and my two files of the evaluator: green.
- Quick set against `origin/main`: `PASS`. No conflict with `origin/main`.
- Not run: the full suite, a FreeBSD, `canary-watch-vm.sh`, any lab host. "By reading" has no test.

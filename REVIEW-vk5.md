# Review of vk5 (CN7): the canary's watcher

> **What:** independent review, report only, of `fa07473c` (`vk5-canary-watcher`) against `cadde787`: `canary-watch.sh`,
> `06-watcher.md`, the heartbeat in `nfs7-serve.sh`, and the cures of E8 to E15 in `canary_eval.py`. **Read it** before the driver
> starts the watcher and before the rehearsal (CN9). **Sections:** verdict, conditions, details, the author's list, E8 to E15, what ran;
> then the **second look** at `d7a67067`, X1 to X10; then the **last look** at `19cc6415`,
> Y1 to Y7; then **one more look** at `70cd6a65`, Z1 to Z5; then **vk5-alive** at `082d7d90`,
> A1 to A6; then **vk5-gaps** at `f00adbc1` and `162acb8f`, B1 to B4, and corrects A1; then its **second look** at `437af3dd`, C1 to C5; then its **third look** at `40d02671`,
> where these are met. Open: B3, D1 and D2.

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

# Last look: `19cc6415`

## Verdict: PASS with conditions

**The proof itself holds.** In `nfs7-serve.sh` and `canary-watch.sh` I found no way to a signal for a process that is not this run's daemon. One tool beside
them has a `kill` without the proof (Y1). The new danger is the other side: **the proof can fail for a moment, and the last guard does not try
again** (Y2, Y3, Y5). A guard that gives up is also a danger for Rocky, by the full swap.

| # | What | Due |
|---|---|---|
| Y1 | `guestgate-f3.sh kill9` sends SIGKILL without the proof | before the first run on f3 |
| Y2 | One failed proof, and the dead-man never fails the volume, or sends SIGQUIT to a healthy daemon | before the merge |
| Y3 | One failed reading at a start leaves a daemon that no tool can end | before the merge |
| Y4 | A lifetime's directory that was left stops every later start | before the rehearsal |
| Y5 | `ps` that takes 3 s or more: no proof | before the first run on f3 |
| Y6 | `GUARD` says a volume is guarded, or needs no guard, when nobody does it | before the rehearsal |
| Y7 | A signal during `mkdir lock` leaves a lock without a PID | before the rehearsal |

Y2 and Y3 come before the merge because the proof brought them, and the NFS windows use the same tool from `main`. Each has a test marked `expectedFailure`.

## X1: the proof

Tried on both `proved` alone, with `ps`'s answer given. **No signal** for: a bhyve, also with the daemon's words in its arguments; the lifetime's wrapper; `jexec`
before it is in the jail; a shell in the jail with the words in another order; a config that only begins the same; two rows of one PID; no
row; an age or user that is no number; three seconds off. The same for a PID that is empty, 0, 1, `00000`, negative, two numbers or too long, and
for a since file that is empty, has two lines, a sign, an exponent or 20 digits.

- **The since files:** a wrong one can only prevent a signal. The jail and the command line must be right as well, and Rocky's bhyve is in no jail.
- **The supervisor** is the one process outside a jail that gets a signal. It must be the parent of the proved daemon in the same `ps` answer, and have begun when
  it was written down. Six ways to be another process: refused.
- **What is left:** the milliseconds between `ps` and the signal, as you write. A shell cannot close that.
- **Other ways to a signal:** `timeout` ends only its own descendants. `kill -0` sends nothing. Then there is Y1.

**Y1.** `guestgate-f3.sh` runs on f3 on top of `nfs7-serve.sh`. Its `kill9` reads `server.pid`, asks `alive`, and sends **SIGKILL**: no start, no
jail, no user. With a `ps` that shows the process on the host, outside any jail, it was killed. The plan names this for F1. Cure: `send KILL "$pid" "$L/server.since"`. The author's test that
every signal follows its proof should read this file too.

## What the proof brought

**Y2.** The dead-man marks the lifetime as fired, and only then asks for the proof.
- `ps` gives no answer for a second: SIGUSR1 refused, SIGQUIT refused, and the mark stays. The volume was **never** failed after that.
- `ps` fails once: the refused SIGUSR1 is taken for a daemon that hangs. A healthy daemon got SIGQUIT, and refuse-all was started.

The same holds for `sysctl`, `jls` and `id`. Cure: keep "not proved" apart from "hangs"; then no mark, no `hung`, and a new try at the next tick. Each try needs the whole proof, so X1 stays as it is.

**Y3.** `server.since` is written after one reading.
- In `stop --restart` it failed once: the new daemon was ready, but refuse-all was launched over it. `current` left the living daemon.
- In `start`: the daemon runs without a dead-man, and `stop` refuses it for good.

Cure: read up to five times, as `take_lock` does. If it still fails, do not launch anything over a living daemon.

**Y5.** The time since boot is read before `ps`. If `ps` takes 5 s, the daemon seems to have begun 5 s earlier, and the proof fails: in all 12 tries of the watcher. By reading, `nfs7-serve.sh` does the same.
This is a host that swaps, just when the canary must end. Cure: read the time before **and** after `ps`; the start must fit between the two, with
the 2 s. That is no weaker: the jail, the user and the command line stay.

## X2 to X10

| # | State |
|---|---|
| X2 | Cured in the watcher. By reading: the dead-man alone still waits for a heartbeat of a time to come; that needs a dead watcher and a clock set back together. Accepted |
| X3 | Cured |
| X4 | Cured for my case; two others are wrong: Y6 |
| X5 | Cured: `guard` is `null`, and no `FAIL` |
| X6 | Cured |
| X7 | Cured |
| X8 | Both cases cured; the first cure has a rest: Y4 |
| X9 | Cured, both forms; a third way to a lock without a PID: Y7 |
| X10 | Cured: `-ww` at every `ps` that reads a command line |

**Y4.** `mkdir life-2` passes, `mode` cannot be written, `launch` gives up, and the directory stays. With room again, every later launch wants `life-2`, finds it and gives
up: no `start` and no refuse-all any more. Cure: remove the directory again when `mode` or `current` fails, or take the next free number. By reading:
`printf >"$VOL/current"` empties the file before it fails; write a new file and rename it.

**Y6.** Two wrong answers:
- `watcher/ended` and `watcher/not-ended` are both there, so the end was not made: `GUARD none needed: the watcher ended the volume`.
- No watcher, and the dead-man has held its own lock for 2000 s with a heartbeat as old: `GUARD the dead-man only`.

Cure: look at `not-ended` first; a heartbeat much older than 120 s without `deadman.fired` is `nobody`. Until then the driver must read `NOTENDED` and `HEARTBEAT` too, as part 06 says for
the second.

**Y7.** SIGTERM, or SIGHUP from a lost `ssh`, during `mkdir "$VOL/lock"`: the shell runs its trap when `mkdir` is done, before `LOCKED=1`. The lock stays without a
PID, and nobody ever removes it. The window is a few milliseconds, but it is real: my own X9 test met it by chance. It was there before
this branch. Cure: let the trap only note the signal while the lock is made and signed, and act on it afterwards.

## What ran

- `vk5-review-3-tests` on top of `19cc6415`: `tools/lab/test_canary_watch_review3.py`, 15 tests, 10 marked `expectedFailure`; with the marks off each fails for the reason given
  here. One line of my `test_canary_watch_review2.py` changed: it failed now and then because of Y7. Please take that with it. No product file changed.
- On btrfs, as root and as nobody: that file three times each, and the 22 tests of the second look: green.
- No conflict with `origin/main` (`9f30847e`), which the branch does not contain yet.
- Not run, as you asked: the author's tests and the quick set. Also not run: the full suite, a FreeBSD, any lab host. "By reading" has no test.

# One more look: `70cd6a65`

## Verdict: PASS with conditions, none before the merge

**The proof is as strict as before about which process it is.** Y1 to Y7 are cured as I reported them. But the dead-man can still refuse all beside a
living daemon and send SIGQUIT to a healthy one. The proof is not at fault: **`alive`** is, the question that is asked before it. `main` has that already, so the merge makes
nothing worse.

| # | What | Due |
|---|---|---|
| Z1 | `alive` takes "no answer" for "no daemon" | before the first run on f3 |
| Z2 | On a full disk, SIGQUIT to a daemon that failed the volume as asked | before the first run on f3 |
| Z3 | A start written down by a slow `ps` is wrong, and then no proof ever passes | before the first run on f3 |
| Z4 | The launch's time is read once: a planned restart becomes refuse-all | before the first run on f3 |
| Z5 | The count of tries outlives a heartbeat: up to 11 looks of silence | before the rehearsal |

Each has a test marked `expectedFailure`.

## Your questions

**Is the proof as strict?** Yes.
- **The launch's window:** used only if `server.since` is missing or has no byte in it. One with a wrong number, a word or an empty line refuses. The window is from 2 s before the launch to 18 s
  after; 3 s before, 19 s after or 600 s after is refused, and so is any `launched.since` that is not one number. Jail, user and command line stay. By reading:
  under `guestgate-f3.sh` it is 101 s wide, as `READY_S` is 100 there; harmless, for the jail and the command line name this one daemon.
- **The two readings around `ps`:** they widen the start by just the time that `ps` took. At 10 s, what is 3 s outside is refused, on both sides. 30 s passes, 31 s does not, and neither does a time that goes back.

**Does the dead-man stop asking in silence?** No. Without a proof for 6 s of its short looks it asked on, wrote it down again, set no mark, and sent one SIGUSR1 when the proof was back. Z5 is a small rest.

**Does it fire twice?** Not in anything I tried.

**Refuse-all beside a living daemon, SIGQUIT to a healthy one?** Yes, both: Z1 and Z2.

**Does a stop or release end its tries?** Yes, and so does a heartbeat. A stop that is itself refused for want of a proof does not end them, which is right.

**`kill9`:** cured. Both the check before the journal and the signal need the proof. Read, not tried again: the author has tests.

**May `unlaunch` remove a directory in which something was started?** No. `current` names the lifetime before `daemon(8)` runs, and `unlaunch` is called only before that. It removes its own three
files and then only an empty directory. A directory with either PID file is not touched; one with other files keeps them, and a later start uses it.

**The noted signal:** cured. By reading, no way is left to a lock without a PID by a signal that can be caught.

## The conditions

**Z1.** `alive` is false when `ps` fails, as when the daemon is gone. With one `ps` that failed, at the
- first question of the dead-man: harmless;
- second: "no daemon", and **refuse-all was launched beside the living daemon**. `current` leaves it: the volume is not failed, and no tool finds the daemon;
- third, in `signal_daemon`: the refusal is taken for a daemon that hangs: **SIGQUIT to a healthy daemon**, then refuse-all;
- first question of a plain `stop`: "no live lifetime", rc 1, but `deadman.stop` is written: the daemon lives without a guard.

The same comes from `server.pid` that could not be written: `stop --restart` launched refuse-all over the new daemon. Cure:
- `alive` needs three answers. As in the proof, `ps` must show the asking shell too; if not, it is "not known". The dead-man then looks again at the next tick, and an action refuses.
- Before any refuse-all that follows "no daemon": the port must be free. A dead daemon does not listen.
- `stop` writes `deadman.stop` only after rc 0.

**Z2.** `signal_daemon` sends SIGUSR1 and then writes `result ... rc=0` into the journal. On a full disk that fails, so the dead-man reads "refused": no grace, no question to
`nfs-status`, and SIGQUIT to a daemon that has just failed the volume and answers. Refuse-all cannot start on such a disk, so nobody answers the mount. Cure: after `send`, nothing may change the exit status.

**Z3.** `record_since` reads the time since boot after `ps` only. With 5 s between the age and that reading, the start is written 5 s late. Every later proof is refused, for good, and `launched.since` is not asked, because there
is a number. The watcher's `proc` does the same for `daemon.seen`: its own signal was refused in all 12 tries. Cure: read the time before and after, and keep the start only if the two differ by at most 1 s; else read again. If no try is
good, write nothing in `nfs7-serve.sh`: the launch's window then does it.

**Z4.** `launch_names` reads the time since boot once. When that failed in `stop --restart`, the old daemon was already stopped, and refuse-all took its place: the canary is over. Cure: up to five readings, as
for the start.

**Z5.** `TRIES` is not set back when a heartbeat comes again. The next time, `no heartbeat` is not written, and the first word on a missing proof can come 11 looks late (55 s). Cure: `TRIES=0` when the heartbeat is
fresh, and with a new lifetime.

## What ran

- `vk5-review-4-tests` on top of `70cd6a65`: `tools/lab/test_canary_watch_review4.py`, 19 tests, 9 marked `expectedFailure`; with the marks off each fails for the reason given here. No other file changed.
- On btrfs, as root and as nobody, twice each: green.
- No conflict with `origin/main` as fetched for this look.
- Not run, as you asked: the author's tests, the quick set, the FreeBSD script. Also not run: the full suite, any lab host.
- In the tests the fake refuse-all server starts although the port is in use. On f3 `daemon -r` would try again until the port is free; `current` has left the living daemon all the same.

# vk5-alive: `082d7d90`

## Verdict: PASS with conditions. None before the merge; A1 to A4 before the run of 24 hours on f3

**No way was found by which a signal reaches a process that is not the run's own.** Z1 to Z5 are met, Z1 with one hole (A1). The merge lost no guard, but
`look` does not know the third answer of `alive` (A5). What is left is about guards that fall silent or act twice, not about other people's processes.

| # | What | Due |
|---|---|---|
| A1 | `alive` takes a PID whose arguments `ps` could not read for "gone": SIGQUIT to a healthy daemon, or refuse-all over it | before the first run on f3 |
| A2 | No `ps` has a time limit: if it hangs, the dead-man and the watcher both wait, and nobody says so | before the run of 24 hours |
| A3 | A line that cannot be written to `watchdog.log` ends the dead-man, before the signal (older than this range) | before the run of 24 hours |
| A4 | A refuse-all server between two starts of `daemon -r` is "gone": a second one is launched (older) | before the run of 24 hours |
| A5 | `ALIVE unknown` is a firm reading for `look`: it is not read again | before the rehearsal |
| A6 | Without dash the tests take a shell that cannot run the tools | when the tests are next changed |

Each of A1 to A5 has a test marked `expectedFailure`.

## Your questions

**Another process for the daemon?** Not for a signal. `alive` asks only for the command line, so a process with the same words is "lives" for it, but every signal goes through the proof (start since boot, jail,
user, binary and config), and `kill9` too. I gave `server.pid` the PID of a stranger and of a process with the daemon's own words in its arguments: `fail`, `hold`, `hung` and `stop` refused all, and nothing was started.
- **PID used again:** as above. If a process with the same words had the PID, the dead-man would ask for ever and say so once a minute; harmless and very unlikely.
- **Two rows of one PID:** no proof, and "unknown" for `alive`. Two rows of the asking shell: the same.
- **The daemon for another:** yes, by A1.

**Can a stop hit a process that is not the run's own?** No.

**The merge.** I compared every function of the files that both branches changed, in the base, both parents and the result. Only `guard` was changed by both in different ways, and it has both changes. `run` and `start` of the watcher have the
form of vk5-alive with the regular-file guard of both; the top of `nfs7-serve.sh` has both. Lost: nothing. Missing in meaning: A5. It merges into `origin/main` as fetched for this look without a conflict.

**The guess about EC2** (the refuse-all stops): **harmless if it is wrong.** The change only leaves out a second naming of the same PID, and the proof asks the same of the row as before. On f3 it does nothing: there the
supervisor and its daemon are two PIDs, and FreeBSD's `ps` goes through the processes once and prints one row for each (read in its source). But if it is wrong, the cause of the failed stops is still open: look at the next EC2 run for `is not proved`.

**Reads without a bound that are left.**
- **The journals:** they cannot fill the watcher. It reads none of them, the others stream. In the worst case the dead-man writes one line a minute (under 1 MB a day), `watcher.log` and `minutes.jsonl` one a look (some MB a day).
  `server.err` has no bound, but the watcher ends the canary at the dataset's limit.
- **The small state files:** a pipe under such a name hangs the reader, an endless device fills it. The document says that only root can put one there. The daemon is root too, in a jail whose root is this directory, so a daemon
  gone wrong could. I see no way by accident in 24 hours, so this is no condition; `[ -f ]` before each `cat` is cheap.
- **`nfs-status`** in the dead-man has a time limit of its own, in the client.

## Z1 to Z5

| # | Met | |
|---|---|---|
| Z1 | yes, but for A1 | a `ps` that fails, at each of the questions; a PID that could not be written; a stop |
| Z2 | yes | after the signal nothing changes the exit status |
| Z3 | yes | both tools. The watcher's own `lock/owner` is still written after a slow `ps`; `lstart` covers it unless the clock steps too |
| Z4 | yes | five readings |
| Z5 | **yes** | a fresh heartbeat and a new lifetime both set the count back; my test passes, the second part by reading |

## The conditions

**A1.** When FreeBSD's `ps` cannot read a process's arguments it prints the name in square brackets, `[homelabfs]` (its manual and `fmt_argv`). The second question of `alive` sees the PID without the words and says "gone". This is Z1 again, for a
reading that fails for one process and not for all:
- once, in `signal_daemon`: "no live nfs-serve", taken for a daemon that hangs: **SIGQUIT to a healthy daemon**, then refuse-all;
- once, in `stop --then-refuse-all`: refuse-all is launched although the tool has just seen that the port is in use;
- twice in a row, in `stop`: `deadman.stop` is written, and the daemon lives without a guard. The exit status is 1.

A `ps` that ends with an error after the shell's own row is taken for "gone" too. How often either happens on f3 I do not know; for a short command line the kernel keeps a copy, so it should be rare. Cure: `[...]` as the command, or an exit status
that is not 0, is "unknown"; and `stop` launches or sends the dead-man home only with a free port, as the failed restart does already.

**A2.** With a `ps` that hangs, the dead-man holds the lock and the watcher waits in its own look. In the test neither wrote a word while the heartbeat went stale. If only the dead-man hangs, the watcher ends the canary after 300 s; that part is
right. Cure: `timeout` before each `ps` of the two, as the watcher has for `zfs`; no answer in time is "unknown". A `ps` that cannot be killed stays silent all the same: only a look from outside sees that.

**A3.** Under the lock `deadman_tick` runs with `set -e`, and `watchdog "dead-man: no heartbeat ..."` has no `|| true`. In the test the log took no line: the dead-man died and no signal was sent. Without the lock the same call is guarded. Cure: the
word never decides: `watchdog` itself returns 0 in the dead-man.

**A4.** The server of a refuse-all lifetime died, its supervisor lives: at the next look a second lifetime was launched. The first supervisor goes on, and no tool finds it. Cure: a refuse-all lifetime is gone only if its supervisor is gone too.

**A5.** `look_judge` was written for `yes` and `no`. `ALIVE unknown (no reading)` falls to "does not say a live daemon" with KIND firm, so one silent `ps` ends `look` with NOT KNOWN (exit 4). It changes nothing and is on the safe side, but its own rule
says that what was not read is read again. Cure: KIND unread for that line.

**A6.** `small_sh` takes busybox or mksh if dash is missing. Debian's busybox runs its own `ps` and `sleep` and so goes past the fakes; mksh counts with 32 bits, so 3 GiB is less than the limit. One test of the fourth look fails with
mksh for that reason (checked), two with busybox (its applets are the likely cause; not followed to the end). Cure: ask the shell for both before it is taken.

## What ran

- `vk5-review-5-tests` at `6fb1c14ad`, on top of `082d7d90`: `tools/lab/test_canary_watch_review5.py`, 12 tests, 9 marked; with the marks off each fails for the reason given here. No other file changed.
- It and the tests of the fourth look on btrfs, as nobody, with PIDs over 150 000: green with dash. Without dash, with mksh: the new ones green, one of the fourth look red (A6); with busybox two red (A6).
- shellcheck 0.11.0 on both tools: clean. golangci-lint 2.15.0 is installed; no Go file is in question. `test_rk5_review` (the hash of the lines): green.
- FreeBSD's `ps` was read in its source, not run. No lab host.
- Not run: the author's other tests, the quick set, the full suite.

# vk5-gaps: `f00adbc1`, and vk5-gaps-look: `162acb8f`

## Verdict: PASS with conditions. None before the merge

**A1 to A6 are met** (A5 in the one commit of `vk5-gaps-look`). A2's cure has two costs of its own: B1 and B2. `canary-alive-vm.sh` ran on a real FreeBSD 15.1 meanwhile: 27 of 29 green, and the two red ones
are a fault of the script, not of the tool (see A1).
I found no new way for a signal to reach a process that is not the run's own; the proof itself is unchanged.

| # | What | Due |
|---|---|---|
| B1 | A `ps` that needs over 5 s is no reading any more: on a host that swaps the dead-man never fires. At `082d7d90` it did | before the run of 24 hours |
| B2 | A `ps` that hangs never gets a signal and stays: one or two more at each look, without a limit | before the run of 24 hours |
| B3 | `alive` has not been shown with the real daemon in the real jail; the VM script does not do that | before the first run on f3 |
| B4 | The VM script asks for `[name]` in a way that FreeBSD never shows; it would run on f3 itself when no guest and no jail is up there; and it says PASS without root | before its result is counted as a PASS |

## A1 to A6

| # | Met | |
|---|---|---|
| A1 | yes | `[name]` and an exit status that is not 0 are "unknown"; `stop` starts refuse-all, or sends the dead-man home, only over "gone" with a free port. `cleanup` refuses on "unknown" too (my attack) |
| A2 | yes, with B1 and B2 | each `ps` ends for its caller. Full disk (the file is made and takes no byte): a true reading, and with both logs unwritable at the same time the signal is sent. A `ps` that hangs there ends in time if it takes SIGTERM |
| A3 | yes | `journal` and `watchdog` decide nothing in the dead-man, and still end every other action |
| A4 | yes | with a supervisor nothing is launched; when it has gone, exactly one |
| A5 | yes | at `162acb8f`. My attack mixes the answers: a silence is no vote. One `no` between two silences changes nothing, two real `no` still count. Also green merged with `next-stack-7` |
| A6 | yes | with only mksh or only busybox (both real) no shell is taken, and the tests that need one skip |

**What stays of A2.** A full disk and a `ps` that takes no signal, both at once: the caller waits (by reading). Two faults at once, and nothing in a shell cures it; no condition.
**The price of A4.** Any process that has the supervisor's old PID keeps the lifetime from "gone": `start`, `stop`, `fail` and `hung` refuse, and nothing is signalled. That is the safe side; a person has to look. My own earlier test used a `sleep` as the supervisor, so it asked for
no more than that.

## A1 after the run on a real FreeBSD

**The cure is right. The danger was smaller than I wrote.** I read FreeBSD 15.1's kernel, `libkvm` and `ps` once more. `ps` first takes the list of processes and then asks for each one's arguments; it prints `[name]` when that second question fails or gives nothing. For a command
line up to `kern.ps_arg_cache_limit` (256 bytes; the daemon's has 162) the kernel keeps a copy, from exec until the process is reaped:

| Case | What `ps` shows for the daemon |
|---|---|
| It has no memory to spare, is swapped out, or hangs | its arguments: the copy is in the kernel |
| It is ending (`P_WEXIT`), however long that takes | its arguments: the copy goes only with the reaping. "lives" is the right answer |
| Zombie | `<defunct>` |
| Reaped between the two questions of one `ps` | **`[homelabfs]`**: it is gone at that moment. "unknown" now, "gone" at the next look |
| Starting | the arguments of `jexec`, which hold the same words, then its own: they are changed in one step |
| Another user asks | the arguments: the right to see the process is enough, also past the limit. That is why the two checks are red |
| A command line **past** the limit | read from its memory: `[name]` while it is ending, or if that memory cannot be read |
| A kernel thread | always `[name]`: it has no arguments. It cannot be the daemon; its PID in `server.pid` would be "unknown" for good, and gets no signal |

So for this daemon as it is started today I found no way in which a **living** one is shown as `[homelabfs]`; the SIGQUIT to a healthy daemon that I showed in A1 needed a `ps` that FreeBSD does not have. The cure costs one look and covers a longer command line or a lowered limit, so it should stay. The other half of A1 (a `ps`
that ends with an error, `stop` over a port in use) does not depend on this.
In `06-watcher.md` the "other side" of A1 (a dead daemon shown as `[name]` for ever) cannot happen for the same reason: once it is reaped it has no row.

## The conditions

**B1.** Y5 let the proof take up to 30 s (`SLOW_S`), because on a host that swaps `ps` takes seconds. `PS_S=5` now cuts each `ps` before that, so the 30 s are never reached. With 7 s for each `ps` the test sees the signal at `082d7d90` and none at `f00adbc1` in 50 s. A host that
swaps is just where the daemon may hang. The dead-man does say so once a minute. Cure: a longer limit, or a second question with a longer one after a 124; the sum of a tick's questions must stay below the 120 s of the heartbeat.

**B2.** `timeout` ends the small shell and not `ps`, so a `ps` that would end at the first SIGTERM stays as well. The dead-man alone left 6 in 26 s in the test (looks each 0.2 s). With the real 5 s between looks I reckon two in 15 s, some 11 000 in a day, without the watcher's: on a host with
other people's VMs that is a danger of its own. Cure: the small shell writes down the PID of its `ps`, which gets a SIGKILL that nobody waits for; and while an earlier one is still there no new one is started ("no reading").

**B3.** See below.

**B4.** For `[name]` ask about a kernel thread: a row of `ps -ax -o pid= -o command=` whose command is in brackets. `alive` must say "unknown" of it, and that needs no other user. The two checks as `nobody` go, or turn round: a command line past the limit is readable, and "lives" is right. Also: refuse if `sysctl -n kern.vm_guest` is `none`, as `canary-dataset-vm.sh` does; without root the last line should say what was left out.

## The merge with `next-stack-7` (`dfbee4f1`)

**The two scripts were not changed there.** `nfs7-serve.sh` and `canary-watch.sh` are the same files at `082d7d90`, `origin/main` and `dfbee4f1`; only `vk5-gaps` changes them, and the merge has them as they are here. What changed there is what calls them, or is joined to them
(`guestgate-f3.sh`, `canary-watchsteps.sh`, the steps for failures and load). The text of both heads merges without a conflict, with `origin/main` too.

In meaning they fit:
- `kill9` reads the clock after the proof, so a slow `ps` cannot make its SIGKILL late.
- `others` in `guestgate-f3.sh` now goes through the new `ps`. The small shell's own command line has none of the words it looks for, and a list that was cut off ends with an error, which it takes for no reading.
- `end_volume` there knows the new refusal ("is not known at this moment") and says to ask again at once.
- The rehearsal plays `ps` for the VM steps as a shell function. The two tools define their own after it and ask nothing that is played.
- A status with a `ps` that hangs takes some 20 s. The watcher's 60 s for `fail` hold that.

`metrics --textfile` over the jail's link is in neither of the two scripts. I did not look at it; it stays with its author.

## The VM script

**Safe on a disposable FreeBSD VM: yes, as root.** It writes in its own new directory (and short files in `/tmp`), changes no setting, makes no jail, and signals only PIDs that it wrote down itself. One small rest: at its end it sends SIGKILL to all of them,
also to those that ended before; a PID used again within that minute would be hit. FreeBSD gives PIDs in turn, so on a VM of one's own that does not matter.

**Does it prove `alive` with the real daemon in the real jail? No.** Its "daemon" is a `/bin/sh` loop with the daemon's words as arguments, there is no jail (`jail_up` and `port_free` are stubs), the supervisor is a `sleep`, and `proved` is not called. What it does prove is worth the run:
FreeBSD's exit status, `<defunct>`, and the limit with FreeBSD's own `timeout` and `sh`: all green in the run of today (its lines came to me as a summary; I did not see the output).
Three tools with one cure taken out each fail the check that is meant for it.

**For B3** the laptop pair is the place, with the merged tools: `status` says `ALIVE yes`; after `stop`, `ALIVE no`; then a refuse-all lifetime whose server gets a SIGTERM: `current` stays, and `stop` ends server and supervisor. `canary-watch-vm.sh --jail` shows the proof in a jail, but with a played daemon too.

## What ran

- `vk5-gaps-review-tests` at `1ab53778d`, on top of `162acb8f`: `tools/lab/test_vk5_gaps_review.py`, 9 tests, 2 marked (B1, B2). On btrfs, as nobody, PIDs over 150 000, with dash: green. With mksh or busybox in its place: skipped (A6).
- B1's test with the tools of `082d7d90`: green.
- `next-stack-7` merged with `f00adbc1`, as root: `test_canary_failsteps`, `_loadsteps`, `_load`, `_rehearse`, `_run_sheet`, `_whole`, `_watchsteps`, `test_wk5_review_1` to `_3`, `test_rk5_review`, `test_nfs7_tools`: green (in parts; one test of the rehearsal ran out of my time first
  and passed alone). With `162acb8f` in the merge: only the tests of `look` for A5, green.
- FreeBSD's `ps`, `timeout`, `daemon` and `kern_proc.c` were read in their source; I ran none of them. No lab host, no VM of my own.
- Not run: the author's own runs, the quick set, the full suite.

# vk5-gaps, second look: `437af3dd`

## Verdict: PASS with conditions. C1 before the freeze, C2 to C5 before the run of 24 hours

Read and attacked: only what changed since `609cadcc`. **B1, B2 and B4 are met** in the normal case; B3 was left out as asked. No gap here sends a wrong signal or calls a dead daemon alive from an old answer; they make a guard silent or late, or start one `ps` too many.
C2 to C5 lie in the two scripts that the freeze will fix, C1 to C3 in the same function. I would cure all five in one change before it.

| # | What | Due |
|---|---|---|
| C1 | The directory of the questions, `/tmp/hfs-ps-UID`, has a name that everybody can know and is taken as it is: a link, or a directory of another user | **before the freeze** (and so before a lab step on f3) |
| C2 | Two askers at the same moment start two `ps` and share one file for the exit status | before the 24 hours |
| C3 | A `ps` that no signal ends is asked again when its loop writes no time for 10 s: they pile up again | before the 24 hours |
| C4 | `wait_exit` counts turns, not seconds: with a slow `ps` a stop, and the wait after SIGQUIT, last far beyond their limit, with the volume's lock held | before the 24 hours |
| C5 | On FreeBSD the watcher's `timeout 30 ... status` and `timeout 60 ... fail` wait for every descendant: a `ps` that cannot be ended holds the watcher (by reading) | before the 24 hours |

## B1, B2 and B4

| # | Met | |
|---|---|---|
| B1 | yes, otherwise than you wrote | the caller waits 30 s. "Late answers count with their age" is **not** built: a late answer is dropped, and the document says so. I agree: an old answer would need its age in each proof |
| B2 | yes, but for C2 and C3 | an asker waits for an earlier one of the same question. A `ps` that takes a signal is ended by its own limit; also with the loop standing still there were never more than two |
| B4 | yes | `kern.vm_guest`, a kernel thread for `[name]`, and what was left out is in the last line. By reading: I did not run it, and by the document this form has not run on FreeBSD |

## Your questions

**The file of a question**

| Attack | Result |
|---|---|
| Two askers, one a little later | the second waits, then asks itself. Good |
| Two askers in the same moment | two `ps` (C2) |
| The asker is killed | its `ps` ends by its own limit; the question is free again after that. Good, but not after 10 s as the document says: `ps_free` first waits until 30 s after that question began |
| A file from an earlier run, from the future (clock set back), cut short, of rubbish | asked again, and a strange file named in it is not removed. Good |
| A step of the clock while a `ps` runs | the loop writes the new time within a second. Good (by reading) |
| A full `/tmp` | `ps` alone, 5 s. If it fills up between the question and the exit status, one reading is lost. Safe (by reading) |
| A link in place of the directory, or another user's directory | **C1** |

**Too late for their own limits?**
- **The dead-man:** three questions before its signal (its look, `fail`'s look, the proof; counted in the test for `fail`), so under 90 s at 30 s each. It shares its first question with every `status`, also the watcher's, and may wait for that one first: up to 30 s more for each of the two looks.
  So on such a host the signal comes some 4 minutes after the last heartbeat, in the worst case 5 to 6, and not after the plan's 130 s. The document's "under the 120 s" leaves out the waiting for another asker. The end is late, not wrong; the numbers belong into the document.
- **The watcher:** `status` has 30 s and asks two questions. From about 15 s for each `ps` on it has no answer in time, gives no heartbeat, and a healthy canary ends `INCONCLUSIVE`. That is the plan's rule (D36) and was so at `082d7d90` too. Know it when a run ends that way.

**A dead daemon that looks alive?** An answer is never used twice. What `ps` prints is at most as old as that `ps`, 30 s. The proof's own bound of 30 s around `ps` is unchanged.

**Can "asked again after 10 s" pile up on a host that swaps?** Not for a `ps` that can be ended. For one in the kernel that takes no SIGKILL, yes: C3.

## The conditions

**C1.** The tool runs `mkdir ... || true` and goes on whatever is there. In the test a link in its place was followed and two files were written through it; as root that is a file of root's choice for whoever made the link (I know of no protection against it on FreeBSD as there is on Linux). A directory that belonged to another user, with one old
question and a fresh time in it, kept the tool at "no reading": the owner can blind the last guard for as long as they like. It needs a local user or a broken-into service on f3, but f3 is production now and the tool runs there as root. Cure: after `mkdir` go on only if it is a directory, no link, one's own (`[ -O ]`)
and closed to others; else the way without a file. Or put it below a directory that only root can write.

**C2.** `mktemp` lies between "no file" and the file. In the test both askers started a `ps`. They share `.rc`: one takes the other's status, or removes it, and then waits 30 s for nothing. A status 0 that is not one's own gives an **empty answer with status 0** (shown with a status that the test puts there). Every caller that I read
wants to see its own row or some text, so that is no reading and never "gone"; the next one written may not. Cure: `mkdir KEY` as the lock of the question, and the status in a file of each asker's own.

**C3.** The sign of life is a loop that forks `date` and `sleep` each second. On a host that swaps that can stand still for 10 s; then the question counts as free. With a `ps` that no signal ends and the loop stopped, three rounds left three `ps`. That is the case for which B2 was made, only slower: at most one in 30 s for each question.
Cure: write down the PID of the `ps` too; as long as that process is there and is a `ps`, the question is not free.

**C4.** Older than this range, but 30 s for each `ps` make it six times worse. `STOP_S` = 15 is 150 turns with at least one `ps` each; in the test 2 s became over 20 questions. At 29 s each a stop of a daemon that does not end would take over an hour, and the lock is held for all of it (the watcher ends the volume after 300 s of that). Cure: compare `now` or
the time since boot with the start.

**C5.** Without `--foreground` FreeBSD's `timeout` becomes the reaper of all its descendants and ends only when none is left (its source: `PROC_REAP_STATUS`, `rs_children == 0`). A `status` that leaves a `ps` in the kernel therefore holds the watcher for good: no heartbeat, no word, no signal of its own. "So the caller always goes on" is true for the
function `ps` and not for these two callers. Linux does not show it, so there is no test. Cure: `timeout --foreground` for both; the `ps` below has its own limit.

## What ran

- `vk5-gaps-review-2-tests` at `827be70e5`, on top of `437af3dd`: `tools/lab/test_vk5_gaps_review2.py`, nine attacks on the function `ps` of each of the two tools and two on the whole tool; marked: C1 (two), C2 (two), C3, C4. The limits of the function are 1, 3 and 2 s there. With the marks off each fails for its reason.
- On btrfs, as nobody, with PIDs over 150 000 and dash: green; the test with another user's directory needs root and was skipped there. With only busybox or mksh: skipped (A6).
- The quick set against `origin/main` on that commit: PASS. All `TestWho...` green. No Go file was changed, so no package had to run again.
- Not run: the author's runs, `canary-alive-vm.sh`, the full suite. No host was contacted.

**Attack first at the next look:** the lock of a question that is left behind by a killed asker or a reboot (the cure of C2 and C3 must not blind the guard), and C1's check with `/bin/sh` of FreeBSD.

# vk5-gaps, third look: `40d02671`

## Verdict: PASS with conditions. Nothing stands in the way of the freeze

Read and attacked: that commit only. **C1, C2, C3 and C5 are met, C4 too.** No way to a wrong signal found. Two gaps are left in `ps`; both end in "no reading" or in one `ps` too many. The freeze fixes the script they are in, so each is to be cured **or accepted in writing**.

| # | What | Due |
|---|---|---|
| D1 | A file system with **one free block**: every question is "no reading", and the way without a file is never taken | before the 24 hours |
| D2 | A question's time is read before the wait for an earlier asker; and an asker that stood still for over 32 s removes the next one's question | before the 24 hours |

## C1 to C5

| # | Met | By what |
|---|---|---|
| C1 | yes | a link, another user's directory, a file, a mode open to others, a link to nothing: refused, nothing written through it (my tests). `/var/run/hfs-ps` as root and the refused link: the operator's FreeBSD run |
| C2 | yes | one of two askers has the question; answer and status are each asker's own |
| C3 | yes | a `ps` whose shell, timeout and loop were all killed still keeps its question (my test) |
| C4 | yes, by reading and the earlier test | seconds, not turns. The last look comes on top, up to about a minute. A step of the clock ends the wait early: a stop then says "did not exit", and the dead-man goes on to its SIGQUIT sooner |
| C5 | yes, by reading and the author's played `timeout` | see "The watcher's `fail`" below |

## The author's questions

**The fifo.** On FreeBSD 15.1 an open for reading returns at once while a process holds it, and waits when none does (the operator's run of `canary-alive-vm.sh`, 37 of 37). Who else can open it: only the same user, it is 0600 in a 0700 directory. Another asker's look opens it for reading only and does not count as "held" (my test). If `mkfifo` fails, only the written time is left, as before.
Each left question costs its finder 5 s for this look, after the wait of up to 32 s.

**The break of a left lock.** Two askers forced to break it at the same moment: two `ps` at most, each asker has its own whole answer or none, and the next question is clean (my test). **Leaving this open is harmless.** Files of the old asker only are removed.

**Check and use.** Below `/var/run`: nobody but root can get between. Elsewhere it holds as long as the directory above has the sticky bit, or only its owner writes there: then nobody else can rename or replace a directory that is one's own. With a `TMPDIR` that others can write and that has no sticky bit, another user can swap it after the check. So: **start the tools as root without `TMPDIR`**; one line in the document. Two tools with different `TMPDIR` also do not see each other's question.
What is left of the attack below `/tmp`: a planted directory is refused, and then each `ps` has 5 s and not 30 (B1 for that case). It is said in the log. It does not concern root without `TMPDIR`.

**noclobber on a full file system.** Quite full: the answer's own file cannot be written and `ps` runs alone. Good. One block free: D1.

**No reading for a minute.** The minute counts from the start of the `ps` that had to be ended, so it is some 30 s after its end (my test, scaled). For the dead-man that is **one more delay of about 30 s for each `ps` that ran into its limit**, once the host is well again. While each `ps` takes over 30 s there is no reading at all, with or without the rest, so there is no upper limit in time: the plan's 130 s do not hold there, nor do the "4 to 6 minutes" of the document, which are for a `ps` just under 30 s. It is the safe side: no signal without a proof. The document should say that second half.

**The watcher's `fail`** (by reading). With `--foreground` SIGTERM after 60 s reaches only the tool's shell. Its trap runs when the `ps` under way has come back, and it then ends without a signal: no left-over process can signal later. But the watcher's own signal comes up to about a minute later than `FAIL_S` says. In exchange it always comes. Worth a line in the document.

## The conditions

**D1.** `ps_take` returns 1 for "another has it" and for "made, but the line did not fit". In the test (a small tmpfs with one block left after the directory) the answer's file took the last block, the question's file was made empty, and `ps` called that "taken": `ps_free` removed it, `ps_take` failed again, and so four times out of four. At `437af3dd` a failed write went to `ps` alone. I do not know how close ZFS comes to this; it needs the file system of `/var/run` to be all but full, and lasts as long as that.
Cure: when the second `ps_take` fails and the question's file is empty or gone, take the way without a file.

**D2.** (a) `ps_t` is set at the start of `ps` and written after the wait: a question that waited 30 s is 30 s old when it begins. The next asker then does not wait for it but gets "no reading" at once, and the rest after a `ps` that had to be ended is shorter. (b) An asker that has its status and is stopped for over 32 s before its `rm` removes the files of whoever took the question in between: a third asker starts a second `ps` beside the running one.
Both are safe: each has its own answer. Cure: set `ps_t` in `ps_take`; remove `.at` and `.life` only if `.at` still names one's own file.

## What ran

- `vk5-gaps-review-3-tests` at `ee39d2c84`, on top of `40d02671`: `tools/lab/test_vk5_gaps_review3.py`, eight attacks on the function `ps` of each of the two tools, three of them marked (D1, D2 twice). With the marks off each of the three fails for its reason. Limits 1, 3 and 2 s there.
- On btrfs, as nobody, with high PIDs and dash: green; D1 needs root and was skipped there. With only busybox or mksh: skipped (A6).
- The quick set against `origin/main` on that commit: PASS. All `TestWho...` green. No Go file was changed, so no package had to run again.
- From the operator, not by me: `canary-alive-vm.sh` of `40d02671` on FreeBSD 15.1-RELEASE-p8 as root, PASS, 37 checks.
- Not run: the author's runs again, the full suite, `wait_exit` and the watcher's `fail` with a slow `ps` on FreeBSD. No host was contacted.

**Attack first at the next look:** D1's cure (the way without a file must not open a second `ps` beside one that hangs).

# Canary plan, part 6: the watcher on f3 (CN7, as built)

> **What:** `tools/lab/canary-watch.sh`, the process on f3 that carries a canary while the workstation is away.
> **When:** before writing `prepare` and `cleanup` of the driver, before the first canary, before changing a limit.
> **Sections:** what it does; the limits; not known; time; who gets the signal; one watcher; **the calls the driver
> must make**; what ran; **what only a real FreeBSD can show**; defaults taken.
> Not normative for the forms: [part 5](05-evidence.md) decides what `minutes.jsonl` must hold.

Nothing of it has run on f3. `canary-watch-vm.sh` passed on a FreeBSD 15.1 VM as it was at `fa07473c` (Paul,
23 of 23, as root and as another user); what was built since is in "What only a real FreeBSD can show". It is off
until the driver calls it; no existing run kind calls it.

## What it does

It runs as root under FreeBSD's `/bin/sh` with the base system's tools only (`date`, `sysctl`, `ps`, `timeout`,
`swapinfo`, `awk`, `sed`, `daemon`, `jexec`, `zfs get`), from the copy staged next to the staged `nfs7-serve.sh`, and
calls that reviewed tool for everything it already does: `status`, `heartbeat`, `fail`. Its one signal of its own is
the second way of "Who gets the signal".

Every 10 s it looks; every minute, and at every look whose heartbeat differs from the look before, it appends one line
to `watcher/minutes.jsonl`. A value it could not read is `null` there. Every line has the daemon's PID and its start
time as `ps` prints it (`daemon_pid`, `daemon_started`; review uk5, E14), so that the reader sees each new daemon,
planned or not.

| Read | With | Limit of 30 s |
|---|---|---|
| alive, PID, lifetime, memory, `nfs-status` | `nfs7-serve.sh status` | yes |
| history operations | `jexec hfsnfs7 homelabfs metrics --textfile` into `watcher/metrics`, limit `operations` | yes |
| dataset used | `zfs get -Hp -o value used DATASET` | yes |
| f3's swap in use and in all | `swapinfo -k`, all devices added; once a minute | yes |
| pages swapped out, free, inactive, laundry | `sysctl -n vm.stats.vm.v_swappgsout v_free_count v_inactive_count v_laundry_count hw.pagesize`; once a minute | - |

**The heartbeat** is `nfs7-serve.sh heartbeat`, the file the dead-man reads. A look gives it only if all of this
holds: every value was read; none breaks a limit; `nfs-status` says serving and the domain is open; the daemon is the
process seen first in this lifetime (same PID, begun at the same time); the dead-man of the volume is seen; the
minute's line and `watcher/state` were written; the end time is not over, read again right before the heartbeat. After the volume was ended it never gives one.

So a watcher that is killed, stopped (SIGSTOP), hung in a command, or whose files the disk does not take, and a daemon
that does not answer, all end the same way: the dead-man fails the volume, at the latest 120 s after the last
heartbeat plus its poll of 5 s. A stopped watcher that comes back later gives no heartbeat first: it sees its own
lateness and ends the volume.

## The limits

| What | At | Then | Verdict ([part 5](05-evidence.md)) |
|---|---|---|---|
| Daemon memory | 512 MiB | ends the volume at once | `FAIL` |
| Dataset used | over 2.5 GiB | ends the volume | `FAIL` |
| History operations | 80% (13,107) | `watcher/read-only` for the driver, once; it cannot reach Rocky itself | - |
| History operations | 90% (14,745) | ends the volume | `FAIL` |
| f3's swap in use | 50% | `watcher/swap-warning`, once, and a line in `watcher.log` | a NOTE |
| f3's swap in use | 75% | ends the volume, reason `host: swap ...` | `INCONCLUSIVE` |
| Pages out to swap in each of 5 readings a minute apart, under 1 GiB free each time | - | ends the volume, reason `host: pages ...` | `INCONCLUSIVE` |
| The end time, by the clock or by the time since boot | over | ends the volume | `INCONCLUSIVE` |
| The clock set back by 5 s or more between two looks | - | ends the volume | `INCONCLUSIVE` |
| A look 120 s or more after the last heartbeat | - | ends the volume | `INCONCLUSIVE` |
| The dead-man of the volume not seen in 3 looks in a row (W7) | - | ends the volume | `INCONCLUSIVE` |
| The volume's lock held by one holder, not the dead-man, for 300 s (W8) | - | ends the volume | `INCONCLUSIVE` |

"Ends the volume" is `nfs7-serve.sh fail --apply`: SIGUSR1 to the run's daemon, which then refuses everything for
good. The reason and its time go to `watcher/ended` first; with that file there is no second start for the run.

**The dead-man is watched too** (review vk5, W7, W8). It is what ends the volume when the watcher cannot; if it is
gone, or if it cannot look because the volume's lock is held for good, a watcher that then dies leaves a canary that
nothing ends. So the watcher reads `deadman.pid` and that process's command line at every look (reads only): a look
without it gives no heartbeat, three in a row end the canary, and `start` refuses without it. A `ps` that fails is
"not known", not "gone": the answer must show the watcher's own shell too.

**f3's memory** (Paul, 2026-12-25). On the real host 2 GiB of swap filled to 93% in a day and a half with Rocky's VM
up; with swap full FreeBSD kills the largest process, which is Rocky's bhyve, and that is a forced kill of Rocky. So
the canary ends itself cleanly before. The plan's earlier "swap 0" is gone: swap in use by itself ends nothing. The
watcher changes no setting of f3 for it and never touches Rocky. A limit of HomelabFS is said before the host's when
both are broken in one look. The swap is read at **every look** (W6): it can fill within a minute. `start` refuses
on a host whose swap is at 75% already. **Ending the volume frees no memory**: the daemon lives on and refuses. So
the driver must go to `cleanup` at once when a run ends by the host's memory (the table below); until then the
daemon's memory stays in use, and that is the time in which the host can still run out.

**The heartbeat rests on a fresh answer** (W4, W5). The daemon is asked last in a look, and no heartbeat is given on
an answer older than 30 s. "No heartbeat for 120 s" ends the run only if nobody else gave one either: the watcher
reads the age of the volume's `heartbeat` file, so the driver's heartbeat at the start of F1's new lifetime counts.

## Not known

A look with any value not read gives no heartbeat and writes why into `watcher.log` (once per reason) and `null` into
the line. **The safe number: looks without a heartbeat for 120 s end the run**, by the dead-man; the plan names 30 s
for an answer of `nfs-status` and 120 s for the dead-man, and nothing longer for any other value. That is 12 looks in
a row, fewer when a command takes its 30 s. One good look in between begins the count anew. A host number that failed
is asked again at the next look, not a minute later; the count of five paging minutes begins anew after it.

## Time

The end time is fixed by the first `start` of a run (`watcher/end`, at most 26 h away); a later start names the same
one or none. The run's first watcher writes it in time since boot too (`watcher/end.since-boot`), and every later
one reads that: a clock set back while no watcher runs, as in F3, gives no more time (W2). It is over when the wall clock says so **or** when the time since boot says so, whichever is first: the
time since boot is `date +%s` less `kern.boottime`, which FreeBSD moves together with the clock. A clock set forward
ends the run early; a clock set back gives no more time, and by 5 s or more it ends the run, because the heartbeat on
the disk would then be a time to come and the dead-man would wait that much longer. A `sleep` that oversleeps is seen
at the next look: 120 s or more since the last heartbeat end the volume by the watcher's own hand. A step forward of
less than 120 s ends nothing; one of 120 s or more makes the heartbeat on the disk that old at once, and the dead-man
may fail the volume before the next look (by reading; review vk5).

A time since boot that cannot be read is not 0 (W3): that look gives no heartbeat, nothing ends by it, and what
counts from a time since boot begins at the first one read. Only a watcher that cannot read when it began itself, in
five tries a second apart, does not start.

## Who gets the signal

Never a pattern. The watcher asks `nfs7-serve.sh status` again right before, compares the PID and when it began with
`watcher/daemon.seen` (lifetime, PID, start in seconds since boot, start as `ps` prints it; written at the first look
of each lifetime), and only then calls `nfs7-serve.sh fail`, which checks the PID, the command line and the ready
line itself and holds the volume's lock. A new lifetime (F1) is seen new.

**When a process began** (review vk5, W1). FreeBSD keeps a process's start as time since boot and adds the boot time
when asked, so a step of the clock moves `ps -o lstart` of every living process: after a step of a second the daemon
and the watcher were strangers. A start is now the time since boot less `ps -o etimes`, which a step leaves; two
readings may differ by 2 s. The same `lstart` to the second counts as the same start too, for a system whose step
moves the other one. The lines of `minutes.jsonl` carry `daemon_started` as `ps` printed it at the first look of the
lifetime, so a step makes no new daemon there either.

**A watcher that ends says why and acts** (W1, W8). It tries at up to 12 looks, 10 s apart: no daemon alive, or the
dead-man has fired: nothing to do, and said. The PID is proven: `nfs7-serve.sh fail`, with 60 s for it. If the tool
cannot (the volume's lock is held by a call that hangs or died), **the second way**: the watcher sends SIGUSR1
itself, to that one PID, proven again right before, and only to a run lifetime whose ready line has
`fail_for_good` (without it the signal would end the process). It takes no lock and touches nothing else. If the PID
is not proven in all 12 looks (another process has it), no signal goes anywhere: `watcher/not-ended` says so, `status`
shows `NOTENDED`, the exit status is 1, and the dead-man acts at its time.

## One watcher

`watcher/lock` is a directory; `lock/owner` holds the watcher's PID and when it began. A second `start` or `run` is
refused while that process lives (a zombie does not live). A dead watcher's lock is cleared only by `start`, one at a
time (`lock.break`), and only when the owner is proven gone: no such process, or that PID began at another time. An
owner that cannot be judged (`ps` or the time since boot gave no answer, another form) keeps its lock (W1). A lock
without an owner, or a left `lock.break`, is never removed by the tool: it names the directory for a person.

## The calls the driver must make

`prepare` and `cleanup` are written on `tk5-second`; `canary-window.sh` was not touched here. On f3, as the other
staged tools: `doas -n /bin/sh /var/tmp/hfs-nfs7-RUN/bin/canary-watch.sh ACTION --run RUN --name NAME [--apply]`.

| When | Call | Note |
|---|---|---|
| `prepare`, with the other tools | stage `canary-watch.sh` as `RUNDIR/bin/canary-watch.sh`; its hash into `reviewed/` | it refuses without the staged `nfs7-serve.sh` |
| step `watch`, after `nfs7-serve.sh start` passed | `nfs7-serve.sh heartbeat --apply`, then `start --dataset DS --end EPOCH --apply` | `PASS watcher PID of RUN runs`; the end time is the plan's `watch_hours` after now; refused without the volume's dead-man |
| every minute or less, while the workstation is there | `status` (reads only) | `ENDED` not `no`: go to cleanup, **at once and before anything else when the reason begins with `host:`** (stop the workload, take the evidence, `nfs7-serve.sh cleanup`: only that frees the daemon's memory; W6); `NOTENDED` not `no`: the volume still serves, end it (`nfs7-serve.sh fail`) and look; `READONLY` not `no`: tell the workload to read only; `SWAPWARNING` |
| before F3, and before the clean stop of the daemon | `stop --apply` | no heartbeat from then on: stop or release the daemon within 120 s, or give heartbeats yourself |
| after F3 | `nfs7-serve.sh heartbeat --apply`, then `start --dataset DS --apply` (no `--end`) | clears the dead watcher's lock; the same end time |
| step `stop-workload`, after `stop` | `finish --apply` | the end line; refused if a watcher died (the file then stays cut, `INCONCLUSIVE`); no `start` after it (W14) |
| before `nfs7-serve.sh cleanup` | copy `watcher/minutes.jsonl`, and `watcher/ended` if it is there, into the evidence under the same names | `watcher.log`, `state`, `swap-warning`, `read-only` under `watcher/` too: not judged, but read by people |

F1 and F2 need no call: in F1 the watcher sees no daemon, gives no heartbeat and takes the new lifetime as new; the
driver's own `start` of the new lifetime must give the first heartbeat, as today.

## What ran

`tools/lab/test_canary_watch.py`, about 7 minutes, on ext4 and on btrfs, as root and not; the review's attacks are
`test_canary_watch_review.py`. The script runs under `dash` there.
*Played*: every command a fake and the clock a file that only `sleep` moves: a good day, each value unreadable or
hanging, each limit at and under its number, the end time by both clocks, the clock forward and back, a sleep that
oversleeps, a PID used again by another process (the daemon's and the watcher's), a full disk for each of its files
(`/dev/full`), killed before every single command of two looks and of an ending look, the lock in each state, and the
whole evidence with the watcher's own file through `canary_eval.py`. *Real time*: the real `nfs7-serve.sh` with its
dead-man at 6 s for 120 s and a fake daemon: the watcher alone keeps the volume; killed, stopped and returned, a daemon
that does not answer, the end time and a limit each fail it in time; two watchers; a start again after a kill.

## What only a real FreeBSD can show

`tools/lab/canary-watch-vm.sh` asks these on a FreeBSD VM (never on f3: it refuses a host with a bhyve guest or the
lab's jail) and ends in one `RESULT` line. It changes nothing but a new directory below `/var/tmp`.

- `/bin/sh` there reads the script and runs a played day of it (dash is close to it, not it).
- The watcher's own `proc` (taken from its text): `ps -o pid= -o state= -o etimes= -o lstart= -p PID,SELF` gives a
  living process a start since boot that stays, a zombie and no process "gone"; the command line of a daemon.
- `sysctl -n kern.boottime` has the form `{ sec = N, usec = N } ...`, and the five `vm.stats` names print five numbers.
- `swapinfo -k` has the header with `1K-blocks`, and a `Total` line with two devices.
- `timeout 2 sleep 30` ends after 2 s with a status that is not 0; `date -u -r EPOCH` works.
- `daemon -f -p FILE -o FILE` starts a process that lives after its starter's session is gone.
- With `--step-clock`, by hand and as root only (W1; 34 checks then): it steps the clock 7 s forward and, seconds
  later, 7 s back, each at the edge of a second, so the clock is right again within about a tenth of a second; ended in
  between, it steps back first; if something else set the clock meanwhile, it leaves it and says so. It asks whether
  `kern.boottime` moves with the step, whether `lstart` does (a note), whether the start since boot stays, and whether
  a second watcher runs through the step forward, keeps its lock, and ends its volume with the signal on the step back.
- Not in the script, for f3 only: the real `homelabfs metrics` line; the 130 s with the real daemon; `daemon(8)`
  under an `ssh` that is cut; `/bin/kill -USR1` to the real daemon.

**Not yet run on a FreeBSD** (built after the VM's 23 of 23): everything with `etimes`, the dead-man's command line,
and `--step-clock`. Please run `sh tools/lab/canary-watch-vm.sh` and, as root, `sh tools/lab/canary-watch-vm.sh
--step-clock` again.

## Found on the way: the dead-man failed a healthy volume

`nfs7-serve.sh` wrote the heartbeat in place (`date +%s >heartbeat`): between the shell's truncation and `date`'s write
the file is empty, a tick of the dead-man that read it then took it for 0 and failed the volume. The watcher's
real-time tests showed it on btrfs (one run in three, at a heartbeat a second). With a heartbeat every 10 s and a tick
every 5 s for 24 hours it would have ended a real canary more often than not. Cured in `nfs7-serve.sh` itself, for its
three writers: the heartbeat is written beside and renamed into place (`beat`), each writer with a temporary file of
its own (`heartbeat.new.PID`; review vk5, W9: the driver and the watcher both write). No output of it changed. Its own tests
(`test_nfs7_tools.py`, 112) pass; that tool has an independent review, which this change needs too.

A second change there (review vk5, W8): when the dataset is full, `mkdir` of the volume's lock fails though nobody
holds it, and the dead-man skipped every look. It now probes with a second directory; if that cannot be made either,
its tick runs without the lock (no action can take it then), fires once by its own memory if the mark cannot be
written, and says so in `watchdog.log` if it can. A lock that somebody holds is skipped as before.

## Defaults taken

- 120 s without a heartbeat end the run, whatever could not be read (D36). The plan had a number for `nfs-status` only.
- The host's limits are judged `INCONCLUSIVE`; a reason of memory, dataset or history in `watcher/ended` is `FAIL`
  also when the minute's line is missing (D37, D38).
- B10 of the plan ("swap 0 on f3" before a canary) is the driver's check and was left as it is, the stricter side;
  with the real host at 93% it will refuse until someone decides. Not this task's to change.
- How much "not read" a run may have is the evaluator's: one line of fifty, all values together, never two in a row (D40).
- The watcher does not pause in F3: the driver stops it and starts it again (the table above).
- Three looks without the dead-man, and 300 s of one holder on the volume's lock, end the canary; 60 s for
  `nfs7-serve.sh fail` before the watcher's own signal; 12 looks of trying before the loud end (D50 to D52).
- A lock of the volume that is held for good while the watcher is dead too is still not closed: `nfs7-serve.sh` says
  so in `watchdog.log`, as before. Curing that needs a change of the lock itself, with its own review.

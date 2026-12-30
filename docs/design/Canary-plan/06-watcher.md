# Canary plan, part 6: the watcher on f3 (CN7, as built)

> **What:** `tools/lab/canary-watch.sh`, the process on f3 that carries a canary while the workstation is away.
> **When:** before writing `prepare` and `cleanup` of the driver, before the first canary, before changing a limit.
> **Sections:** what it does; the limits; not known; time; who gets the signal; no reading is not a no (with A1 to A6); reads without a bound; one watcher; **the calls the driver
> must make**; what ran; **what only a real FreeBSD can show**; defaults taken.
> Not normative for the forms: [part 5](05-evidence.md) decides what `minutes.jsonl` must hold.

Nothing of it has run on f3. `canary-watch-vm.sh` passed on a FreeBSD 15.1 VM as it was at `fa07473c` (the operator,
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
| history operations | `jexec hfsnfs7 homelabfs metrics --textfile /watcher/metrics` (the jail's own path, D98), limit `operations` | yes |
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

**f3's memory** (the operator, 2026-12-25). On the real host 2 GiB of swap filled to 93% in a day and a half with Rocky's VM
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
One of a time more than 5 s ahead is not fresh (X2). The driver gives heartbeats only in `start`, never in a loop.

**Who guards, for a person** (X4). `status` also prints `DEADMAN` (runs, or not seen), `LOCK` (free, or the holder
of the volume's lock), `HEARTBEAT` (its age) and one line `GUARD`: the watcher; the dead-man only; or **nobody**,
when the watcher does not run and either no dead-man is seen or the volume's lock is held by another process, so the
dead-man cannot look. That last case is the one nothing ends by itself. Also **nobody** (Y6): `watcher/not-ended`
is there, which is looked at before `watcher/ended`; or no watcher runs and the heartbeat is 240 s old and more
while no lifetime has `deadman.fired`.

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

**A watcher that ends says why and acts** (W1, W8). It tries at up to 12 looks, 10 s apart: no daemon alive, the
dead-man has fired, or a refuse-all server stands in the daemon's place: nothing to do, and said. The PID is proven: `nfs7-serve.sh fail`, with 60 s for it. If the tool
cannot (the volume's lock is held by a call that hangs or died), **the second way**: the watcher sends SIGUSR1
itself, to that one PID, proved right before (below), and only to a run lifetime whose ready line has
`fail_for_good` (without it the signal would end the process). It takes no lock and touches nothing else. If the PID
is not proved in all 12 looks (another process has it), no signal goes anywhere: `watcher/not-ended` says so, `status`
shows `NOTENDED`, the exit status is 1, and the dead-man acts at its time.

**The proof before a signal** (review vk5, X1; the operator's requirement of 2026-12-25). f3 runs a production VM, so no signal may reach a
process that is not proved to be this run's daemon at that moment. One call, right before the signal,
`ps -ww -o pid= -o ppid= -o etimes= -o jid= -o uid= -o command= -p PID,SELF`, must show all of this, and the tool's
own shell beside it (so a `ps` that failed is not read as an answer):

| What | Compared with |
|---|---|
| the start in seconds since boot (time since boot less `etimes`) | what was written down at the lifetime's first look (`watcher/daemon.seen`), within 2 s; `lstart` does not count here |
| the jail (`jid`) | `jls -j hfsnfs7 jid`, and that jail's root is the run's directory |
| the user (`uid`) | the tool's own (`id -u`) |
| the command line | the run's binary, `nfs-serve --config`, and this volume's config, as the jail names them |

A PID of 0 or 1, the tool's own, or a reading that fails: no signal. The same rule holds for **every signal of
`nfs7-serve.sh`** (`fail`, `hold`, the dead-man's SIGQUIT, `stop`): they all go through its `send`, which calls the
same proof with the start that `start` wrote into the lifetime (`server.since`). The supervisor of a refuse-all
lifetime is `daemon(8)` on the host with a title of its own: it is proved by its child, which is the daemon as above
and names it as its parent in the same call. A test finds a `kill` without that proof in either tool
(`no_proof`). **What is left:** the moment between the `ps` call and the signal, some milliseconds, in which the PID
would have to end and be given to another process; a shell has no way to close that.

**No reading, no signal; but a guard asks again and says so** (review vk5, last look, Y1 to Y5).
- **A slow `ps`** (Y5): on a host that swaps `ps` takes seconds. The time since boot is read before and after it,
  and the start must fit between the two readings, with the 2 s; over 30 s between them is no reading. Jail, user
  and command line are as strict as before.
- **The dead-man** (Y2): "not proved at this moment" is not "the daemon hangs". It then sets no mark and sends no
  SIGQUIT, asks again at every look (5 s) until the signal is sent or the daemon is gone, and writes
  `dead-man: NO SIGUSR1 was sent ... (try N)` into `watchdog.log` at the first try and once a minute.
  `deadman.fired` now means that SIGUSR1 was sent. A SIGQUIT whose proof fails is owed in the same way.
- **The start** (Y3): `start` reads it up to five times. The launch's own time since boot is written into
  `launched.since` before anything is started; a daemon whose start stayed unread is proved by having begun between
  that and the end of its 15 s to get ready, so `fail` and `stop` can end it. `stop --restart` never launches
  refuse-all over a daemon that lives.
- **`guestgate-f3.sh kill9`** (Y1): its SIGKILL goes through the same `send`; refused otherwise.

## No reading is not a no

Review vk5, one more look (Z1 to Z5; slice `vk5-alive`). **`alive` in `nfs7-serve.sh` has three answers:** `lives`;
`gone` (a second `ps` shows the asking shell and not the PID, or the PID with another command line); and
`unknown`. Without a PID (`server.pid` could not be written, as on a full disk) a lifetime is gone only if its exit
status is written, or the jail is up and nothing listens on the port. On `unknown` an action refuses (exit 2,
`not known at this moment`), `status` prints `ALIVE unknown (no reading)`, and the dead-man does nothing, asks again
at every look, and says so in `watchdog.log` at the first try and once a minute. So no reading never leads to
refuse-all, to SIGQUIT, to a start, to a cleanup or to a stop that calls itself done; `stop` writes `deadman.stop`
only when the daemon is gone for sure, and a restart that failed launches refuse-all only then and with a free port.

Also: after the signal nothing changes `signal_daemon`'s exit status (Z2); the start is written down only from a
reading with the time since boot before and after `ps` at most 1 s apart, in `server.since` and in the watcher's
`daemon.seen`, which stays unwritten for that look (Z3); the launch's time is read up to five times (Z4); a heartbeat
that came again, or a new lifetime, ends the dead-man's count of tries (Z5).

**Every other reading whose failure was taken for a no**, in the three tools that run on f3:

| Reading | A failure was taken for | Now |
|---|---|---|
| `cat LIFE/mode` | "refuse-all; nothing to signal": the dead-man marked the lifetime as fired and sent nothing, for good | no reading: refused, asked again |
| `cat heartbeat`, the file is there | a heartbeat of 1970: SIGUSR1 at once | asked again for 120 s; then it is old |
| `cat g8-deadline.start` | an arithmetic error, which ends the shell: the dead-man | asked again |
| `nfs-status` after SIGUSR1 | "hung": SIGQUIT to a daemon that answers | asked three times |
| `ps -ax` in `kill9` (`others`) | "no other daemon": the admin socket was removed | FAIL, the socket stays |
| `jls` in `port_free` | "no jail, so the port is free" | as before for `start` and `stop`, which ask `jail_up` or the PID too; not enough for "gone" without a PID |
| `cat current`, the file is there | "no lifetime" | no reading |
| `jls` in `jail_up`, for the dead-man | "the jail is gone": one wrong line in `watchdog.log`, the tick is skipped | **open**: harmless, it asks again at the next tick |
| the ready line (`declares`) | "did not declare fail_for_good": the dead-man goes on to SIGQUIT and refuse-all | **open**: it ends the volume, which is the safe side; a daemon that lives passed this check at its start |
| `kill -0` of `deadman.pid` (`deadman_runs`) | "no dead-man": `start` starts a second one | **open**: both look under the lock, the mark lets one fire, both go home at a stop |
| `kill -0` of the lock's holder | "the holder is dead" (also EPERM, for another user's process) | **open**: all of a run's tools are one user's |
| `grep` of the journal (`meant`), `cat gate-since` | "nobody meant it": `ENDED BY ITSELF` for a stopped lifetime | **open**: a wrong line fails the gate, never passes it |
| `cat watcher/lock/owner` | "the owner is gone" | **open**: a lock without an owner is never removed by `start` |
| `cat VOL/current` in the watcher's end | no `deadman.fired` is found: it ends the volume | **open**: the safe side |
| `swapinfo`, `zfs get`, `sysctl`, `status` in the watcher | `null` in the line, never a value | as before |

### After the look at 082d7d90 (A1 to A6; slice `vk5-gaps`)

- **A1.** A process whose arguments `ps` could not read is printed as `[homelabfs]`; a `ps` may also end with an
  error after its first rows. Both are `unknown` now, never `gone`. `stop` launches refuse-all, or sends the dead-man
  home, only over a daemon that is gone for sure **and** with a free port. The review of `vk5-gaps` read FreeBSD's sources: the daemon as it is
  started today (162 bytes of arguments, under the 256 that the kernel keeps) is shown with its arguments while
  it lives and while it ends, as `<defunct>` as a zombie, and as `[homelabfs]` only in the moment it is reaped;
  then "unknown" for one look and "gone" at the next. The cure covers a longer command line or a lowered limit.
- **A2, with B1, B2 and C1 to C5** (the looks at `f00adbc1` and `437af3dd`). Every `ps` of `nfs7-serve.sh` (and of
  `guestgate-f3.sh`, which is joined onto it) and of the watcher goes through a function `ps`:
  - The caller waits `PS_S` = 30 s for the answer, as the proof's `SLOW_S`: on a host that swaps `ps` takes
    seconds, and that is where a daemon may hang (B1; with 5 s the dead-man never fired there). After `PS_SAY_S`
    = 5 s the one that waits says so, the dead-man in `watchdog.log` and the watcher in `watcher.log`, once a minute
    at most.
  - **How late the dead-man is then** (found by the second review): it asks three questions before its signal (its
    look, `fail`'s look, the proof), and shares its first one with every `status`, the watcher's too, for which it
    may wait 30 s at each of the two looks. With a `ps` of nearly 30 s the signal comes **4 to 6 minutes after the
    last heartbeat, not after the plan's 130 s**. The end is late, not wrong. That is for a `ps` just under 30 s. **While
    every `ps` takes over 30 s the dead-man gets no reading at all**, so neither the 130 s nor the 4 to 6 minutes hold
    then and there is no upper limit in time: no signal without a proof. Once the host is well again, each `ps` that
    ran into its limit costs about 30 s more (its question rests). For the same reason a new `start` just after a
    watcher was killed may say that no dead-man is seen, for up to a minute: wait, then start it again. The watcher's own `fail` comes back up to about
    a minute after `FAIL_S`, when the `ps` under way has come back; in exchange it always comes. The watcher's own `status` has 30 s for
    two questions: from about 15 s for each `ps` it gives no heartbeat, and a healthy canary ends `INCONCLUSIVE`
    (D36; so at `082d7d90` too).
  - The answer goes to a file, and the caller's `timeout --foreground` ends the small shell that waits, not
    `ps`: a `ps` that hangs in the kernel takes no signal, `timeout` would wait for it, and a pipe would stay open
    with it. So the function always comes back, with exit status 124: no reading. The watcher's two calls of the
    tool (`status`, `fail`) have `--foreground` as well (C5): without it FreeBSD's `timeout` waits for every
    descendant, also a `ps` that cannot end. Linux does not show that; the test plays it with a `timeout` that
    never comes back without `--foreground`.
  - **Where the files are (C1).** As root with no `TMPDIR`: `/var/run/hfs-ps`, where only root writes, which a boot
    empties and which is not on the volume. Otherwise `hfs-ps-UID` below `TMPDIR` or `/tmp`. Before each use the
    tool looks with `ls -ldn`: a directory and no link, its own, mode 0700. If not, it is not used, the tool says
    so, and `ps` runs as on a full disk (below). `-O` of `test` is not in POSIX and not used. **The tools are started as
    root without `TMPDIR`.** With a `TMPDIR` that others can write and that has no sticky bit, another user can swap
    the directory after the look; two tools with different `TMPDIR` do not see each other's questions.
  - `ps` runs under its own `timeout -k`, which ends it after `PS_S` if it takes a signal at all. Of one question
    (the same arguments for the same volume) **one `ps` at a time** (B2, C2): the question's file is made with the
    shell's noclobber, so of two askers at one moment one has it; the other waits for the first one's end and then
    asks itself. Each asker has the answer and the exit status in files of its own. After a `ps` that had to be
    ended the question rests for a minute from its start. Nothing piles up.
  - **Whether an earlier `ps` is still there (C3)** is read from a fifo that the `ps`, its `timeout` and its shell
    hold open: an open for reading comes back at once while one of them lives, and waits when none does. That
    needs no `ps` and no signal, and a host that swaps cannot turn it into "gone": no word from the small shell in
    5 s counts as "under way". The time that a loop writes each second is only the cheaper sign, looked at first.
    That loop ends by itself 5 s after the last moment of `timeout -k` (37 s in all): a shell that was killed between
    the exit status and its hand-over, a full disk that took no
    byte of it, or an `mv` that failed, would else leave a question "under way" for good.
  - **A `ps` that never ends** keeps its question for as long as it is there, not for 10 minutes: nothing more is
    asked of it, so nothing is signalled and nothing is started on it. That is the safe side, because no signal goes
    out without a proof, a guard that cannot see must not act, and a second `ps` would hang as the first; it is said
    once a minute, and a person has to look.
  - **What a killed asker or a reboot leaves** blinds nobody: nobody holds the fifo, so the next asker takes the
    question. It first waits until 32 s after that question began, for an asker that lives may still take its
    answer. Two askers that find such a left question at the same moment can each start a `ps` once, each with its
    own answer.
  - An answer that came after its asker had gone is **not** taken later (the operator's proposal was to take it
    up to 30 s old): the proof and the written start time a `ps` by the clock before and after it, and an old
    answer would need its age in each of them. Its files are removed when the same question is asked again.
  - **Accepted as it is (D2 of the third review; decided by default on 2026-12-26):** a question that waited for
    an earlier asker begins with the time from before the wait, so the next asker may get "no reading" at once
    and a rest is shorter; and an asker that stood still for over 32 s between its answer and its clean-up removes
    the question of whoever took it in between, so a third asker starts a second `ps`. A lost reading or one `ps`
    too many, each with its own answer: both safe. The review's two tests keep their marks.
  - Where no file takes the answer (a full disk, a directory that is refused, or one free block that the
    answer's file takes, so that the question's file gets no line: D1), `ps` runs under `timeout` alone
    for 5 s. The question of a `ps` that is under way always has its line, so this way never starts a second `ps`
    beside one that hangs: the last guard still gets its reading; a slow `ps` is no reading there (two faults at once).
  - `wait_exit` (after SIGTERM, and after the dead-man's SIGQUIT) counts seconds and not turns (C4): with a look
    of up to 30 s each, 150 turns held the volume's lock for over an hour.
  - Not shown by a test: a `ps` that takes no SIGKILL (played by a `timeout` that sends none). Under FreeBSD's `sh`
    `canary-alive-vm.sh` asked the fifo, the link and `/var/run` (below); `wait_exit` and the watcher's `fail` with
    a slow `ps` did not run there.
- **A3.** In the dead-man a line that `watchdog.log` or the journal does not take decides nothing; every other
  action still fails on it. The other side: the dead-man then signals without its word in the log; `deadman.fired`
  and the daemon's own output still show it.
- **A4.** A refuse-all lifetime is gone only when its supervisor (`supervisor.pid`) is gone too: between two starts
  by `daemon -r` it is `unknown`, and no second server is launched beside it. The other side: if the supervisor has
  died and another process got its PID, the lifetime stays `unknown` with a line a minute, and no refuse-all is
  started again; nothing listens then, so every mount is refused all the same.
- **A5.** `look` takes `ALIVE unknown` for a silence and reads again (in `canary-watchsteps.sh`).
- **A6.** The tests take a shell other than dash only if it counts past 32 bits and takes `ps` and `sleep` from PATH.

## Reads without a bound

f3 has little memory and Rocky runs beside the run. A tool that reads a file
whole, when another process or a broken disk could have made it large or
endless, can take that memory. Found by the operator's full suite on
2026-12-25: `tail -n 1` of the minutes on a device gave zeros without an end
(cured: the last minute is read only from a regular file). A look through the
canary's lab tools for the same, only what can happen on f3:

| Read | Who writes it | State |
| --- | --- | --- |
| `tail -n 1` of `minutes.jsonl` (watcher: run, start, finish) | the watcher; the name could be a device | cured: regular file only; `finish` asks `-f` first |
| `server.out`, `server.log` for the ready line (`nfs7-serve.sh`) | the daemon; a first line without an end is held whole by grep | cured: first 64 KiB of a regular file |
| the answer of `nfs-status` in `status` | the daemon, through jexec | cured: cut at 64 KiB; the watcher takes it from that `status` into a variable, so the same cut holds for it |
| `watcher/metrics/*.prom` (watcher) | the daemon, each minute | cured: regular files, a megabyte of each |
| `wc -l` and `tail -c 1` of the minutes in `finish` | the watcher | no memory: both stream; a line per minute, about 10 MB in a week |
| the journals of `nfs7-serve.sh` and `canary-dataset.sh` (`sed ... \| tail -n 1`, `grep`) | the tools; they grow by a line per action and per dead-man word | **open**: streamed, but a dead-man that says "not known" every tick for days adds about 200 bytes a tick; `not_known_said` writes each word once a minute at most. No bound on the file's size |
| `guestgate-f3.sh evidence`: `tail -c 1048576` of each lifetime file | the daemon | bounded already |
| small state files read by `cat` into a variable (`current`, `heartbeat`, `*.pid`, `*.since`, `end`, `dataset`, `lock/owner`) | the tools, in the run's directory, mode 0700 | **open**: not bounded and not asked for `-f`. Only root can put something else there; a broken disk gives a read error, which is taken as no reading |

Not looked at here: `canary-window.sh` and `canary-steps.sh` (the driver's
author has them), and the Python tools, which read whole files of the
evidence on the workstation, not on f3.

## One watcher

`watcher/lock` is a directory; `lock/owner` holds the watcher's PID and when it began. A second `start` or `run` is
refused while that process lives (a zombie does not live). A dead watcher's lock is cleared only by `start`, one at a
time (`lock.break`), and only when the owner is proven gone: no such process, or that PID began at another time. An
owner that cannot be judged (`ps` or the time since boot gave no answer, another form) keeps its lock (W1). A lock
without an owner, or a left `lock.break`, is never removed by the tool: it names the directory for a person.

## The calls the driver must make

The driver makes the calls of `prepare`, of the step `watch`, of `status`, of the clean end and of the copy since
`tk5-watcher` ([part 4](04-driver.md#the-daemon-and-its-watcher)); F3's two rows are in `fail F3` ([part 7](07-failures.md)). On f3, as the other
staged tools: `doas -n /bin/sh /var/tmp/hfs-nfs7-RUN/bin/canary-watch.sh ACTION --run RUN --name NAME [--apply]`.

| When | Call | Note |
|---|---|---|
| `prepare`, with the other tools | stage `canary-watch.sh` as `RUNDIR/bin/canary-watch.sh`; its hash into `reviewed/` | it refuses without the staged `nfs7-serve.sh` |
| step `watch`, after `nfs7-serve.sh start` passed | `nfs7-serve.sh heartbeat --apply`, then `start --dataset DS --end EPOCH --apply` | `PASS watcher PID of RUN runs`; the end time is the plan's `watch_hours` after now; refused without the volume's dead-man |
| every minute or less, while the workstation is there | `status` (reads only) | `GUARD nobody`, `WATCHER` not `runs` while the run goes on, or a `HEARTBEAT` older than 120 s: **say it loudly and end the canary** (X4); `ENDED` not `no`: go to cleanup, **at once and before anything else when the reason begins with `host:`** (stop the workload, take the evidence, `nfs7-serve.sh cleanup`: only that frees the daemon's memory; W6); `NOTENDED` not `no`: the volume still serves, end it (`nfs7-serve.sh fail`) and look; `READONLY` not `no`: tell the workload to read only; `SWAPWARNING` |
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
- The proof's `ps` call gives six columns to this user, root or not; the watcher's `proved` refuses its own shell and
  PID 1; and a watcher whose `fail` is refused sends **no signal** to a daemon that is in no jail of the run, says so
  and leaves with `watcher/not-ended`.
- A PID over `kern.pid_max` (99999) makes `ps` refuse the whole call: "not known", never "gone" (seen on 15.1).
- With `--jail`, by hand and as root only (38 checks then): it makes a jail of its own name at `/`, starts one process
  in it with a daemon's command line, and asks whether `ps -o jid` shows that jail, to root and to `nobody`, and
  whether `proved` takes it and refuses the same command on the host, another start and another volume; then it
  removes the jail, also when it is ended in between.
- With `--step-clock`, by hand and as root only (W1; 39 checks then): it steps the clock 7 s forward and, seconds
  later, 7 s back, each at the edge of a second, so the clock is right again within about a tenth of a second; ended in
  between, it steps back first; if something else set the clock meanwhile, it leaves it and says so. It asks whether
  `kern.boottime` moves with the step, whether `lstart` does (a note), whether the start since boot stays, and whether
  a second watcher runs through the step forward, keeps its lock, and ends its volume with the signal on the step back.
- With `--daemon BINARY` (a build of `homelabfs` for FreeBSD), by hand and as root only (D98; 36 checks then): the real
  daemon serves a new volume in a jail made as the lab's, with the link in it and a network of its own. The program
  refuses `--textfile` over the link; the smoke's own text and every line of the watcher have the history's use. Run
  here on Linux with the real program in a `chroot` instead of the jail: passed. **Not yet run on FreeBSD.**
- Not in the script, for f3 only: the 130 s with the real daemon; `daemon(8)`
  under an `ssh` that is cut; `/bin/kill -USR1` to the real daemon.

**Run on FreeBSD 15.1** at `d7a67067` (the operator, 2026-12-26): 25 of 25 as root and as nobody, 34 of 34 with
`--step-clock`: a step moves `lstart` and `kern.boottime`, not the start since boot. **Not yet run there:** the
proof's `ps` call with `jid` and `uid`, `ps -ww`, the watcher without a jail, and `--jail`. Please run
`sh tools/lab/canary-watch-vm.sh` as nobody and as root, and as root `sh tools/lab/canary-watch-vm.sh --jail
--step-clock`.

`tools/lab/canary-alive-vm.sh` (as root, about a minute; the same refusals) asks what A1 to A4 assume:
`ps -p GONE,SELF` ends with 0 and one row; a zombie is `<defunct>`; what `ps` shows the user nobody of root's
process with more arguments than `kern.ps_arg_cache_limit` (the whole line or `[name]`), and that `alive` goes by
it; `alive` says `unknown` of a `[name]` that a `ps` of the script's own prints; the daemon's own command line is
shorter than that limit; `timeout --foreground` and the `mktemp` form exist (`timeout -k` is used too and not asked alone); `alive` against real processes
(lives, gone, a zombie, a supervisor that lives, a kernel thread, which the system's own `ps` shows as `[name]`:
"unknown"); a `ps` of its own that answers after 2 s or after 7 s is taken; one that hangs and takes no SIGTERM is
no reading after 30 s for two askers at once, who start one `ps` between them, and its own timeout ends it; the
dead-man's word comes once; a log that takes no line ends every action but the dead-man; a fifo that is held opens at
once and one that nobody holds makes the open wait; a link in place of the directory of the questions is not
followed, and as root that directory lies below `/var/run`. It refuses a host that
is no VM (`kern.vm_guest` is `none`), and its last line names what was left out without root.

**Run on FreeBSD 15.1-RELEASE-p8** (ZFS, root) at `162acb8f` (the operator, 2026-12-26): 27 of 29. All of the
above held but one assumption of the script, not of the tool: with the default settings `ps` shows nobody the
whole long command line of root's process, so "lives" was the right answer there. **No way to make a real `[name]`
was found** for a process with arguments; the script now asks what `ps` shows to nobody, and takes a kernel thread
for `[name]` (review of `vk5-gaps`, B4: the daemon as it is started today is never shown so while it lives). 37
checks, about two minutes; **on FreeBSD 15.1-RELEASE-p8 (a KVM guest, root, the system's `sh`), at `40d02671`: PASS,
37 checks**, among them the fifo both ways, the link, `/var/run/hfs-ps` and two askers with one `ps`; root's `ps` shows
nobody the whole long command line there. Not tried: the `security.bsd` settings. Not in it, for f3 only: a `ps` that
really hangs in the kernel, and the real `daemon -r` between two starts.

## Found on the way: the dead-man failed a healthy volume

`nfs7-serve.sh` wrote the heartbeat in place (`date +%s >heartbeat`): between the shell's truncation and `date`'s write
the file is empty, a tick of the dead-man that read it then took it for 0 and failed the volume. The watcher's
real-time tests showed it on btrfs (one run in three, at a heartbeat a second). With a heartbeat every 10 s and a tick
every 5 s for 24 hours it would have ended a real canary more often than not. Cured in `nfs7-serve.sh` itself, for its
three writers: the heartbeat is written beside and renamed into place (`beat`), each writer with a temporary file of
its own (`heartbeat.new.PID`; review vk5, W9: the driver and the watcher both write). No output of it changed. Its own tests
(`test_nfs7_tools.py`, 112) pass; that tool has an independent review, which this change needs too.

More changes there after the second look (X1, X7, X8, X10): every signal goes through `send` and its proof (above);
`start` writes `server.since` or `supervisor.since` and fails if it cannot (a lifetime of an older copy has none and
gets no signal: stop it with the copy that started it); the tick without the lock leaves a volume with
`deadman.stop` alone; `launch` makes no `current` for a lifetime whose directory could not be made; `jail-gone` is
written with `touch`, so a full disk does not end the dead-man; `ps -ww` for the command line.

After the last look (Y4, Y7): a launch that cannot write the lifetime's files removes its directory again, takes a
directory of that number that has no PID file, and renames `current` into place; a signal that comes while the
lock is made and signed is acted on right after, so no lock stays without a PID.

And for the lock (X3, X9): a lock whose PID cannot be written is removed again, the shell's own memory and not
the file says whether it holds the lock, and the lock carries when it was taken (`lock/since`). The dead-man's tick
runs without the lock in two more cases of a full dataset: its own lock could not be signed, or the lock is a dead
process's and `lock.break` cannot be made. The watcher counts **the dead-man's own lock** too: one hold is one
holder and one `since`; the same one for 300 s is a dead-man that hangs, and the canary ends.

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
- A lock of the volume that a **living** process holds for good while the watcher is dead too is still not closed:
  `nfs7-serve.sh` says so in `watchdog.log`, and the watcher's `status` says `GUARD nobody if this stays` (X4).
  Curing that needs a change of the lock itself, with its own review.

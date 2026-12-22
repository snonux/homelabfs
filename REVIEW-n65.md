Review round 1 for n65

Reviewed: `b6309a74` against merge base `620dc365` (5 files under `tools/lab`).
Report only. No lab host was contacted. FreeBSD `/bin/sh` and `daemon(8)`
behaviour below is from reading and knowledge; everything run here ran on
Linux with dash.

Checks run:

- `test_nfs7_tools.Serve`, 30 runs under load (6 parallel batches of 5, plus 4
  CPU burners on 4 cores, load average 6-9): **30/30 OK**.
- Red first, new tests with the old tool: main's `nfs7-serve.sh` fails 6 (first
  tick, start under a dead-man, clean stop, `--restart`, stale lock, chain
  replay); `c66bfef`'s fails 5 (the same without the first tick). Head: 26/26 OK.
- Modules at head: chain 8 OK, stepdry 11 OK, blockers 43 OK (1 skip, no sshd),
  window 44 OK. tools (72 run) and rehearse (31 run) failed only their shellcheck
  tests, with this machine's shellcheck 0.9.0 (SC2015; in `nfs7-serve.sh` the
  same 2 lines as on main). With 0.12.0 both `Static` classes pass (11 OK) and
  `nfs7-serve.sh` is clean. No HungServer failure seen.
- `nfs7-unrecorded.txt`: 334 rows changed (168 apply, 166 read-after-apply), 527
  lines before and after. Replacing `327c3ef11123` by `523951331e0f` in the old
  rows gives the new rows exactly; `523951331e0f` is head's script. Hash only.
- Merge with current `origin/main` (`8a93dd2`): no conflict.
- 7 mutations of head's tool, each run against Serve plus the chain replay:
  - caught: no lock in start; no lock in stop; no heartbeat in start; no EXIT trap;
  - **not caught**: no heartbeat in `--restart`; no lock in
    fail/hold/hung/release; the dead-man keeps `deadman.pid`.
- CRAP check: not applicable (no Go). Full `tools/lab` suite: not run, as told.

BLOCKING:

1. n65, `tools/lab/test_nfs7_tools.py`,
   `test_restart_under_a_tick_with_a_stale_heartbeat` (and the W7 `--restart`
   part of the chain replay): **false pass**. The heartbeat refresh in
   `stop --restart` (`nfs7-serve.sh`, `restart)` branch) is a stated part of the
   fix, and no test fails without it.
   - Why it matters: the lock only delays the tick. Without the refresh, the
     first tick after the restart reads the old heartbeat and sends SIGUSR1 to
     the new lifetime, which is the failure this test's docstring describes.
   - Why the test misses it: `during_held_tick` ends by letting a second tick
     go, and the test asserts at once, before that tick can act.
   - How to see it: change `now >"$VOL/heartbeat" && (launch run)` to
     `(launch run)`. The test still passes 10/10. In 5/5 probes of the same
     scenario USR1 was absent at the assert and present 3 s later. Head's tool
     stays clean in the same probe (5/5), so the tool is right and only the
     test is short.
   - Smallest fix, tried here: in `during_held_tick`, after the second
     `hold_tick`/`let_go`, hold and let go once more, so the second tick has
     ended before the asserts. With that, the mutation fails both this test and
     the chain replay, and head's tool passes all 26 tests.

NON-BLOCKING:

1. **Two contenders on one dead PID: yes, one can remove the other's new lock**
   (`lock_try`, between the PID re-read and `rm -rf "$VOL/lock"`). A replay with
   a pause at that point gives two holders every time; 200 trials that start
   both contenders together, under load, gave 56 double holders.
   Reachable with the real callers, but only if all of these coincide:
   - an action died without its EXIT trap. A dropped ssh is enough: the next
     `say` gets SIGPIPE, and dash then runs no EXIT trap (checked); FreeBSD sh
     should behave the same;
   - the next action arrives within milliseconds of the 5 s tick that would
     clear the lock;
   - for harm, the heartbeat is also over 120 s old, or a G8 window has ended.
   A normal unlock cannot trigger it: the holder is alive until the lock is
   gone, so the re-read fails. The result is the old race: SIGUSR1 or refuse-all
   on a disposable volume, which fails closed. Hence not blocking, but the
   comment "So no tick acts on a heartbeat ... it read before an action changed
   them" is too strong. Suggested: serialise the removal with a second mkdir
   (`$VOL/lock.break`) and re-read the PID inside it.
2. **A stuck lock silently disables the dead-man.** A lock with no PID (killed
   between `mkdir` and `echo`, or no space for the PID file) or with a reused
   PID makes every tick skip, for ever and without a WATCHDOG line. The comment
   calls the reused PID "closed"; that holds for actions, not for the dead-man,
   whose job is to act when the driver is gone. Very unlikely (the tick clears a
   dead PID within about 5 s). Suggested: one WATCHDOG line after LOCK_S of
   skipped ticks, and a corrected comment.
3. The locks in fail, hold, hung and release have no test. `release` against a
   tick at the end of the G8 window is the one worth adding: without the lock
   the tick can start refuse-all after the release.
4. `test_start_right_after_a_clean_stop_keeps_a_dead_man` also passes with
   main's tool and with `deadman.pid` kept. It pins the behaviour but does not
   force the overlap its docstring names.
5. `cleanup` takes no lock. If it removes the volume before the told-to-end
   dead-man's next tick, that dead-man loops for ever (`mkdir` fails, no stop
   file). Main has a similar leak; W9 normally runs long after the stop.

Answers to the other points asked:

- Traps and exits: INT/TERM/HUP exit through the EXIT trap. Subshells
  (`(launch run)`, `(hung)`, `(signal_daemon ...)`) reset the trap, so they do
  not release the parent's lock; `$$` stays the parent's PID, which is the
  right holder.
- `daemon(8)` children: the lock is a directory, so no descriptor or lock is
  inherited, and caught signals reset on exec. The dead-man writes its own PID.
  `deadman.pid`: FreeBSD 15.1's pidfile removal checks the file identity, so an
  old supervisor should not delete a new dead-man's file (not tested here).
- LOCK_S (45 s) against the longest tick: 10 s grace + 2 s `nfs-status` I/O
  timeout + 10 s after SIGQUIT + 15 s ready = about 37 s. Both sides poll in
  0.1 s steps, so load stretches both. Enough. `stop --restart` that falls back
  to refuse-all can hold about 50 s, but the driver sends its actions one at a
  time and a tick only skips.
- DEADMAN_S 2 to 120 in the tests: no assertion weakened. The dead-man tests set
  the heartbeat to 0, so they still fire; 120 is the real value. The changed
  wait in the G8 test and `settle()` in stepdry are waits, not assertions.
- Chain: covered. It replays W6's `stop_clean` then a new lifetime, W6.5's
  `--g8`/release and W7, with a 195 s old heartbeat before each start, stop and
  release. It fails with main's tool (at the first clean stop) and without
  start's heartbeat write. Its `--restart` step has the gap in BLOCKING 1.

Verdict: BLOCKED

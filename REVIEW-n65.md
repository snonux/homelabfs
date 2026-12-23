# Review of n65, round 1

Reviewed: `b6309a74` against merge base `620dc365` (5 files, `tools/lab`).
No lab host was contacted. Everything ran on Linux with dash, not on FreeBSD.

**State when this was written (2026-12-23):** `b6309a74` is already in
`origin/main` (merge `6678aa7`), with later fixes `53e3e1e` and `ef95f20`
(4b5). Each finding says whether it is still open on main `17e2586`.
BLOCKING 1 is.

```text
Review round 1 for n65
Checks run:
- Suite, tools/lab at b6309a74, 48 parts in 4 lanes: 1073 run, 2 failures,
  both test_nfs_scripts.HungServer (test_nfs_cost,
  test_run_base_under_home_is_refused: "FAIL ss missing", no ss here).
  The same two fail the same way at the merge base: not from n65.
- test_nfs7_tools.Serve x30 under load (6 batches of 5, 4 CPU burners, 4 CPUs,
  load 6-9): 30/30 pass, 25 tests each.
- shellcheck -s sh nfs7-serve.sh: clean.
- Red first, new tests with the merge base's tool: 6 of 8 fail as described.
  test_deadman_quiet_... passes (it pins the DEADMAN_S harness fix) and
  test_start_right_after_a_clean_stop_... passes (it is a regression pin).
  With c66bfef's tool: 5 of 8 fail (its first-tick fix was already in).
- nfs7-unrecorded.txt: replacing 327c3ef11123 by 523951331e0f, the tool's hash
  prefixes, in the old file gives the new file byte for byte. Hash only.
- Experiments: see the findings.
BLOCKING: 1 (open on main), 2 (fixed on main)
NON-BLOCKING: 5
Verdict: BLOCKED
```

## BLOCKING

1. **n65, `tools/lab/nfs7-serve.sh:550` (`heartbeat)`), read at `:403`: the
   driver's own heartbeat can make the dead-man fail a healthy daemon.
   OPEN on main (`:664`, `:490`).**
   - Problem: `now >"$VOL/heartbeat"` truncates the file, then forks `date`.
     `heartbeat` takes no volume lock. A tick that reads the file in between
     gets an empty string, not a `cat` error, so `|| echo 0` does not apply.
     `$((t - beat))` counts it as 0, and the tick sends SIGUSR1
     (fail_for_good). The log says `no heartbeat for 1797987327 s`.
   - The bug was on main before n65. It blocks because it is n65's own symptom
     (a USR1 to a healthy daemon) and the fix leaves it open: the new comment
     says no tick acts on a heartbeat it read before an action changed it.
   - How to see it: real `start`, its real dead-man, and `heartbeat --apply` in
     a loop, with POLL_S 0.01 to collect samples faster. SIGUSR1 came after 21,
     32 and 14 heartbeats (loaded) and 11 (not loaded). On main `17e2586`:
     after 123, 42 and 28.
   - Likelihood in a window: the file is empty for about 0.8 ms per write on
     this idle machine (f3 not measured). Driver and dead-man both poll every
     5 s, so about 1 in 6000 per heartbeat, roughly 10 % per hour of watched
     workload. W8 has workloads with a 3000 s cap. The result is a failed run,
     not data loss.
   - Fix that worked: write `heartbeat.new`, then `mv` it over `heartbeat`.
     The same experiment then made 6861 heartbeats with no SIGUSR1. Use it for
     the writes in `start` and `--restart` too, and do not treat an empty or
     non-numeric value as 0. Needs a red-first test.

2. **n65, `tools/lab/test_nfs7_tools.py`,
   `test_restart_under_a_tick_with_a_stale_heartbeat`: false pass.
   FIXED on main (`53e3e1e`).**
   - Found first by the parallel review (`n65-review-1b`); I reproduced it.
   - With the heartbeat write removed from `stop --restart`, the test still
     passes at `b6309a74`. It ends before the first full tick after the restart.
   - On main the same mutation makes it fail. The chain test caught the mutation
     on both revisions in one run each.

## NON-BLOCKING

1. **Two contenders on one dead PID: yes, one can remove the other's new lock**
   (`lock_try`, `:230-245`). FIXED on main (`ef95f20`, `lock_break`).
   - Both read the dead PID twice; A removes the lock and takes it; B's `rm -rf`
     removes A's lock and B takes it. Forced with a pause before B's `rm`: both
     held it. With no pause and arrivals 0-5 ms apart: 74 of 300. Arriving at
     the same instant: 0 of 300.
   - Reachable with the real callers, but rarely. It needs a truly stale lock,
     then a tick and an action within a few ms of each other; ticks are 5 s
     apart, so under about 1 in 1000 per stale lock. Harm also needs an old
     heartbeat or an ended G8 window. Hence not blocking.
   - A normal release cannot cause it: the PID file goes with the lock, so the
     second read differs.
2. **How a lock becomes stale:** SIGKILL, or SIGPIPE when the ssh link drops and
   the script prints its next line. Only INT, TERM and HUP are trapped.
   Reproduced; the stale rule then recovers. Trapping PIPE would release at once.
3. **A lock without a PID is never removed, and the dead-man then stays blind.**
   A signal between `mkdir` and the PID write leaves one (reproduced); by reading,
   so does a failed PID write such as a full disk. Actions fail closed; the
   dead-man does not. Main (`ef95f20`) now logs a WATCHDOG line after LOCK_S.
4. **`cleanup` before the dead-man's next tick leaves it looping for good:**
   its volume is gone, so it never gets the lock or sees `deadman.stop`
   (still alive after 10 s; with the merge base's tool it had ended by 8 s).
   W9 puts other remote steps in between, so it is unlikely. FIXED on main.
5. **LOCK_S (45 s) is close to the longest tick.** The configured waits add up
   to 35 s, but the loops count `sleep 0.1` steps plus process starts, and the
   dead-man's `nfs-status` call has no timeout in the script. An overrun only
   makes a waiting action fail closed.

## Points asked for that hold

- Trap and exit paths: `exit`, `refuse`, `fail` and `exit 3` all release through
  the EXIT trap. In `(launch run)` and `(hung)` traps are reset, so a subshell
  does not release its parent's lock, and `$$` stays the parent's PID.
- A `daemon(8)` child inherits nothing: the lock is a directory, not an open
  file. Its `lock/pid` is never the child's.
- PID reuse only keeps a stale lock held (see NON-BLOCKING 3 for the dead-man).
- No assertion was weakened. DEADMAN_S 2 -> 120 is the tool's real value; the
  dead-man tests set the heartbeat to 0, so they still fire. `deadman_runs()`
  only allows for the PID file being removed at the end.
- The chain test covers `stop_clean` then a new lifetime with a 195 s old
  heartbeat, using the walk's own calls (W4 to W7), and fails on the merge base:
  `['run', 'refuse-all'] != ['run']`. It never overlaps a `heartbeat` action
  with a tick, so it cannot see BLOCKING 1.

Not checked: FreeBSD `/bin/sh` and `daemon(8)` themselves. Those points come
from reading the script and from dash.

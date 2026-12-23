# Review 7b5, round 4: the fixes for S1 and T1 to T7

Head `6bc02fe`; only `git diff addc0a1 6bc02fe -- tools/lab docs/lab`. Tried over
the author's fakes; no lab host was contacted. My scripts are
`tools/lab/repro_7b5_*.py` on this branch; drop them and this file at merge.

## S1, both ways again

| Way | Now |
|---|---|
| `finish` without `--apply`, Rocky down | `Rocky on f3 now: stopped. A dry run starts nothing`, `RESULT DRY RUN finish: nothing was done`, exit 3 |
| dry run of 2.4, then the driver dies after Rocky's stop | the log shows `RESULT DRY RUN window`; `state` ends with `window started`, so 5.1 says "may be down" |

Fixed. My steps for T2, T5 and T6 were repeated too and hold; T1, T3, T4 and T7 by
reading and by the author's tests.

## BLOCKING

**U1. With two runs, one wrong `--run` makes 5.1 and the driver say that nothing is
owed while Rocky is down.** `fence-window.sh:83` and sheet 5.1. `take_lock` writes
the lock file before the run is checked, so a *refused* start also replaces the
only pointer to the run that owes Rocky. 5.1 judges only that run. The sheet itself
leads to two runs on one day: after `CANCELLED`, "a new run number".

Steps, tried with run numbers r7 and r1:

1. An earlier run was cancelled; its `finish` passed.
2. The next run's window dies after Rocky's stop (power cut or SIGKILL).
   5.1 is right at this point: `window started`, may be down.
3. The operator types `finish --apply` with the *earlier* run, for example from the
   shell's history. Answer: `REFUSED finish passed already: ... a Rocky that is down
   now is not from this run`.
4. 5.1 again: the lock names the earlier run, the last line is `finish passed`, and
   the table says "up and checked at that time; this run owes nothing".

Rocky is down, and nothing names the run that must bring it back. A `facts` of a new
run does the same to the pointer: 5.1 then prints no `window` line, "this run never
stopped it" (tried; that `facts` itself does fail loudly).

So yes, the sheet must say it, and one sentence is not enough. Fix:

- 5.1: look at all runs, for example
  `grep -E ' (window|finish) ' docs/lab/results/*-fence-r*/state`. Every run with a
  `window` line and no `finish passed` may have left Rocky down.
- Driver: write the lock file only after `fence_plan_ok` and the refusals, or let
  each refusal name every other run in the results folder that still owes `finish`.

## The questions asked

**Rocky stopped and the record missing?** No.

- The stop request is on the disk before `vms.sh` runs. With only the synced content
  left after a power cut, `finish --apply` brought Rocky up.
- If `sync` fails for that line, no stop is sent. If it fails for the line *after*
  the stop, the window ends and `finish` starts Rocky.
- A check that is too old cancels before the line is written. `cancel` runs in the
  driver itself, not in a subshell, so `finish` always follows.

**Can the window never start?** Not at normal speed. Between the look and the stop
are that look itself and three calls. With 3 s for every call the window still
started. If f3 or Rocky is slower than about 15 s a call, it cancels every time, with
Rocky up. See V1.

**Exit code 3 in every caller.** Right. Nothing in the repository calls
`fence-window.sh` except its tests. It is set only in `fence_main`, after `end_well`,
so no inner check can take it for a failure. `on_exit` passes it on. A failed check
in a dry run gives 1, a refusal 2, and `facts` stays 0 or 1.

## NON-BLOCKING

- V1. Let the dry run of 2.4 print the age of the look at the point where the stop
  would be asked for. Today the operator learns only in the real window that 60 s are
  too few, and that costs a run number.
- V2. `start_guest` does not check `journal 'intent guest-started'`. If that line
  cannot be written, the guest starts, and `finish` later leaves it alone as not this
  run's, with Rocky down (by reading; loud). Add `|| return 1`. The same for
  `mark window started`: only its `sync` is checked. 5.2's "a power cut loses no
  record" depends on both.
- V3. 5.1 says "if `RUN` or `E` is empty". With an empty lock file `E` is `.`, not
  empty, because `dirname ''` prints `.`.
- V4. `git checkout COMMIT` in 5.1 also takes away evidence that was committed after
  the plan, `state` included. Better: `git checkout COMMIT -- FILE...`, with the
  files that the message names.
- V5. If the stop request could not be synced, the log says "Rocky was not asked to
  stop" and then "Rocky was asked to stop: waiting". Harmless; about 4 min.

## Checks

| Check | Result |
|---|---|
| `test_fence_dry_run.py`, `test_fence_window.py` | 18 and 21 tests, OK |
| `test_fence_restart.py`, `test_fence_endings.py` | 23 and 39 tests, OK |
| `bash -n`, csh lint of the sheet | clean |

## Verdict

**BLOCKED** on U1. S1 and T1 to T7 are closed, and the new order of the checks is
sound.

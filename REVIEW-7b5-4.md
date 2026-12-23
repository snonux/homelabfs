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

# Round 5: U1 and V1 to V5 (`cbcf15f`, `6d5cbc3`)

Head `6d5cbc35`, these two commits only, over the fakes; no lab host. My scripts are
`repro_7b5_8.py` and `repro_7b5_9.py`.

## U1 again

Fixed. After the slip to the finished run, a run that does not exist, and `facts` of a
new run, the answer and `owed` both name the run that owes. The printed command,
copied as it is and run from `/`, brought Rocky up, and `owed` then said `none`.
V1 to V5 are fixed, by reading and by the author's tests.

## BLOCKING

**W1. If the folder that the lock names is gone, `owed` says that nothing is owed
while Rocky is down.** `fence-window.sh`, `known_runs`, `fence_owed`, `note_lock`.
`lock_dirs` still finds the path, but `known_runs` lists only folders that exist, and
nobody compares the two.

Steps (`repro_7b5_9.py`, a real `git switch`):

1. The window dies after Rocky's stop. `owed` is right: `OWES FINISH`.
2. The evidence is committed on a branch ("commit it after the run, whatever the
   result", section 8), then another branch is checked out. Section 2.1 forbids that
   before `finish` has passed, but a slip is what 5.1 is for. `git stash -u` does
   the same.
3. `owed`: `none of the 1 runs ... owes a finish`, exit 0. 5.1 then says "this
   exercise did not leave Rocky down". With no other run there it says `NO RUN`,
   which 2.1 expects before the first run ever.
4. `facts` of a new run then overwrites the lock, and the last pointer is lost.

The lock file held the right path all the time. The old block of 5.1 failed loudly
here (`cd: No such file`); the new one gives an all-clear.

Fix: a folder that the lock names and that has no readable `run` file counts as
owing: `OWES FINISH ? (its folder DIR is gone: bring it back, for example with git
switch or git stash pop)`, exit 1, and no new window. `note_lock` keeps that line too.
A row in 5.1 for it.

## Can a run that owes be missed, or one that does not be named?

| Case | Result |
|---|---|
| another checkout | named while the lock names it; the lock keeps it. With an empty lock it is missed, but the answer names the folder it looked in |
| folder copied or renamed in the same place | named; the command has the right `--evidence`, quoted; it worked. A copy is named too; its `finish` passed as well |
| `--evidence` elsewhere | named through the lock |
| two users | the state is seen, the other user's lock is not: `owed` can say `OWES` without `A DRIVER LIVES` (by reading). See X2 |
| torn, empty or missing `state` | counts as owing |
| `state` older than the journal (restored from a commit) | **missed**, and `finish` is refused: X1 |
| owes nothing: `state` left empty by a power cut in `facts` | named, and stuck if `facts/rocky.txt` is empty too: `finish` fails for ever. The way out below covers it |
| evidence of earlier runs in the repository | a passed run is never named. One committed as owing is named in every checkout; on another workstation its `finish` is refused, because `hfs-fence` is not there. The same way out |

## The kernel question

Confirmed: `FAIL Rocky: another kernel`, each time, and no new window. That is the
safe side, so it does not block. The default is right. What the sheet should say:

> **`FAIL Rocky: another kernel` is the only `FAIL`:** Rocky is up; this is no
> emergency. Do not repeat `finish`. In daylight, check by hand and write down:
> Rocky's `uname -r` is its default kernel, and somebody knows of the update; no new
> failed unit; `vm list` shows `hfs-test0` Stopped; the run's key line is gone; the
> last replication is done. Then
> `fence-window.sh close --run RUN --reviewed --why "TEXT" --apply`.

`close` is a small new step. It should refuse unless a live read shows Rocky running
and no guest; refuse while a driver lives; need `--why`; and write its own line,
`TIME finish closed`, never `finish passed`. `owed` then says `closed by hand` for that
run and exits 0. Nothing calls it by itself. Until it exists, the sheet should say:
no new window, tell Paul. Nobody edits `state` by hand.

## NON-BLOCKING

- X1. `debt_of`: a journal with `intent rocky-stopped` and a `state` without a `window`
  line should be `unread`, not `none`. Tried: `none`, exit 0, Rocky down. It needs a
  `state` put back by hand or by git, because the window's line is synced first.
- X2. 5.1 should say "as the user who ran the window". Print `A DRIVER LIVES` before
  the `OWES` lines: at 3 in the morning the first line is the one that gets copied.
- X3. `NO RUN` in 5.1 is "wrong checkout". Add: Rocky may be down until the right one
  is found.
- X4. `Rocky is not healthy` sends the reader to the console and "the same command"
  even if only the kernel differs. Give that its own row (above).
- X5. `fence_plan_ok` looks for `: FAILED`. In another language `sha256sum` may print
  another word, and the `git checkout` command is then missing. Run it with `LC_ALL=C`.

Otherwise 5.1 is good for that hour: one command, four answers, one line to copy.

## Checks

| Check | Result |
|---|---|
| `test_fence_two_runs.py`, `_dry_run`, `_window`, `_restart` | 23, 18, 21 and 23 tests, OK |
| `test_fence_endings.py` | 39 tests, OK |
| `bash -n`, csh lint of the sheet | clean |

## Verdict, round 5

**BLOCKED** on W1 alone.

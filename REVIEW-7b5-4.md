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

## Close by hand (`5a0e8696`)

Only this commit; the next one (without USER@HOST) was not pushed when I looked.
Script: `repro_7b5_10.py`. The commit does not touch W1: tried again, still
`none of the 1 runs ... owes a finish` with Rocky down.

**BLOCKING, W2. It closes the debt while a stop of Rocky is still on its way, and
then no `finish` is possible.** `fence-window.sh`, `close_ok`.

1. The window asks Rocky to stop; the driver and its call die (power cut). Rocky has
   not reacted yet: it still says `running`, and no call is left on f3.
2. `finish --run RUN --close-by-hand 'new kernel' --apply`: `RESULT PASS close-by-hand`.
3. Rocky goes down. `owed`: `none of the 2 runs ... owes a finish`, exit 0.
   `finish --apply`: `REFUSED this run was closed by hand already`.

`finish` knows this case and believes "running" only 240 s (`SETTLE`) after the
request; `close_ok` does not look. The sheet says "only if `finish --apply` ran", which
would have waited, but the driver does not check that: it also closed a run whose
`finish` was never tried. Fix: if `finish_rocky` would still wait for the stop (a
request in the journal with no `result rocky-stopped` or `intent rocky-started` after
it), refuse until it is `SETTLE` old.

| Question | Answer |
|---|---|
| Closed while Rocky is down, stopping or not reachable? | No, refused (author's tests, and by reading). Only the stop that is still to come: W2 |
| While a guest runs? | No: all three guests must be proven down, and no lifecycle call may be left |
| Typed by mistake for `finish`? | Hardly: it needs its own flag and a reason. A forgotten reason (`--close-by-hand --apply`) is refused, its result line has another name, and `owed` never prints the command |
| Is 5.1 still clear? | Yes. The part for the night is unchanged, and the close comes after it, "by day". See Y2 and Y3 |

NON-BLOCKING:

- Y1. Without `hfs-fence` (another workstation, `$HOME/hfs-RUN` cleaned) the close is
  refused like `finish`: that debt has no way out. The close runs only the scripts, so
  it need not check the binary's hash. This corrects my table above, which said that
  the way out covers it.
- Y2. Put the row `another kernel` above `Rocky is not healthy`. Both messages appear,
  and the reader stops at the first row, which says "the same command".
- Y3. "with the run of the `OWES` line as `RUN`" loses `cd`, `--evidence` and
  `--private`. Better: copy the printed command and put `--close-by-hand 'REASON'`
  before `--apply`. Refuse the word `REASON` itself: copied as it is, it closed the run.

`test_fence_two_runs.py` and `test_fence_dry_run.py` at this commit: OK.

## Verdict, round 5 and close by hand

W1 and W2 are open; everything else is closed.

**BLOCKED**

# Round 6: W1, W2 and the turned rule (`0e2b910`, `f2f122e`, head `68595444`)

Only these two commits. Over the fakes; no lab host was contacted. Scripts:
`repro_7b5_9.py` to `repro_7b5_12.py`.

**W1 is closed.** The evidence committed, then another branch: `owed` ends with 1 and
names the run, the folder and where to look, with and without other runs beside it.
**W2 is closed.** A close 5 s after the stop request is refused with the seconds left;
after the late stop `owed` names the run and `finish --apply` brings Rocky back.
X1, X2, X5, Y1, Y2 and Y3 are closed too.

## BLOCKING

None.

## Can a healthy state block for good?

| State | New window | Does it say what to do |
|---|---|---|
| no lock file, first run | runs; the first step writes the file | yes (`NO RUN` / `NO RECORD`) |
| old finished run, cancelled run | runs | - |
| finished run whose folder went to a branch | runs (`owes nothing` in the lock) | - |
| damaged or foreign lock file | refused | yes: search, then "Never found" (`mv`) |
| run with `facts` only, folder on a branch | refused, "Rocky may be down" | yes: bring it back; one step of the new run then clears it |
| folder whose `plan` died, or planned by an older driver (no `state`) | refused | **no**, see Z2 |

None is for good, and all of them come before Rocky's stop.

**`finish`** brought Rocky back with a damaged lock, without a lock, beside a run
without a `state`, and passed with a stop request 2 hours in the future. One new
dependence is left: Z1.

**The 240 s** count from the last request in the journal. If the clock went back, the
close waits longer (7200 s in my try) and says so; `finish` passes meanwhile. If it
jumps forward, the close may come early; it still needs a running, answering Rocky and
no call on f3. **Threefold (720 s)**: only without a journal, from the time of the
`state` file. Enough; a checkout only makes it later.

**`fence-owed.sh` sourced:** sets no trap and no shell option, starts nothing, and its
names do not collide with `nfs7-window.sh`. It is in `FENCE_TOOLS`.

## NON-BLOCKING

- **Z1, do this before the window.** `fence-window.sh` `start_log`: `note_lock || die
  "cannot write $LOCK"` also holds for `finish`. If the lock file cannot be written or
  synced (home disk full or failing), every `finish --apply` is refused and Rocky stays
  down. Before this commit it went on. Steps: Rocky down, driver dead, `sync` of the
  lock fails; `finish --apply` ends with 2 and only `REFUSED cannot write
  .../.hfs-fence.lock` (`repro_7b5_12.py`). It does not block: it is not silent, `owed`
  still names the run, a window's own `finish` does not pass here, and freeing the disk
  clears it. But it breaks "finish never depends on this". The line that I tried, with
  which Rocky came back:
  `note_lock || [ "$ACTION" = finish ] || die "cannot write $LOCK"`.
  If only the note at the end fails, a good `finish` ends as `RESULT STOP finish` right
  after `PASS Rocky is healthy`, without a reason: say one.
- **Z2.** A folder with `run` but no `state` (`plan` died, or an older driver planned
  it) bars every window. The printed `finish` and a close are both refused with
  "differs from the reviewed fill ... ROCKY MAY BE DOWN", though no window ever began.
  Way out for the sheet: no `journal`, no `driver.log` with `window apply=1`, and the
  lock does not name it: move the folder out of `docs/lab/results`. **Look for such a
  folder on the workstation before the window.**
- **Z3, for o55's merge** (read at `c3a1e007`, not run). Its `FENCE_TOOLS` lacks
  `fence-owed.sh`, so a change of that file is not seen; its `plan` does not call
  `note_plan`, so a power-cut run that is only planned bars a fence window (Z2); its own
  `run_of`, `known_runs`, `debt_of`, `finish_command` and `~/.hfs-power-cut-owes` can go.

## Checks

At `68595444`: `test_fence_owed` 21, `_two_runs` 34, `_dry_run` 18, `_window` 21,
`_restart` 23, `_endings` 39, all OK. `bash -n` of both scripts and the csh lint of the
sheet: clean. The Z1 line was tried and taken back; no file of the author is changed.

## Verdict, round 6

**I would let the window on f3 run.** Nothing here can hurt Rocky or another VM, or
leave Rocky down without a word. The one line of Z1 as printed above needs no new
round from me, only `test_fence_*` once more, a new build and a new `plan`.

**PASS**

# Review of bc5: a dry run ends with its own line

Report only; nothing of the branch was changed. Drop this file at merge.

- Reviewed: `origin/bc5-dry-run` at `e18eb7e5`, against its parent. Asked the
  remote again at the end: still that head. The author's N4 to N6 of batch
  review 6 were not there, so this report does not cover them.
- Line numbers are those of `e18eb7e5`. No lab host was used. "Seen" means that I
  ran it with the branch's own fakes; "read" means by reading the code only.

## BLOCKING

### B1. A failed `rollback` dry run can end on the very line of a passed one

`tools/lab/nfs7-window.sh:1932`, `:351-353`, `:1737`; `docs/lab/NFS7-window-plan.md:241`

`rollback` is the one changing action of the driver that does not go through
`run_step`, so its failure prints no `RESULT` line of its own. The last line is
then whatever the last tool printed. Since bc5 each tool ends its own passed dry
run with the same form of line, and the action of the jail and net tools is also
called `rollback`:

| `nfs7-window.sh rollback` without `--apply` | Exit | Last line on stdout |
|---|---|---|
| passes | 0 | `RESULT DRY RUN rollback: nothing was done` |
| the f3 snapshot of `:1737` fails, after the jail part | 1 | `RESULT DRY RUN rollback: nothing was done` |
| the pin holds | 3 | `RESULT DRY RUN pin: nothing was done` |

All three were seen. The second is byte for byte the passing line. A driver
killed between the tool's line and its own leaves the same line (read). In the
pinned case `PINNED: ...` stands three lines above, but the end still has the
form that the plan gives to "a passing dry run".

So the plan's sentence is not true for this action. How bad it is: the exit
status is right in every case and nothing is changed on a host. The harm is a
person who reads the last line, as this task tells them to, and goes on to the
apply. Before bc5 the failed run ended on the tool's `PASS rollback`, so it was
not better; but this is the fault the task is there to remove.

How to see it: in `test_nfs7_stepdry.RealHosts`, after W1a's apply, run
`rollback` without `--apply`, (a) with `f3_snapshot` failing once `jail_rollback`
has returned, (b) with `world('running', pinned=True)`. The present test misses
it: `test_rollback_dry_runs` passes `result=None` for its failing cases.

Smallest fix, in `main`:

```sh
local rc=0
rollback_all || rc=$?
if [ "$APPLY" = 0 ] && [ "$rc" = 0 ]; then
	dry_run_end rollback
elif [ "$APPLY" = 0 ]; then
	say "RESULT STOP rollback rc $rc (dry run: nothing was done)"
fi
return "$rc"
```

plus the last line checked in `test_rollback_dry_runs` and for a pinned dry run.
I tried this: both failed runs then end `RESULT STOP rollback rc 1` or `rc 3`
`(dry run: nothing was done)`, and the rollback, step-dry-run and reader tests
pass. It does not cover the kill; for that the driver's line would need a name
of its own, such as `RESULT DRY RUN window rollback: ...`. That part is optional.

## NON-BLOCKING

- **N1. A failed dry run of W5 reads as a failed apply.** `nfs7-window.sh:1861-1863`.
  It ends `RESULT FAIL W5: W6-W8 do not run; next W5b, then W9`, the same as an
  apply (both seen), and sends the reader on to W5b. Every other step ends
  `RESULT STOP <step> (dry run: nothing to roll back)`. It was so before bc5 and
  does not read as done, but it belongs to this task. Fix, tried: add
  `&& [ "$APPLY" = 1 ]` to the condition; exit status 1 stays.
- **N2. W0 is called a dry run only when it fails.** `:1882` (read). W0 runs
  without `--apply`, so a real preflight that fails ends `RESULT STOP W0 (dry run:
  nothing to roll back)`, while one that passes ends `RESULT PASS W0`. Also old.
  Fix: leave the words "dry run" out for W0.
- **N3. A refused `nfs7-net.sh rollback` can end stdout on a `PASS` line.**
  `nfs7-net.sh:279` and `:290`, then `:306-307`. With `--conf-sha` and a switch of
  another run: exit 2, last stdout line `PASS rocky.conf is W0's (--conf-sha)`,
  the refusal on stderr only (seen). The author's own `dry_end` calls that wrong;
  `DryRunSweep.test_net` misses it because its `rollback` has no `--conf-sha`.
  Print `ok:` for these two part checks, or add the case as a known exception.
- **N4. A passing `rollback --apply` prints no `RESULT` line** (read, `:1932`),
  while the plan says that a passing apply ends `RESULT PASS <step>`. Print it, or
  say in the plan that `rollback` is judged by its exit status.
- **N5. The plan's sentence is hard to read** (`:240-242`). "as does each `--apply`
  tool's but nfs7-rocky.sh" can be taken to mean that a tool's apply ends
  `RESULT PASS`. It ends `PASS <action>`, or without such a line (`serve start`,
  `mark`). Suggested: "Each tool's passing dry run ends the same way, with its
  action; not nfs7-rocky.sh's: read its first line."
- **N6. The guestgate part of the commit message is out of date.** At `47591cd5`
  on `b55-gate-prep`, `prepare` prints `RESULT PASS` only with `--apply`, and a dry
  run ends `RESULT DRY RUN NAME: nothing was changed or tested` with exit 3. The
  window says "nothing was done" with exit 0. That difference is worth one line
  in the guest gate's run sheet.

## The five questions

**Q1, dry run and apply told apart.** An apply never prints the new line: every
print needs `APPLY` not to be 1. A tool prints it only after its action returned
0; `fail`, `refuse`, the pin exits and `set -e` all leave earlier, so a failed or
killed tool prints nothing new. In the driver every step but W5 (N1) ends a
failed dry run with a line that says so. The gap is `rollback` (B1). W0 keeping
`RESULT PASS W0` is right: it only reads.

**Q2, readers.** Two places in the driver parse `RESULT`: `result_of` (`:510`)
and `w8_summary` (`:1671`). Both skip the line. Neither can meet it today, as a
dry run writes no `.out` file; the filter is a guard. The other captures of tool
output (`serve_look`, `nfs_field`, the `.mountstats` and `.nfs-status` files) use
`status` or `mountstats`, which print no new line. W0's `f3-net.txt` now ends with
the line, and I found no code that looks for a result in it. The nfs6 tools read
their own files. The one sheet that describes these lines is the plan (B1, N4,
N5). For `b55-gate-prep`: `joined` in `guestgate.sh` needs `main "$@"` as the last
line of the serve and client tools, and it still is.

**Q3, exit codes.** Unchanged. `dry_run_end $?` returns what the action returned.
Actions that are no longer the last command of `main` keep their status: a plain
failing call ends the script under `set -e` as before, and the `&&` list of
`nfs7-net.sh rollback` hands its status on. The driver's
`rollback_all && { ... }` gives 0, 1 and 3 as before.

**Q4, nothing else changed on a host.** I compared the five scripts line by line.
In `nfs7-client.sh`, `nfs7-jail.sh`, `nfs7-net.sh` and `nfs7-serve.sh` the whole
change is one call after `esac` and one function before `main "$@"`. No command,
path, check, trap or order changed. With `--apply` the call only tests variables
and returns. `nfs7-window.sh` changed in five places, none of them a remote
command. The file modes are as before, and the SHA-256 values are those of the
commit message. The unrecorded list has 537 lines before and after and is the
same once the hashes are taken out (seen).

**Q5, `nfs7-rocky.sh`.** Accepted; its line does not mislead in a real window.
There the driver passes `--apply`, so `PASS` is real; `lan-check`, `boot-check` and
`pin-check` only read; and the driver uses the exit status, never the text. In a
driver's dry run of a step, the step's own last line follows. What is left is a
person who runs the tool by hand without `--apply`: `rollback` and `nm-private`
(seen), `lan-pin` and `lan-unpin` (read) end on their apply's `PASS` line, and only
the first line says `DRY RUN`. `lan-unpin` matters most: the plan leaves it for
later by hand (`:300`, `:579`), and its line says "takes effect at the next clean
reboot". The hint in N5 is enough for now. The reason for the exception holds:
`nfs7_recorded.py:204-208` carries r5's answer only for this exact file.

## Checks run

- `test_nfs7_[a-j]*`: 106 OK, 1 skipped. `test_nfs7_[k-s]*`: 132 OK, 2 skipped.
  `test_nfs7_[t-z]*`: 155 OK, 1 expected failure (rocky). Together 393,
  the author's number. `test_harness_guard`: 8 OK.
- Red first: the new tests on the parent's five scripts fail as claimed: the jail
  test in 4 cases, the step dry runs, `DryRunSweep` and `ResultReaders`.
- Docs: `check_doc_size`, `doc_index check` and `check_links --live` OK.
- Trial merges (`git merge-tree`) with `origin/main` `31f8dc2e` and with
  `b55-gate-prep` `47591cd5`: no conflict. Tests were not run on the merges.
- Not run: `shellcheck` is not installed here, so the author's SC2015 failures did
  not appear and its result is not confirmed. There is no `crap-check.sh` in the
  repository. FreeBSD's `/bin/sh` was not used: the fakes run the f3 tools with
  this machine's `sh`.

## Verdict

BLOCKED, for B1 only: a few lines in one function, and one test.

# Round 2: `70e6aca7`

Scope: the hunks since `e18eb7e5`, without the merge of main. Report only; no lab
host was used. Line numbers are those of `70e6aca7`.

B1 and N1 to N5 of round 1 are fixed. Three new points block. Each has a small fix,
and I tried all three together in a throwaway worktree.

## BLOCKING

**R2-B1. Ctrl-C in a terminal ends a step with no `RESULT` line and exit 141.**
`tools/lab/nfs7-window.sh:1895`, with the trap at `:97-120`. A terminal sends SIGINT
(or SIGHUP) to the whole process group. The `tee` of `run_step` gets it too and dies
first; the trap then writes into a broken pipe, and SIGPIPE ends the driver. Seen
with `run --step W1 --apply` and a signal to the group: INT, TERM and HUP all end by
SIGPIPE, and the last line on stdout and in `W1.log` is `== W1 ... apply`. A signal
to the driver alone does print the line. `rollback` has no `tee` and prints it both
ways. So the plan (`NFS7-window-plan.md:241-242`, "a ... signalled one says so") is
false for the usual way to stop a step, for every step and for W9, and the exit code
is not 130, 143 or 129.
Fix: `exec > >(trap '' INT TERM HUP; exec tee -a "$E/$step.log") 2>&1`. `tee` still
ends when its last writer ends. Tried: all 12 cases print the line, with 130, 143
or 129. A test must signal the group; the present one signals only the driver.

**R2-B2. A signal during a rollback prints "nothing rolled back".**
`nfs7-window.sh:102`. The text is fixed, but `rollback`, W9, `undo-w3` and the
rollback that follows a failed step may be half done. Seen: `rollback --apply`,
stopped after its first part, ends `RESULT STOP rollback SIGINT: ended by a signal,
nothing rolled back; inspect`. On f3 the jail may be gone and Rocky still stopped
then, and the person is told the opposite.
Fix: say `ended by a signal, not finished; inspect`. `LastLine` has the old text as
its expected value and must change with it.

**R2-B3. A second W9 removes the volume that the first one kept, and passes.**
`nfs7-window.sh:1735-1740` and `:1866-1869`. `STOP_FAILED` lives only in one call.
After a stop that failed because the daemon ended with a status other than 0, the
next call finds "no live lifetime", which is a good stop. Seen with the real f3
tools on the fakes and a daemon that exits 1 on SIGTERM:

| Calls | First | Second |
| --- | --- | --- |
| W9, W9 | rc 1, `volume w6 kept: its stop failed` | rc 0, `rm -rf .../w6`, `RESULT PASS W9` |
| `rollback`, W9 | rc 0, `RESULT PASS rollback`, stop failed above | rc 0, `rm -rf .../w6`, `RESULT PASS W9` |

Running W9 again is what a person does after its exit 1. The plan says "a failed
stop keeps its volume" (`:538`), and failed resources must be preserved.
How narrow it is: `cleanup` removes only a volume marked passed, and a passed volume
is normally stopped. It is live again when W7 is repeated (`step_gate` allows it) and
the driver is cut off. My probe made that state by hand, with `mark --passed` and then
`start`. This is the same state that batch review 6, N4 is about.
Fix: in the failure branch of `unwind_mounts`, also run
`serve mark --name "$v" --failed "${AF[@]}" || true`. `cleanup_ok` then refuses the
volume in every later call. Tried: in both rows the volume stays.

## NON-BLOCKING

- **R2-N1.** `RESULT PASS rollback` also follows "stop of volume w6 failed (above)"
  (table above). Rocky must still start, so the exit code can stay, but the line
  could name the volumes in `STOP_FAILED`.
- **R2-N2.** A background function that gets a signal in its first moment, before
  bash has reset the traps, prints a false `RESULT STOP W6 rc 0: ended without its
  own line` (5 of 5 when killed at once, 0 of 3 after 0.3 s). The driver never kills
  its workload, so I found no path to it. `[ "$BASHPID" = $$ ] || exit` as the first
  test in `result_at_exit` would close it (not tried).
- **R2-N3.** Usage errors found by `parse` (a bad option or run number) come before
  the trap: exit 2, usage on stderr, no `RESULT` line. The plan's "every end of a
  driver action" is a little too wide; say "once its arguments are valid".
- **R2-N4.** A signal to the driver alone now waits for the running child (3 s in my
  probe; an ssh without a limit can take long). Before, TERM and HUP ended the driver
  at once, and INT let the step go on to `RESULT PASS`. The new way is better; one
  line in the header would help a person whose `kill PID` seems to do nothing.
- **R2-N5.** `guestgate-f3.sh:77` sets `READY_S=100` after `LOCK_S` was computed. A
  legal start of the gate can hold the lock for 100 s, and `stop --restart` up to
  220 s, so the "longest legal hold" in `nfs7-serve.sh:92-97` is not true there: an
  action that waits fails closed after 60 s, and the dead-man may write its "lock
  held" line. It was the same with 45 s. For b55: compute `LOCK_S` again there.

## The questions

**My rollback cases.** Fixed. Snapshot fails after the jail part: rc 1, last line
`RESULT STOP rollback rc 1 (dry run: nothing was done)`. Pin held: rc 3, last line
`RESULT STOP PINNED rollback (dry run: nothing was done)`. A clear dry run: rc 0,
`RESULT DRY RUN rollback: nothing was done`.

**The exit trap.**
- *Exit code:* kept in every case but R2-B1. Checked: 2 for a refusal, 7 for a plain
  failure, 130, 143 and 129 for a signal to the driver.
- *Twice:* never from the driver itself. `RESULT_SAID` and `trap - EXIT` stop it. A
  signal after the line gives 143 with the `PASS` line above it: a very short window,
  and the exit code is right.
- *Subshell:* `( ... )`, `$( ... )`, `<( ... )`, a pipe and a background function that
  ends by itself do not run the trap. A `die` inside one leaves the main shell's own
  line. Only R2-N2 is left.
- *Sourced:* sourcing sets no trap; `main` does. `guestgate.sh`, `guestgate-rehearse.sh`
  and `nfs7-rehearse.sh` have their own `main` and traps. None of them uses the new
  names, except a local `result` variable in `nfs7-rehearse.sh`, which does not touch
  the function. `guestgate.sh` replaces `run_step`, `rollback_all` and `stop_window`.

**`LOCK_S` 60 s.** Right for the window. The longest hold is `stop --restart`: 15 s
stop, 5 s exit status, 15 s failed launch, 15 s refuse-all, together 50 s; a dead-man
tick is 35 s. Every action that takes the lock is covered. On f3 only this changes:
an action behind a stuck holder fails after 60 s instead of 45 s, and the dead-man's
"lock held" line comes 15 s later. Its 120 s heartbeat limit is unchanged.

**W9.** The first call does what the commit says, and it still removes the
table, the connection and the jail, so the end state on the hosts is as before.
R2-B3 is the second call. A stop that finds no live daemon still counts as good, so a
normal window's W9 still ends with 0 (the author's test, and window r8's chain).

**`nfs7-net.sh`.** Two texts changed, nothing else. No tool, evaluator or run sheet
reads the old `PASS rocky.conf` or `PASS byte copy`; the one test that did is updated.
The driver uses the exit status. `PASS undo-check` and the tool's last lines are as
they were.

**Merge with `b55-gate-prep` `458516c3`.** No conflict, and its tests pass on the
merge (below). `Guest-gate-run.md:37` there still says that bc5's review is open.

## Checks run

- On `70e6aca7`: `test_nfs7_[bcfjk]*`, `test_nfs7_[rs]*`, `test_nfs7_tools.py` (1
  expected failure) and `test_nfs7_window.py`: 401 tests, all OK, 3 skipped.
- On the merge: `test_guestgate_runner.py`: 62 OK, 1 skipped;
  `test_guestgate_[ce]*`: 116 OK; `test_*_rehearse.py`: 46 OK, 2 skipped.
- With the three fixes: `W9FailedStop` and the other `LastLine` test pass. The
  186-case test differs only in the text of R2-B2, in its signal cases.
- Docs: `check_doc_size` and `check_links --live` OK.
- Not run: `shellcheck` is not installed here, there is no `crap-check.sh` in the
  repository, and f3's `/bin/sh` and `tcsh` were not used. I did not repeat the
  author's red-first runs for this round.

## Verdict of round 2

BLOCKED: R2-B1, R2-B2 and R2-B3. Three small changes in `nfs7-window.sh`, a test
that signals the process group, and a test that runs W9 twice.

# Round 3: `f81c1c01`

Scope: the hunks since `70e6aca7`. Report only; no lab host was used. Line numbers
are those of `f81c1c01`.

**Would what is left harm a real window? No, with one driver at a time.** The points
below are wrong or missing words after an interruption. In every case I ran, the
hosts ended as they should or the step stopped by itself. Two terminals at once
could harm a window (R3-N2), but that gap is older than bc5 and bc5 does not widen it.

## BLOCKING

None.

## The three points of round 2

- **R2-B1, Ctrl-C to the group: fixed.** INT, TERM and HUP, to the driver or to the
  whole group, for W1 and `rollback`: 12 of 12 end with their line, with 130, 143 or
  129, and the line is in `W1.log` too.
- **R2-B2, an interrupted rollback: fixed.** With the real `nfs7-serve.sh` and
  `nfs7-jail.sh` on the fakes (`nfs7-net.sh` and `vms.sh` were faked), cut off at
  `rocky.conf-switch` and at `rocky-start`: the line names the parts behind it, the
  one cut off and the ones not started, says "Rocky may be stopped", and gives the
  next command. That command works: the second `rollback` started Rocky again and
  ended `RESULT PASS rollback`, both times.
- **R2-B3, a second W9: fixed.** W9 then W9, and `rollback` then W9, with a daemon
  that exits 1: the volume stays, and the rollback's line names it.

N1 to N5 of round 2 are fixed too.

## NON-BLOCKING

- **R3-N1. A W9 after the volumes are gone can never pass, and says a removed volume
  is kept.** The author's sweep missed this one, and so did my round 2: it came with
  `70e6aca7`. `nfs7-window.sh:1818-1823`, `nfs7-serve.sh:486`. `stop` cannot write
  `deadman.stop` into a removed volume, so it fails. Seen after a W9 cut off in its
  `jail` part, and after a W9 that passed: the next W9 prints "stop of volume w6
  failed (above); it is marked failed and kept", "do not run W9 before you inspect
  it" and `RESULT STOP W9 rc 1`. Yet w6 was removed correctly, and the jail is gone
  as well. No harm to a host, but the line of the cut-off W9 tells the person to run
  exactly this command, and the window then has no `RESULT PASS W9`.
  Fix, tried in both cases (`RESULT PASS W9`, rc 0), in `stop` of `nfs7-serve.sh`
  before `L=$(life)`, as `guestgate-f3.sh` already does it:
  `[ "$APPLY" = 0 ] || [ -e "$VOL" ] || [ -n "$AFTER" ] || { say "no $VOL: nothing to stop"; return 0; }`
  I would take it before the next window.
- **R3-N2. Nothing stops a second driver in a second terminal.** Seen: `rollback
  --apply` ends `RESULT PASS rollback` while W1 still runs in the first terminal,
  which then ends `RESULT PASS W1`. The bad case, by reading: the second terminal
  stops the server just before W6 mounts. Its `stop` also ends the dead-man, so a hard
  mount on Rocky gets no answer until someone starts the server again. This is older
  than bc5 and `Guest-gate-run.md:270` (on `b55-gate-prep`) lists it. Until there is a lock, the run sheet
  should say: one terminal; after `kill PID`, wait for the `RESULT` line. A lock must
  not be inherited by the background workload, or a Ctrl-C would block the rollback.
- **R3-N3. The `undo-w3` line points to the wrong place.** `nfs7-window.sh:1519` says
  "finish by hand: plan section 7", which is "Evidence layout". After a cut in
  `rocky-start` Rocky is stopped, and `undo-check` refuses the repeat because the
  journal holds a rollback, so the person needs this pointer. Right: W3's rollback
  in the plan (`:351-356`) and `NFS7-r5-fixes.md:115-119`. `:1912` has the same number.
- **R3-N4.** "parts done or not needed" can include a part that failed: `rollback_all`
  goes on after a failed jail rollback, and W9 after a failed stop. "behind it (see
  their lines above)" would always be true.
- **R3-N5.** A step that is repeated and cut off keeps its old `passed` in
  `state.json`, so the next step's gate is open. By reading: after a W7 repeated and
  cut off, W8's `start` refuses because the port is in use, so it fails closed.
- **R3-N6.** If Ctrl-C hits W9 while a stop runs, the driver ends before it can mark
  the volume. A daemon that then exits with an error is not seen by the next W9. Only
  a passed volume that is live again is affected, as in R2-B3.
- **R3-N7.** The commit message says the lock limit is "unchanged (40 s)" for the nfs7
  tools. It is 60 s (15 + 5 + 2 x 15 + 10), and that is unchanged. The code is right.

## The sweep: what I tried

| Case | Result |
| --- | --- |
| W9 cut off in `stops`, then W9 | rc 0, `RESULT PASS W9`, volume and jail gone |
| W9 cut off in `jail`, then W9; W9 twice | hosts clean, rc 1 with a false text (R3-N1) |
| `rollback`, then W9 | rc 0, passed volume removed, jail gone |
| `rollback` cut off (two places, one run each), then `rollback`, then W9 | Rocky runs again, W9 rc 0 |
| After a rollback with the NIC in place: W6, W8 | fail closed, no server started; W7 refused |
| After a rollback from W4: W3; W2 then W3 | W3 stops at `jail_verify`; Rocky is started again |
| After a rollback: W5c | passes; it only prepares Rocky's connection, and `rollback` or W9 removes it |
| W0 after an applied step | refused, W0's record stays |

`journal` writes only with `--apply`, so dry runs do not close the way to a new W0.

## Behaviour on a host

Only `nfs7-serve.sh` changed among the tools that run on f3 or Rocky; the hashes of
the other four are the same. Its change is the one named: `lock/limit`, read by
waiters and the dead-man; 60 s for the window as before, 230 s for the guest gate.
The driver's one new call to a host is `mark --failed` after a failed stop, also
named. I found no change that the commit does not name.

## Merge with `b55-gate-prep` `ac5f098c`

No conflict (`docs/Index.md` merges by itself), and none of the new names is used in
the gate's scripts. All tests below pass on the merge.

## Checks run

- On `f81c1c01`: the four parts of `test_nfs7_*` (`[bcfjk]*`, `[rs]*`, `tools`,
  `window`): 410 tests, all OK, 3 skipped, 1 expected failure.
- On the merge: `test_guestgate_runner.py` in three parts, 62 OK, 1 skipped;
  `test_guestgate_[ce]*`: 124 OK; `test_*_rehearse.py`: 46 OK, 2 skipped.
- Docs: `check_doc_size`, `check_links --live` and `doc_index check` OK.
- Not run: `shellcheck` (not installed), `crap-check.sh` (not in the repository), f3's
  own `sh` and `tcsh`. I did not repeat the author's red-first runs; the three points
  were red in my own probes on `70e6aca7` in round 2.

## Verdict of round 3

PASS. R3-N1 is one line and worth taking before the next window.

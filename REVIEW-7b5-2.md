# Review 7b5, round 2: isolated fence exercise on f3

Head `75d54414`. "Fakes" are the author's fixture; the scripts under test were
not changed. No lab host was contacted.

## Checks

| Check | Result |
|---|---|
| `test_fence_window.py`, `test_fence_endings.py` | 21 and 39 tests, OK |
| the same after a trial merge of today's main (`9821ed9c`, with a55 r8) | 21 and 39 tests, OK; no conflict |
| `go test -race -count=1 ./internal/fencebroker/... ./cmd/hfs-fence` | ok |
| FreeBSD `go vet` of the same packages | ok (not run on FreeBSD) |
| kill test as root with `HFS_FILESTORE_KILL_BASE` set, on Linux | PASS, 9 of 30 kills left a temporary file |
| `bash -n`, `sh -n`, csh lint of the sheet | clean |
| shellcheck | 1 warning (N5), else info |
| `doc_index.py check` | fails only for this file, which is dropped at merge |

## Round 1's blockers, steps repeated

| | Steps | Now |
|---|---|---|
| B1 | SIGHUP to `window` in case 1, then `finish --apply` 12 times | fixed: refused 12 times, no moment with both VMs up, the window passed |
| B2 | swap in use, or `iom1` up, after `facts` | fixed for these: `CANCELLED`, Rocky never asked to stop. **R1 and R2 are what is left of it** |
| B3 | `start-rocky` never returns in the window's `finish`; Ctrl-C and SIGTERM to the group | fixed: each call cut, tried again, then `STOP: Rocky is down` and its state |
| B4 | one failed call at resume, snapshot, start | fixed: `RESULT PASS finish`, one start each |
| B5 | `window --apply 2>&1 \| tee FILE`, Ctrl-C while the guest is suspended | fixed: guest continued and stopped, key removed, Rocky up; the log has it all |

## BLOCKING

**R1. Rocky is stopped although a process on f3 already bars its restart.**
`could_return` (`fence-window.sh:261`) does not run the checks that `start_rocky`
(`:702`) needs: `rocky-down` and `guests-down` refuse while any process on f3 has
`rocky` or `hfs-test0..2` as a word. Only `facts` looks for that, up to an hour
earlier.
Steps: `facts` and `install` pass; someone opens `vm console rocky` or
`vm console hfs-test1` on f3; `window --apply`.
Result, both tried: all five checks pass, `stop rocky`, no guest can start,
`BAD processes name ...`, `Rocky on f3 now: stopped`. Rocky stays down until that
session is closed.
Fix: before the stop, read from `fence-host.sh` that only bhyve and vm-bhyve name
Rocky, that nothing names a guest and that no lifecycle call runs.

**R2. The memory check before the stop cannot see a start that will be refused.**
The projection is "available now + 12 GiB" (`nfs7-window.sh:303`, used at
`fence-window.sh:272` and `:249`). Rocky does not hold 12 GiB. a55 r8 measured
13.9 GiB available with Rocky running and 14.4 GiB after its stop; the projection
said 25.9 GiB on a host of 15.7 GiB. It refuses only below 1 GiB, while the real
start needs 13 GiB. The real margin was 1.4 GiB.
Steps: f3 has 12.5 GiB available with Rocky running and 12.9 GiB without.
Result: `PASS Rocky could be started again`, `stop rocky`, then
`admission: available 13851267072 < 13 GiB` until `finish` gives up; Rocky down.
On the lab this takes about 1.4 GiB more use on f3 than at r8.
Fix: in this driver, project with what Rocky's bhyve really holds (its RSS), not
with 12 GiB. Inactive pages may be Rocky's too, so do not count them twice.
`nfs7-window.sh` can stay as it is.

**R3. One Ctrl-\\ during `finish` leaves Rocky down, and the terminal says
nothing.** Bash ignores SIGQUIT itself, but its `( ... )` subshells do not.
`fence_finish` runs in one (`:110`, `:625`, `:795`), and so does the `tail`
(`:90`). Every trap names INT, TERM, HUP, PIPE and TSTP; none names QUIT.
Steps: `finish --apply` with Rocky down, or the `finish` of `window` between two
start attempts; one SIGQUIT to the process group.
Result, both tried: `finish` dies, Rocky is down and stays down. The terminal
stops in mid-text with no STOP and no `RESULT`. The log has `Quit` and
`RESULT STOP`, but not Rocky's state.
In a case, the window goes on after Ctrl-\\, but with a dead terminal.
Someone for whom Ctrl-C and Ctrl-Z do nothing will try Ctrl-\\ next.
Fix: `trap '' QUIT` in `start_log`, before the `tail` starts, and a test.

## Every point, one fault

| Fault | Result |
|---|---|
| a call fails or hangs | said, and repeated in `finish`; before the stop it cancels |
| Ctrl-C, SIGTERM | `finish` follows. Exception N1 |
| Ctrl-\\ | **R3** |
| Ctrl-Z, SIGHUP, Ctrl-S, dead reader | ignored; the log goes on |
| second start | refused, also while a killed driver's last call or `finish` still runs |
| SIGKILL of the driver in `finish` | better than the table says: the subshell goes on, holds the lock and brings Rocky back |
| f3 reboots in a case, or during the memory wait | Rocky's autostart is recognised, no second start. Exception N3 |
| workstation reboots | nobody tells, as the sheet says; `finish` works afterwards. See N6 |
| Rocky started beside a guest | not found. Both directions check VM state, contexts, processes and cut calls, and `vms.sh` checks again |

**Table 5.2 against the code.** These rows hold: `plan` to `uninstall`; stop request
(sent once, only by `rocky_stop`); the `finish` rows for failure, second start and
kill; after `RESULT PASS`; and "other causes" except as noted. These do not:

- the text above the table and the `finish` column "ignored": not for Ctrl-\\ (R3);
- `window` before the stop request, Ctrl-C: "`finish` checks it" is false while the
  checks run (N1);
- same row, "one call fails": true, but R1 and R2 pass this point unseen;
- cases 1 to 5: "`hfs-fence` is ended first" holds for a signal, not for a failed
  case (N2);
- "f3 reboots": not after a crash with a guest up (N3).

## The new parts

- **Lock.** Holds across runs and checkouts of one user. `hfs-fence` and remote
  calls inherit it, `tail` does not. A second user, workstation or a55's driver is
  not excluded; the sheet says so.
- **Cut `vms.sh` still on f3.** `in_flight` matches both the login shell's quoted
  form and the plain one, and both start paths check it first.
- **`ssh` function.** Every call of the three scripts goes through it: `F3`, `ROCKY`
  and `GUEST` expand to the word `ssh`, which finds the function, and `vms.sh` gets
  it as an exported function (`fence_main` tests that). Arguments and stdin pass
  unchanged. `-o` options come first, so they win. `hfs-fence` calls the real `ssh`
  with its own limits, no user configuration and no shared connection. The jump
  host's inner `ssh` gets no options, but ends with the same `timeout`.
- **Repeats.** Rocky's stop is never repeated. Rocky's start reads the state before
  each try. The guest's stop is repeated, always graceful.
- **`driver.log`.** The driver does not depend on the terminal. No private key goes
  into it.
- **After lb5.** The kill test builds and passes over lb5's store and calls the same
  parent check as `Open`. Section 9 fits it. The order rule is in all three
  documents and agrees with the code: `facts` and `install-dirs` refuse an existing
  `/var/db/homelabfs-fence`.

## NON-BLOCKING

- N1. `could_return` sets `APPLY=0` for the whole driver. SIGTERM or Ctrl-C there
  makes the `finish` that follows a dry run: it prints `+ ... key-off`, the **key
  stays enabled** and nothing says so. Rocky is up. `finish --apply` repairs it.
  Reproduced. Restore `APPLY` in `on_exit`, or use a subshell.
- N2. A failed case leaves `hfs-fence` running (`end_runner` is called only for a
  signal or its own time limit). It outlived `RESULT STOP`, held the lock, and the
  next `finish` was refused for up to its 150 s. Call `end_runner` before
  `fence_finish` (`:625`).
- N3. After a crash of f3 with `hfs-test0` up, its `run.lock` stays and `vm list`
  says `Locked (HOST)`. `guests-down` then fails for good, so `finish` and
  `uninstall` cannot pass, although Rocky autostarts. Read from vm-bhyve's source.
  For Rocky, `rocky_now` takes `Locked (HOST)` for running: `Rocky on f3 now:
  running` while it is down. Reproduced. Accept only digits in the brackets.
- N4. `suspend_guest` does not check that `suspended` was written. On a full disk the
  guest is stopped and no `finish` knows whom to continue. Add `|| return 1`.
- N5. `swap_zero` pipes into `grep -q` under `pipefail`; a rare race can only cancel.
- N6. After a reboot of the workstation `$RUN` is empty and 5.1's command prints only
  the usage. Name the run there; the lock file has it.
- N7. `stop_guest` decides once that `hfs-test1` and `hfs-test2` are down, then may
  use `stop-lab` minutes later. Read it again before each use.

## What the operator compares by eye before `window --apply`

1. **Fill:** the commit is the reviewed one, merged with today's main. The merge
   changes `nfs7-window.sh` and `nfs7-rocky.sh`, so build and `plan` after it and
   compare the plan's hash with the reviewed one. `git status` is empty.
2. **Nobody else:** the a55 window is closed; no driver of another user or
   workstation; the owner of `iom1` to `iom3` knows. The lock cannot see these.
3. **Processes on f3 (R1):** `ps -ax -ww -o pid,args`. With the word `rocky` only
   `bhyve: rocky (bhyve)` and vm-bhyve's `_run rocky`; nothing with `hfs-test0..2`.
4. **Memory (R2):** ignore the projected number. Free pages plus the RSS of Rocky's
   bhyve must be clearly above 13 GiB. r8 had 14.4 GiB after the stop.
5. **`facts/f3-facts.txt`:** read each `NOTE`, the date and the five `vm list` times;
   they should lie well below 1.5 s, not just below.
6. **`facts/rocky.txt`:** this is what Rocky is compared with later. Kernel
   `5.14.0-741.35.1.el9_9` if nothing was updated since r8; every `failed` unit is
   known; the `running` list is Rocky's normal one. A fault in it now would later
   count as healthy.
7. **Rescue:** open the VNC console once and see a login prompt. `facts` only sees
   that something listens.
8. **Replication:** the last cycle ended without an error. Start just after one, not
   just before the next.
9. **`authorized_keys` on f3:** exactly one `s15-RUN` line with
   `restrict,command=`, and the other lines are as before.
10. **Workstation:** no sleep, on power, inside `tmux`, a second pane with
    `tail -F driver.log`. Do not press Ctrl-\\.

Items 3, 4 and 10 are a stopgap for this list, not a replacement for the fixes.

## Verdict

**BLOCKED** on R1, R2 and R3. Round 1's reproductions all end well now, and no way
was found to run Rocky beside a guest. The three fixes are small and all belong in
the 7b5 scripts.

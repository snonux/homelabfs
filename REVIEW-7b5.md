# Review 7b5, round 1: isolated fence exercise on f3

Reviewed: work commit `532c1daa` (base `6540ad9d`) on
`claude/fence-exercise-f3-o42box`, with `REPORT-7b5.md` as claims only. The task
named `532c1daf`; no such commit exists, and `532c1daa` is the branch's only work
commit. No lab host was contacted. "Fakes" below means the author's own test
fixture with the reviewed scripts unchanged.

## Checks

| Command | Result |
|---|---|
| `python3 -B -m unittest discover -s tools/lab -p 'test_fence_*.py'` | 21 tests, OK, 203 s |
| `test_vms_sh.py` | 22 tests, OK, 1 skipped |
| `test_nfs7_window.py` | not run |
| 22 guards removed one at a time, all 21 tests each | 1 caught, 21 not (N9); the unchanged control passes, and two window-side defects (no resume, no interrupt trap) are caught |
| `go test -race -count=1 ./internal/fencebroker/... ./cmd/hfs-fence` | ok |
| kill test alone, `-race -count=3 -v` | PASS; 17, 8 and 12 of 30 kills left a temporary file |
| FreeBSD `go vet` of both store packages | ok (not run on FreeBSD) |
| `bash -n` on both scripts | clean |
| shellcheck on both scripts | info only: SC2329, SC2009, SC2015, SC1091 |
| `f3-csh-lint.py` on the sheet; README size; doc size with `--base`; links | OK |
| `doc_index.py check`, `tools/docs` tests (62) | 1 failure, only because `REPORT-7b5.md` and this file are not indexed; both are dropped at merge |
| crap-check | not run: no non-test Go code changed |

## BLOCKING

All five leave Rocky down, or run it beside a guest. Each was reproduced over the
fakes.

**B1. Two drivers can run at once, and then Rocky and `hfs-test0` run together.**
`fence-window.sh:431` ignores SIGHUP, so the window goes on after a lost terminal.
Nothing locks the run. Section 5 of the sheet says to repeat `finish` "also after
a lost terminal". `start-rocky` and `start-guest0` in `vms.sh` each check the
other VM and then start their own, with several `vm list` calls in between.
Steps: start `window --apply`; during case 1 send SIGHUP; run `finish --apply`.
Result: `finish` is not refused. It stops the window's guest and starts Rocky,
while the window goes on to its next guest. With `vm list` at 0.4 s and eight
different delays, two runs had **both VMs up for 3.7 s**
(`start rocky`, `start hfs-test0`). In the other six the guest was refused only by
timing. This breaks the hard rule and puts 14 GiB of guests on a 16 GiB host.
Fix: an exclusive lock for every changing action, taken before anything else and
refused loudly when held, and a sheet that says to look for the live driver first.

**B2. Rocky is stopped although its restart is already known to be refused.**
`facts` may be an hour old (`:31`, `:429`). Right before the stop, `rocky_stop`
reads only replication, `who` and iormesh inside Rocky. It does not read swap,
other VMs or memory again, but the guest start and Rocky's restart both need them.
Steps: pass `facts` and `install`; then let f3 use 4 KiB of swap, or let the owner
of `iom1` start it; run `window --apply`. Result in both cases: `stop rocky`,
`Refusing start-guest0`, `Rocky start not admitted`, `Rocky is down and was not
started`. The production node stays down until someone clears a condition that
was visible before the stop. Fix: directly before `rocky_stop`, repeat the VM
states, swap 0, no pin and the projected `rocky_start`; cancel on any failure.

**B3. A silently dead connection stops `finish` for good, with Rocky down.**
The `F3` and `ROCKY` ssh commands have a connect timeout but no `ServerAlive`
setting and no `timeout`; `vms.sh:154` has neither. (`hfs-fence` itself has both.)
A dead peer then holds the call until TCP keepalive gives up, about two hours by
default, unless the operator's own ssh configuration says otherwise. Inside
`window`, `finish` ignores INT and TERM, and so do its ssh children.
Steps: let the ssh of `start-rocky` in the final `finish` never return.
Result: no STOP line, and still waiting 60 s after Ctrl-C and SIGTERM to the whole
process group; Rocky down. The same holds for a hang earlier in the window: the
45-minute limit is only read between cases. Fix: a bound on every remote call,
`vms.sh` included, that becomes a loud STOP or a retry.

**B4. One failed ssh call in `finish` leaves Rocky down.** f3 has a record of
single connection and banner timeouts (n1, n3, n5, n11, n14, n15 in
`docs/Lab-operations.md`). Three calls are made once only. Each was failed once,
and everything after it worked:

| Failed call | Result |
|---|---|
| `resume` (`:509`) | the guest stays suspended, so neither graceful stop can work; after the full waits `a guest still shows`, Rocky down |
| `f3_snapshot` in `rocky_now` (`:478`) | `f3 gives no answer about Rocky`, Rocky down |
| `vms.sh start-rocky` (`:526`) | `Rocky is down and was not started. Clear the named reason`; no reason is named |

These are loud, but Rocky could have been started safely each time. Fix: retry
each for a bounded time. A repeated start must read Rocky's state first. Retry
the resume before each graceful stop.

**B5. Ctrl-C with the output piped to `tee` ends the driver without `finish`.**
Section 8 wants "the terminal output" as evidence but gives no command for it, and
section 3 says Ctrl-C goes to `finish`. SIGPIPE is not handled.
Steps: `window --apply 2>&1 | tee FILE`; Ctrl-C while the guest is suspended.
Result: `tee` dies, the driver dies at its next line of output, and nothing is
printed. Left behind: **the guest suspended, Rocky down, the key line enabled**.
Fix: ignore SIGPIPE, or let the driver write its own log, and give the exact
command in the sheet.

## NON-BLOCKING

- N1. `authorized_keys` without a final newline is not restored byte for byte: the
  newline that `install-finish` adds stays. The `NOTE` and sheet 4.2 then blame
  someone else. Access is unaffected.
- N2. If key removal fails in `finish`, only ssh's error shows. Nothing says that
  the key is still enabled.
- N3. After an f3 reboot the PID in `suspended` can belong to another process.
  The refusal is right, but every later `finish` then ends in STOP although Rocky
  is healthy. Drop the file once the guest is proven down.
- N4. `stop_guest` calls `stop-lab`, which also stops `hfs-test1` and `hfs-test2`,
  gracefully. A late `finish` during another lab run would stop that run's guests
  and start Rocky. The rule here is `hfs-test0` only.
- N5. The key line has no `from=`. `restrict` and the forced command already limit
  it well (below), so this is only a second barrier.
- N6. The sheet says INT and TERM are ignored "once `finish` runs". That is true
  inside `window` only; a separate `finish` dies on Ctrl-C. It can be repeated.
- N7. A failed key change can leave `authorized_keys.s15` in paul's `.ssh`; no
  step removes it.
- N8. "SIGTERM stays pending" for a suspended bhyve is not the mechanism. bhyve
  ignores SIGTERM and reads it as a kqueue event, which the kernel records before
  it drops the signal. The result after SIGCONT is the same.
- N9. Most guards have no test. The report's 11 seeded defects are other ones, and
  that claim is not disputed. Of 22 guards I removed one at a time, only the
  process check in `rocky-down`/`guests-down` was missed by a test. Some of the
  rest have a second check behind them (`vms.sh` tests the VM states again; the
  start time also identifies the PID), so a survivor is a missing test, not a
  hole. No test fails without:
  - in `fence-host.sh`: the title check or the binary check before a signal;
    guests-down or no-supervisor before `remove`; the one-line limit of `key-off`;
  - before starts: Rocky proven down and guests down before the guest; nothing
    shows Rocky before Rocky;
  - in `window`: age of the facts; `install` passed; run once only; the 45-minute
    limit; SIGHUP ignored; the shutdown inside the guest;
  - in `facts`: other VMs stopped; replication done; Rocky could start again;
  - in `finish`: late stop; new boot; same kernel and units;
  - in `changed-launch`: that nothing was armed or stopped.
  Test first the ones only this driver has: facts age, 45 minutes, Rocky could
  start again, late stop, same kernel and units.

### What goes stale when lb5 merges

Git merges both branches without a conflict, but the result does not build:

- `kill_test.go:28` calls `Open(dir)`. lb5 has `Open(dir, copyDir)` and returns
  `*Copied`. `go vet` on lb5 with this file: `not enough arguments in call to
  Open`. All tests of the package stop compiling. **Whichever merges second must
  fix this.**
- Section 9 of the sheet: with lb5, `Open` needs a tombstone copy on another file
  system. One directory below `/var/db` is no longer enough, so the commands, the
  `HFS_FILESTORE_KILL_BASE` variable and the cleanup need a second place.
- lb5 mounts a dataset at `/var/db/homelabfs-fence`. If the store is installed
  first, `facts` says BAD and `install-dirs` refuses, so this exercise cannot run
  as written. The other way round, the mount hides the helper. Run 7b5 first and
  uninstall it, or change the install step.
- `hfs-fence` gains `store-check`; the helper script is unchanged. Rebuild the
  binary and make a new `plan`.
- The window, the key handling and the five cases do not use the store and stay
  valid.

## What holds

- **Hard rules.** Nothing forces a VM off. Only `vm stop` and a shutdown inside
  the guest are used, and Rocky gets one stop request. pf, zrepl, `sshd_config`
  and f2 are not changed. No key or token is printed. Failed cases keep the
  launch records until `--reviewed`.
- **Signals.** `suspend` and `resume` need the exact title, start time and
  `/usr/sbin/bhyve` for the PID. Empty, short, reused or Rocky's PIDs are refused.
  `drop-waiter` matches one whole `pwait -v PID` line. The local `pkill` takes only
  `ssh` children of the driver's own `hfs-fence`. A failed or empty `vm list` or
  `ps` reads as "not down", never as "down".
- **Key.** One line, equal to the runbook's: `restrict` and a forced command to a
  root-owned helper with four fixed verbs. A holder can read facts about the three
  lab guests and, only while Rocky is down, arm and gracefully stop one. No shell,
  forwarding or start. The file is replaced whole with owner and mode kept, and
  with a final newline it comes back byte for byte.
- **Rocky stays down for a guest.** If `hfs-test0` ignores both graceful stops,
  not starting Rocky is right, and the message is clear.
- **Memory.** One 2 GiB guest needs 6 GiB available and swap 0; Rocky needs
  13 GiB. Sound for one driver.
- **FreeBSD facts, read in source.** releng/15.1: `lockf` closes its descriptor in
  the child, and `-kn` neither creates nor removes the file; `pwait -v` prints the
  expected line; bhyve's SIGTERM handling as in N8. vm-bhyve 1.7.5: `vm list`
  finds a stopped process as `Running (PID)`; `vm stop` matches the whole title
  `bhyve: NAME` and signals twice, one second apart; exit status 1 ends the VM and
  0 restarts it. `facts` tests the real commands before anything is stopped. What
  it cannot show is named in sheet section 6.
- **csh.** Only plain words cross to the login shell; scripts go to `/bin/sh` on
  stdin. The one csh expansion, `$SSH_ORIGINAL_COMMAND`, is proven by the refused
  preflight while Rocky still runs.
- **Kill test.** Real SIGKILL, and it checks lock, content and order. It proves
  nothing about ZFS until section 9 runs.

## Verdict

**BLOCKED** on B1 to B5. The f3 side is careful, and its signal and key handling
can stay. The faults are in the workstation driver's endings. Do not run the
window before a second review of those.

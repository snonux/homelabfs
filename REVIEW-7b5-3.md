# Review 7b5, round 3: isolated fence exercise on f3

Head `addc0a16` (fix `352789f`). "Fakes" are the author's fixture; the scripts
under test were not changed. No lab host was contacted. My reproductions are
`tools/lab/repro_7b5_*.py` on this branch; drop them and this file at merge.

## Checks

| Check | Result |
|---|---|
| `test_fence_window.py`, `test_fence_endings.py`, `test_fence_restart.py` | 21, 39 and 23 tests, OK |
| `bash -n`, `sh -n`, csh lint of the sheet | clean |
| trial merge with today's main (`0dd9b323`) | no conflict; it changes no file of the fill |

## Round 2's findings, steps repeated

| | Now |
|---|---|
| R1 session or call that bars the restart | fixed: `CANCELLED`, Rocky never asked to stop |
| R2 projected memory | fixed: 12.5/12.9 GiB cancels in the author's test, whose numbers are mine |
| R3 Ctrl-\\ | fixed: `finish` alone and inside `window` goes on and brings Rocky up |
| N1 signal during the checks | fixed: key removed, Rocky checked. Also for INT and TERM during the very last check, to the driver or the group: no stop is sent |
| N2 runner left by a failed case | fixed: none left, the next start is not blocked |
| N3 `Locked (HOST)` | fixed: Rocky counts as down, a guest as down with a `NOTE` |
| N4, N5, N7 | fixed (author's tests, and by reading) |
| N6 `$RUN` after a reboot | fixed, but see T4 |

B1 to B5 of round 1 still end well.

## BLOCKING

**S1. A dry run ends with `RESULT PASS`, also while Rocky is down.**
`fence-window.sh:831`, sheet 5.1. Without `--apply` nothing is done, but the last
line is the same as after a real success. This is older than the fix; I missed it
in rounds 1 and 2. Both ways tried:

1. Rocky is down after a STOP. The operator types `finish --run "$RUN"` and forgets
   `--apply`; 5.1's table only says "repeat `finish`". It prints three `+` lines and
   `RESULT PASS finish`, exit 0. Rocky stays down and the key stays enabled.
2. Dry run of 2.4, then `window --apply`; the driver dies just after Rocky's stop.
   The first line of 5.1's `tail -n 20` is `RESULT PASS window`, from the dry run.
   By 5.1, Rocky may be down if there is *no* `RESULT PASS` of `window` or `finish`.
   So the operator reads that all is well.

Fix: end a dry run with another line, such as
`RESULT DRY RUN finish: nothing was done`, and let a dry `finish` name Rocky's
state. In 5.1, judge by `finish passed` in `$E/state`, which a dry run never
writes, and write `--apply` wherever the table says to repeat something.

## The questions asked

**The check before the stop.** No false negative found in what it reads: it uses
the same functions as `rocky-down` and `guests-down`, and the snapshot adds foreign
VMs, contexts, daemons and swap. An unread value refuses. What remains is time (T1).

**The projection.** It cannot be too high in the ways asked:

- RSS leaves out guest memory: the sum is too low. With 200 MiB instead of about
  2 GiB, `facts` refuses before the install (tried). At r8's values the RSS must be
  at least about 0.7 GB, or this window can never run. `facts` shows that at once.
- Wired pages: a page counts once in the RSS, wired or not, and is never also free.
- Inactive pages are left out, and the ARC is not mapped into bhyve.

It cannot see memory that something else takes later; that ends loudly.

**Can the operator still end the driver?**

| State | How |
|---|---|
| `facts`, `install`, `uninstall` | Ctrl-C, after the call that runs |
| `window` up to the last case | Ctrl-C or SIGTERM: `finish` follows |
| `finish` | not with any key or SIGTERM. It ends by itself; every loop has a limit, but the sum can be about an hour |
| `finish`, forced | SIGKILL to the driver **and** its subshell; to the driver alone it goes on |

That is right for Rocky, but the sheet does not say it (T3).

**`hfs-fence` ended before `finish`.** Sound: TERM, 10 s, then KILL, and only then
SIGCONT and the guest's stop. What it leaves on f3 can only act on `hfs-test0`.

## NON-BLOCKING

- T1. "Seconds before the stop" holds only if f3 and Rocky answer fast. About nine
  calls follow the process check, each cut only after 150 s. Run `before-stop` last,
  or cancel if it is older than 60 s. A session opened in the gap ends loudly.
- T2. `stop_guest` reads the other guests only once before `stop-lab` (`:445`). Two
  single failed calls, with no guest anywhere, end `finish` with
  `STOP: hfs-test1 and hfs-test2 (no answer) not stopped`, and Rocky stays down
  (tried; loud). The sheet promises repeats. Use `again` there.
- T3. Say in 5.3 how to end `finish`, how long it can take, and that waiting is right.
- T4. 5.1 at 3 in the morning:
  - After a reboot the shell is not in the checkout, and the paths are relative.
    Begin with `cd`.
  - `*-fence-r1` shows the wrong log for r2. Use the path in the lock file.
  - "Wait 6 minutes" is wrong if the subshell of `finish` goes on; follow the log.
  - `uninstall --reviewed` lacks `--apply`; as written it removes nothing and says
    `RESULT PASS uninstall` (tried).
- T5. If the checkout changed after the window, `finish` says only
  `a tool or hfs-fence differs from the reviewed fill` (tried). Add that Rocky may be
  down and that the reviewed commit must be checked out again.
- T6. A power cut of the workstation within about 30 s of `window started` can lose
  that line. `finish` then says `this run had no window, so finish has nothing to
  do` with Rocky down (tried by removing the lines). Call `sync` after that mark and
  after `intent rocky-stopped`.
- T7. A session that names a guest cancels correctly, but the `finish` that follows
  tries to stop guests for minutes and says "Tell Paul", while Rocky runs. Harmless.

## Verdict

**BLOCKED** on S1 alone. It is a change to one output line and to the text of 5.1.
R1 to R3 and N1 to N7 are closed, and I found no way in which Rocky is stopped
although its restart is visibly barred at the time of the check.

# REVIEW qc5, round 1: the guest_vm window, before its run

> **Summary (not normative; the text below decides).** What: an independent review of
> `origin/qc5-window-prep` (`ce291233`) against `origin/main` (`707aadfe`). When: before
> the run on f3, and when the points below are fixed. Sections: result; blocking;
> before the run; other findings; the seven questions; the conditions; mutants; checks;
> not checked; round 2 (`58cdb1c8`), which has the verdict that counts now.

Report only: no file of the branch was changed. My tests are
`tools/lab/test_review_qc5.py` and `internal/vmproc/reviewqc5_test.go`, on this branch only.
All pass; those named `test_gap_*` and `TestReviewWatchWithoutATap` pass **as long as the gap
exists**. Nothing ran on f3, Rocky or FreeBSD.

## Result

**PASS for the run.** I found no way in which the tools force a VM off, start Rocky beside
a guest, or stop, kill, write or delete what is not the run's own, apart from the two
small races in point 8.

PASS holds with two conditions on the person who runs it, because the sheet does not have
them. Points 1 and 2 give the text:

1. After `install --apply`, both `runs, pid N` lines must show a number. If not: STOP.
2. Section 2.5 of the fence sheet is done too, except its item 9 (this run puts no key into
   `authorized_keys`). Somebody stays until the `RESULT` line, and nobody runs an NFS7
   window or has a prepared guest gate.

**A green window does not meet all conditions.** 8, 9 (UUIDs), 11 and 12 stay open, and so do
the last sentence of 4, and 3 if it ended with a `NOTE`. 5 needs a look at the output (point 3).

**PASS is for `ce291233` as it stands.** Main moved to `8203bd29` during this review. It changes
`nfs7-window.sh`, which this window sources, and `csihost` and `nfscsi.go`, which its test binary
contains. The merge has two conflicts, both only in the index (`docs/Index.md` and
`tools/docs/doc_index.py`). On that merged tree `test_guest_vm.py` (20), the rehearsal, `TestCSIGuest*`,
`TestWatch*` and `TestReal*` pass, and `guestVMReleased` is still `false`. I read the change of those
files only quickly, and ran neither the fence tests nor my own on it. So either run from
`ce291233`, or merge, and have the merged commit looked at before `plan`. Item 1 of section 2.5
of the fence sheet asks for the second.

## BLOCKING

None.

## Fix before the run if the tools are touched anyway

A changed tool needs a new `plan` and a look at the change. Without a change, the conditions
above are enough.

1. **The canary can run unseen, and Rocky is then stopped for nothing.** `guest-vm-host.sh`,
   `start`, prints `OK serve runs, pid ` with an empty pid if `process` does not know the line of
   `ps`. The start still passes, and so does `install`. `stop` then says `etcd does not run`,
   the claim store stays up, Rocky is stopped, and only `guest-end` fails. Rocky comes back, but
   the canary runs on for up to 4 h. Section 8 of the sheet leaves this to the reader's eye.
   *Reproduce:* `test_gap_an_unseen_canary_passes_the_install_and_rocky_stops_for_nothing`.
   *Fix:* an empty pid is `BAD` in `start`.
2. **The sheet alone is not enough to run it** (question 7). *Fix:* add to section 3 or 4:
   - tmux; no sleep and on power; a person until `RESULT`; one look at the VNC console before;
   - section 2.5 of the fence sheet as a step. Section 2 names that sheet, but nothing tells
     the reader to do its checks;
   - "no NFS7 window and no prepared guest gate": this lock sees neither;
   - which hosts `HOST` in 3.2 means, and commands for the operator's list (address and MAC
     inside Rocky, the ARP entry, the bridge's entry);
   - the last lines `RESULT PASS window` and `RESULT PASS uninstall`, and the end state with its
     commands: Rocky runs, three guests `Stopped`, no process of uid 8750, both folders gone;
   - 3.2 asks for a name in `by-hand.txt`, but the evidence is public: write "the operator".
3. **`end-*` can pass without a word on condition 5.** `TestRealEnd` wants no tap with the old
   PID at the end, but never checks that a tap had it before. If `ifconfig` shows the
   PID in another form, or not at all, the step passes. *Reproduce:*
   `TestReviewWatchWithoutATap`. *Fix:* the first look must show a tap with the first PID.
   *Without a fix:* the first `ended=false` line in each `watch.txt` must have
   `taps=...:PID` with the PID of the launch. If not, condition 5 stays open.

## Other findings

4. **`go test` fails for a normal user, on this branch only.** `TestGuestVMLabRehearsal` needs a
   source port below 1024, takes 60 s and ends in `bind: permission denied`. The older tests of
   that port skip without root. **Fix this before the merge**; the run is not affected, since
   `stage` and `probe` run as root on Rocky. *Reproduce, as a normal user:*
   `go test -run TestGuestVMLabRehearsal ./internal/daemoncli`. *Fix:* skip without root.
5. **After a crash of f3 with hfs-test1 running the debt cannot be ended by `finish`.**
   vm-bhyve then says `Locked (HOST)`. The shared code counts that as down for hfs-test0, but
   `stop_second` waits only for `Stopped`, asks twice, and stops with "it is not forced".
   If Rocky did autostart, `finish --close-by-hand` is the way out. If not, Rocky stays down until
   a person has cleared the lock, as with the fence exercise. The sheet has neither.
   *Reproduce:* `test_gap_hfs_test1_locked_keeps_the_debt`.
6. **`right` does not look for its own PASS.** `client` takes exit status 0, which a binary
   without `TestRealClient` also gives. `table` looks for `--- PASS`, `client` does not.
   `wrong` would fail then, so `two-guests` as a whole does not pass. *Reproduce:*
   `test_gap_right_passes_without_the_test`. *Fix:* the same `grep` as in `table`.
7. **Checks without a test.** Each can be removed and the author's 20 tests pass (list under
   Mutants). The code is right today. The most important: the reason of a `wrong` refusal, the
   result of the part after Rocky's return, and three of the rules in `admit_second`.
8. Two small races, both narrow and without a forced stop:
   - `process` checks uid and binary, then the signal follows. A pid reused within
     that moment would get it.
   - `end-stop` calls `vms.sh stop-lab`, which stops all three guests gracefully. If somebody
     started another guest after the last check, it is stopped too.
9. **Rocky's return can be late, but it is bounded.** `end_runner` stops the canary first: up to
   about 7 min if f3 answers badly. `stop_second` gives up after about 6 to 7 min if f3 is away,
   the shared code after 10. Then `finish --apply` again.
10. If the workstation dies during a watched end, one ssh call can hold the lock for
    up to 5 min. `finish` is refused until then. The sheet could say so.
11. `facts` does not look for processes that already run as uid 8750. `uninstall` would then
    refuse, which is safe.
12. `test_guest_vm.py` is sensitive to load: with five copies on four cores `test_whole_run`
    failed once for a reason of its own (`pwait wchan`).

## The seven questions

**1. Lines that run as root.**

| Question | Answer |
|---|---|
| Run name | A strict pattern before anything else; empty or wrong is refused |
| VM name | Never an argument. A number is mapped to three fixed names. Only hfs-test1 is started or stopped here |
| Pid file wrong, empty, reused | The pid counts only with uid 8750 **and** the exact path of the run's binary. Else no signal (race: point 8) |
| Folder | Must not exist at `setup`; no link and the right `run` file before each use and before `rm -r`, which names only that folder |
| Uploaded binaries | Hash compared, then owned by root. The canary's user can write only in `home` |
| Network | Deletes one ARP entry, that of the lab address. pf is only read. Two ports are open until the canary ends |
| Rocky | Its own folder. No mount, unit, package or network setting |
| Keys | The run's own new keys only. The client's key goes through a pipe |
| Rocky stopped other than cleanly | No. Its stop and start are the fence exercise's code, unchanged |

What an abort does to Rocky:

| Abort in the window | Rocky |
|---|---|
| Ctrl-C, SIGTERM, lost terminal | Comes back by `finish` |
| Lost connection to f3 | Repeated for minutes; then a loud STOP with Rocky down, and `finish --apply` |
| Full disk | Before the stop: cancelled. Later: `finish` goes on; no guest is started without its record |
| f3 reboots | Autostarts. After a crash see point 5 |
| **SIGKILL, power cut or sleep of the workstation** | **Stays down, and nobody tells.** `owed` names the run, `finish --apply` repairs it. The same as in the fence exercise, and accepted there |

I killed the driver and all its children with the doubled address set, during the guest's
reboot, and between the recorded end and the kill of the daemon. I also interrupted it while
hfs-test1 started. Each time `finish` brought Rocky back and left no guest and no canary.

**2. Guests and Rocky together: no.** Rocky's start needs both guests down by state, vmm context
and process, and no start call that still runs. hfs-test1 starts only with Rocky
`Stopped`, hfs-test0 alone, no other context, swap 0 and 6 GiB free; hfs-test2 is never started.
A witness in the fake `vm` saw no overlap in a whole window and in the four aborts. A second
`window` with the same run is refused.

**3. The lock.** Nothing is weaker. `fence-owed.sh` only learns the name `guest-vm`, and the
shared scripts are unchanged. A fence window and this one see each other's debt, both ways
(`test_the_fence_window_and_this_one_see_each_other`). Limits:

- An **NFS7 window** and a **guest gate** do not use this lock, before and after this change. The
  admission sees a pin, a mount and an NFS7 daemon. It does not see a guest gate that is only
  prepared. An NFS7 window's own look at daemons does not know this canary.
- An **older checkout** does not know `guest-vm`. It says `OWES FINISH ?` and refuses, which is
  safe, but its own next note in the lock loses the run's name. Use one checkout.

**4. The steps:** see the next section.

**5. Shells and users.** `test_guest_vm.py`, 20 tests each: root with dash, uid 8750 with dash,
and uid 8750 with bash as `/bin/sh`: all ok. The Go rehearsal fails without root (point 4).
There is no csh here, so that part is by reading: only plain words reach the login shell, and
every script goes through standard input to `/bin/sh` or `bash`.

**6. The product.** `guestVMReleased` is a constant, `false`, and the branch does not change
`nfscsi.go`. Only `_test.go` files lift the refusal. No flag, key or variable does. It stays so
until a change of its own.

**7. The sheet.** Commands, expected lines and order are right and complete for the tools. What
is missing is in point 2.

## Does a PASS prove its condition?

| # | Step | Verdict |
|---|---|---|
| 1, 7, 10 | None | Stated as met; not measured here |
| 2 | `two-guests` | Yes. Both guests answer a ping first; a wrong direction counts only if the refusal names another PID behind the tap |
| 3 | `duplicate` | Only with the line `the wrong proof was seen`. With a `NOTE` it stays open |
| 4 | `end-*` | Yes for the three ends: another launch, or none, and no return. **No** for "a restart without the end of the process stays blocked": Go tests only |
| 5 | `end-*` | Only if a tap had the PID before (point 3) |
| 6 | `install`, `guest-end`, after | Yes, with two notes. Rocky's reboot is a stop and a start, not a reboot inside one process. IO or JUKEBOX is what the *new* boot gets for the ended stage; the old boot cannot ask any more |
| 8 | By hand | Open until written. The canary volume is new and disposable |
| 9 | `install` | `TestRealTable` yes, as both users, and a skip fails. The UUIDs by hand |
| 11 | By hand | Open until the operator confirms it |
| 12 | None | Always open after the window |

A reboot that did not happen is found three times: another boot ID, a higher stage, and one
unproven stage more. A VM that never ran fails at `ping` or at the first look.

## Mutants

One change at a time in a copy of the tree, then the author's tests. An unbroken copy
passed first.

**`test_guest_vm.py`, 35 mutants of the three scripts and `fence-owed.sh`: 22 killed, 13 survive.**

Survivors:

- `guest-vm-host.sh`: any refusal counts as `wrong`; admission without the vmm contexts, without
  "another VM runs", without swap; uploaded binaries not compared; an existing folder is reused;
  `remove` without the owner check; no 4 h limit.
- `guest-vm-window.sh`: a failed part after Rocky's return still passes; new boot and stage not
  compared; the same pid after the reboot; no 45 min limit.
- `fence-owed.sh`: a folder name with `guest-vm` is not known (used only if the file `run` is lost).

Killed, among others: a guest beside Rocky, signals without uid or binary, `finish` without
hfs-test1, a deaf hfs-test1 taken for stopped, hfs-test1's start not noted, no kill of the
daemon, claim store not stopped, a watch that fails, MAC addresses in the evidence.

**Go, 8 mutants: 5 killed, 3 survive.** The watch survives without "nothing may run after
`gone`", without "over", and without the fault "over, and runs". For the first the driver has its
own look (`guests_gone`).

## Checks

| Check | Result |
|---|---|
| `test_guest_vm.py`, three ways (question 5) | 20 ok each |
| `test_review_qc5.py` | 10 ok |
| `test_fence_window.py`, `_endings`, `_restart`, `_dry_run` (the shared code) | all ok, one run |
| `test_fence_owed.py`, `test_fence_two_runs.py` | 22 and 34 ok |
| `go test -race`: `TestWatch*`, `TestReal*`, `TestReview*` of `vmproc` | ok |
| `TestGuestVMLab*`, `TestCSIGuest*` of `daemoncli`, as root | ok |
| `go vet` for FreeBSD/amd64 of `vmproc` and `daemoncli` | clean |
| `check_doc_size.py` | ok |
| `doc_index.py check` | fails only because this report has no index line. Left so, as for cc5's: this branch is not for a merge |
| Path of the admin socket on f3, computed | about 99 bytes of 103: fits |

## Not checked

- Anything on f3, Rocky or FreeBSD: the form of `ps`, `ifconfig`, `vm list` and `daemon`, `chroot`
  with numbers, `Locked`, and pf. The fakes and my reading assume what the sheet's section 8 lists.
- A real csh, and a workstation other than Linux.
- A real sleep, power cut or full disk of the workstation; a kill of its processes stood for it.
- A real guest gate or NFS7 window next to this one; by reading only.
- The whole of `nfs7-window.sh` and `guestgate.sh`; I read the parts that this window uses.
- Whether hfs-test1 really is proved with the doubled address, and Rocky's own services after its
  start beyond the shared health check.
- `golangci-lint` and `shellcheck`.

Verdict of round 1: PASS, with the two conditions under Result.

# Round 2

Reviewed: `git diff a6935bbf 102c1443` and the merge `58cdb1c8` (main `b2ffeb10`). Report only.
My tests are now `tools/lab/test_review2_qc5.py`. Those of round 1 are gone from this branch:
their gaps are closed, and the others are the author's (`test_guest_vm_aborts.py`).

**For the merge: PASS with conditions. For a window: PASS with conditions.** The scripts and the
sheet are right; what is wrong is in four tests.

| For | Condition |
|---|---|
| The merge | Point 1: the two tests of this branch pass on the merged commit |
| A window | The full suite and all tests of the lab drivers pass on exactly the commit that is used (AGENTS.md, Tests). Today they cannot: point 1, two of them in main |

## Findings

1. **Four tests fail since the evidence of today's fence runs is in the repository.** They want
   `none of the 1 runs` or `none of the 2 runs` from `owed`, which also counts the real folder
   `docs/lab/results`. It now holds `fence-20261223-r1` and `-r2`, so the answer is 3 or 4. The
   tool is right, the tests are not isolated.
   - This branch: `test_guest_vm_aborts.py:139` (`Crash.test_both_locked_end_the_debt`) and `:185`
     (`Owing.test_the_fence_window_and_this_one_see_each_other`). The evidence came
     with the merge; I did not run them on `102c1443`.
   - Main, since `af2b00ea`: `test_fence_two_runs.py:206` and `test_fence_dry_run.py:119`.

   *Reproduce:* `PYTHONPATH=tools/lab python3 -B -m unittest test_guest_vm_aborts.Crash.test_both_locked_end_the_debt`.
   *Fix:* do not only change the number, for the next evidence breaks it again: want
   `none of the [0-9]+ runs`, or run the driver from a copy with its own results folder, as my
   `TodaysRuns` does.
2. **The sheet does not name the full suite** as a precondition. One line in 3.2 is enough.

## Round 1's conditions and points

| Round 1 | Now |
|---|---|
| Condition 1, a pid must be seen | Met by the tool: `install` fails without it. Before Rocky's stop the driver also wants the daemon's pid and `OK etcd ended`; else `CANCELLED` |
| Condition 2, the checks by eye, a person, nobody else | Met by the sheet: 3.1 and 3.5 |
| 2, the sheet alone | Met. Hosts, commands, last lines, end state and crash of f3 are there |
| 3, a tap must have the PID first | Met: the watch does not begin, and the guest is not asked to end |
| 4, `go test` as a normal user | Met: skips without root |
| 5, `Locked` hfs-test1 | Met: down only for a lock of this host, without a vmm context and without a process |
| 6, `right` without its test | Met |
| 7, checks without a test | Tests were added; I did not repeat the mutants |
| 8, the two races | Met: signals go out as uid 8750, and `end-stop` stops hfs-test0 alone |

## Can something new leave Rocky down, or start a guest beside it?

**I found nothing.**

- `Locked` counts as down only for the decision not to stop hfs-test1. Every start of Rocky still
  asks `fence-host.sh`, which looks again. A lock of another host, a guest that is just
  starting, an empty answer and a failed call are not down.
- A cut `stop-lab` or `start-lab` in its new form still bars Rocky's start.
- If f3 comes back with Rocky while the driver lives, neither hfs-test0 nor hfs-test1 starts.
- If the answer about etcd cannot be written, or the daemon's pid file is lost, the window is
  cancelled before Rocky's stop.
- `fence-host.sh`: the shared scripts have the SHA-256 of those that passed on f3 today
  (`20261223-fence-r2/plan.sha256sums`), except `fence-owed.sh`. The larger of RSS and largest
  object counts, so nothing counts twice; r2's projection was 0.18e9 bytes too low, the safe side.
- hfs-test1's own rule has room: after Rocky's stop f3 had 14.2e9 bytes in free pages. Less
  2 GiB for hfs-test0 that is far above the 6 GiB that it wants.

## Does `owed` name every run?

**Yes**, tried with today's real evidence and all three drivers, which answer alike. As it is,
nothing is owed. `r2` without `finish passed`, with a state older than its journal, `r1` without a
state, one owing run of each kind, and a fence run whose checkout is gone: each is named, with
the command of its own driver where the folder is there. A checkout without this branch still
says `OWES FINISH ?` to a guest-vm line; that ends with the merge.

## The product

`guestVMReleased` is `false`. Against main the branch changes no Go file but tests, so the default
path is unchanged. New for an operator is only the alert `HomelabFSCSIGuestRefused`; its series
exists only with `guest_vm`.

## Checks and gaps

My 12 tests, a whole window with the witness of round 1, the Go rehearsal, `TestWatch*`, the
alert tests, `go vet` for FreeBSD of both packages, and the size check of the docs: ok.
Not checked: anything on f3, the full suite, the Go code that main brought, and the author's
other runs. That `kill` as uid 8750 reaches the canary is seen first before Rocky's stop.

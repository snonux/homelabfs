BLOCKED

# Independent review of vc5-zc5-lock, round 1

Subject: `vc5-zc5-lock` 099173de against `origin/main` 2cebb90d, reviewed on the
merged state. Two findings block, F1 and F2: both are regressions against main,
and both touch "Rocky left down". F2's fix is one token. F3 to F8 are conditions
(settle them, or record why not); F9 and F10 are minor.

Tests: branch `vc5-zc5-review-tests` (the merge plus two test files, no tool
changed). Each finding is one red test there; the guards are green:

    python3 -B -m unittest discover -s tools/lab -p test_vc5_zc5_review.py -k test_f1_ -v
    go test ./internal/powercut -run TestReview -v

Run as root on fake hosts only (bash 5.2, dash as /bin/sh). Result: 7 guards
green, 10 red (F1 to F8 and F10; F6 has two). In Go 1 green, 1 red (F9). No lab
host was contacted. Not run: the full Go suite, and the author's own tests.

## The merge

Clean (ort); only `test_guestgate_runner.py` was changed on both sides. One
meaning changes: main raised the ready time of a power-cut round (recorder 15
min, driver 1200 s), so F2 bars `finish` for longer than it would have on the
branch's own base.

## Findings

**F1, blocks. A killed NFS7 window with Rocky down reads as "nothing owed".**
SIGKILL of `nfs7-window.sh run --step W1b --apply` directly after Rocky's stop:
Rocky is `Stopped`, and `fence-window.sh owed` ends 0 with "none of the 3 runs
... owes a finish". With main's tools the same steps end 1, "NO RECORD of a
driver". The new NFS7 line counts as a record, but is read as kind `nothing`
(`fence-owed.sh` `lock_lines`), and the next `note_lock` drops it. The commit
message of 401b3585 says that a cut-off NFS7 window owes no finish in `owed`; it
does not say that the answer went from 1 to 0. Guest-gate-run.md's checklist
uses exactly this 0 as the go-ahead.
Reproduce: `test_f1_a_killed_nfs7_window_is_not_nothing_owed`.
Way out: an NFS7 or gate line without an end mark is named, with its `rollback`
or `cleanup`, and ends 1.

**F2, blocks. After a killed power-cut driver, `finish` is refused while the
recorder lives.** `power-cut-window.sh:312` starts the recorder with
`8>&- 9>&-`. The lock is no longer on fd 9 but on `LOCK_FD`, so the recorder and
its writer inherit it. SIGKILL in a round: Rocky is down, and
`finish --apply` is refused with "another driver holds". Measured with the fakes:
free after 78 s on the merged state, about 6 s with main's tools. In the lab the
bound is the recorder's own: 15 min ready plus 3 min hold. The advice in the
refusal ("follow the log to its end") does not help: `driver.log` gets no more
lines. With `{LOCK_FD}>&-` in place of `9>&-`, in a scratch copy: free after 10 s,
finish PASS.
Reproduce: `test_f2_finish_after_a_kill_in_a_round`.

**F3, condition. The step gate is read before the lock.** `nfs7-window.sh` `main`
runs `step_gate`, then `window_lock`. W1b passes its gate, a `rollback --apply`
runs to RESULT PASS, then W1b gets the lock, stops and starts Rocky and ends
RESULT PASS W1b. Main has no lock at all, so this is not a regression, but it is
the case the lock is for. `fence-window.sh` takes the lock first.
Reproduce: `test_f3_the_step_gate_is_read_under_the_lock`.

**F4, condition. NFS7 windows and the guest gate do not name a debt.** Beside a
fence run that owes its finish, `run --step W1b --apply` stops and starts Rocky,
ends 0 and says nothing about the debt. `guestgate.sh` calls `owing` nowhere
either (by reading). Only fence and power-cut drivers name it and refuse. The
debt itself stays in the lock.
Reproduce: `test_f4_an_nfs7_window_names_a_fence_debt`.

**F5, condition. A relative `--evidence` damages the lock.** `nfs7-window.sh`
accepts one (docs/lab/results/20261218-nfs7-r4/README.md:78 used one) and writes
`log e/journal`. `LOCK_LINE` wants an absolute path, so `owed` says "OWES FINISH ?
(... empty or damaged)" and fence windows are barred until the `mv` of sheet 5.1.
Reproduce: `test_f5_a_relative_evidence_does_not_damage_the_lock`.

**F6, condition. With a read-only home nothing can undo.** `take_lock` opens the
lock for writing and dies if it cannot. Fence `finish --apply`: "REFUSED cannot
open", Rocky stays down (the same on main). NFS7 `rollback --apply`: REFUSED,
while main's tools pass it, so that half is a regression. The header of
`fence-owed.sh` and NFS7-window-plan.md promise the opposite: a step that only
undoes "is never refused because the file cannot be written".
Reproduce: `test_f6_finish_with_a_read_only_home`,
`test_f6_a_rollback_with_a_read_only_home`. A read-only open is enough for flock.

**F7, condition. A really full evidence disk is not named.** The new line
"f3.txt cannot be written (a full disk?)" comes only when that one file fails
(the author's test links it to /dev/full). On a full tmpfs `stop_guest` fails
first: "f3 gives no answer about the guests", "a guest is not proven down ... Tell
Paul", "Rocky on f3 now: unwritable". This is the wrong cause that zc5 set out to
remove. Rocky stays down; with space again, finish passes.
Reproduce: `test_f7_a_really_full_evidence_disk_is_named`.

**F8, condition; as on main. NFS7 stops Rocky without its note, and the rollback
then passes with Rocky down.** `rocky_stop` (`nfs7-window.sh:1369`) ignores a
failed `journal "intent rocky-stopped"`. The disk fills after the checks: Rocky is
stopped, the journal has no line, the step ends "RESULT STOP PINNED W1b" (wrong
cause). With space again `rollback --apply` ends RESULT PASS and Rocky is still
`Stopped`. After this change `owed` ends 0 on top of it (F1). `fence-window.sh`
cancels the stop in the same case, which is right.
It does not block because main does the same, but it is one of the two outcomes
this change is meant to prevent, so I would settle it together with F1.
Reproduce: `test_f8_no_stop_of_rocky_without_its_note`.

**F9, minor. The kill rehearsal still fails on a torn tail in a start job.**
`killChain` now accepts a torn tail in the results, but not where the next
round's start job meets it first: `m.Error != ""` fails there although `m.Torn` is
set and `JudgeCuts` counts it. So the flake is only half gone. It fails closed.
Reproduce: `TestReviewStartOfATornVolume`.

**F10, minor. SIGKILL between the copy and the cut of the lock leaves a lasting
alarm.** The rest of the longer old text stays behind the new one, is read as
damage and is carried on by every `note_lock`, also after a finish that passed:
"OWES FINISH ?". Fails closed, the way out is in sheet 5.1, and the moment is short.
Reproduce: `test_f10_a_kill_between_copy_and_cut_leaves_no_lasting_alarm`.

**Text, minor.** Guest-gate-run.md:40 still says that fence and power-cut windows
"have other locks"; since vc5 they share the gate's.

## The eight attacks

1. **Two at once: holds.** All 15 pairs of NFS7 step, NFS7 rollback, gate, fence
   and power cut, released in the same moment from two checkouts, with the lock
   missing, empty, `no run yet`, in main's format and of a killed NFS7 driver:
   always one in, the other refused, and the next one gets in (`Together`). The
   test calls each driver's own lock functions, not whole windows. By reading: a
   gate planned before the merge runs its own `reviewed/` copy, which does not
   know the common lock, so merge only with no gate plan open. Old NFS7 plans are
   refused, their rollback too, because `fence-owed.sh` is not in them.
2. **SIGKILL at each step.** Fence at 12 commands from the note of the lock to
   `note_lock end`, power cut at 4: the debt is named from the note on, and the
   printed command, copied as it is, brought Rocky up (`Killed` keeps four). A kill
   of the main process during finish does not stop finish: its subshell goes on,
   holds the lock and ends. Not so: F1, F2, F4, F10.
3. **Full and read-only disks.** Home full: no fence window opens and no VM call
   is made; `finish` starts Rocky, says that the lock was not written and keeps the
   lock's content. With no lock file and a full home, finish starts Rocky but leaves
   an empty lock, so `owed` alarms. Evidence disk full: finish cannot start Rocky,
   on purpose (sheet 5.1), but names the wrong cause (F7). A fence window whose disk
   fills after the stop ends STOP and `owed` names it. Not so: F5, F6, F8.
4. **Overrides in power-cut-window.sh: fit**, by reading, in names, arguments and
   return codes: `say`, `check_step`, `fence_close`, `fence_facts`, `host`,
   `fence_window` and the plain redefinitions. No new function name collides. The
   one thing that no longer fits is the closed descriptor (F2).
5. **Pin check: right for the question asked.** On a real /proc it says PINNED for
   a thread's own namespace, for one that went on to a second thread, and for one
   whose main thread ended; 8 runs beside threads that come and go gave no false
   alarm (`Pins`). A missing `task` is safe on Linux: the kernel shows it as long as
   the process exists, so it is missing only once the process is gone. Unlistable
   is unreadable: right. Two limits, both older than this change: NOT PINNED for a
   namespace that only an open descriptor holds, and for a process alone in its
   namespace whose main thread is in a chroot while another thread is not.
6. **keeps(): no acknowledged record can be missing.** It wants `At >= Logged`,
   torn or not, and `Logged` comes from the recorder's log. But a tail that we tore
   and not the kill is accepted and only logged (shown by
   `TestReviewTailThatTheKillDidNotTear`, which appends half a frame after the
   kill). JudgeCuts treats it the same, so this is the rule, not a slip; the
   rehearsal no longer finds a writer that leaves half a frame by its own fault.
7. **nfs7-unrecorded.txt: a renumbering only.** 538 rows before and after, the
   same order, equal once the hashes are taken out. 362 rows change: the hash of
   `nfs7-serve.sh` (334) and of `nfs7-rocky.sh` (28); both match the files.
   `test_every_command_is_recorded` is green on the merged state.
8. **Removed tests and assertions**
   | Removed | Held now by |
   |---|---|
   | `Pins` as a subclass of `RockyRealProc` (its tests with the pins file) | the same tests in `test_nfs7_tools.RockyRealProc`, on the one script |
   | `Pins.test_a_mount_that_only_one_thread_of_a_live_process_holds` | moved to `RockyRealProc` unchanged |
   | `PinsFake.test_only_a_thread_with_another_namespace_is_read`, `test_a_namespace_that_cannot_be_compared_is_read` | moved to `RockyThreads` unchanged |
   | `PinsFake.test_the_threads_of_a_live_process_cannot_be_read` | moved, promise changed: a missing `task` was status 2 and is now 0; a `task` that is no folder is 2. Safe, see 5 |
   | `killChain`: every outcome is OK | `killResult`: OK, or torn with every acknowledgement; see 6 |
   | the exact artifact set of the NFS7 plan | the same, plus `fence-owed.sh` |

   Nothing else was removed.

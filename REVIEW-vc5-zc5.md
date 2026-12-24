PASS with conditions (round 4, at 14a18967; rounds 1 to 3: BLOCKED)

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

## Round 2

**BLOCKED.** Subject: d63bcdb4 only. F2 to F10 are cured, F1 is not cured at its
cause (G1), and one printed way out is refused while Rocky is down (G3). G2, G4,
G5 and G6 are conditions. All are in the new "owes nothing" end mark and the new
printed commands; the lock itself is right.

Tests: `vc5-zc5-review-tests`, now on top of d63bcdb4, no tool changed. Every
`test_f*` and guard is green, every `test_g*` is red until settled:

    python3 -B -m unittest discover -s tools/lab -p test_vc5_zc5_review.py -k test_g1_ -v
    go test ./internal/powercut -run TestReview -v

Run as root on fake hosts only; no lab host was contacted. Not run: the full Go
suite, and the author's tests except `test_a_dead_driver_leaves_no_lock`,
`TestNeverStood` and `TestKillResult` (green).

### Findings

**G1, blocks (F1 again). W4 and W5 write "owes nothing" while Rocky is down.** W2
stops Rocky and W5b starts it. `run_step` leaves out the end mark only for W2 and
W3, but W4 and W5 pass in between, so in the ordinary order `owed` ends 0 with
Rocky `Stopped`: from W4's end until W5b begins. A second way: W1b is killed after
the stop (`owed` 1, right), then W1a of the same run is repeated and passes:
Rocky is `Stopped`, `owed` 0. In both cases the lock no longer bars another run.
Reproduce: `test_g1_no_end_of_the_line_while_rocky_is_down`,
`test_g1_an_earlier_step_again_does_not_settle_a_kill`.
Way out: decide by the journal (a `rocky-stopped` without a later
`rocky-started`), not by the step's name.

**G3, blocks. A killed `undo-w3` names a way out that is refused, with Rocky
down.** SIGKILL after its stop of Rocky: `owed` prints `nfs7-window.sh rollback
--run R ...`. That ends "REFUSED rollback: ... is undo-w3's run" (B7), and Rocky
stays down. `undo-w3 --run R --from FROM --apply` again brings Rocky up and settles
the line, but nothing names it.
Reproduce: `test_g3_the_way_out_of_a_killed_undo_w3_brings_rocky_up`.

**G2, condition. After W5b the named rollback never settles the debt.** W6 is
killed; Rocky runs with its second NIC, so `rollback --apply` undoes what it can and
ends "STOP rollback rc 1", each time (plan section 9: by design). The line stays, and
every other window and gate is refused. Only `cleanup --apply` (W9) settles it, and
nothing says so. Fails closed, Rocky is up; but it is not a way out.
Reproduce: `test_g2_the_way_out_of_a_window_killed_after_w5b_settles_it`.

**G4, condition. A step that is refused leaves a debt.** The line is written
before `step_gate` (the cure of F3), and a refusal does not end it. A step typed too
early, `--step W10`, or any step on a finished run turns "owes nothing" into `OWES
ROLLBACK`; a gate's `run` before `prepare` into `OWES CLEANUP`. All other runs are
then barred, and the printed way out would undo a healthy window. On a finished run
it also runs into G2: rollback ends 1 and still owes; W9 again settles it.
Reproduce: `test_g4_a_refused_step_leaves_no_debt`,
`test_g4_a_refused_gate_leaves_no_debt`.
Way out: read the gate after `take_lock`, but before `note_lock`.

**G5, condition; older than this commit. A rollback starts a Rocky that its run had
already brought back.** `rollback_all` asks only whether the journal has a
`rocky-stopped`, not whether a `rocky-started` came after it. After a passed W1b,
with Rocky then stopped by somebody else, it calls `start-rocky`. The admission
(guests stopped, memory) still guards it. It matters more now, because G4 prints
this command for runs that owe nothing. The new sentence in the code, "never a start
of a stop that is not ours", is not kept here.
Reproduce: `test_g5_a_rollback_does_not_start_a_rocky_that_its_run_brought_back`.

**G6, condition. The gate prints a command that cannot start Rocky.** The gate runs
from `EVIDENCE/reviewed`, so for an NFS7 debt it prints `cd EVIDENCE/reviewed &&
tools/lab/nfs7-window.sh rollback ...`. That copy has no `vms.sh`, which
`plan_ok` hashes and `rocky_start` calls. By reading, the same holds for a fence run
in a folder of its own (`fence-window.sh` is not in the copy). `fence-window.sh
owed` in the checkout prints the right path.
Reproduce: `test_g6_the_gate_names_a_way_out_that_can_start_rocky`.

**Minor.** `state_undone` runs before the pin check: a rollback that ends PINNED and
undid nothing still marks the steps "rolled back" in `state.json`. Rollback and W9
still run after it.

### The five questions

1. **F1 to F8 at their cause?** F1: no, see G1; the killed step itself is named now.
   F2: yes, for every child that can outlive its driver. F3: yes, but G4. F4: yes, but
   G6. F5, F6, F7, F8: yes. F9 and F10: yes.
2. **The two red tests: the author is right**, and I corrected both. An empty lock or
   a killed window must bar a step that opens something. `Together` now wants, for
   all 15 pairs and every lock file: never two in; each one that is not in says why;
   none in at all only where a debt is named; a rollback still gets in then; and
   once the debt is settled exactly one gets in. `TestReviewStartOfATornVolume` calls
   `neverStood` in place of its copy of the old condition.
3. **A lock as main writes it.** Main writes no NFS7 or gate lines, only fence,
   power-cut and guest-vm ones. If the run's folder is there and says `finish
   passed`, nothing is owed and the first window opens
   (`test_a_finished_run_in_the_form_of_main_owes_nothing`). The runs recorded in this
   repository owe nothing. If the folder is gone, or the lock is empty, the first
   window is refused; new is that NFS7 windows and gates are too. The way out is sheet
   5.1 ("Never found": look, then `mv`): right and safe, but the message does not
   name the sheet.
   **An old finished run's rollback, copied as printed**, does call f3 and Rocky:
   pin-check, `nfs7-serve.sh stop` per volume, `ns-down`, then the rollbacks of
   `nfs7-rocky.sh` and `nfs7-jail.sh`. By reading, these act only on what the run's
   own journal on that host made, so another run's jail, table or connection is refused
   or left. The exception is Rocky's start (G5): with Rocky stopped by another, the
   fake got `start-rocky`. If the tools changed since the run's plan, the command is
   refused before any call. Cleanup never starts or stops Rocky (by reading).
4. **HOME per test hides nothing that was tested before.** Inside one test all drivers
   still share it, and `Together` runs every pair on one. What was missing is one run's
   debt against another run's window with the real steps; it is right, and now a guard:
   `test_a_killed_window_bars_another_run_and_its_way_out_works`.
5. **The read-only fallback: no, never two.** flock holds the inode, however it was
   opened. Shown on a home mounted read-only, for each pair of rollback and finish,
   three times, and for one that opened read-only against one that came after the
   remount (`test_a_read_only_home`). Drivers that open a window do not get in there.
   On NFS an exclusive lock on a read-only descriptor should fail, which refuses (not
   tested).

## Round 3

**BLOCKED.** Subject: 5c908b88 and c715ae20. G1 to G6 and the minor one are cured,
G3 except for one kill point (H3). Two findings block: a journal line that was cut
is a debt no command settles, and it can hide the stop of Rocky (H1); an `undo-w3`
killed around its net rollback leaves Rocky down with a way out that is refused (H3).
H2, H4, H5, H6 and H7 are conditions. The idea is right: the journal decides, in one
function. What is missing is an end for every debt it can name.

Tests: `vc5-zc5-review-tests`, on top of c715ae20, no tool changed. Every `test_f*`,
`test_g*` and guard is green, every `test_h*` is red until settled:

    python3 -B -m unittest discover -s tools/lab -p test_vc5_zc5_review.py -k test_h1_ -v

Run as root on fake hosts only; no lab host was contacted. Not run: the full Go
suite, and the author's own tests except `TestNeverStood` and `TestKillResult`.

### Findings

**H1, blocks. A cut journal line is a debt for ever, and can hide Rocky's stop.** A
full disk takes the first bytes of a line (`2026-12-2`), then there is space again;
the next line is written behind it, so both are lost.
(a) `journal_debt` never forgets an unread line. The printed `rollback --apply` ends
"RESULT PASS rollback" and `owed` still names the run; W9 passes too, with the same
result. No action settles it, and every other window and gate is refused. Only editing
the journal or moving the lock away helps, and nothing says so.
(b) If the line behind the cut one is `intent rocky-stopped`, the write succeeds, so
Rocky is stopped. The debt is named, but the printed rollback says "Rocky is stopped
by somebody else" and leaves it down, each time.
Reproduce: `test_h1_a_line_that_was_cut_is_a_debt_that_its_way_out_ends`,
`test_h1_a_cut_line_does_not_hide_the_stop_of_rocky`.
Way out: `journal` ends an unfinished last line before it writes; a passed rollback, W9
or cleanup also settles the unread lines before it.

**H3, blocks (rest of G3). `undo-w3` killed between `intent undo-net` and its
result.** Rocky is down and W3 may be rolled back on f3 already. The printed `undo-w3`
runs `nfs7-net.sh undo-check`, which refuses once its journal on f3 holds a rollback
(`test_nfs7_r6undo.py` checks that refusal on the real tool). It says "finish by hand"
and Rocky stays down. After the work by hand the check still refuses, so by reading
nothing settles this debt either. The author's sweep passes this point because its fake
f3 always passes `undo-check`; mine gives the real refusal.
Reproduce: `test_h3_undo_w3_killed_before_the_result_of_its_rollback`.
Way out: with an `intent undo-net` in the journal and Rocky stopped, repeat the net
rollback (it is made to be repeated) instead of the check.

**H2, condition. After W3, Rocky brought back by somebody else (by hand, or f3's own
start).** The journal still says "stopped", so `owed` names the rollback. With Rocky
running with its NIC that ends 1 each time, and the debt stays. W9 typed by hand
settles it at once, but is not named. Fails closed, Rocky is up.
Reproduce: `test_h2_rocky_brought_back_by_somebody_else_after_w3`.
Way out: the rollback notes `rocky-seen-running`, as W9 does; then W9 is named.

**H4, condition. `undo-w3` starts a Rocky that somebody else stopped.** Killed before
it stopped anything; then somebody else stops Rocky. The printed `undo-w3` skips its
own stop, rolls W3 back and calls `start-rocky`. G5's rule is not applied here.
Reproduce: `test_h4_undo_w3_does_not_start_a_rocky_that_somebody_else_stopped`.

**H5, condition; older than these commits. The same run name in a second folder hides
the first one's debt.** `own_line` compares the run name or the folder. Run R is killed
with Rocky down; a second plan of R with another `--evidence`, then its `rollback`:
R's line is replaced, and `owed` ends 0 with Rocky `Stopped`. The plan forbids two
folders for one run, but no tool refuses it.
Reproduce: `test_h5_the_same_run_name_in_another_folder_does_not_hide_rocky`.
Way out: compare the folder only.

**H6, condition. A run that ended well may not go away any more.** The line says
"owes nothing"; then the evidence folder leaves the checkout (another branch). Now it
is `OWES ROLLBACK`, all windows are barred, and the printed rollback cannot run without
the folder; the line does not say to bring it back, as a fence run's does. The comment
of `note_lock` still promises "then its folder may go", and fence runs keep that.
"Missing is a debt" is right for a line without the end mark; the mark was written from
the journal, so with the folder gone it is the best there is.
Reproduce: `test_h6_a_run_that_ended_well_may_go_away`.

**H7, condition; as on main. Fence `finish` starts a Rocky that it had already brought
back.** `finish` starts Rocky, then fails on replication, so the run still owes.
Somebody else stops Rocky; the printed `finish` starts it again. `stop_asked` only asks
whether the journal ever had a stop: G5 in the fence driver.
Reproduce: `test_h7_finish_does_not_start_a_rocky_that_it_had_brought_back`.

### The four questions

1. **G1 to G6 and the minor one at their cause?** G1, G2, G4, G5, G6: yes. G3: yes
   for every kill point but H3's. Minor: yes, a PINNED rollback marks no step.
2. **The two red tests: the author is right.** W1a leaves a switch and a jail, so the
   run owes before the refused step; and the window that `undo-w3` undoes has a jail
   and a volume of its own. Corrected: `test_g4` wants the lock unchanged to the byte
   by a refused step, once with a debt and once with none. `test_g3` runs what is
   printed for the undo run, wants Rocky up and that run settled, then runs what is
   printed for the window and wants `owed` at 0. `Together` is unchanged and green.
3. **journal_debt attacked.**
   | Case | Result |
   |---|---|
   | line cut in the middle | H1 |
   | two runs | right: each named with its own command (`test_g3`); one name in two folders: H5 |
   | a step repeated | right: a result ends only its own cut, not Rocky's stop |
   | an intent without a result | right, except `undo-net` (H3) |
   | a power-cut or fence run | not read by this function; its `state` decides as before, and it still bars and is named |
   | main's old format | main writes no NFS7 or gate line; a finished fence run with its folder owes nothing |
   | a finished NFS7 run, folder there | r8, recorded in this repository: nothing. Folder gone: H6 |

   Run over the recorded journals, r3, r5 and gate r9 read as owing: they were undone in
   another run or by tools that did not write `undone`. No lock of main names them, so
   they bar nothing.
   **A debt that nobody can settle: yes**, H1 and H3. In H2 and H6 the named command
   does not settle it, but another one, or bringing the folder back, does.
4. **Rocky stopped by somebody else.** The printed rollback leaves it down when the
   journal shows this run's stop and start (G5). The printed `undo-w3` (H4) and `finish`
   (H7) start it. One case cannot be told apart from a journal: this run stopped Rocky,
   somebody else started it and stopped it again; the rollback then starts it. The
   rollback still undoes this run's own things on f3 in all cases.

## Round 4

**PASS with conditions**: J1 and J2 (one cure in one place) and J4 (one `sync`). No
round 5 is needed: their four red tests turning green, beside the author's own suite,
is enough.

Subject: `vc5-zc5-lock` 14a18967 against round 3. Tests: `vc5-zc5-review-tests`
03116542, on top of 14a18967, fake hosts only. My 36 tests of rounds 1 to 3 are all
green. The author's sweep was read, not run again.

**None of the findings is new in 14a18967.** The tests of J1 to J3 are red on c715ae20
too, and the journal had no `sync` there either: I missed them in the earlier rounds;
the simplification did not bring them.

### H1 to H7, and N8

| Finding | At 14a18967 |
|---|---|
| H1 cut journal line | met: the next line starts on its own, `close-line` ends the debt, and Rocky's stop stays visible |
| H2 Rocky brought back by somebody else | met; J1 is a hole in the same rule |
| H3 undo-w3 killed around its net rollback | met |
| H4 undo-w3 starts a Rocky that somebody else stopped | met for the case reported; one failure branch is left (J3, no condition) |
| H5 the same run name in another folder | met |
| H6 a settled run whose folder is gone | met |
| H7 finish starts Rocky a second time | met |
| N8 | not checked as such: my reports have no N8. The only one in the lab tools is "zc5, batch review 7 N8" (`test_fence_owed.py`), the sheet's row for a full disk; that row and its test are there. If another N8 is meant, I have not judged it |

**Removed parts.** None of them protected Rocky, a guest or evidence.
`rocky-seen-stopped` and W9's way to the rollback only chose the next command: a
start that nothing proves still leaves `rocky starting`, so the run stays named. The
rollback printed for a missing folder could not run without that folder.

### Findings

**J1 (condition). A stop of Rocky that is still on its way counts as "Rocky runs".**
`rollback_rocky` writes `rocky-seen-running`, and `rollback_all` then `undone`, as
soon as `vm list` does not say `Stopped`. After `intent rocky-stopped` without
`result rocky-stopped`, Rocky may still be shutting down. The rollback ends with
PASS, Rocky goes down, and `owed` says that nothing is owed. Two ways to it:

- Ctrl-C while W1b waits for the stop, then the printed rollback at once
  (`test_j1_a_stop_on_its_way_is_not_a_rocky_that_runs`);
- `vms.sh` gives up after its bounded wait; W1b's own rollback runs, with nobody
  hurrying (`test_j1_a_stop_that_took_longer_than_the_wait`).

How likely: Rocky must still answer ssh when the rollback checks the pin; otherwise
the run stays owed. In a normal shutdown sshd goes early, so this is a window of
seconds, or a guest that acts late on the ACPI request. It is a condition all the
same, because the end state is exactly the forbidden one: Rocky down, PASS, nothing
owed. `fence-window.sh` already handles this case (`stop_to_come`, `late_stop`).
Cure: do the same here. While the last stop has no `result rocky-stopped` and is
younger than the bounded wait plus a margin, wait, or end 1 and keep the debt.

**J2 (condition, same place). A `vm list` without Rocky counts as "Rocky runs".**
`f3_snapshot` runs its commands without `set -e`, so a failed `vm list` leaves an
empty section and rc 0, and `vm_state_of` gives an empty string, which is not
`Stopped`. If that happens in the rollback's own snapshot while Rocky is stopped by
this run, the rollback writes `rocky-seen-running` and `undone`: Rocky down, nothing
owed (`test_j2_a_vm_list_without_rocky_is_not_a_rocky_that_runs`). `undo_w3_start`
and `w9_rocky` make the same comparison (read, not tested). Cure: only a state that
is there and is not `Stopped` proves that Rocky runs; an empty one ends 1 and changes
nothing.

**J3 (no condition). undo-w3 can still start a Rocky that somebody else stopped.**
If it finds Rocky stopped and `nfs7-net.sh rollback` then fails, `undo_w3_net` calls
`rocky_up` without asking whose stop it was
(`test_j3_a_failed_undo_does_not_start_a_rocky_that_somebody_else_stopped`). It holds
the lock, and `vms.sh` refuses while a guest runs, so nothing is in danger; but "no
tool starts a Rocky that somebody else stopped" is not true there. `undo_w3_start`
in place of `rocky_up` is enough.

**J4 (condition, small). After a power loss of the operator's machine, an undo-w3 that
stopped Rocky is not named.** `journal()` of the NFS7 window does not sync;
`fence-window.sh` and the lock's own note do. undo-w3 is a run of its own, so within
the first seconds nothing of its journal is on the disk. If power goes then, the
folder has no journal, which counts as "did nothing", although the lock's line still
says `undo-w3 since ...`. `owed` names at most the old window, and nothing if that one
is not in the lock (`test_j4_a_power_loss_while_undo_w3_stops_rocky`; the test drops
what was not synced). W1b is safe: W1a's lines, long on the disk, keep the run named
(guard). Unlikely, but it ends in the forbidden state. Cure: sync the journal in
`journal()`, at least before `intent rocky-stopped` lets the stop go ahead, as the
fence window does.

### The five points

1. **close-line.** Yes, a person can close a line that was really `intent
   rocky-stopped`: the tool prints the line but does not look at Rocky. The step that
   asked for the stop is then itself without a result, so the run stays owed; its
   rollback starts nothing and says that a person decides
   (`test_a_closed_line_that_was_the_stop_of_rocky`, three forms of the damage). Only
   if that step also has its good result after the damaged line does `owed` fall
   silent (checked on `journal_debt` alone). Neither a full disk nor a power loss
   gives that: without its line the driver does not stop Rocky, and a power loss ends
   the driver, so the step gets no result. It needs damage to a line in the middle of
   the file, and a person who skips the sheet's look at Rocky. The sheet is enough.
   No condition. Of use: let close-line print Rocky's state.
   A NUL tail without a line end needs close-line twice; the second call is named.
2. **undo_w3_again.** Sound. The real `nfs7-net.sh rollback --apply`, run twice with
   Rocky stopped and once more with the switch still there, passes each time and
   leaves `rocky.conf` as W0 had it; beside a running Rocky it refuses and changes
   nothing (`NetRollbackTwice`). The dead driver's ssh call keeps the lock, so the two
   rollbacks do not overlap. If the first one *failed* and Rocky was started again,
   the next undo-w3 says "somebody started it", though the run did so itself: the
   debt stays named, a person looks once more.
3. **Two commands after a cut W5b start.** Right. The rollback with Rocky up and the
   NIC in place ends 1 and writes no `undone`; the run stays named between the two
   commands, and W9 ends it. By reading, and by the author's sweep; apart from J1 and
   J2 I found no state in between that says "nothing owed".
4. **A gate by its folder.** A window's folder that holds
   `reviewed/tools/lab/guestgate.sh` would be named with the gate's cleanup, which
   never starts Rocky (tried by hand). `guestgate.sh plan` refuses a folder that has
   a plan; `nfs7-window.sh plan` does not, so a person can make such a folder by
   giving a window a gate's `--evidence`. The run stays named, with "Rocky is stopped
   by this run", so nothing is silent. No condition.
5. **The changed tests.** Nothing that matters is checked less. `settle` allows two
   commands where it allowed one, never the same twice (point 3 needs that), and
   still checks at the end of every case that Rocky is up. The sweep still takes every step and every kill
   point, and fails if a part is skipped. undo-w3 is swept only with an f3 that
   refuses undo-check after the rollback: the stricter of the two. The watchdog of
   30 s concerns load, not a check. What no sweep can see is J1: its kills come at
   journal lines, and its fake Rocky stops at once.

No VM start beside a window that holds the lock was found: each start by a tool is
under it. `vms.sh --approved-action start-rocky`, which the tools name for a person,
takes no lock, as before; the sheet leaves that decision to the person.

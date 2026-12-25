# REVIEW tk5, second look: prepare, cleanup and kept

> **Summary (not normative; the text below decides).** What: an independent review of
> `canary-window.sh` and `canary-steps.sh` at `29760521`, and at its end the third look at the cures, `efdbb22a`
> (conditions E1 to E7), and the fourth, `dd22ca71` (F1 to F3; what a first `prepare --apply` could harm or leave). When: before the merge, before the runs of D5, before the first `prepare --apply`, and when
> the watcher (CN7) is written. Sections: verdict with conditions; findings; what held; the attacks asked for, one by
> one; what to run on the hosts first; checks; not checked; the third look (verdict, findings, the points asked, D5
> call by call, what is due before `prepare --apply`, checks);
> the fourth look (verdict, what could harm or stay, the points asked, checks).

Report only, no code of the branch was changed. My tests are `tools/lab/test_tk5_review_2.py` on
`tk5-review-2-tests`. Class `Holds` is green. Class `Asked` is **red at `29760521` on purpose**: each test
holds one thing asked for here. Nothing of mine ran on a host.

## Verdict

**PASS with conditions.** It may be merged: nothing runs by itself, and `prepare` refuses today, since B4 to B6 are unset.
**No `prepare --apply` on the hosts before D1 to D4.**

I found no way in which it removes or changes a production dataset, a snapshot, a VM, `pf.conf`, zrepl's configuration or
`rocky.conf`. Its faults are of two other kinds: after a cut at the wrong moment `cleanup` stops for good, and the
cleanup of a **closed** run can take the jail of a later one.

| # | Condition | Due |
|---|---|---|
| D1 | A run whose journal ends in `undone` is closed: `cleanup --apply` refuses before any call (1) | Before the first `prepare --apply` |
| D2 | `cleanup` gets past a staging that was cut (2) and a `create` that was cut (3) | Before the first `prepare --apply` |
| D3 | "Does a call still run" sees staging and removal too (4) | Before the first `prepare --apply` |
| D4 | The state comparison leaves out what comes and goes: every transient unit, not only `session-N.scope` (5) | Before the first `prepare --apply` |
| D5 | The read-only runs of the section below, in that order, answers kept | Before the first `prepare --apply` |
| D6 | A STOP that no second `cleanup` can pass has a written way for a person (6) | Before the first `prepare --apply` |
| D7 | `cleanup` stops a daemon whose watcher is gone (7) | With CN7, before any `start` |
| D8 | The small ones: 8 to 12 | With the next change of the file, at the latest with CN7 |

C1 to C7 of the first review: its tests are in the branch and are green there. One test was changed, by one line: the played
answer got the new sections of f3's read. That is right.

## Findings

1. **High: the cleanup of a closed run goes on, and can take another run's jail.** `cleanup` asks only whether the journal has
   lines, not whether it ends in `undone`. The jail's name is the same for every run and every window, and `nfs7-jail.sh rollback` takes
   a jail as its own if its journal *ever* had `intent jail-apply`, also after its `jail-rollback`. A canary closed with
   `kept` leaves this journal on f3.
   - *Reproduce, the driver:* `Asked.test_a_closed_run_s_cleanup_takes_the_next_run_s_jail`. *The real tool, on
     recorders:* `Asked.test_the_real_jail_tool_takes_the_next_run_s_jail`: it runs `jail -R hfsnfs7`.
   - *What limits it:* a mount on Rocky ends it as `PINNED`; a process in the jail makes the tool refuse; and Rocky's real
     `rollback` refuses a table that is another run's, before the jail's turn (the played one does not). So the other
     run must have its jail, and neither table nor daemon: a window between its steps, or a `prepare` that ended at `net`.
   - It also writes `intent` after `undone`: if it then stops, the closed run owes again, and the lab is blocked.
   - *Fix:* refuse in `canary_cleanup` when `undone` is the last line; the author's own test calls it a second time after its end
     and must then expect the refusal. Second barrier, a task of its own: `owned` in the jail tool counts an intent only until its rollback.
2. **High for its use: a staging that was cut makes `cleanup` stop for good.** `cat >homelabfs` on f3 sees the end of its input when the
   line is lost, and leaves **a part of the file, with status 0**. The driver says `NOT KNOWN`, rightly. Then `cleanup` finds a
   file with another hash and says STOP, each time. `kept` refuses too. The program is by far the longest transfer
   (Wi-Fi, limit of 180 s), so this is the likeliest cut of all. The author's tests let a lost call have no effect or its whole effect.
   - *Reproduce:* `Asked.test_a_program_that_was_staged_in_part`, `Asked.test_a_client_tool_that_was_staged_in_part`.
   - *Fix:* send to `NAME.part` and rename it on the host only when its hash is right. `cleanup` may then remove a
     `.part` by its exact name after its hash was read and written into the journal. Not by leaving the hash check out.
3. **High for its use: a `create` that was cut inside the dataset tool.** Three moments, all on real paths: a reboot of f3, or a `zfs`
   call over 60 s.
   - After `zfs create`, before `made dataset`: `destroy` refuses, "only create goes on without one". But `cleanup` never
     calls `create`. STOP for good. *Reproduce:* `Asked.test_a_create_killed_before_it_noted_the_dataset`.
   - After it, before `chmod 0700`: `destroy` refuses the mode. *Reproduce:* `Asked.test_a_create_killed_before_its_chmod`.
   - After the parent's `create`, before `made parent`: `cleanup` finds no dataset, takes the parent for another's, and **removes the
     journal with the mark**. The parent stays, and no tool may destroy it any more. *Reproduce:*
     `Asked.test_a_create_killed_before_it_noted_the_parent`.
   - *Fix:* if the dataset tool's journal has `intent create` and no `result create`, `cleanup` first calls
     `create --apply` once more, which the tool is made for, then goes on. If that refuses, the keep directory stays.
4. **Medium: a staging or a removal that still runs is not seen.** The look in `ps` wants `--run RUN`. The staging is
   `sh -c "umask 077; mkdir -p .../bin && cat >..."`, and the texts of the driver itself run as a bare `sh -s`. `cleanup`
   goes on beside them. *Reproduce:* `Asked.test_calls_that_ps_shows_without_run`. *Fix:* also look for `hfs-nfs7-RUN`; and give
   the driver's own texts the arguments `-- text NAME --run RUN`, which `sh -s` takes and nobody reads.
5. **Medium: the state comparison.** Measured on the hosts by you: f3 gives the same 150 lines twice; on Rocky one of 343
   differs each time, the reader's own `session-N.scope`. So every `cleanup` would end in `differs`. By the same way,
   `systemctl list-unit-files` lists **every transient unit**, and Rocky runs a cluster: a pod's `cri-containerd-*.scope` and a
   `run-*.scope` or `run-*.timer` come and go in 24 hours, which two reads 60 s apart do not show. *Fix:* leave out all lines
   whose state is `transient` (and `generated`), and compare the canary's own unit by its name. On f3, compare listeners
   without unconnected UDP sockets, which get a new port at each restart of a service.
   - *Does it stop safely, and can a person get on?* **Yes, both.** All of the run is gone by then, `differs` is written, nothing is forced.
     `cleanup` again passes if the difference has gone, else `kept` closes the run and writes the difference into `KEPT.md`.
   - But a person who has to type `kept` after each good run learns to type it. So D4 is not cosmetic.
6. **Medium: "The one command" is not always one that helps.** After a snapshot by zrepl, an `epair` whose name was not noted, or a file
   that somebody put there, each `cleanup` ends in the same STOP and names itself. A person can get on: `Holds` shows it for a snapshot, which
   is destroyed by hand by its full name. The text should have a list: which STOP, who looks, what may be typed.
   `kept` is closed for these cases, and that is right.
7. **Medium, not reachable today: a daemon left without its watcher.** Its dead-man runs as `nfs7-serve.sh deadman --run RUN`
   and ends only after the daemon was stopped. `cleanup` sees it, says "wait for its end" and never comes to `stop`. The step
   that will start the daemon is unknown to `cleanup` too. So the branch "volume was served" works in the tests, but with
   a real daemon nothing gets there. *Reproduce:* `Asked.test_a_daemon_without_its_watcher`. *Fix:* not count
   `deadman`, after `pin-check`, and call `stop` first.
   What is good: no `start` is in `prepare`, and the dead-man itself fails the volume after 120 s.
8. **Low: a name with a blank passes `only`.** `for n in $(ls -A)` splits it: `bin serve.journal` counts as two names of the list. The
   foreign file is safe, since `destroy` refuses a dataset that is not empty. But the text promises that nothing is removed then, and the run's
   files are gone. *Reproduce:* `Asked.test_a_blank_in_a_name_is_seen_before_anything_goes`. *Fix:* `ls -A | while IFS= read -r n`.
9. **Low: `remove` takes `..` and an absolute path.** No caller gives one. *Reproduce:*
   `Asked.test_a_path_out_of_var_tmp_is_an_unsafe_line`. *Fix:* the line must begin with `hfs-nfs7-$RUN` or `hfs-nfs7-keep/$RUN`,
   followed by `/` or its end, without `..`.
10. **Low: the hash in `closed-kept` is never compared.** With any hash and no `KEPT.md` B13 passes over the directories.
    *Reproduce:* `Asked.test_a_closed_kept_line_with_another_kept_md`.
11. **Low: a journal that is gone means "nothing to undo", status 0, "owes nothing"**, although `before/` and `prepare/` are there.
    *Reproduce:* `Asked.test_a_journal_that_is_gone`. *Fix:* with one of these folders: STOP.
12. **Low: the text and a comment say more than the code.** `undo_f3_files` says that `verify` has shown the run directory to be
    the dataset's. No `verify` is called. The hashes and `destroy` protect it all the same, but the first review asked for it.
    Call it, or say it as it is.

## What held

- **Links.** A file or directory that is a link is a STOP. A link put in place of a file between check and removal: only the link goes.
  The one case left is a *directory* swapped in this moment for a link to one with the same file. It takes root on the
  host, since the run directory has mode 0700, and it could only cost a file with the very same bytes.
- **Lines.** Blanks, wildcards, `$`, `;`, a line end, an empty name: all "unsafe line". A directory in place of a listed file is a STOP.
- **Two operators at once.** The second `cleanup` or `prepare` is refused by the lock, also while the call of a killed first one still
  runs. The lock is one user's on one workstation; a second workstation is seen only by the traces on the hosts.
- **`volume-init` killed right after its `mkdir`:** cleaned.
- **`closed-kept` without `undone`, or cut in the word:** the run is still owed.
- **`tcsh`.** I gave every command line for f3 to `tcsh -c`. `doas` gets exactly the words that were meant.

## `zfs destroy` and rollback

There is one `zfs destroy` in all that is sent, without `-r`, `-R` or `-f`, and no `zfs rollback`. The tool takes two names, the
run's dataset and `zroot/hfs-canary`; I tried six others, among them `zroot`, a snapshot and another run's, and all are refused before any
call. Both need this run's mark, set locally, and the guid. A dataset with a snapshot or child is refused by the tool, and by ZFS itself without `-r`.
A clone needs a snapshot as its origin, so no origin can go. **It can name nothing that is not of this canary.**

## What to run on the hosts first

All read-only, in this order; keep each answer as test data. Stop at the first surprise.

1. `canary-window.sh check` for the planned run. It has no `--apply`.
2. The state texts of both hosts, twice, **a day apart**, and once during a normal hour of the cluster. After D4 there must be no difference.
3. The texts `calls`, `sums`, `volume` and `fetch` with the names of the planned run: nothing is there, so the answers are `absent` and an
   empty list. This shows `ps`, `sha256 -q` and `wc` on f3, and the last line through `tcsh`, `doas` and `sh`.
4. `canary-dataset.sh create` without `--apply`, after the line in zrepl's configuration and its restart.
5. `nfs7-jail.sh dry-run`, then `nfs7-rocky.sh prep-net` without `--apply`: names in use, the bridge, `nft -c`.
6. `canary-window.sh prepare` without `--apply` (it runs `check`), then `cleanup` without it: `NOT PINNED`, no call running.

Then the first changes, smallest first, not the whole of `prepare`: `canary-dataset.sh create --apply`, `verify`, `destroy --apply` for the
dataset and the parent, under a run name of its own. It is the one tool that never ran on f3, and it touches production's pool. Look at
`zfs list` and at the snapshot jobs before and after, with more than 10 min between. Its keep directory `/var/tmp/hfs-nfs7-keep/RUN` with
the journal stays: copy it, then remove these two by their names, else B13 refuses the canary. Only then `prepare --apply`, at once
followed by `cleanup --apply`, with no daemon. That is the whole first evening.

## Checks

| Check | Result |
|---|---|
| `Holds` (11) | Green |
| `Asked` (13) | Red, as intended |
| As the user `nobody`, on btrfs, temporary folders too: mine | The same: 11 green, 13 red |
| The same for `test_canary_steps`, `test_canary_window` and `test_tk5_review` | All green, 21, 61 and 18; none skipped, so also the two that root skips |
| `tools/quickset.py` on the tests branch | **PASS**, 157 s; it runs no Python tests. On this report's branch `doc_index.py` wants a line for the report, as before; I did not run the set there |

## Not checked

- Anything on f3 or Rocky. The three moments of finding 3 were made by taking lines out of the tool's journal, on the model of ZFS.
- `nfs7-serve.sh` and `prep-net` killed inside, on a host: by reading only.
- An `epair create` that was cut: by reading, the tool then guesses nothing and stops while any `epair` is on f3.

## Third look, `efdbb22a`

Looked at only: D1 to D4 and D6, the forged `closed-kept` line, finding 9, and the read-only actions of D5. My tests are
`tools/lab/test_tk5_review_3.py` on `tk5-review-3-tests`: `Holds` is green, `Asked` is **red at `efdbb22a` on purpose**.
No product code was changed, and nothing of mine ran on a host.

### Verdict of the third look

- **D5 may run now, in the order given**, with the two notes below on what its first and last step print today.
- **`prepare --apply` may follow after it, but not directly.** Still due: E1; the dataset tool alone, once;
  the values of B4 to B6; zrepl's line and restart (B11).
- **Not to be merged before E7:** the changed jail tool makes four existing tests red.
- D1, D2 and D4 are closed. D3 is closed for the cuts it was about, and opened E1 and E2. D6 is closed but for the rows of E1 and E6.

| # | Condition | Due |
|---|---|---|
| E1 | `cleanup` goes on to `destroy` when its `create` once more is refused or fails | Before the first `prepare --apply` |
| E2 | The look for running calls does not count the daemon itself | With CN7, before any `start` |
| E3 | `state` compares only with a folder that has both hosts' answers | With the next change |
| E4 | A `destroy` that was cut before its `rmdir` ends the next `cleanup` well | With the next change |
| E5 | The jail tool's rollback leaves an epair that a later run made | A task of its own |
| E7 | The four tests that hold the jail tool's text and calls are brought up to date | Before the merge |
| E6 | The texts of D5's table and of D6's table say what is below | With E1 |

### Findings of the third look

- **E1. Medium: `create` once more has become a new STOP that repeats, and it can leave something that was not there.**
  `undo_f3` returns when that `create` does not pass. `create` asks for more than `destroy` does: room in the pool, and that no
  job covers the dataset. Three cases, each with a cut `create` before it:
  - Nothing was made, and the pool has less room now: `create` refuses at every cleanup, with nothing to take back.
    *Reproduce:* `Asked.test_a_create_that_was_refused_room_after_it_was_cut`.
  - The dataset was made and noted, and `create`'s own `verify` fails for room or a job: `destroy`, which would take it, is never
    called. *Reproduce:* `Asked.test_a_dataset_that_create_may_not_confirm`. No kill is needed for this one: a `create`
    whose `verify` fails on f3 for one of the two also leaves no `result create rc=0`.
  - Nothing was made; `cleanup` makes the parent, then `zfs create` of the dataset fails: the parent now stays.
    *Reproduce:* `Asked.test_create_once_more_leaves_what_was_not_there`.
  - `kept` refuses here, and the table of ways out has no row for it. With the `canary-steps.sh` of `29760521` (only the session line
    of the comparison brought up to date) all three end clean, so this is new.
  - *Fix, tried on a copy, in two parts that belong together:*
    1. In `undo_f3`, a `create` that ended with the tool's own 1 or 2 does not return; the journal is fetched again, and `destroy` decides
       with its checks of mark, run and guid. Any other status stops as today.
    2. Before the keep directory goes, one read of `zfs list`: if `zroot/hfs-canary` or the run's dataset is there and was not before
       `prepare`, STOP, and the keep directory stays. Its journal is the only thing that can take them back.
  - My first try was part 1 alone, for every status but 4. It was wrong: with the tool killed after it made the parent and before it noted it, the keep
    directory went and nobody could take the parent any more. `Holds.test_a_create_cut_*` see that.
  - With both parts the three tests are green, and so are all my cut `create`s, the three of the second look, and the author's `Cleanup`, `Kept` and
    `test_a_kill_at_each_step_of_cleanup_twice_in_a_row`.
- **E2. Medium, not reachable before CN7: the new look in `ps` counts the running daemon as a call.** D3 added the run's
  directory to the pattern, and the daemon's own line is `/var/tmp/hfs-nfs7-RUN/bin/homelabfs nfs-serve --config ...`. `cleanup` then
  says "wait for its end" and never comes to its own `stop`; `kept` has the same look. Leaving out the dead-man (D7) has no effect
  beside it, and the text "that one line is in and tested" is true only of a `ps` with the dead-man alone.
  *Reproduce:* `Asked.test_a_running_daemon_is_no_call_of_the_run`. *Fix:* leave out `homelabfs nfs-serve --config` and the `nfs7-life` shell too.
- **E3. Low: `state` compares with the newest folder, also with one that was cut.** The next run then says `DIFFERS`, with `No such file` in
  its lines; the one after it is right again. *Reproduce:* `Asked.test_a_state_that_was_cut_is_no_earlier_answer`.
- **E4. Low, and older than this branch's cures: one STOP too many.** The dataset tool is killed between `zfs destroy` and `rmdir`. The next
  `cleanup` does the rest, but the tool's last line is then `+ rmdir ...`, so the step counts as 90. The cleanup after that passes.
  *Reproduce:* `Asked.test_a_destroy_that_was_cut_before_its_rmdir`.
- **E5. Low: the jail tool compares a path only if a jail is up.** If a later run's `apply` was cut after its epair was named and before its jail
  was made, the rollback of an older run destroys that epair. *Reproduce:* `Asked.test_an_epair_of_a_later_run`. A closed canary
  no longer comes here (D1), so it takes a rollback typed by hand. *Fix:* count `intent jail-apply` only until `result jail-rollback rc=0`.
- **E7. Medium for the merge: four tests that were green at `29760521` are red.** The new comparison in `nfs7-jail.sh` changes its text, its hash and
  the calls of `rollback` for a window's name too. All four are right to ask, and none shows a fault of the tool:
  - `test_canary_kind.OldNames.test_every_piece_is_as_on_main`: the calls of `rollback` in the record of old names (one `jls ... path` more);
  - `test_nfs7_chain.Chain.test_every_command_is_recorded_or_listed` and `test_no_listed_command_has_a_recording`: the tool's hash in
    `testdata/nfs7-unrecorded.txt`;
  - `test_rk5_review.OldPaths.test_the_code_differs_only_there`: the lines in which the tool may differ from the old one.
  - *Fix:* both lists made again by their own tools, and the new lines named in the test, with a reviewer's look at the difference: only this comparison.
- **E6. Texts.** Today `check` cannot end with `PASS check`, and `prepare` without `--apply` cannot end with status 3 (see D5). The table
  of ways out has no row for the dataset tool's "the journal's last line was cut".

### The points asked

| Point | Closed? | What I tried |
|---|---|---|
| D1, the closed run | **Yes** | After `cleanup` and after `kept`: `cleanup`, `cleanup --apply`, `kept` and `prepare` make no call, and the lock file is unchanged |
| D1, the jail tool | **Yes**, but E5 | See the next paragraph |
| D2, staging | **Yes** | Each of the three files ended after 0 bytes, 1, all but one, and all; then `cleanup` killed at its removal, then again: clean. A part that changed after its hash was noted: read and noted again, then removed |
| D3, `create` | For cuts **yes**; else E1 | The real tool killed before and after each of its three changing commands, then `cleanup`'s `create` or `destroy` killed the same way, 30 pairs: all end clean, some after one more `cleanup` (E4) |
| D3, the look in `ps` | **Yes** for staging and removal; E2 | |
| D4 | **Yes** | By reading, and the author's tests. The condition is written down: a transient unit of ours carries one of the three names |
| D6 | **Yes**, but E1 and E6 | Each row read against the tools: no `-r`, full names, never a directory. The `epair` row rightly asks for a look at the bridge and the jails first |
| `closed-kept` | **Yes** | Another hash, no `KEPT.md`, an empty one, a cut hash, a word behind it, a second and wrong line, capitals: B13 is not true. Who can write both files can still forge both; that is git's to show |
| Finding 9 | **Enough** | Every line of every removal in whole and in cut runs names the run's directory or its keep directory. All paths are built from the checked run name, none from a host's answer but the `.part` names, which the text itself was given. My stricter form would guard only a future caller |

**Can `create` once more touch another run's dataset? No.** With another mark on the run's own name it refuses, and nothing changes. With
another run's parent and dataset beside it, only this run's dataset goes. **Can it create something that stays?** After a cut, no: it carries the
mark, the run is owed, and the next `cleanup` goes on from there. After a *failure*, yes, until E1.

**Does `rollback` still take the jail of an older run? Yes, and that is right.** The tool as it was before made the jail, for a window's name and
for a canary's; the tool of today takes it back whole. The path it compares is the one that `verify` has compared in every `apply` since r8, so a
jail that ever passed has it. If `jls` does not give the path, the tool refuses and changes nothing. One limit: a run planned earlier uses its own copy
of the tool, without the comparison.

### D5, call by call

I ran all of D5 on the played hosts and recorded each command line, and ran each text **as sent**, f3's through a real `tcsh`, on
recorders of every command that could change a host, and once more under `strace`.

| Action | What it sends | Can it change a host? |
|---|---|---|
| `check` | As in the first review | No |
| `state` | `vm list`, `zfs list`, `sockstat`, `ifconfig -l`, `pfctl -sr`, `jls name`; `nmcli ... show`, `nft list tables`, `systemctl list-unit-files`; names in `/var/tmp` | No |
| `texts` | `ps`, `sha256`/`sha256sum`, `wc`, `cat` of the run's own names | No |
| `dry-dataset` | `canary-dataset.sh create` without `--apply`: `zfs list/get`, `zpool list`, reads of configuration files | No. The model counts every changing `zfs` call: none. No keep directory is made |
| `dry-net` | `nfs7-jail.sh dry-run`; `nfs7-rocky.sh prep-net` without `--apply` | No. `kldload`, `ifconfig` and `jail` are printed with `+`; `nft -c` only parses |
| `prepare`, `cleanup` without `--apply` | `check`; `pin-check` and `ps` | No |

- No line for a host holds `--apply`. The lock file, the run's journal and both hosts are as before.
- Under `strace` no file was written, made, renamed or removed, but in the `mktemp -d` of `nfs7-rocky.sh` on Rocky, which it removes.
- What the recorders cannot show: with empty answers the tools' dry runs end early. For their whole length I rely on
  the model of ZFS, and on the older sweep that runs each dry run on every journal state (`test_nfs7_tools.DryRunSweep`, green here).

**What you will see today** (`Holds.test_d5_with_the_values_and_zrepl_of_today`):

1. `check` ends with `STOP`, for exactly **B4, B5, B6 and B11**. Those four are expected; any other is a surprise. The first three are the unset
   values, B11 is zrepl's line, which comes only at step 4.
2. So `prepare` without `--apply` ends with `RESULT DRY RUN prepare` and **status 1**, not 3.
3. If a `state` stops, the next one says `DIFFERS` against it (E3): look at `No such file`, and run it once more.

### Before `prepare --apply`

1. E1 and E7. E1 changes a tool, so it takes a new plan; the answers of D5 stay good as long as the texts they ran are the same.
2. D5 whole, with no surprise, `dry-dataset` after zrepl's line and restart.
3. The dataset tool alone, under a run name of its own: `create`, `verify`, more than 10 min, `destroy` of the dataset and the parent, as above.
4. The values of B4 to B6, and `check` with `PASS check`.
5. Then `prepare --apply`, at once followed by `cleanup --apply`, with no daemon.

### Checks of the third look

| Check | Result |
|---|---|
| `test_tk5_review_3` as root | `Holds` (20) green; `Asked` (7) red, as intended |
| The same as `nobody`, on btrfs, temporary folders too | The same |
| `test_tk5_review_2` | 24 green: `Asked` of the second look is green now. The author changed two of its lines, for the name `NAME.part`: right |
| `test_tk5_review`, `test_canary_steps`, `test_canary_window`, `test_nfs7_jail`, `DryRunSweep`, as `nobody` on btrfs | All green |
| `test_nfs7_keep`, `test_nfs7_chain`, `test_rk5_review`, `test_canary_kind` | Green but for E7. In the unpacked copy on btrfs some of them fail or are skipped, for want of git; I ran `keep`, `chain` and `rk5` again in the checkout |
| `test_canary_kind.Same.test_serve_but_for_metrics` | Red twice beside three other tests, also at `29760521`; green alone. It depends on time, not on this branch |
| `tools/quickset.py` on the tests branch | **PASS**, 174 s; it runs no Python tests, so it does not see E7. Not run on this report's branch, as before |

Not checked: anything on f3 or Rocky; the staging command under FreeBSD's own `sh` and `sha256 -q`; the `awk` lines of the state text under FreeBSD's
`awk` (step 2 of D5 shows both hosts' answers: look once that `== listeners` has the lines you expect, and not none).

## Fourth look, `dd22ca71`

Looked at only: E1 to E5 and E7, the dry cleanup without a journal, and what a first `prepare --apply`, followed at once by
`cleanup --apply`, could do to f3 or leave there. My tests are `tools/lab/test_tk5_review_4.py` on `tk5-review-4-tests`: 44 green, and
one, in class `Asked`, **red at `dd22ca71` on purpose** (F1). No product code was changed, and nothing of mine ran on a host.

### Verdict of the fourth look

**PASS with conditions.** E1 to E5 and E7 are closed. The branch may be merged. `prepare --apply`, with `cleanup --apply` right after it and
no daemon, may run once F3 is done. F1 and F2 do not hold it up.

| # | Condition | Due |
|---|---|---|
| F1 (low) | The dry `cleanup` of a run whose journal is gone, but whose folders are there, says what the applied one says: STOP | With the next change of the file |
| F2 (low) | The table of ways out: how a person ends a cut line of `dataset.journal`; a row for a dataset that was made and not mounted | With the next change of the text |
| F3 | What the third look asked for on the hosts, all of it: zrepl's line, its `configcheck` and restart; `dry-dataset` with `RESULT PASS`; the dataset tool alone, once, under a run name of its own, for more than 10 min; the values of B4 to B6; `PASS check` with the new plan | Before the first `prepare --apply` |

F3 is not a fault of the branch. At `dd22ca71` `canary-values.json` has no values for B4 to B6 yet, so `prepare --apply` refuses by itself. Nothing in the
repository shows that zrepl's restart or the dataset tool alone was done; if both were, only the values and `check` are left.

### What could still harm the host, or stay

**Harm to something foreign: I found no way.**

- **Datasets.** The only changing calls are `zfs create` of `zroot/hfs-canary` and of `zroot/hfs-canary/RUN`, and `zfs destroy` of one of these by its full
  name, with no `-r` or `-f`, after mark, run and guid were compared. A parent and a neighbour of another run kept their guids in all four cases I tried
  (there before, or made meanwhile; `create` refused, or not).
- **Jails and interfaces.** With another's jail or epair there, `apply` and `rollback` both end with 2 and change nothing. `check` (B13) also stops before
  `prepare` if a jail `hfsnfs7*` or any `epairN` is on f3. The lab's bridge gets one member more and loses it again; `cleanup` does not touch the bridge otherwise.
- **The pool.** `create` refuses if less than 20% would stay free with every canary's quota used.
- No VM, no `pf.conf`, no `zrepl.yml`, no `rocky.conf`: no step writes them.

**What `cleanup` cannot take away by itself.** In each of these it stops, says so, and keeps the journal; a person does one thing, then `cleanup` ends well:

| What stays | When | What a person does |
|---|---|---|
| The dataset, its parent and the keep directory, because of a snapshot | The running zrepl did not read its line (a file without the restart). This is the likeliest one, and why the dataset tool goes alone first | The restart, then `zfs destroy` of that one snapshot by its full name |
| The dataset, because it is not mounted | `zfs create` made it and could not mount it | `zfs mount zroot/hfs-canary/RUN` |
| One epair with its first name (`epairNa`) | f3 or the tool dies between `ifconfig epair create` and the journal's line | `ifconfig epairNa destroy`, after looking |
| The parent alone | `create` was cut before it noted the parent, and is refused now for room or a job | What the refusal names; `cleanup` then takes it |
| Everything on f3 (Rocky's part is taken back first) | Another run's jail has come up meanwhile: `rollback` refuses with 2 | Nothing by hand: that run's own cleanup, then this one |
| A run marked `differs` | Something else changed on Rocky or f3 between the two states | `kept`, if the difference is not the run's |

**What stays by design, without a word in the comparison:** the kernel module `if_epair` stays loaded until f3's next reboot, if it was not
loaded before. It does nothing without an epair. `state` does not read the loaded modules.

### The points asked

- **E1: closed.** A `create` cut before and after each of its two changes, then refused for room, for a job that covers, or by a failed `zfs create`: while it
  is refused, either `cleanup` ends clean or it stops with the journal kept; once the reason is gone, it ends clean. That holds too with `cleanup` itself
  killed before, killed after or cut off at each of its calls. Only 1 and 2 go on: after 3, 126, 127 or an answer without its last line
  no `destroy` is sent. If the one read of `zfs list` fails, the keep directory stays. A dataset that was there before `prepare` does not hold it back.
- **E2: closed; it misses no call of this run that I could name.** The three patterns are looked for in a line that already names this run. The daemon, its shell and the
  dead-man are left out. Counted beside them: every action of the tools, the staging, the removal, `volume-init` by the program itself, a
  changing `zfs` on any canary's dataset, another program in the run's directory. A running daemon does not hide a running `zfs destroy`. A foreign daemon was never in this look: it
  asks for this run only, and B13 asks for any `nfs-serve` before `prepare`. The played `ps` is my own; f3's shows such a daemon first with CN7.
- **E3: closed.** A folder without one host's answer is passed over, also two in a row; with no whole one it says `FIRST`, and a real difference is still seen.
- **E4: closed.** Both destroys, killed before and after their changes: one `cleanup` more is enough. The new last line counts only with status 0 and only for this run's directory.
- **E5: closed, and right for a tool that has run on the lab.**
  - *Runs rolled back by the older tool* (their journals are on f3 now): a later run's `apply`, cut at each of its changes, is left as it is by the older run's
    rollback, dry and applied, with status 2 whenever one of our names is there.
  - *Its own things are still taken:* a rollback cut at each change goes on to its end; after `apply`, `rollback` and a second `apply` of the
    same run, whole or cut at each change, the rollback takes all.
  - *For a window:* the early end writes no line, so W0's look at the journal's last line (`jail_left`) is as before. A window's rollback typed again now says
    "nothing is left" with status 0 in place of `PASS rollback`; only the canary's driver reads that line, and it knows both.
- **E7: closed; every difference is named and right.**
  - `nfs7-unrecorded.txt`: against `29760521` only the hash of `nfs7-jail.sh` differs, on ten lines, and `1e81e4447ffe` is the file's hash.
  - `canary-kind-old-names.json`: one piece of all, the calls of the applied jail rollback. I made the record at both commits with its texts and
    compared them: the only difference is `jls -j hfsnfs7 path` and one `jls -j hfsnfs7 jid` more, both reads. E5 itself adds none there.
  - `test_rk5_review`: 13 lines in place of 1; the 12 new ones are listed one by one and are all in `rollback` and `rolled_back`. The rest is still asked for as before.
- **The dry cleanup without a journal: right for a run that never began**, status 3 and no changing call. **F1:** it says the same,
  "no journal yet: nothing to undo", for a run that was prepared and whose journal is gone. `cleanup --apply` says STOP there, and is right.
  *Reproduce:* `Asked.test_the_dry_cleanup_of_a_run_whose_journal_is_gone`. *Fix:* the same look at the folders in `cleanup_dry`.
- **F2:** the new row for "the journal's last line was cut" sends the reader to part 1 for the way to end that line. Part 1 has no such text. Only a power cut of f3 leads there.

### Checks of the fourth look

| Check | Result |
|---|---|
| `test_tk5_review_4` as root | 44 green, 1 red, as intended |
| The same as `nobody`, on btrfs, temporary folders too | The same |
| `test_tk5_review_3` | 27 green: `Asked` of the third look is green now |
| `test_canary_kind`, `test_nfs7_chain`, `test_nfs7_jail`, `test_nfs7_keep`, `test_rk5_review`, `test_canary_steps`, `test_canary_window`, `test_tk5_review`, `test_tk5_review_2` (235 tests, each in its own process, as root) | All green, but for the next row. Two are skipped as root; as `nobody` on btrfs both are green |
| `test_canary_kind.OldNames.test_every_piece_is_as_on_main` and `Same.test_serve_but_for_metrics` | Red once beside other tests, for the calls of one `nfs7-serve.sh stop`; both green alone. They depend on time, as the second did at `29760521`; the serve tool is not changed here |
| `tools/quickset.py` on the tests branch | **PASS**, 203 s; it runs no Python tests |

Not checked: anything on f3 or Rocky; a power cut of f3 between two steps; FreeBSD's own `ps` with the daemon's shell in it (CN7).

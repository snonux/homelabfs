# REVIEW tk5, second look: prepare, cleanup and kept

> **Summary (not normative; the text below decides).** What: an independent review of
> `canary-window.sh` and `canary-steps.sh` at `29760521`. When: before the merge, before the first
> `prepare --apply`, and when the watcher (CN7) is written. Sections: verdict with conditions; findings;
> what held; the attacks asked for, one by one; what to run on the hosts first; checks; not checked.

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

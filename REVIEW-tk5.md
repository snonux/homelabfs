# REVIEW tk5: the canary's driver, plan, check and status

> **Summary (not normative; the text below decides).** What: an independent review of
> `tools/lab/canary-window.sh` at `70dcfcf3`. When: before it is merged, before `prepare` and `cleanup`
> are written, and when the four values are set. Sections: verdict with conditions; what is sent;
> findings; B3 and the two verdicts; the played answers; the four values; what prepare and cleanup
> must have; checks; not checked.

Report only, no code of the branch was changed. My tests are `tools/lab/test_tk5_review.py` on
`tk5-review-tests`. Class `Holds` is green. Class `Asked` is **red at `70dcfcf3` on purpose**: each test
holds one thing asked for here. Nothing of mine ran on a host.

## Verdict

**PASS with conditions.** Nothing that `plan`, `check` or `status` sends changes f3 or Rocky, but for a
temporary folder that Rocky's reviewed tool makes and removes. No canary can pass today: B4 to B6 are unset, and
`prepare` refuses. But `check` said `PASS` in twelve situations in which a point was not true, or was not
read. So it may be merged; its PASS may not be relied on before C1 to C4.

| # | Condition | Due |
|---|---|---|
| C1 | A read counts only with its last word: `pin-check` with `RESULT NOT PINNED`; f3's snapshot and the `ps` in `F3_MORE` with a mark when a command failed, and an end mark (1, 2) | Before `check` runs for a canary; best before the merge, few lines |
| C2 | B8: a missing lock file is not true; a folder that holds a canary's driver is a canary's, whatever its name or plan say; the windows' and gates' journals are read too (3, 4) | Before `prepare --apply` exists |
| C3 | `prepare` takes the lock **first** and reads all 13 points under it; an earlier `check` counts for nothing (5) | With `prepare` |
| C4 | B3 is the judge's own word over both runs, not a sum of lines (6) | Before the first canary |
| C5 | B10's sum is not believed as it is (7) | Before F3 is written (CN8) |
| C6 | A run name is used once (8); B7 reads its whole sentence (9); a time limit of 0 is refused (10) | With `prepare` |
| C7 | The hashes of the evidence that B1 to B3, B6 and B7 read are in `plan.json` (11) | With `prepare` |
| C8 | One real `check` on f3 and Rocky, its answers kept and used as the tests' answers | Before `prepare --apply` runs for the first time |

## What is sent

I ran the texts that `check` and `status` send, as they are sent: f3's command line through `tcsh`, then
`doas` and `sh`; Rocky's through `bash`. Every command that could change a host was a recorder. All
recorded calls are reads (`Holds.test_what_is_sent_only_reads`). The dataset tool ran on its model.

- **One write on Rocky:** `nfs7-rocky.sh` makes a folder with `mktemp -d` for each call and removes it. `check` calls it three
  times. "Changes nothing" is right in effect; the design should name it.
- `tcsh` never reads more than the words of one short line. No word of it has a character that `tcsh` treats specially.
- A tool that was changed after the plan is not sent. `guestgate.sh` is read by the shell before its hash is
  compared, but only defines functions then.

## Findings

1. **High for its purpose: an empty `pin-check` counts as "no mount".** B13 takes status 0 alone. The tool always
   ends with `RESULT NOT PINNED`. A script that loses its end on the way to `bash -s` runs no
   `main`, prints nothing and gives 0. `status` says `none` then. The tests play this answer as empty, so they could not
   see it. *Reproduce:* `Asked.test_a_pin_check_without_an_answer`. *Fix:* the last line must be that line.
2. **Medium: commands on f3 that failed read as "nothing".** The snapshot's status is that of its last command.
   - `swapinfo` failed: its error line is the section, no number is found, swap is "0", B10 is true.
     *Reproduce:* `Asked.test_swapinfo_that_failed`. *Fix:* the header `Device` must be there.
   - `ps` failed: no daemon runs and no `zfs` call runs, says B13. `jls` and `ifconfig` beside it do mark a
     failure. *Reproduce:* `Asked.test_ps_that_failed`. *Fix:* the same `FAILED` mark for `ps`.
   - The snapshot has no end mark. It is the window's text, so add the mark in the driver's own call.
3. **Medium: an unfinished canary can stay hidden.** Where name and `plan.json` disagree, all five cases that I tried
   are found (`Holds.test_folder_and_plan_that_disagree`). Not found is a folder whose name goes on
   (`20261224-canary-r1-failed`, `...-r2.old`) with a damaged or missing plan: just what a person does with a
   failed run. *Reproduce:* `Asked.test_b8_a_canary_whose_folder_was_renamed`. *Fix:* `reviewed/tools/lab/canary-window.sh`
   in it, or `-canary-r` in its name, makes it a canary's; one whose run is not known is "not true".
   - A canary in **another checkout** whose line an old undo dropped from the lock is not found either. Its keep
     directory on f3 or Rocky shows it (B13), once its first step on a host has run. Good; say so in the text.
4. **Medium: what the lock does not know.**
   - No lock file: B8 is true. `fence-window.sh owed` says `NO RECORD` and fails for the same state.
     *Reproduce:* `Asked.test_b8_without_a_lock_file`.
   - A **window or gate** whose line was dropped is not seen (T5). r3, r5 and r9 are the reason given, and it is true: I read all their
     journals, and only these three are not settled. *Reproduce:*
     `Asked.test_b8_an_unfinished_window_that_the_lock_lost`. *Fix:* read them all; accept these three by folder and SHA-256 of the
     journal. What is left on the hosts is often seen by B9 and B13, but not a second card in `rocky.conf`.
5. **Medium: the calls take minutes, and the lock is read once, at the end.** f3 is read first. A gate that begins after that and ends
   before the lock is read leaves no trace in the result. *Reproduce:*
   `Asked.test_b8_a_driver_that_ran_during_the_reads`. Ten calls of up to 180 s, some tried three times, make
   half an hour and more, so the first answer can be that old.
   - *Fix for `check`:* the lock is read before and after, and its content must be the same; each read notes its time, and
     over 10 minutes from first to last is not true. It should not hold the lock: a read must not stop another driver.
   - A look with `flock -s` holds the lock for a moment. A driver that starts in that moment is refused. Rare, safe, and
     `owed` does the same.
6. **Medium: B3 adds lines of two files.** See the next section.
7. **Medium: B10 is true on almost any day.** It is `m0 + 12 GiB >= 13 GiB`, so 1 GiB available is enough. But most of Rocky's 12 GiB
   are not in use: before r5 the sum was **24.0 GiB on a host with 15.7 GiB**, and r8's was 25.9. After the work of r5
   the real value stood at 13.45e9 bytes, under the 13.96e9 of 13 GiB, and Rocky stayed down until `debug.uma_reclaim`.
   The rule comes from `W0`, so it is no fault of this branch. *Fix:* what Rocky's `bhyve` really holds (`ps -o rss`)
   in place of 12 GiB, never more than `hw.physmem`, and a clear word that B10 says nothing about a day later: F3 reads again.
8. **Low: a finished run passes again.** With a journal that ends in `undone`, B13 is true. The document says "no step".
   *Reproduce:* `Asked.test_b13_a_run_that_was_already_there`. *Fix:* any line in the own journal is not true.
9. **Low: B7 is true for "under 1 s in all but two of the ten".** *Reproduce:*
   `Asked.test_b7_reads_the_end_of_its_sentence`. *Fix:* `in all ten commits,`.
10. **Low: `CANARY_CALL_S=0` has no limit**, since `timeout 0` has none. *Reproduce:*
    `Asked.test_no_time_limit_is_refused`. *Fix:* a number from 60 to 600.
11. **Low: the evidence is read from a checkout that lives on.** The plan holds a hash of each tool, but none of `state.json`, the verdicts,
    `about.txt` or the gate's folder. A review of `plan.json` does not cover them.
12. **Low: a wrong reason.** If a call *inside* `canary-dataset.sh` ends by its own 60 s, status 124 comes back and `check` names the
    driver's limit of 180 s. By reading. It refuses rightly.

## B3: is "each case passes in at least one of r4 and r5" honest?

**The result is honest, the rule is not strong enough.**

- **The result.** I ran the judge over both folders: `PASS all`, 22 of 22 rounds, status 0. Both are of one build
  (`2e96abfa87ce`). r5 is inconclusive only because `--short` left out `full`, not because a try of it gave no
  answer. r4 has it, 5 of 4 needed. No case failed in either.
- **The rule** would say the same for things that are not true:
  - two runs of **different builds**, each with the cases that the other lacks (`Asked.test_b3_two_builds`);
  - r5's verdict **cut off** after its third line (`Asked.test_b3_a_verdict_that_was_cut`);
  - the same verdict twice (`Asked.test_b3_one_run_twice`).
- It is also too strict elsewhere: samples of two runs may be enough together, and only the judge adds them.
- *Fix:* the joint verdict as a file of its own in the evidence, made by `power-cut-window.sh judge` with both folders
  named, with its hash in the driver. B3 is then: this file, this hash, its line `PASS all`. No rule about lines is needed.
- **What B3 does not say, and the canary's report should:** build `7e4e20a7` was cut, not the canary's. Since then `main` changed
  the storage, `el5` above all. Nobody has cut the power under that. `full` never had a write that failed inside
  a frame (0 of 5). With trim off, as the canary has it, that is acceptable for disposable data.

## The played answers

| Answer | Against | Result |
|---|---|---|
| f3's snapshot, `vm list`, swap, sysctl | r8's `W0-preflight/f3.txt` | The same form; the real text passes |
| `nfs7-net.sh status` | r8's `f3-net.txt` | Real is `rocky: (6387)`, played is `Running`. Not used by a point |
| `rocky-iormesh-check.sh` | r8's file | The real text passes |
| `lan-check --with-nic` | r8's `W5b.log` | Real is `network1: enp0s5f1 (MAC ...)`, after `initramfs:` lines. Passes |
| Rocky's `rpm` | r8 | Real is `nfs-utils-2.5.4-45.el9.x86_64`. In German "Das Paket ... ist nicht installiert" is refused too |
| `pin-check` | the tool's code | **Differs:** never empty (finding 1) |
| `jls name`, `ifconfig -l` | the code of `nfs7-jail.sh` | f3's end is renamed `hfsnfs7h`, the tester's `hfsnfs7th`; the pattern has both, and `epair` with a number |
| Rocky's `left`, both lists of `/var/tmp`, `ps` on f3 | nothing | Never seen: C8 |

Two lines where one is expected are refused for vmm, a VM, a sysctl, `LEFT` and a running `zfs`. FreeBSD's `awk` runs only inside
the dataset tool, which passed in a FreeBSD VM with real ZFS and has never run on f3.

## The four values

| Name | Value | Why |
|---|---|---|
| `HOMELABFS_COMMIT` | The full hash of **one merge on `main`**, not earlier than `2375ef46` (`el5`), chosen when `tk5`'s and `CN6` to `CN8`'s code is in | `el5` is the cure of the full dataset (K9). r9's build `772ac14a` and the power cuts' `7e4e20a7` do not have it. Freeze it as the `rc5` window did; a later change in `internal`, `cmd` or `go.mod` means a new value and a new suite |
| `HOMELABFS_SHA256` | The hash of the **reviewer's own** build, by the FreeBSD command in [Guest-gate-run](docs/lab/Guest-gate-run.md#which-binary), equal to the builder's | It cannot be known before the commit. Without `GOEXPERIMENT=nodwarf5` and go1.27.4 the bytes differ |
| `FULL_SUITE_COMMAND` | `HFS_ALL_KILLS=1 go test -race -count=1 -timeout 55m ./...` | [Test-automation](docs/Test-automation.md) names `HFS_ALL_KILLS=1 go test -race ./...`. `-count=1`, since a cached pass is no run on this day; `-timeout 55m`, since go's own limit is 10 min and slow packages need it. `HFS_RC5_LONG` is only for a window with `--trim`; the canary has trim off. The test's `COMMAND` lacks `HFS_ALL_KILLS=1` |
| `SMOKE_GATE` | The folder of a **new** guest gate with that program: at least G1, G3 and G8 | r9 passed all three, but with `772ac14a`. 709 files of the product differ since. T4 (always, not "if changed") is right |

The order is forced: commit, suite, build by two people, gate, then the file in one reviewed commit, then `plan`. The value file itself
changes the commit of the checkout, not that of the program; so `HOMELABFS_COMMIT` is older than the
checkout that plans, and that is right.

**Leave all four `null` now.** The record for B4 should also have the wall time, the package list and the log's
SHA-256, which Test-automation asks for: three lines of text alone prove little. A suite with a package that was
repeated alone is not `PASS` in this record without a line that says so.

## What prepare and cleanup must have that the design does not say

**prepare**

1. **The lock first**, as `one_lock` does, held to its end; then all 13 points, read anew. Without that a gate can start between.
2. **An intent for each step before its first call, and the journal on disk (`sync`)** before it goes on. A journal line that cannot be written stops the step.
3. **The order**, with the reason: dataset, `verify`, staging, jail, network on Rocky, volume. The dataset must be mounted before the first file is
   written: a file staged earlier would lie under the mount, and the volume would lie outside of the quota if the mount were missing.
4. **After the jail: `verify` again**, and that the volume's directory is on the dataset. If the dataset is gone, everything goes to f3's pool without a limit.
5. **A cut call is "not known"**: no next step, and no blind repeat. First a look whether it still runs on the host, then the tool's own `status`, then the same step again. The tools' journals make that safe; the driver's own `rc` does not.
6. **The dead-man between the steps.** From `start` on it needs a heartbeat every 30 s; `prepare` ends, and until CN7's watcher runs nobody gives one. So `prepare` must not leave a daemon running, or it hands over to the watcher itself.
7. **What was there before**, as a file: VMs, datasets with their guid, listeners, interfaces, `pfctl -sr`, Rocky's connections, tables and units, both lists of `/var/tmp`. The plan's step 5 compares with it, and no part writes it.
8. **The exclusion in zrepl, for every job**, read after a restart of zrepl (L1 of the review of `qk5`). `check` prints the line, but cannot see whether the running zrepl has read it. Then a wait of more than one interval (10 min) and a look for snapshots, before 24 h depend on it.

**cleanup**

1. **From every state, any number of times**, and also when the lock file cannot be written; the mounts on Rocky are read first and decide. No answer means pinned: nothing is changed, status 3.
2. **The evidence comes home first**, compared by hash, before anything is removed on a host: daemon logs, metrics, `serve.journal`, `watchdog.log`, `bin.sha256`, the unit's log, the three kept journals.
3. **A list of what may be removed by name.** Not `rm -rf` of the run directory: `bin/`, `bin.sha256`, `serve.journal` and `watchdog.log`, each by name, then `rmdir`. Anything else in it is a stop. On f3 only after `verify` of the dataset, so that it is the dataset's directory.
4. **Order at the end:** serve cleanup, jail rollback, files, `canary-dataset.sh destroy`. `used` falls some seconds later (5 s in the VM), so try again for a minute, only for that reason. Then the parent `zroot/hfs-canary`, only if this run made it. Then the keep directories, **last on each host**: the dataset tool's own journal is in one of them, and without it nobody may destroy the dataset any more.
5. **A cut `destroy` is not known** (finding 12 of the review of `qk5`): wait for its end on f3, look, never `create` again.
6. **A failed canary has an end too.** `undone` is written only when all is gone, but the design keeps the volume, the dataset and the keep directories. Then the run **owes for good**, and no window starts, while the person looks for days. The design needs a word for it: for example a line `kept` with the reason and the list, which `owed` shows, and a command that a person runs after looking, which writes `undone`. It must not be `undone` by hand in an editor.
7. **Rocky's stop (F3) in the middle.** If the journal has `rocky-stopped` without a start, the driver's `cleanup` has no way to start Rocky, by design. It must then name the exact command and the 13 GiB rule, and it must not say PASS.
8. **`undone` last**, after a new read of both hosts has been compared with the state before.

## Checks

| Check | Result |
|---|---|
| `Holds` (5) | Green |
| `Asked` (13) | Red, as intended |
| The judge over r4 and r5, built from this commit | `PASS all`, 22 of 22 |
| All windows' and gates' journals, read with the lock's rule | Only r3, r5 and r9 are not settled |
| `test_canary_window.py` | All pass, run in parts; 1 skipped, since root reads every folder |
| Both modules on a real btrfs, their temporary folders too | The same results |
| `tools/quickset.py` on the tests branch | **PASS**, 229 s; it runs no Python tests |
| `tools/quickset.py` on this report's branch | Fails in `doc_index.py` only: a root report is not in the index, as with the earlier reviews. It ends there, before the Go tests; those passed on the tests branch, over the same code. If this file goes to `main`, it needs its line |

## Not checked

- Anything on f3 or Rocky; the answers in the last line of the table of played answers.
- `guestgate_eval.py`, `rk5` and `qk5` themselves: reviewed elsewhere.
- Whether `el5` needs a power cut of its own before a canary. I would not ask for it with trim off and disposable data, but it is your decision, and it belongs in the report.

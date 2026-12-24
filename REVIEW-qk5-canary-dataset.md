# REVIEW qk5: the canary's dataset tool

> **Summary (not normative; the text below decides).** What: an independent review of
> `tools/lab/canary-dataset.sh` at `b4ca99fa`. When: before it is merged, before its first
> `--apply` on f3, and when CN5 calls it. Sections: verdict with conditions; what `zfs destroy` can
> reach; findings; hangs and empty answers; the model against real ZFS, with what to measure in a
> VM; checks; not checked; **second look at `29a0d6d9`** (the state that counts).

Report only, no code of the branch was changed. My tests are
`tools/lab/test_review_canary_dataset.py` on `qk5-canary-review-tests`. Class `Holds` is green.
Class `Asked` is **red at `b4ca99fa` on purpose**: each test holds one thing asked for here.
Nothing of mine ran on a host or on real ZFS.

## Verdict

**PASS with conditions.** I found no way to make `zfs destroy` name, cover or remove a dataset
other than the run's own or the parent that it made. What can go wrong is one step beside it: the tool
can destroy its **own** dataset without having looked into it (finding 1), and it can say "not
covered" or "absent" where it has read nothing (findings 2 to 4).

| # | Condition | Due |
|---|---|---|
| K1 | Before a destroy, the mount table shows the dataset at the run directory, once, and nothing over it (1) | Before the first `--apply` on f3 |
| K2 | A zrepl file that is not understood in full is `UNREAD`, never "not covered" (2) | Before the first `--apply` on f3 |
| K3 | A check that fails is a reason to refuse, not an empty list of reasons (3) | Before the first `--apply` on f3 |
| K4 | "Absent" only if ZFS says that the dataset does not exist (4) | Before the first `--apply` on f3 |
| K5 | A run or pool name of more than one line is refused (5) | Before the merge: one line each |
| K6 | The measurements M1 to M4 below, in the VM, with their lines in the evidence | Before the first `--apply` on f3 |
| K7 | A person reads on f3 which file zrepl really uses, and the crontabs (2) | Before the first `--apply` on f3 |
| K8 | The driver bounds each call, and looks for one that still runs on f3 before it goes on (hangs) | With CN5 |
| K9 | The full dataset, the daemon's fault with a task of its own | Before a canary that could come near its quota |

The findings 6 to 10 are low. They can go in with K1 to K4 and are no condition.

## What `zfs destroy` can reach

| Attack | Result |
|---|---|
| Any other name on the command line, also with a journal rewritten for it and that dataset carrying this run's mark, name and guid | Refused. The target must be the string that is made from pool and run. Tested with six production-like names |
| Journal copied from another run, as it is or edited | Refused: dataset or mark differs. The parent too. Tested |
| Property inherited, received or forged | Inherited and received are refused by source. Forged with all marks **and** the right guid would pass, but only root can do that, and only for the run's own name |
| Pool changed between the two checks (another pool of that name) | Refused by the guid. Tested. After the second check a moment stays open; ZFS cannot destroy by guid. The name would still have to exist there |
| A child, snapshot or clone that appears after the check | `zfs destroy NAME` without `-r` fails |
| A bookmark that appears after the check | It would go with the dataset, as far as I know. Harmless here: M6 |
| A crash at every step | By the author's tests and by reading: the mark is noted before anything is made, so the order is right. On f3 journal and dataset are in the same pool if `/var/tmp` is on `zroot`; then a power cut cannot keep the dataset and lose the earlier line |
| Links | The dataset's name knows none. The directory's link is refused by `create` and `destroy`; see 6 and 7 |
| Quoting | Every name is quoted where it is used. The one unquoted list holds property names, which have no blank or wildcard |

## Findings

1. **Medium. The tool looks into a directory and does not check that it is the dataset.**
   `mounted yes` and the property `mountpoint` do not say where it is mounted. If the dataset is
   mounted elsewhere (by hand with `mount -t zfs`, to look at a kept volume; or `zfs set -u
   mountpoint`), or something is mounted over the run directory, then `ls`, `fstat` and the mode look
   at another, empty directory. The dataset is destroyed with 3 GiB in it.
   With `umask 077` the bare directory may also have the mode 0700, so the mode check does not
   save it. `fstat` may, by chance: it then lists what is open on `/var/tmp`'s own file system.
   *Reproduce:* `Asked.test_the_directory_that_is_looked_into_is_the_dataset`.
   *Fix:* exactly one line of `mount -p` has the run directory, its first word is the dataset, and
   no other line has the dataset. As a second look, a refusal if `referenced` is above a few MiB.
2. **Medium. `zrepl_covers` says "not covered" for valid files that cover the whole pool.** It knows
   one spelling of the key and passes over all others without a word:
   `"filesystems":`, `filesystems :`, `-   filesystems:` (more than one blank after the dash), a job in
   one line `- {name: x, type: snap, filesystems: {...}}`. PyYAML reads each as the same filter. Forks of
   zrepl also have, from memory, `datasets:` and `include_jobs:`; both pass too.
   A file that is absent is "not covered" as well, although the daemon can be started with another
   one (`zrepl_config` in `rc.conf`).
   *Reproduce:* `Asked.test_a_filter_in_another_valid_yaml_form_is_not_passed_over`.
   *Fix:* count the other way round. Every line that contains `filesystems`, `datasets` or `include`
   must be one that the parser took, and the number of jobs of type `push`, `snap` and `source` must
   be the number of blocks read; else `UNREAD`. A zrepl process without the file is `UNREAD`.
   For patterns that it does read, the order of precedence is right as far as I know zrepl.
   - It is only the first barrier. If a snapshot is taken all the same, `verify` and `destroy` refuse,
     and nothing is lost but the clean end and some room on f2.
   - Cron jobs are not looked at (`syncoid`, `zfs snapshot -r`): K7, by hand.
   - The [window plan](docs/lab/NFS7-window-plan.md) counts `zrepl.yml` as key material
     that is never read. This tool reads it on f3 and prints only the pattern. That is fine with me, but one of the two texts should say so.
3. **Medium. A check that dies counts as passed.** `each_bad "$(covered)"` uses only the output. If awk
   fails on the file, or `zfs get` fails in the look for znapzend, the output is empty and `create` goes on.
   *Reproduce:* `Asked.test_a_reader_that_fails_is_not_read_as_not_covered`,
   `Asked.test_properties_that_cannot_be_read_are_not_none`.
   *Fix:* each of `covered`, `room` and `in_use` prints a last line `END`; without it, refuse.
4. **Medium. Any failure of `zfs list` reads as "absent".** `destroy` then says `is absent` and ends
   with 0 while the dataset is there. CN5 would take that for a clean end. With an earlier intent it
   also tries `rmdir` and notes `rc=0`. `room` and `covered` leave out their part as well.
   *Reproduce:* `Asked.test_zfs_that_fails_does_not_mean_absent`.
   *Fix:* absent only with the text `dataset does not exist`; anything else is a FAIL.
5. **Low, one line. `grep` checks each line of a name by itself.** `--run` with
   `../../../outside`, a newline and a good name passes, and a folder is made outside of the keep directory.
   The same with `--pool`. ZFS allows no newline in a name, so no dataset can be hit.
   *Reproduce:* `Asked.test_a_run_name_of_two_lines`, `Asked.test_a_pool_name_of_two_lines`.
   *Fix:* a `case` that refuses every character outside `[a-z0-9-]` first.
6. **Low. The journal is written through a link.** `/var/tmp` is open to every local user. Who makes
   `hfs-nfs7-keep` first chooses the file that root appends to. The jail tool has the same base and
   no check either. *Reproduce:* `Asked.test_a_journal_that_is_a_link_is_not_written`.
   *Fix:* base, folder and journal belong to root, are no links, and are not writable for others.
7. **Low. `create` changes the mode of a link's target**, if the dataset is not mounted and its directory was
   replaced by a link. *Reproduce:* `Asked.test_the_mode_of_a_links_target_stays`. *Fix:* the check of the
   directory before `chmod`.
8. **Low. Without a noted guid `destroy` goes on.** The document says that a dataset is the run's only with
   that guid. *Reproduce:* `Asked.test_a_dataset_without_a_noted_guid_is_not_destroyed`. *Fix:* `destroy`
   wants one; `create` notes it again after a cut, as today.
9. **Low. A first journal line that was cut makes a dataset for nobody.** The next line is appended to the
   torn one, so mark or dataset are never found again. Nothing foreign is touched, but a person has to
   remove it. *Reproduce:* `Asked.test_a_torn_journal`. *Fix:* a mark that has not 32 characters,
   or a last line without its end, is refused before anything is made.
10. **Low. sanoid's ` [ zroot ]` with blanks is not seen.** *Reproduce:*
    `Asked.test_a_sanoid_section_with_blanks`.

## Hangs and empty answers

| Case | What the tool does |
|---|---|
| `zfs`, `zpool` or `jls` hangs | It waits for ever: no call has a limit. Nothing is removed meanwhile. A pool that is suspended cannot be interrupted by a `timeout` either |
| The caller gives up, and the hung call goes on later | **The tool then continues on f3 by itself**, up to `zfs destroy`. What it checked before the hang is old by then; only what comes after it is new. So K8 |
| `zfs` ends with 0 and prints nothing | Refused, for the dataset and for the parent. Tested |
| `jls` prints nothing | Taken as "no jail", which is right: a host without a jail prints nothing |
| `fstat` prints nothing | Taken as "nothing open". It always prints a header, so nothing means not read. ZFS itself would still refuse a busy one. *Reproduce:* `Asked.test_fstat_that_prints_nothing_is_no_answer`; *fix:* want the header |
| Two calls at once | No lock. Two `create` can note two marks, and the dataset is then nobody's: safe, but by hand. CN5 runs one at a time |

## The model against real ZFS

What I know is from the documentation and the code of OpenZFS, not from a run. Steps 1 to 6 of your
script already show the sources of the properties, the mount, the snapshot, the quota and `fstat`.

| # | The model says | Real ZFS, as far as I know | Measure in the VM |
|---|---|---|---|
| **M1** | Knows only "mounted", not where | A covered or moved mount still says `mounted yes` | Mount a tmpfs over the run directory, then `verify` and `destroy`. Then `zfs unmount`, `mount -t zfs DATASET /mnt`, the same. A file must be in the dataset each time. **Must refuse**, after K1 |
| **M2** | "Busy" is a switch; nothing changes | `zfs destroy` first unmounts, then destroys. With a covered directory FreeBSD may take off the upper mount | `zfs destroy` itself, without the tool: with a process inside; with a `nullfs` mount of the directory elsewhere (`fstat` and `jls` do not show it). It must fail, and `zfs get mounted` must still say `yes` |
| **M3** | `zfs create` does everything or nothing | It can make the dataset, fail to mount, and end with 1 | `chflags schg` on an empty run directory's parent, or a file at the mount point. Then what `create` and `destroy` say, and whether a person needs more than the tool |
| **M4** | A failed `zfs list` is always "does not exist" | Other errors have the same status 1 | The exact text and status for an absent dataset, for an absent pool, and for an exported pool. K4 depends on that text |
| M5 | May or may not leave the directory | Leaves it for a mount point set on the dataset | `ls -d` right after a plain `zfs destroy` |
| M6 | Bookmarks do not stop a destroy | The same; they go with it | One bookmark, plain `zfs destroy` |
| M7 | Mounts whatever is in the directory | Since 2.0 it also mounts over a directory with files | A file in the directory, plain `zfs create`: the file is hidden, not lost |
| M8 | A list without a match prints nothing | The same with `-H` | `zfs list -H -o name -d 1 -t snapshot PARENT` without a snapshot: output, errors, status |
| M9 | `readonly` and others are `local` or inherited | After `mount -u -o ro` the source is `temporary` | `zfs get` after it; `verify` must refuse |
| M10 | A destroy is final at once | It is, once the command returns. Before that, a power cut can undo it | Reset the VM directly after `zfs create` and after `zfs destroy`, 5 times each, with journal and dataset in **one** pool, as on f3. The test pool lies on a file and the journal beside it, which is another order of writes |
| M11 | `used` is a fixed number | It follows some seconds later | `used` and `referenced` of a new, empty dataset, and after 90 MiB were written and removed: how low the limit of K1's second look can be |

## Checks

| Check | Result |
|---|---|
| `Holds` (4) | Green |
| `Asked` (13) | Red, as intended |
| The four YAML forms of finding 2, read with PyYAML | All select `zroot<` |
| `tools/quickset.py origin/main` | **PASS** on the tests branch at `ccd0ba31` (256 s). It runs no Python tests; those I ran by themselves |
| Docs checks on this report | Pass, but for `doc_index.py`: a review at the root has no line in the index, as with the earlier ones. If it is merged, it needs one |

## Not checked

- Anything on f3 or on real ZFS, and FreeBSD's `sh`, `awk`, `ls` and `fstat`: here `sh` is dash and `awk` is mawk.
- f3's `zrepl.yml`: which spelling it has, and whether it covers `zroot/hfs-canary`.
- zrepl's own parser: the four forms are valid YAML; that zrepl takes them follows from that.
- `canary-dataset-vm.sh` I read only: its guards keep it off a lab host, and it destroys only the pool that it made.
  `canary-quota-client.py` I did not read.
- The author's tests were not run again. The full quota is out of this review.

## Second look: `29a0d6d9`

**PASS with conditions.** K1 to K5 are cured: all 17 of my first tests are green, and they were not
changed. K6 is done by your run in the VM (16 steps, no finding). K8 is cured inside the tool; its
other half stays with CN5. I again found no way to another dataset. My new tests are
`tools/lab/test_review2_canary_dataset.py` on `qk5-canary-review-2-tests`; its class `Asked` is red at
`29a0d6d9` on purpose. Nothing ran on a host or on real ZFS.

| # | Condition | Due |
|---|---|---|
| L1 | After the line is in `zrepl.yml`: `zrepl configcheck`, a restart of zrepl, and zrepl's own answer for `zroot/hfs-canary/RUN` (`zrepl test filesystems`) for **each** job, kept as evidence (11) | Before the first `--apply` on f3, by a person |
| L2 | `create` and `verify` do not pass once a destroy of this dataset began and its end is not known (12) | Before the first `--apply` on f3 |
| L3 | The list of the parent's snapshots: a hang is not "none" (13) | Before the first `--apply` on f3, one line |
| L4 | A call that was ended by the time limit is told as that, and the way on is named (14) | With CN5 |
| L5 | The documents say what the VM run showed (15) | Before the merge |
| K7, K8, K9 | As before: the crontabs (zrepl's file is known now); the driver's own limit; the full dataset | As before |

### Findings

11. **Medium. The reader reads the file, not the zrepl that runs.** zrepl reads its file when it starts (from
    memory; its documents that I found do not say it). If a person adds the line and does not restart it, the tool says
    "not covered" while the running job goes on taking snapshots. The same with a line that has a wrong
    indent: that is no valid YAML, zrepl would not start with it, and the reader takes it as an
    exclusion. *Reproduce the second:* `Asked.test_an_exclusion_that_is_no_valid_yaml`.
    *Fix:* L1 by hand. In the tool, if you want it: refuse when the file is newer than the start of
    the zrepl process, and call every entry `UNREAD` whose indent differs from the first one's.
    Nothing would be lost otherwise: `verify` and `destroy` refuse at the first snapshot.
12. **Medium. `create` says PASS for a dataset whose destroy may still run.** The journal has
    `intent destroy`, but `create` looks at that only when the dataset is absent. If a caller gave up on
    a destroy that hangs and calls `create` or `verify`, both end with 0; the late destroy then takes the
    dataset, with what was written and closed since. A file that is open stops it.
    *Reproduce:* `Asked.test_no_pass_while_a_destroy_may_still_run`.
    *Fix:* `create` refuses after any `intent destroy` for the dataset. `verify` refuses if no
    result follows it, and a time limit is noted as "not known", not as `rc=1`.
13. **Low, one line. K3 has one place left.** `[ -z "$(t zfs list ... -t snapshot PARENT 2>&1)" ]` drops the status.
    A call that was ended after 60 s prints nothing, and nothing means "no snapshot".
    *Reproduce:* `Asked.test_a_list_of_snapshots_that_hangs_is_not_none`.
14. **Low. What the tool says after its time limit.** It refuses rightly, but the words mislead:
    - `zfs destroy` that is in the kernel ends its work and the dataset is gone; the tool says `failed` and
      notes `rc=1`. The next call puts it right. *Reproduce:* `Asked.test_a_cut_destroy_is_not_told_as_failed`.
    - Ended between unmount and removal, the dataset is there and not mounted. `destroy` and `create` then
      refuse for ever; only `zfs mount NAME` by a person helps, and nothing says so.
      *Reproduce:* `Asked.test_a_cut_destroy_that_had_unmounted`.
    - `zfs create` that was ended gives status 124 without a FAIL line; the header knows 0, 1 and 2.
      *Reproduce:* `Asked.test_a_create_that_was_cut_says_so`.
    - A `zfs get` that hangs in `mine` reads as "not made by this run" (by reading).
15. **Low. Documents behind the facts.** `Canary-plan.md` still says that the form of today has not run and lists CN2 as
    never on real ZFS; `USED_MAX` is still "to be measured".
16. **Low. The mount table's match ends at ` (`.** A dataset that was mounted by hand at a directory named
    `/var/tmp/hfs-nfs7-RUN (old)` passes as mounted at the run directory. If it holds less than 8 MiB it is destroyed.
    *Reproduce:* `Asked.test_a_directory_whose_name_goes_on_with_a_bracket`. *Fix:* match ` (zfs,`.
17. **Low. Two entries that the reader should call `UNREAD`:** the same pattern twice with both values, and a
    backslash in a pattern. *Reproduce:* `Asked.test_the_same_pattern_twice`,
    `Asked.test_a_pattern_with_an_escape`.

### What held

| Attack | Result |
|---|---|
| `"zroot<": true` with `"zroot/hfs-canary<": false`, in both orders | Not covered, as in zrepl |
| Every set of up to three of nine patterns, in every order, with every value, against zrepl's rule written down a second time | The number of covering jobs is the same, no `UNREAD` |
| A second job (`push` or `snap`), before or after | Covers unless it has an exclusion of its own. **Each job needs the line** |
| `"zroot/hfs-canary": false` without `<` | Still covered, right: it excludes only the parent |
| The line beside the filter, as a comment, in a hook, without a value, with a tab | Covered or `UNREAD` |
| A destroy that ends after the limit | The tool waits for it, says FAIL; the next call ends with 0; `create` refuses |
| A destroy that outlives the tool, with calls in between for the dataset and the parent, and another run's dataset beside it | The other run's dataset and the parent stay |
| Mount lines that only look right: a longer dataset or directory, a device named like it, twice, below, none | Refused |
| 8 MiB: one byte more, `-`, empty, exactly 8 MiB | Refused three times; exactly 8 MiB passes, as written |

The 8 MiB rule can only refuse more, so it is safe. Two notes for CN5: 5 s after a removal is one measurement, so it
should try again for about a minute. And after very many small files the emptied dataset may stay larger than after
one large file: worth one measurement in the VM (100,000 files made and removed). If it stays above 8 MiB, a
person looks; do not raise the limit for it without a number.

### Checks of the second look

| Check | Result |
|---|---|
| My first 17 tests at `29a0d6d9` | Green, file unchanged |
| `Holds` (7) | Green |
| `Asked` (9) | Red, as intended |
| The two wrong indents, read with PyYAML | Both are refused as YAML |
| `tools/quickset.py origin/main` | **PASS** on the tests branch at `860c3024` (174 s); it runs no Python tests |

Not checked: `canary-dataset-vm.sh` as it is now, your logs of the VM run, and the running zrepl. zrepl's rule for patterns is that of its
[documentation](https://zrepl.github.io/configuration/filter_syntax.html), which I read as a search summary only.

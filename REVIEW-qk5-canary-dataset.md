# REVIEW qk5: the canary's dataset tool

> **Summary (not normative; the text below decides).** What: an independent review of
> `tools/lab/canary-dataset.sh` at `b4ca99fa`. When: before it is merged, before its first
> `--apply` on f3, and when CN5 calls it. Sections: verdict with conditions; what `zfs destroy` can
> reach; findings; hangs and empty answers; the model against real ZFS, with what to measure in a
> VM; checks; not checked.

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

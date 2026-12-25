# Review of qc5-window-2-fill (`99fe1157`): the sheet and the form before the guest_vm window

> **What:** a short look at section 3.0, the changed fill (section 9) and the by-hand form. **When:** before the commit for the window is
> frozen, and on the day. **Sections:** verdict; conditions; findings; your five questions; what was run. The earlier look is
> [REVIEW-qc5-window-2](https://github.com/snonux/homelabfs/blob/qc5-review-window-2/REVIEW-qc5-window-2.md).

## Verdict: PASS with conditions

No tool changed, and nothing new puts Rocky, a guest or production data at risk. The conditions are about the text: the order of the steps, a restart
of f3 before the window, and the public evidence. All can be met without a change of a tool.

## Conditions

| # | Condition | Due |
|---|---|---|
| C1 | Fill in both `hfs-lab` hashes **before** the tag, not after it. `main` has moved, so they are wrong there already (finding 1) | Before the commit is frozen |
| C2 | The full suite and all lab driver tests pass on exactly the tagged commit (step 3; C5 of the earlier look) | Before `install --apply` |
| C3 | The sheet says what a restart of f3 before step 9 means, and how it is noticed (finding 2). Until it is written, the operator follows finding 2 | Before `install --apply` |
| C4 | On the day: a new `RUN`, and `sha256sum -c` once more directly before `plan` (finding 3) | Step 6 |
| C5 | Form A is all "yes" (C6 of the earlier look) | Before `window --apply` |
| C6 | `facts/f3.txt` and `facts/projected.txt` are cleaned of MAC addresses and UUIDs (finding 4) | Before the evidence is committed |

Findings 5 to 7 are small and hold nothing up.

## Findings

**1. Medium. The order tags a commit that is not the one to run.** Step 1 freezes and tags. Step 2 may then change section 9, "and that commit is then the frozen
one", so the tag names another. This is not a rare case. Go code on `main` has changed since `af8560b3` (40 files at `2555ac08`), and I built both states:

| Binary | `99fe1157` | `99fe1157` merged with `main` `2555ac08` |
|---|---|---|
| `hfs-lab.linux` | as in the fill | `70857b960ebb661ae98f6d52fe72f2b9804ee2813d8732ad6c0083e6eb1bdf60` |
| `hfs-lab.freebsd` | as in the fill | `1fc9fa1b793672f13d82d5a526acabf6ba6c460cfaa8239d89b87785ccf00785` |
| `hfs-vmproc.freebsd` | as in the fill | the same |

Nothing wrong can run unseen: `sha256sum -c` stops there. *Fix:* build on the merged commit, put the hashes in, merge that, build and compare again, then tag, then
the full suite. A commit that changes only the sheet does not change the binaries: `af8560b3`'s hashes came out again at `99fe1157`. The right-hand column is for
`2555ac08` only.

**2. Medium. A restart of f3 before step 9 is not covered.** Section 6.2 is about a restart in the window. No step before it asks for f3's start time, and step 8 repeats
only B1, B2 and B8. *Fix:* read `ssh f3 'sysctl -n kern.boottime'` in step 5 and again in step 8. If it differs, go back to step 5; details in question 4.

**3. Low. The block of 3.2 belongs to two steps.** Its first half is step 2, its second half step 6, and days may lie between them. `RUN` then has the wrong day or, in a new shell, is
empty, and `/tmp/qc5` may be gone or changed. `plan` does not compare the hashes. *Fix:* two blocks; the second begins with `RUN=` and `sha256sum -c`.

**4. Medium, for the public repository. The driver does not remove everything that section 2 says.** "The driver removes MAC addresses, f3's UUID and its boot ID" is true for the
answers of `guest-vm-host.sh` only. `facts` also writes f3's `ifconfig -a`, all of `rocky.conf` (two MAC addresses, the VM's UUID) and 200 lines of its log to `facts/f3.txt`, unfiltered, and
a copy to `projected.txt`. In the evidence of power-cut r6 both kinds stand there as `MAC` and `UUID`; that was done for the commit, and no tool in `tools/lab` does it. Section 5.3 asks only for "addresses and names".
*Fix:* say in 5.3: MAC addresses and UUIDs too, first in these two files.

**5. Low. Two steps ask for something that comes later.** Step 5 wants all `READ` rows, but `AFTER-STOP` is written by `facts` in step 6. Step 4 fills in C and D, but the form is copied in
step 6, because `plan` makes the folder. *Fix:* "except `AFTER-STOP`" in step 5; keep the answers of step 4 until 6.

**6. Low. `zrepl status` in 3.5, point 8, lost its `--mode dump`.** Without it the command opens zrepl's interactive screen, from which, as far as I know, a key can wake or reset a job. Section 9 has
the right command. *Fix:* point to B8 there.

**7. Low, text.**

- 3.0 says that the 6 GiB for a guest count free pages and the cache. For hfs-test0 `vms.sh` counts inactive pages too; only hfs-test1's rule does not.
- "Wait" in 3.5 needs a number. By [Power-cut](docs/lab/Power-cut.md#6-if-something-stops) waiting does not help within an hour: the kernel begins after 15 idle minutes, and later gives back 6 MB every 20 s, about 1 GB an hour.
- "14:16" has no time zone. The commit that says it is from 13:34 UTC, so it is a local time; the rest of the evidence is in UTC.
- The times in 4.1 are from before the limit. A small cache can make ZFS slow down writers earlier. This window writes little, so I expect no more than some seconds; not measured.

## Your five questions

### 1. The memory claims

**Right: the new limit can only make a check refuse too early, not too late.** I read every sum:

| Check | Free pages | Cache above its floor | Inactive pages |
|---|---|---|---|
| `AFTER-STOP`, 14.25e9 | yes, and what Rocky's bhyve holds | yes | no |
| Rocky's start, 13 GiB | yes | yes | yes |
| hfs-test0, 6 GiB | yes | yes | yes |
| hfs-test1, 6 GiB | yes | yes | no |
| hfs-test1, its own 2 GiB | yes | no | no |

- **Floor and limit in one sum:** the floor was 527,494,912 bytes in every recorded reading of December. The limit is 1,610,612,736. So the cache adds at most about **1.08e9**
  bytes, unless it is over its limit for a moment. In r4 to r6 it added 7.2e9 to 10.1e9 after the guests. That part is a promise of ZFS, not free memory; it was the one that could be "too late", and it is now small.
- The floor is below the limit, so the subtraction holds. That the floor is still the same is not recorded since; row B3 reads it.
- **What stays:** 14.25e9 is only 0.29e9 above 13 GiB, and r6 lost 0.35e9 on the way (14.735e9 to 14.388e9). If memory goes to the zones during the window, Rocky's start is refused while Rocky is
  down. That is loud, and section 6 has the way (`uma_reclaim`, every VM `Stopped`). The sheet says so.

### 2. The order 1 to 9

- **Is the frozen commit the tested one?** Yes if step 3 runs on the commit of step 2. The tag of step 1 is then wrong (finding 1).
- **Facts that go stale:**

| Fact | Goes stale by | Caught by |
|---|---|---|
| `facts` | One hour | The driver refuses `install` and `window` |
| Memory, swap, VM states, replication | Anything | The driver reads them again directly before Rocky's stop |
| A2, A3: Rocky's PID and tap | A restart of Rocky or f3 | `install` proves Rocky again; after it, the canary no longer serves, and the window cancels |
| B8, "just after a cycle" | 10 minutes | Only by eye. In step 8 do `facts` first, B8 last |
| B9, B10, the cache's limit | A restart of f3, somebody's work | Nothing (finding 2) |

### 3. The commands of section 9 and the form

**They change nothing that matters, and none touches `da0`, zrepl's configuration or a production dataset.** The only `zfs list` names the lab's own tree. Two notes on "every command only reads":

- `facts` makes a temporary file on f3, holds a lock on `/COPYRIGHT` for 3 s, and starts a few short processes of its own. It was so in each earlier window.
- `ping` and `arping -D` send packets; the sheet says it for `arping`.

**What they print is not all public.** `ip -br link`, `arp -n`, both `ifconfig` lines, the four UUIDs, `who`, and perhaps the log of hfs-test1 show MAC addresses, UUIDs or names on the operator's screen. The form asks only for
"yes", "no" or a number, and says that it becomes public. That is enough, as long as no output is pasted. No command prints a disk's serial number. The evidence of `facts` is finding 4.

### 4. f3 restarts between step 5 and step 9

No danger for Rocky or a guest, but the run is over, and the sheet should say so.

| When | What happens | What to do |
|---|---|---|
| Between 5 and 7 | **Nothing notices.** `facts` from before the restart still counts for up to an hour. f3 may have another kernel now (B10), the limit is 0 again | Step 5 again, with B9, B10 and form A; then `facts` |
| Between 7 and 9 | The canary is dead and nothing starts it again. The driver sees it before Rocky's stop and says `CANCELLED`; Rocky runs on | `uninstall`, then the next `rN` from step 5. If `window --apply` was already tried: `uninstall --reviewed` after a look |

**Without the limit the window may still run**, as the fill says: every rule was made before the limit existed. `AFTER-STOP` alone does not decide everything, though. The cache can then grow during the
window as in r4 to r6, so a refusal of hfs-test1 (2 GiB free pages) or a late start of Rocky is likelier. This window should not set the limit itself; whoever set it decides that.

### 5. `da0`

**No tool of this window lists or scans disks.** I searched the host scripts, the two drivers they share, `vms.sh` and the Go code behind the canary for `geom`, `gpart`, `camcontrol`, `zpool`, `mount`, `find`, `df` and `/dev`:

- `df` is asked for `/var/tmp` only, `zfs list` for `/var/db`, `/var/tmp` or the lab's tree.
- `find` stays below `/run/netns`, `/opt` and `/run` on Rocky. The one in `fence-host.sh` belongs to an action that this window does not use.
- The canary's daemon asks `zpool get failmode` for the one pool that its folder is on. That is a question to the kernel, not a scan for disks.
- Below `/dev` only `vmm` is listed, and Rocky's console device by its name.
- By hand, `swapoff -a; swapon -a` (6.3) follows `/etc/fstab`, so it touches the swap devices named there. It was `ada0p3` in r6, and the sheet compares it.

`vm-bhyve` itself was not read; it gets only the names of the lab's guests and Rocky.

## What was run

The three binaries, built at `99fe1157` and on its merge with `main` `2555ac08`, with go1.27.5 and the commands of 3.2. The merge has no conflict and changes nothing below `tools/`. The rest is by reading, against the evidence of
power-cut r4 to r6. I wrote no tests and did not run the author's by themselves. `tools/quickset.py` at `99fe1157`: PASS, with the lint. The one change in `test_guest_vm.py` is the table of what the fakes assume, moved there from section 8 with the same nine lines.

**Not checked:** anything on f3 or Rocky; that the limit and the floor are what the sheet says today; ZFS's behaviour under the limit.

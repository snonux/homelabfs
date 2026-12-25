# Canary plan, part 1: the dataset tool (CN2, task qk5)

> **What:** `canary-dataset.sh` as built: create, verify and destroy of a canary's dataset, what each refuses, what a
> cut-off call means, the run on real ZFS, and what a person does on f3 before the first apply.
> **When:** before calling or changing the tool, or before a canary on f3. Part of [the canary plan](../Canary-plan.md).
> **Sections:** The dataset tool; The real run, in a FreeBSD VM; The exclusion on f3, before the first apply.
> This summary is not normative; the text below decides.

## The dataset tool (CN2, task qk5)

`tools/lab/canary-dataset.sh`, fed on stdin like the jail tool. State on 2026-12-25: written, tested against a model of
ZFS, reviewed twice (PASS with conditions; the report is on the branch `qk5-canary-review`), the conditions K1 to K5,
K8 and L2 to L4 built in. On real ZFS the VM script below called it, in a FreeBSD 15.1 VM, and passed (at the state
of the first review's cure; L2 to L4 after it ran on the model only). **It never changed anything on f3**, and no
driver calls it. `create` and `destroy` are dry runs without `--apply`: they print each changing command as `+ ...`
and only read.

| Command | Does | Refuses |
|---|---|---|
| `create --run RUN` | `zroot/hfs-canary` (not mounted, only if absent), then `zroot/hfs-canary/RUN`: quota 4 GiB, no reservation, `sync=standard`, mounted at `/var/tmp/hfs-nfs7-RUN` with mode 0700; then `verify` | a pool that is not ONLINE or too small; a job that covers the dataset; a mount point that exists; a dataset of that name that the run did not make |
| `verify --run RUN` | reads only: the dataset is the run's, is as `create` left it, and the pool still has the room | a child, snapshot or bookmark; a property that `create` did not set; a changed quota, mount, `sync`, `readonly`; a mount table that does not show the dataset at the run directory; a job that covers it |
| `destroy --run RUN --dataset NAME` | `zfs destroy NAME` for exactly one dataset named in full: the run's, or the parent if this run made it | all of `verify` but the room; a file in it; a jail on it; an open file; more than 8 MiB used. Checked a second time directly before. No `-r`, `-R`, `-f`: a busy dataset makes ZFS fail, and nothing is removed |

- **The run's own:** before it makes anything, `create` writes a random mark to the run's journal
  (`/var/tmp/hfs-nfs7-keep/RUN/dataset.journal`), sets it and the run's name as user properties
  (`org.homelabfs:canary-mark`, `-run`), and notes the dataset's guid. A dataset is the run's only with the name, both
  properties set on itself (an inherited one does not count) and that guid; only `create` goes on without a noted guid,
  to note it after a cut. Without the journal nothing is the run's. The journal, its folder and the base belong to the
  caller, are no links and closed to others, and the journal's last line is whole; else nothing is read or written.
- **Where it is mounted (K1):** `mounted yes` does not say where. The mount table must have the dataset once, at the
  run directory, with nothing else on or below it. `destroy` also refuses a dataset that uses more than 8 MiB while
  its directory looks empty. After files were removed ZFS follows some seconds later: then call again (M11).
- **Room:** after every dataset below `zroot/hfs-canary` has used its whole quota, this run's included, 20% of the pool's
  size stay free (B11). A kept dataset of a failed run claims what is left of its quota.
- **Jobs (K2):** `/usr/local/etc/zrepl/zrepl.yml` is read on the host; of its content only a pattern, a job type or a
  line number is printed. (The [NFS window plan](../../lab/NFS7-window-plan.md) lists that file among those it never reads;
  this tool does read it, for this one question.) Each `filesystems:` block is read as zrepl reads it: the longest
  pattern that matches decides, `x<` is `x` and all below. **What is not understood in full is UNREAD, and UNREAD
  refuses:** another spelling of the key, `datasets`, `include`, flow style, anchors, tabs, a type that is not known, a
  job of type `push`, `snap` or `source` without a block that was read, zrepl running without that file, `zrepl_config`
  in `rc.conf`. Also refused: a sanoid section for the dataset or one above it, periodic snapshots in
  `/etc/periodic.conf`, a znapzend property, a snapshot of the parent. The dataset gets `com.sun:auto-snapshot=false`.
  An entry with another indent than the first of its block, the same pattern twice and a backslash in a pattern are
  UNREAD too. Cron jobs and tools that are not in this list are not seen (K7: a person reads the crontabs on f3 before
  the first `--apply`); a snapshot that is taken all the same makes `verify` and `destroy` refuse. The reader reads the
  file, not the zrepl that runs: [the list below](#the-exclusion-on-f3-before-the-first-apply-l1) is for that.
- **No answer is not a good answer (K3, K4):** a check that fails or does not reach its end counts as failed. A dataset
  is absent only when ZFS says `dataset does not exist`; any other failure ends the call.
- **Time (K8):** each call of `zfs`, `zpool`, `jls`, `fstat` and `mount` ends after 60 s, and the tool with it, so it
  never goes on with what it read before a hang. A suspended pool can keep a process past its signal: the driver
  (CN5) still bounds the whole call and looks for one that runs before it goes on.
- **After a cut:** `create` again takes the journal's mark and makes what is missing. `destroy` again finishes. After a
  destroy began, or when a made dataset is gone, the run makes no new one: a new dataset takes a new run name.
  If ZFS made the dataset and did not mount it, both commands refuse and a person looks. Real ZFS does that with
  status 0 (M3), so the mount table is what tells it.
- **After the time limit (L4):** a changing command that the limit ended is not "failed". The tool says
  `FAIL '...' was ended by the time limit of 60 s: whether it still goes on, and what it did, is not known`, ends with
  1, and for a destroy notes `cut destroy ... end=unknown` in place of a result. What to do: call the same action
  again; it reads what is there. A destroy that ended its work in the kernel is then found done (`absent`, status 0). A
  destroy that was ended between unmount and removal leaves the dataset there and not mounted: `destroy` and `create`
  refuse and name the way on, which only a person takes: `zfs mount NAME`, then `destroy` again.
- **Once a destroy began (L2):** after `zfs destroy` was called once for the dataset, `create` refuses for it, for
  ever. `verify` fails while the journal has an `intent destroy` that no line closes (`rc=1`: ZFS refused;
  `rc=not-run`: the second check refused and ZFS was not called): until then the dataset may go at any moment. Only
  `destroy` goes on.

Defaults taken for open points (safest first; a review may change them):

| Point | Default |
|---|---|
| Where the jail tool wants its run directory for a canary | `/var/tmp/hfs-nfs7-RUN` with `RUN` the canary's name: today's rule of `nfs7-jail.sh`. CN3 decides; another name is one line (`NAMES=`) and the tests' paths |
| Order with the jail tool | `create` first; `nfs7-jail.sh apply` keeps a directory that exists. `destroy` after the jail's rollback and after the driver emptied the run directory (CN5): a dataset with any file stays |
| A failed volume | never removed by the tool: the dataset is not empty. A person looks, empties it, then `destroy` |
| The parent | made if absent, and removed only by a separate `destroy --dataset zroot/hfs-canary` of the run that made it |
| Other pools | `--pool` takes only names `hfsct...` (a test pool on a file); the quota is 16 MiB to 4 GiB |
| An emptied dataset | may use 8 MiB (`USED_MAX`). Measured (M11): below it 5 s after 96 MiB in one file were removed. The driver tries `destroy` again for about a minute; many small files are not measured |

Tests: `python3 -B -m unittest discover -s tools/lab -p 'test_*canary_dataset.py'` (about 4 minutes): each refusal,
foreign properties, the shell killed before and after every changing command with a second call, the form of
`zfs destroy`, a call that hangs, and the review's attacks (`test_review_canary_dataset.py`). The model
`tools/lab/canary_zfsmodel.py` is **assumed**; its header lists what it assumes of ZFS.

### The real run, in a FreeBSD VM

`tools/lab/canary-dataset-vm.sh` shows on real ZFS what the model assumes. It makes pools only on files below
`/var/tmp`, and refuses a machine that is no VM guest or has bhyve loaded. In a FreeBSD VM that may be thrown away, as
root, with `canary-dataset.sh`, `canary-dataset-vm.sh`, `canary-quota-client.py` and a FreeBSD `homelabfs`
(`mage build`) in one directory:

```sh
sh canary-dataset-vm.sh --homelabfs "$PWD/homelabfs"    # the NFS part needs python3; without --homelabfs it is left out
```

**Measured on 2026-12-25, FreeBSD 15.1, real ZFS, with the daemon that has el5's cure: `RESULT PASS`, 16 steps,
0 findings.** The client got status 28 (`NFS3ERR_NOSPC`) after 30,015,488 acknowledged bytes, and the volume opened
again on the full dataset with every byte. M11: `used` fell below 8 MiB 5 s after the file was removed. M2 and M4 to
M9 came as listed below. M3: `zfs create` with a file at the mount point ended with status **0**, made the dataset and
did not mount it. The run before, on 2026-12-24 with the daemon of that day, gave the fault el5 (below).
`ok N` is a step that must be so, `measured Mx` what real ZFS does (no verdict; the text after the colon is the
answer), `FINDING` something that is not as it should be while the script goes on. It must print, in this order
(`NNN`, dates, numbers and hashes differ):

```text
ok 1 the default quota is refused: the pool has too little room
ok 2 a dry run shows the commands and makes nothing
ok 3 create makes hfsctNNN/hfs-canary/canary-YYYYMMDD-rN with quota 100663296, mounted at /var/tmp/hfs-nfs7-canary-YYYYMMDD-rN; verify passes
measured M11 a new, empty dataset: used ..., referenced ...
ok 4 a snapshot and a foreign property are each refused, and verify passes again without them
ok 5 M1 a dataset covered by another mount, and one mounted elsewhere by hand, are refused by verify and destroy
measured M9 after mount -u -o ro, readonly (value, source): on temporary
ok 6 M9 verify refuses a dataset that was made read-only by mount -u
ok 7 a local write over the quota fails: dd: ...: Disc quota exceeded
measured M11 directly after the file was removed: used ...; a dry run of destroy then ends with status 2 (1 line 'looks empty'); below 8388608 after S s; then used ..., referenced ...
ok 8 destroy refuses a dataset with a file in it and one that a process holds
ok 9 M8 a list of snapshots without a snapshot prints nothing and ends with 0
measured M4 an absent dataset: status 1, 'cannot open ...: dataset does not exist'
ok 10 M4 an absent dataset is told with status 1 and 'dataset does not exist'
measured M4 an absent pool: status ..., '...'
measured M4 an exported pool: status ..., '...'
ok 11 M4 destroy on an exported pool does not end with 0 and 'absent' (status 1)
measured M7 zfs create with a file in the mount point's directory: status 0, dataset made yes, the file is hidden
measured M6 zfs destroy of a dataset with a bookmark: status 0, dataset there no
measured M5 after zfs destroy the mount point's directory is left; the file in it is there
ok 12 M2 zfs destroy with a process inside fails and leaves the dataset mounted (...)
ok 13 M2 zfs destroy with a nullfs mount of the directory elsewhere fails and leaves the dataset mounted (...)
measured M3 zfs create with a file at the mount point: status 0, dataset made yes, mounted no ...
not measured M10: a power cut after zfs create and zfs destroy needs a reset of the VM from outside
ok 14 a full quota gives ENOSPC to the client: RESULT fill bytes=N status=28 (NFS3ERR_NOSPC) sha256=...
ok 15 the volume opens again on the full dataset and gives every acknowledged byte back: RESULT check bytes=N of N sha256 same
ok 16 destroy removes exactly the dataset, then the parent; the pool is as before
RESULT PASS canary-dataset-vm, 16 steps, 0 findings, with the NFS part; logs in /var/tmp/hfsct.XXXXXX
```

The values after `measured` are those of the run of 2026-12-25 as it was reported (M3 word for word; the others "as
expected", their texts were not copied here); M1 has a second form of its line if `mount -t zfs` is refused in the VM. Exit status: 0 pass, 3 passed with findings, 1 fail, 2 refused.
A `FAIL ...` ends the script with `RESULT FAIL ...; kept for a person: ...`: the pool, the dataset and the jail stay.
The client of the NFS part is `canary-quota-client.py`, a small NFSv3 client without a kernel mount, because the
daemon serves MOUNT and NFS on one port and nothing may hang in the VM. It is not Rocky's kernel client.

**With a daemon that has the fault el5 (before its cure), steps 14 and 15 do not come.** In their place the script prints:

```text
FINDING el5: a full quota did not give ENOSPC to the client: RESULT fill bytes=N status=5 (NFS3ERR_IO) sha256=...; the daemon said: ...
FINDING el5: the volume does not open again on the full dataset: ... disc quota exceeded
ok 14 the way out: with the quota raised to 167772160 the volume opens after S s and gives every acknowledged byte back: RESULT check bytes=N of N sha256 same
ok 15 destroy removes exactly the dataset, then the parent; the pool is as before
RESULT FINDINGS canary-dataset-vm, 15 steps, 2 findings (the FINDING lines); the daemon has el5 and no data was lost; the tool's own steps passed; with the NFS part; logs in ...
```

`FAIL DATA NOT REACHED ...` or `FAIL DATA LOST OR CHANGED ...` in place of the way out's line is the other case:
acknowledged bytes are not there, also with room. That is not el5 but a loss.

**The fault el5 (2026-12-24, its own task).** On FreeBSD 15.1 with real ZFS and a quota of 96 MiB: the client got
`NFS3ERR_IO` (5) after 48,103,424 acknowledged bytes, not `NOSPC`; two new starts were refused with `disc quota
exceeded`; with the quota raised to 160 MiB the daemon was ready after 12 s and every acknowledged byte was there.
Before that the same was seen twice on Linux with a tmpfs of 48 and of 96 MiB in place of the dataset. So a full
dataset ends the volume, and it opens again only with more room; nothing acknowledged was lost. The canary must never
reach its quota: the limit "Dataset used 2.5 GiB of 4 GiB" of step 3 keeps it away, and raising the quota is the way
back for a person. With el5's build (2026-12-25) the client gets `NOSPC` and the volume opens again on the full dataset.

### The exclusion on f3, before the first apply (L1)

Read-only on f3, the tool's reader says rightly that the `snap` job with `"zroot<": true` covers `zroot/hfs-canary`:
`create` refuses there today. No tool of the lab changes `zrepl.yml`. **It is changed where the file is made**: if a
configuration tool renders f3's `zrepl.yml` (it does from 2026-12-25 on, and nobody edits the file by hand then), in
that tool's source of the file, and the tool writes it; else in the file itself. The line is the same either way, and
the dataset tool's check on f3 decides whether it is there. Whoever makes the change keeps what each step printed:

1. In `/usr/local/etc/zrepl/zrepl.yml` as it is on f3 afterwards, under `filesystems:` of **every** job that covers `zroot` (each `push`, `snap`
   or `source` job with `"zroot<": true` or `"<": true`), one line more, with the indent of the entries beside it:
   `"zroot/hfs-canary<": false`. Without `<` it excludes only the parent. One job without the line still covers.
2. `zrepl configcheck`: it must end with 0. A wrong indent is no YAML, and zrepl would not start with it.
3. `service zrepl restart`: zrepl reads its file when it starts; without the restart the old filter goes on.
4. For each job: `zrepl test filesystems --job JOB --input zroot/hfs-canary/canary-YYYYMMDD-rN` must say that the
   dataset is not selected (the options are from memory: `zrepl test filesystems --help` on f3 decides).
5. `canary-dataset.sh create --run RUN` as a dry run: it must not print `a zrepl job selects the dataset`.
6. The crontabs of root and of every user, and `/etc/crontab`, for a job that snapshots `zroot` (K7).

The replication to f2 ([Lab-replication](../../Lab-replication.md)) uses the same file: only the one line is added.

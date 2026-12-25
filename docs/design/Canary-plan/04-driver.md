# Canary plan, part 4: the driver (CN5, task tk5)

> **What:** `tools/lab/canary-window.sh` with `canary-steps.sh`, the canary's driver on the workstation: what `plan`,
> `check`, `status`, `prepare`, `cleanup` and `kept` do, how each point B1 to B13 is read, what a cut call means, who
> removes a canary's directories, the defaults taken, what is not checked.
> **When:** before running or changing the driver, before the first `prepare` on the lab, before the first canary.
> **Sections:** State; Actions; The points of check; Calls to a host; prepare; cleanup; A STOP that repeats; A canary
> that is kept; For the watcher's author; **The daemon and its watcher** (`watch`, `look`, `unwatch`, `driver.log`,
> `taken.list`, the plan's three numbers, the hooks of CN8); Before the first prepare; The keep directories;
> Decisions; Not checked.
> This summary is not normative; the text below decides. The plan itself: [Canary-plan](../Canary-plan.md).

## State

2026-12-25: all six actions are written. `plan` and `check` ran once against the real f3 and Rocky (commit
`06273913`, C8 of the review of `tk5`: 83 s; the hosts' answers are the tests' plays since,
`tools/lab/testdata/canary-check-real.txt`). **`prepare`, `cleanup` and `kept` (`canary-steps.sh`) never ran on a
host**: they are played on files and on the model of ZFS only (`test_canary_steps.py`), so nothing shows yet that the
tools do on f3 and Rocky what the play does. `prepare` ends before the daemon's first start: the steps `smoke`,
`watch` and `fail` of the plan are CN6 and CN7.

The driver sources `guestgate.sh` and uses its functions (bounded calls, the reviewed copy, the reads of f3 and
Rocky), and through it `nfs7-window.sh` and `fence-owed.sh`. It has no step that stops or starts a VM.

## Actions

| Action | Does |
|---|---|
| `plan --run RUN --bin HOMELABFS --suite RECORD [--apply]` | Without `--apply`: prints what it would record, writes nothing, ends with `RESULT DRY RUN plan: nothing was written` and status 3. With it: copies every tool, the pinned host key file, the program and the record into the evidence directory (`docs/lab/results/YYYYMMDD-canary-rN`), writes `plan.json` with one SHA-256 each and the values of [`canary-values.json`](../../lab/canary-values.json), and `plan.sha256`. A run has one plan. It contacts no host |
| `check --run RUN` | Reads B1 to B13, says each as `Bn true` or `Bn NOT TRUE` with its reasons, and ends with `PASS check` (0) only if all 13 are true, else `STOP check` (1). It writes its reads into a new folder `check-TIME-PID` of the evidence directory and nothing else, anywhere |
| `status --run RUN` | The lock, the last lines of the journal, what the journal owes, whether Rocky has a mount from the server, what `canary-dataset.sh verify` says. It judges nothing and ends with 0 |
| `prepare --run RUN [--apply]` | Without `--apply`: `check`, and the list of its steps (3, or 1 if a point is not true). With it: [prepare](#prepare) |
| `cleanup --run RUN [--apply]` | Without `--apply`: what would stop it, and what it would undo (3). With it: [cleanup](#cleanup) |
| `kept --run RUN --apply` | A person's end of a canary that keeps something: [A canary that is kept](#a-canary-that-is-kept) |
| `state`, `texts`, `dry-dataset`, `dry-net` `--run RUN` | Read-only, no `--apply`: [Before the first prepare](#before-the-first-prepare) |
| `watch`, `look`, `unwatch` `--run RUN [--apply]` | The daemon with its watcher, the look at both, their clean end: [The daemon and its watcher](#the-daemon-and-its-watcher) |

Every action but `plan` runs from the copy that `plan` made, and first compares `plan.json`, each tool, the program
and the record with the plan's hashes. A tool is compared again when it is sent. `check` and `status` take no `--apply`.
Status: 0 done, 1 a point is not true or a STOP, 2 refused, 3 a dry run or a `cleanup` with a mount left on Rocky,
4 a changing call whose end is not known.

## The points of check

A point that cannot be read is not true. Each point is read whatever the one before gave.

| Point | Read from | True when |
|---|---|---|
| B1 | `20261223-nfs7-r8` below `docs/lab/results` of the checkout that made the plan | `state.json` has W6 to W9 `passed`, and its journal owes nothing |
| B2 | `20261223-guest-gate-r9` | `guestgate_eval.py evaluate` (the plan's copy) says PASS |
| B3 | `20261224-power-cut-r5/judge-r4-r5.txt`, the judge's verdict over r4 and r5 together, and each run's `verdict.txt` | each of the three files has the SHA-256 that the driver holds; the joint verdict ends with `PASS all` and names both runs. The judge is not run again |
| B4 | the record given to `plan --suite` | its lines `commit:`, `command:` and `result:` name `HOMELABFS_COMMIT`, `FULL_SUITE_COMMAND` and `PASS`, each once |
| B5 | the plan's copy of the program | its SHA-256 is `HOMELABFS_SHA256`, and its build information names `HOMELABFS_COMMIT`, unmodified |
| B6 | the folder `SMOKE_GATE` below `docs/lab/results` | its plan is whole and names this program; `guestgate_eval.py next` says `DONE PASS` for G1, G3 and G8 |
| B7 | `20261224-truncate-wait-vm/about.txt` | it has the whole line `Result: under 1 s in all ten commits, so B7 of the canary plan is met.` |
| B8 | the lock, before and after the reads of the hosts; `owing` of `fence-owed.sh`; **the journal of every canary, NFS window and guest gate** in the results folder, beside this run's folder and in the folders that the lock names | the lock file is there, is free, and holds after the reads what it held before; the reads began at most 600 s ago; no run is named as owing; no other canary's journal has a step without `undone`; no folder is a canary's without a known run; no window's or gate's journal is open |
| B9 | f3's first read; `rocky-iormesh-check.sh` | Rocky runs, the three guests, `freebsd` and every other VM are stopped, vmm holds only Rocky; the check ends with `iormesh-check: clean` |
| B10 | f3's first read | swap used is 0; Rocky's bhyve was started at most 12 hours ago; what is available now plus what Rocky's bhyve holds, at most `hw.physmem`, is at least 13 GiB |
| B11 | `canary-dataset.sh create --run RUN` as a dry run | status 0, last line `RESULT DRY RUN create: nothing was done`, no `FAIL` or `REFUSED` line |
| B12 | `nfs7-net.sh status`; `nfs7-rocky.sh lan-check --with-nic` and `status` | `switch hfsnfs: present`; `PASS lan-check` with a `network1:` line; an `nfs-utils-N` line |
| B13 | both reads of f3; Rocky's `pin-check`, `left` and a list of `/var/tmp` | each read came to its last line and no command in it failed; no `nfs-serve` process, nothing on port 32049, no jail `hfsnfs7`, no epair, no changing `zfs` command still running; no mount, connection, table or holder on Rocky; nothing of a canary in `/var/tmp` of either host, but of one that a person closed with `kept`; this run has no journal: a run name is used once |

**The zrepl line.** If the dry run of B11 says that a zrepl job selects the dataset, or that the file cannot be read
with certainty, `check` prints the line that a person adds on f3, `"zroot/hfs-canary<": false`, and where
([part 1](01-dataset-tool.md#the-exclusion-on-f3-before-the-first-apply-l1)). The driver never changes that file.

**B3 (C4 of the review of `tk5`).** The joint verdict was made on 2026-12-25 in `docs/lab/results` by
`../../../tools/lab/power-cut-window.sh judge 20261224-power-cut-r4 20261224-power-cut-r5` (status 0, the same bytes
with `--trim`), and is kept beside r5's evidence. A sum of the lines of two verdicts would also pass for two builds,
for a verdict that was cut, and for one run twice. A new power cut run means a new joint verdict and new hashes in the
driver. What B3 does not say: the cut build was `7e4e20a7`, not the canary's; `main` changed the storage since (`el5`).

**B10 (C5, and the operator's addition of 2026-12-25).** The window's sum added Rocky's whole 12 GiB to what is
available: 24 GiB on a host of 15.7, true on any day. Now it is free and inactive pages, what the ARC can give back
(its size above `c_min`), and the resident size of Rocky's bhyve (its one line of `ps`, by the PID of `vm list`), cut
at `hw.physmem`. The reason names each number. Swap must be 0, and the reason says whether it is in use (with the
KiB) or was not read. In a day and a half with Rocky up, f3's swap grew from 0 to 93 % of 2 GiB, and a full swap ends
in FreeBSD killing Rocky's bhyve; so a bhyve older than 12 hours (`ps -o etimes=`) is not true. The way out is a
clean stop and start of Rocky by the run sheet ([Lab-operations](../../Lab-operations.md)), by a person or the
window's operator, never by this driver. All three are told, not only the first. `prepare` reads them again.

**The evidence is pinned by the plan (C7).** `plan` records the SHA-256 of each file that B1, B2, B3, B6 and B7 read;
`check` compares them before it reads them. A file that changed since the plan is not true.

**The journals (the review of `rk5`).** An old checkout's undo can drop a canary's line from the lock
([part 3](03-run-kind.md#an-old-checkout)). So B8 does not rely on the lock: every folder that is a canary's by its
name (`YYYYMMDD-canary-rN`) or by the run in its `plan.json` is read with the canary's rule, where only `undone`
settles. A folder that cannot be listed is not true.

**More of B8 (C2 of the review of `tk5`).**

- No lock file is not true: nothing says which runs there were. A person looks for runs in other checkouts and on the
  hosts and then writes the line `no run yet` into `~/.hfs-fence.lock`.
- A folder whose name goes on after `-canary-rN` (`...-r1-failed`), or that holds the driver's copy
  (`reviewed/tools/lab/canary-window.sh`), is a canary's. If neither its name nor its `plan.json` says its run, it is
  not true until it has its name back.
- The journals of NFS windows and guest gates are read too, by the lock's rule. Three are open by today's rule and
  ended before it: `20261218-nfs7-r3`, `20261218-nfs7-r5`, `20261223-guest-gate-r9`. Each is taken as settled by its
  folder's name and the SHA-256 of its journal, held in the driver, and by nothing else. A canary in another checkout
  whose line the lock lost is not found this way; its keep directory on a host shows it (B13), once its first step ran.
- `check` holds no lock: a read must not keep another driver out. So it reads the lock before the first read of a
  host and compares it after the last; each read notes its begin and end in `reads.log`. A changed lock, or more than
  600 s (`CANARY_READS_S`, which can only be lowered) from the first read to the verdict, is not true: run `check` again.

## Calls to a host

Each call has the driver's own time limit, `CANARY_CALL_S` (180 s; each call inside `canary-dataset.sh` ends after
60 s). `status`, `heartbeat` and `fail` of `nfs7-serve.sh` have 40 s instead (`guestgate.sh`'s `LOOK_S`, in its
`serve`; the watcher gives its own status 30 s). The pause between two readings of `look` is `READ_PAUSE_S`, 5 s,
and no limit of any call (review 7, V1: under the name `LOOK_S` it had made that limit 5 s). A call that the limit ended is **not known**: what it found, and whether it still runs on the host, is not
known. It is never said as failed or done, it is not tried again, and its points are not true. A call that ssh itself
could not make or lost (status 255) is tried three times. What a tool answered stands and is not asked again. B13 also
looks for a changing `zfs` command that an earlier call left running on f3.

**A read counts only with its own last line (C1 of the review of `tk5`).** A text that loses its end on the way to
the host's shell runs its first lines, or none, and ends with 0. So: `pin-check` must end with `RESULT NOT PINNED`,
`left` with `LEFT END`, `lan-check` has its `PASS` line, the iormesh check ends with `iormesh-check: clean`, the dry
run of the dataset with its `RESULT` line, and the driver's own three texts with `== end`. The first read of f3 is
the driver's own text with the sections of the window's snapshot: `vm list`, `swapinfo`, `sysctl`, `ps` and `sockstat`
leave a line `FAILED` when they fail, and that is **not known**, never "nothing runs". `nfs7-net.sh status` and
`nfs7-rocky.sh status` have no last line of their own; their points need a line that only a whole answer has
(`switch hfsnfs: present`, `nfs-utils-N`). `status` says `not known` for a `pin-check` without its last line.

## prepare

`prepare --apply` runs once per run name. Order, and why:

1. **The lock first, then every point again (C3).** It refuses if `~/.hfs-fence.lock` is missing or held, takes it,
   refuses if another run owes, writes its line, and only then runs `check`: all 13 points, read under the lock. An
   earlier `check` counts for nothing. A point that is not true ends it with nothing changed and nothing owed.
2. **The state before:** one read of each host (VMs, datasets with their guid, listeners, interfaces, pf rules,
   jails; connections, tables, unit files; the names in `/var/tmp`), kept as `before/f3.txt` and `before/rocky.txt`.
3. **The steps**, each with `intent NAME` on the disk before its first call and `result NAME rc=N` after it:
   `dataset` (`canary-dataset.sh create`), `stage-f3` (the program and `nfs7-serve.sh`, each written as `NAME.part` and
   renamed on the host only when its SHA-256 is the plan's, then read back), `jail`
   (`nfs7-jail.sh apply`), `net` (`nfs7-rocky.sh prep-net`), `stage-rocky` (`nfs7-client.py`, read back), `vol canary`
   (`nfs7-serve.sh volume-init`). The dataset is mounted before the first file is written: a file staged earlier would
   lie under the mount. After the dataset, after the jail and at the end, `canary-dataset.sh verify` must pass.
4. **The wait:** 660 s (`CANARY_SNAP_S`), more than one interval of the snapshot job, then `verify` again: the
   running zrepl may not have read the line that excludes the dataset, and `verify` refuses a snapshot.

It ends with `RESULT PASS prepare`. **No daemon runs and nothing is mounted** (decided: prepare never leaves a daemon
without its watcher; the daemon needs a heartbeat every 30 s, and the watcher is CN7's). From its first `intent` on,
the run owes its cleanup. A step counts only with its tool's own last line (`PASS create`, `PASS apply`,
`PASS prep-net`, `PASS volume-init`). A journal line that cannot be written stops before the step.

**A call that was cut off.** A changing call that the driver's time limit ended (124, 137) or that ssh lost (255)
is **not known**: the journal gets `not-known NAME rc=N limit=S` and no result, nothing more is started, and the last
line is `RESULT NOT KNOWN prepare at NAME` with the one command that goes on: this run's `cleanup` (status 4). A
changing call is never made a second time by `prepare`. A step that failed ends with `RESULT STOP prepare` and the
same one command. `prepare` cannot be started again: a second one is refused and names `cleanup`.

**A staging that was cut (D2 of the second review).** A line that is lost while a file is sent ends `cat` on the
host with status 0 and a part of the file; the program is the longest transfer, so this is the likeliest cut. The
part has the name `NAME.part` and never the file's. `cleanup` reads its hash, writes `part HOST NAME SHA-256` into
the journal, and removes it by that name and hash.

## cleanup

`cleanup --apply` runs from every state but one, and any number of times; a kill at any of its calls leaves a state
from which the same command goes on. **A closed run stays closed (D1):** if the journal ends with `undone`, `cleanup`
refuses before the lock and before any call. The tools' journals of a closed run still name the jail and the table,
and those names are every run's: a cleanup typed once more could take a later run's. For the same reason
`nfs7-jail.sh rollback` now takes a jail that is up only if its path is this run's directory, and after its own
rollback came to its end it takes nothing: a jail or an epair that is there then is a later run's (E5). A journal that is gone
while the folders of a `prepare` or a `cleanup` are there is a STOP, not "nothing to undo". Before it changes anything:

- **Rocky's mounts decide first:** `pin-check` must end with `RESULT NOT PINNED`. Else `RESULT PINNED cleanup`,
  status 3, nothing changed.
- **No call of this run still runs** on f3 or Rocky (`ps`, for `--run RUN`, for the run's directory, and for a
  changing `zfs` command on a canary's dataset): a call that was cut off may go on there. A staging names the run's
  directory; the removal text runs with the words `text remove --run RUN`, which only `ps` reads (D3). If one runs,
  or `ps` fails: stop, wait, again. Not counted: the daemon (`nfs-serve --config`), the shell that waits for it
  (`nfs7-life`) and its dead-man. They end only after `cleanup`'s own stop (E2).
- **The journal names only steps of `canary-steps.sh`.** A step of a later task (`smoke`, `watch`) is not undone by
  guessing: stop. A journal that says this run stopped Rocky: stop; a person starts Rocky by the run sheet. `cleanup`
  starts and stops no VM and touches nothing of f3's or Rocky's own configuration.

Then, in reverse, **only what the journal names**:

1. The files of the run come home first (`home/f3`, `home/rocky`): each whole, compared by the SHA-256 that the host
   gave; and the volume's logs.
2. `vol canary`: a volume that no lifetime ever served is marked passed and removed by `nfs7-serve.sh cleanup`. A
   volume that was served, or is marked failed, has no verdict here: [it is kept](#a-canary-that-is-kept).
3. `net`: `nfs7-rocky.sh rollback`. Then Rocky's run directory and keep directory.
4. `jail`: `nfs7-jail.sh rollback --pin-clear`.
5. If the dataset tool's journal, as it came home, has `intent create`, no `result create rc=0` and no destroy, its
   create was cut inside the tool: `cleanup` first calls `create --apply` once more, which makes and notes what is
   missing (D3). If the tool itself says no (status 1 or 2: no room now, a job covers the dataset, a failed
   `zfs create`), `cleanup` goes on and `destroy` decides, which asks for less; any other status stops. Before the
   keep directory goes, one read of `zfs list`: if the parent or the run's dataset is there and was not before
   `prepare`, STOP, and the keep directory stays (E1; the two parts belong together). Then the files in f3's run directory, then `dataset`: `canary-dataset.sh destroy --dataset zroot/hfs-canary/RUN`, and
   the parent only if the dataset tool's journal, as it came home, says `made parent`. Then f3's keep directory.
6. A new read of both hosts, compared with the state before `prepare`. Only then `undone`. Left out, because it comes
   and goes by itself (D4; decided by Paul, 2026-12-25): on Rocky **every transient unit, but one with a name of ours**
   (`hfs`, `homelabfs`, `canary`), so that a unit that we left behind is still seen; on f3 every socket that is not
   TCP. Each read is an ssh login whose own `session-N.scope` is in the list (seen on the real Rocky), and the
   cluster's scopes come and go. **Whatever of ours ever starts a transient unit must give it such a name.**

**Each thing is proven to be the run's right before it goes, never by a pattern.** Dataset, jail and network go by
their tools' own undo, which reads the tool's journal on the host (name, guid, mark). Files go by one text with a
list: `unlink NAME SHA-256`, `rmdir DIR`, and `only DIR NAMES`. The text first checks the whole list (a file with
another hash, or a name in a directory that the list does not have, is a STOP and nothing is removed), then removes
each file after hashing it again. A path of the list never begins with `/` or holds `..`. There is no `rm`, no
`-r`, no `-f` and no wildcard. A `destroy` that refuses
because `used` has not fallen yet is asked again for about a minute; nothing is forced.

If the hosts are not as before, `cleanup` prints the difference, writes `differs` into the journal and stops: what is
the run's is taken back and `cleanup` run again; what is not is closed by a person with `kept`.

## A STOP that repeats

After these, each `cleanup` ends in the same STOP and names itself; `kept` is closed for them, rightly. A person
looks, types what is below by the thing's full name, then runs `cleanup` again (D6). Nothing here is typed before
the answer of the read beside it was looked at.

| The STOP says | Who looks, and at what | What may be typed, on which host |
|---|---|---|
| `canary-dataset.sh` refuses for a snapshot or bookmark of the run's dataset (the likeliest: the running zrepl did not read its line, a file without the restart) | the operator: `zfs list -t snapshot,bookmark -r zroot/hfs-canary/RUN` on f3; whose job made it (zrepl's line, [part 1](01-dataset-tool.md#the-exclusion-on-f3-before-the-first-apply-l1)) | first zrepl's restart, so that no new one comes; then `zfs destroy zroot/hfs-canary/RUN@NAME`, one full name each, no `-r`; never a name outside `zroot/hfs-canary/RUN` |
| `nfs7-jail.sh`: `an epair may be left from a cut-short create: epairNa` | the operator: `ifconfig epairNa` on f3, and that no jail and no bridge holds it | `ifconfig epairNa destroy` for that one name |
| `DIR holds NAME, which the list of this run does not name` | the operator: the file, on the host the output file names | copy it home if it matters, then `unlink` it by its full path; never the directory |
| `FILE is not the file whose SHA-256 this run holds` | the operator: the file and its hash; a staged file that changed is a finding | written into the run's folder first; then `unlink` by its full path |
| `create once more did not pass`, then `STOP zroot/hfs-canary... is on f3 and was not there before prepare` (E1) | the operator: the answers of `undo-create` and `undo-dataset` in `cleanup/` (no room, a job that covers the dataset, a failed `zfs create`), and `zfs get org.homelabfs:canary-run,org.homelabfs:canary-mark` of that name | what the refusal names (room in the pool; zrepl's line and restart); then `cleanup`. The keep directory stays until then: its journal is what allows the destroy |
| `canary-dataset.sh`: `the journal's last line was cut` (only a power cut of f3 leads here) | the operator: the last lines of `/var/tmp/hfs-nfs7-keep/RUN/dataset.journal` on f3, and `zfs get guid,org.homelabfs:canary-run,org.homelabfs:canary-mark` of `zroot/hfs-canary` and `zroot/hfs-canary/RUN` beside them; the answers go into the run's folder first | the line is ended, nothing else: `printf '\n' >>/var/tmp/hfs-nfs7-keep/RUN/dataset.journal`. No line is removed, completed or made up. Then `cleanup`. A cut line that names less than was made is made good by `create` once more; if a tool then refuses for a guid or a mark, nothing more is typed: that is a finding, and the dataset stays |
| `canary-dataset.sh` refuses because the run's dataset is not mounted (`zfs create` made it and could not mount it, or a destroy was cut) | the operator: `zfs get mounted,mountpoint zroot/hfs-canary/RUN`, and that `/var/tmp/hfs-nfs7-RUN` is an empty directory or absent | `zfs mount zroot/hfs-canary/RUN`, that one name; then `cleanup` |
| `jail hfsnfs7 is up with another path`, `... after this run's rollback came to its end`, or a table or connection `was not made by this run` | the operator: which run it is (`owed`, the lock) | nothing: it is another run's, and that run's own cleanup takes it |
| `the journal names steps that this cleanup cannot undo` | the author of that step (CN6, CN7) | that step's own undo, then `cleanup` |
| `this run stopped Rocky` | the operator, by the run sheet ([Lab-operations](../../Lab-operations.md)) | the run sheet's start of Rocky, once f3 has swap 0 and 13 GiB |
| `the journal is gone or empty, but its folders ... are there` | the operator: git, another copy | the journal back in its place; no command runs without it |
| `the hosts are not as before prepare`, and the difference is not the run's | the operator | `kept`: it writes the difference into `KEPT.md` |
| `RESULT PINNED cleanup` | the operator: Rocky's mounts ([NFS-guest-path](../../NFS-guest-path.md)) | the unmount by the client tool; Rocky is never stopped for it |

**What `cleanup` cannot take away by itself** (fourth look at tk5) is all in this table: the dataset with a snapshot,
the dataset that is not mounted, an epair with its first name, the parent alone after a `create` that is refused,
everything on f3 while another run's jail is up, and a run marked `differs`. In each of them `cleanup` stops, says
so and keeps the journal; a person does the one thing of the row, then `cleanup` ends well.

**What stays by design, and no comparison says so:** the kernel module `if_epair`, if it was not loaded before,
stays loaded until f3's next boot. It does nothing without an epair; `state` does not read the loaded modules, and
no step unloads it.

## A canary that is kept

Decided: a failed canary that is kept gets an end. `cleanup` of a canary whose volume was served or is marked failed
stops the daemon, takes network and jail back, and leaves the volume, its dataset and f3's two directories. It writes
`kept WHY` and ends with `RESULT KEPT cleanup` (1). The run stays owed: nothing else starts.

`kept --run RUN --apply` is the person's command, after looking. It must run at a terminal, and the person types the
run's name there. It takes the lock, reads again that no mount is left and nothing runs, reads what is in `/var/tmp`
of both hosts, writes `KEPT.md` (what stays and where, the difference if there was one), then `closed-kept` and
`undone` into the journal. **It removes nothing.** After it:

- the run is owed no more (the lock, B8);
- its name, its dataset and its directories stay refused: B13 takes a run name once, and the dataset tool refuses a
  dataset or a mount point that is there;
- B13 of a later canary passes over the run directory and keep directory of exactly this run, found by its folder's
  journal (`closed-kept`, nothing owed). The dataset's quota still counts in B11;
- W0 of an NFS window still refuses the keep directory ([part 3](03-run-kind.md#not-done-here)): a person removes
  the kept things before the next window, when the finding is written. The dataset is not set read-only: no reviewed
  tool does that.

## For the watcher's author

What `vk5` (CN7) and the first start of the daemon needed from `cleanup` is built: the next section. Still theirs:
the holder, the namespace and the mount on Rocky (while a mount is left, `cleanup` ends as `PINNED`), and a name
with `hfs`, `homelabfs` or `canary` for every transient unit, else the comparison after `cleanup` does not see it.

## The daemon and its watcher

Task tk5, the step after `vk5`: the calls of [part 6](06-watcher.md#the-calls-the-driver-must-make), built and played
off the lab; none ran on a host. Every action is dry without `--apply` (reads only, status 3). The driver sends **no
signal of its own**: a daemon is ended by `nfs7-serve.sh fail` or `stop`, whose proof decides, and by nothing else.
It touches nothing of f3's or Rocky's configuration; zrepl's line and `da0` stay as the plan says.

**What `plan` records now.** `plan.json` also holds `binary_sha256` (the program's hash), `watch_hours`,
`pace_seconds` and `min_rounds`, as [part 5](05-evidence.md) reads them. They come from `canary-values.json`, beside
the four values: `watch_hours` 1 to 25 (24), `pace_seconds` 1 to 3,600 (300), `min_rounds` 1 to 300 (nine tenths of
the rounds that fit, 259). A number out of its range refuses the plan. `canary-watch.sh` is an artifact; `prepare`
stages it beside `nfs7-serve.sh` with its hash, and `cleanup` takes it by that hash.

**`driver.log`.** Every action with `--apply` writes what it says into `driver.log` of the run's folder, after a line
`== TIME ACTION RUN`; a dry run and a read-only action write nothing there. The last line of a run that ended well
is `RESULT PASS cleanup RUN ...`, with the run as a word of its own, which is what the evidence check reads (D43,
D58). A line that names another canary's run (a debt of an earlier run, a foreign jail) stays in the log, and the
evidence is then `INCONCLUSIVE`, rightly. A closed run writes nothing more.

**`taken.list`.** `take NAME FILE` copies a file that names neither its run nor its time into the evidence under
NAME and appends `TIME RUN SHA256  NAME` (D44). A name is taken once. Taken again with the same bytes, nothing is
written; with other bytes the first stays, the later bytes are kept beside it as `NAME.later-TIME`, and the driver
says so: a name that the list does not have makes the evidence `INCONCLUSIVE`, so a second taking never lies unseen.
Taken in this step: `nfs-status.json` (in `watch`), `daemon.log` and `metrics.prom` (in `unwatch`, or in `cleanup`
if there was none).

**Not on f3 yet (2026-12-25):** the review of the seam between the driver and the real tools (`REVIEW-tk5-watcher.md`, branch `tk5-review-5`)
asks for eight cures first (F0, F2 to F6, F9, F10), and a run that was planned before them is never watched.

**`watch --apply`** begins the canary's serving. Refused unless `prepare` passed (`settled` in the journal), no
daemon was ever started for the run, and no `cleanup` began. It takes the lab's lock as `prepare` does: **while
another run owes its end, no daemon starts**. Then it reads both hosts again and B9 and B10 must be true (swap 0,
Rocky's state), however long ago `prepare` was; else `RESULT STOP watch` and nothing was started.

| # | Journal step | Calls | Good |
|---|---|---|---|
| 1 | `daemon` | `nfs7-serve.sh start --apply`, then `status` | status 0; `ALIVE yes`; within 30 s an `NFSSTATUS` line with `"serving":true` and the plan's `binary_sha256` (the daemon hashes its program after its ready line), taken as `nfs-status.json`. Another hash ends the start; no line, or one without the hash, is not taken |
| 2 | `watcher` | `nfs7-serve.sh heartbeat --apply`, then `canary-watch.sh start --dataset zroot/hfs-canary/RUN --end EPOCH --apply`, then its `status` | `PASS watcher PID of RUN runs`; `GUARD the watcher` and nothing behind it |

EPOCH is now plus `watch_hours` and one hour more, for the clean end (at most the watcher's 26 h); the journal gets
`watching end=EPOCH`. It ends with `RESULT PASS watch RUN`.

**No daemon without its watcher.** If step 2 fails, is refused or is cut (`not known`), the driver at once calls
`nfs7-serve.sh stop --pin clear --apply` (step `daemon-stop`; nothing is mounted yet). **A start whose answer is
lost** may have left a daemon: `start` goes on without its `ssh` (it ignores `HUP` and a closed pipe from the launch
on, so the dead-man is started). If the stop is lost too, the driver reads the host once more before it says anything
about the dead-man: `DEADMAN runs` and it says that the dead-man ends the volume after 120 s; else that this is not
known, or that nobody guards, with `look --apply` as the command. `watch` cannot be run a second time.

**`look`** reads `canary-watch.sh status` and `nfs7-serve.sh status` (reads only) into `look-TIME-PID/` and says one
of these, the first that holds. With `--apply` it also makes the call of the third column.

| The two status texts say | `look` says | Reading | With `--apply` |
|---|---|---|---|
| one is not whole; no single `ALIVE` line; `ALIVE yes` without a `MODE` | `RESULT NOT KNOWN look` (4) | firm | nothing; look again |
| `ALIVE no` | `RESULT DEAD look: no daemon of the volume lives` (1) | twice | nothing to end; `cleanup` |
| `MODE refuse-all` | `RESULT ENDED look: the canary's daemon is gone, a refuse-all server stands in its place` (1) | firm | nothing; `cleanup` |
| `NOTENDED` not `no` | `RESULT END IT look: the watcher could not end the volume` (1) | firm | `nfs7-serve.sh fail --apply` |
| `"serving":false` or `"domain_closed":true` | `RESULT ENDED look: REASON` (1), REASON from `ENDED`; with `host:` first: `cleanup AT ONCE: only it frees the daemon's memory` | firm | nothing to end; with a REASON the journal gets `ended-by-watcher REASON` |
| `ENDED` not `no`, and the daemon serves | `RESULT END IT look: the watcher wrote its end, but the daemon serves` (1) | firm | `fail` |
| `WATCHER not known`, `DEADMAN not read` or `GUARD not known` (a `ps` gave no answer) | `RESULT NOT KNOWN look` (4) | unread | nothing |
| `GUARD nobody ...` | `RESULT END IT look: nobody guards` (1) | twice | `fail` |
| no `NFSSTATUS` line that has `serving` and `domain_closed` | `RESULT NOT KNOWN look` (4) | unread | nothing |
| `WATCHER` not `runs`, with no `unwatch` begun | `RESULT END IT look: the watcher does not run` (1) | twice | `fail` |
| `HEARTBEAT` 120 s old or more | `RESULT END IT look: no heartbeat` (1) | firm | `fail` |
| `HEARTBEAT` not readable, or more than 5 s in the future | the same | twice | `fail` |
| `GUARD the watcher; NO dead-man behind it` | `RESULT END IT look: no dead-man` (1) | twice | `fail` |
| none of these | `RESULT GOOD look` (0); `READONLY` and `SWAPWARNING` are said beside it | firm | - |

**`look` never ends a canary on one unclear reading, and never says that something ended without proof; but what
nobody guards is not left for ever** (review 5, part 2: S1 to S7). It reads up to three times, 5 s apart. A *firm*
row decides at once. A row marked *twice* decides when a second reading misses the same thing (`GUARD nobody`
counts for the watcher and for the dead-man; two different things, each missing once, do not add up); an *unread*
one is read again. `ALIVE no` beside `WATCHER not known` or `DEADMAN not read` is unread, in a reading and after a
`fail`; an `ended` file with no watcher, no dead-man and no `NFSSTATUS` is END IT, twice (review 7, U1 to U3). Three readings that do not settle are NOT KNOWN, with the sentence that the dead-man acts by itself only if
`DEADMAN runs` was read. A daemon that hangs with `GUARD nobody` is so END IT, not NOT KNOWN; one `ps` without an
answer in `nfs7-serve.sh status` (`ALIVE no`) is not DEAD. A heartbeat up to 5 s in the future is a clock set back,
as the watcher takes it. **`look --apply` takes the lab's lock before its first reading** and holds it to its end:
while a `watch` or `unwatch` of this run holds it, `look` only reads and says `Nothing was done`; with another
holder it acts without the lock. **A `fail` that finds no live daemon** proves no end: the status is read once more,
and only `ALIVE no` there is said as "no daemon lives"; else `RESULT NOT ENDED look`, no signal was sent, look
again. `look` and `unwatch` refuse a closed run (journal ends with `undone`) without a call, as `cleanup` does.

After a `fail` the journal has `intent end-volume` and its result, and the last line names `cleanup`. One whose answer is lost is said as not known, one that fails otherwise as `RESULT NOT ENDED look` (1): a person
looks at f3 with the lines of `status`; the driver has no second way and sends nothing itself. `READONLY` is said,
not acted on: the workload's call is not built (below). `status` shows the same lines and the same judgement
after its own, and changes nothing.

**`unwatch --apply`** is the clean end. First `pin-check` must say `NOT PINNED` (else nothing is begun, status 3).

| # | Journal step | Call | Good |
|---|---|---|---|
| 1 | `watcher-stop` | `canary-watch.sh stop --apply` | `PASS no watcher of RUN runs` |
| 2 | `daemon-stop` | `nfs7-serve.sh stop --pin clear --apply` | status 0, within the 120 s that no heartbeat comes |
| 3 | `watcher-finish` | `canary-watch.sh finish --apply` | status 0; on a second call its refusal `has its end line` |
| 4 | `take` | the watcher's files, `metrics.prom`, `daemon.log` | each whole, by the hash the host gave |

Step 4 puts `watcher/minutes.jsonl`, and `ended`, `not-ended`, `watcher.log`, `state`, `swap-warning`, `read-only`
if they are there, under `watcher/`; the one file `watcher/metrics/*.prom` as `metrics.prom`; the volume's logs as `daemon.log`. What is no plain file on the host is said and left there, and the others come. It
ends with `RESULT PASS unwatch RUN`. Run again after a cut it goes on: each call is good a second time. Between 1
and 2 the dead-man would end the volume after 120 s; that makes the canary a failed one, not an unsafe one.

**`cleanup` knows these steps.** With `watcher` in the journal it first calls `canary-watch.sh stop --apply` and takes
the files of step 4, unless a `take` passed before (a later `stop` writes into the logs again); then, as before, a volume that was served is stopped and **kept** with its
dataset, and a person closes the run with `kept`. So in this step every canary whose daemon ran ends as kept: the
driver has no verdict. A cut call of a watcher step is `not known`, as any other. The look for calls that still run is made up to three times, 5 s apart, and does not count a `status` of the staged `nfs7-serve.sh`: the watcher asks it every 10 s.

**A cut between two steps**, each played in the tests before and after the call: `daemon`, `watcher`,
`daemon-stop`, `watcher-stop`, `watcher-finish`, `end-volume`, and the fetches between them. After each, `cleanup`
ends with the daemon and the watcher gone, or says what it does not know.

**Left open, with the names the next steps use.** Nothing of this is built here.

| Open | Whose | The hook |
|---|---|---|
| F1: `guestgate-f3.sh kill9`, then `nfs7-serve.sh start` | CN8 (`wk5`) | journal step `F1`; `start` gives the first heartbeat of the new lifetime, the watcher takes it as new; no call to the watcher |
| F2: the run's epair down for 60 s | CN8 | journal step `F2`; no call to the watcher |
| F3: Rocky restarted | CN8 | journal step `F3`: `canary-watch.sh stop --apply`, the daemon's clean stop and `release` within 120 s; afterwards `nfs7-serve.sh heartbeat --apply`, then `canary-watch.sh start --dataset DS --apply` with no `--end` |
| `failures/Fn.json`, `Fn-check.out` | CN8 | written on f3, taken with `take` |
| The smoke, the mount, the paced workload's unit, `READONLY` passed on to it, the kernel log | a step of CN5 after CN8 | journal steps `smoke-before`, `restart`, `smoke-after`, `stop-workload`, `remount`, `final-check`; `restart` uses `unwatch`'s steps 1 and 2 and `watch`'s step 2 without `--end` |
| The journal in the form of part 5 (`check`, `prepare`, ... each once), `clocks.json`, `state-before.json`, `state-after.json` | the same step | `take` is there for the two states |
| A verdict that lets a served volume go (`mark --passed` after `canary_eval.py` says `PASS`) | the same step | until then: kept |

`cleanup` undoes none of `F1` to `F3` or of the workload's steps: a journal that names one stops it, as before.

## Before the first prepare

All read-only, in the reviewer's order (D5). Each is one command from the checkout, after `plan --apply`; each keeps
its answers in a new folder of the run's evidence directory. Stop at the first surprise; keep the answers as test data.

| # | Command (`tools/lab/canary-window.sh ... --run RUN`) | Passes with | Answers in |
|---|---|---|---|
| 1 | `check` | `PASS check`. Until the values of B4 to B6 are set and zrepl's line is in: `STOP` for exactly B4, B5, B6 and B11 (and B10 while Rocky's bhyve is old or f3 swaps) | `check-TIME-PID/` |
| 2 | `state`, twice, a day apart, and once in a normal hour of the cluster | `RESULT FIRST state`, then `RESULT SAME state`. It compares with the last folder that has both hosts' answers | `state-TIME-PID/` |
| 3 | `texts` | `RESULT READ texts`: no call, `VOLUME absent`, every file `absent` | `texts-TIME-PID/` |
| 4 | `dry-dataset`, after zrepl's line and its restart | `RESULT PASS dry-dataset` | `dry-dataset-TIME-PID/` |
| 5 | `dry-net` | `RESULT PASS dry-net` (the jail's dry run, then `prep-net` without `--apply`) | `dry-net-TIME-PID/` |
| 6 | `prepare`, then `cleanup` (both without `--apply`) | `RESULT DRY RUN prepare`, status 3 (status 1 while `check` stops); `RESULT DRY RUN cleanup`, status 3, no `PINNED`, no call running, and `no journal yet: nothing to undo` | `check-TIME-PID/`, `cleanup-dry/` |

None of them takes the lock, writes a journal or sends `--apply` to a tool. On a host they run reads and the tools'
dry runs. Run on f3 and Rocky on 2026-12-25 with `efdbb22a`: as in the table, `state` twice `SAME`. `nfs7-rocky.sh` makes and removes its own temporary directory on Rocky in every action, also in `pin-check`
and in a dry run. The first changes after them are the reviewer's: the dataset tool alone, under a run name of its own.

## The keep directories

A canary has, on f3 and on Rocky, a keep directory `/var/tmp/hfs-nfs7-keep/RUN` (the tools' journals) and a run
directory `/var/tmp/hfs-nfs7-RUN`. W0 of every later NFS window refuses while one is there
([part 3](03-run-kind.md#not-done-here), C3 of the review of `rk5`). Who takes them away:

- **After a canary whose volume was never served: the canary's own `cleanup`**, on both hosts, before it writes
  `undone`: it copies the journals into the evidence directory, compares the copies, removes the two keep
  directories and Rocky's run directory, and f3's run directory goes with the dataset (`canary-dataset.sh destroy`).
- **After a canary that is kept: a person**, after looking. The tools remove nothing of it: the volume, its dataset
  and f3's journals stay. Until the person's `kept`, nothing else starts. After it, a later canary may start; the
  person removes the directories on f3 when the finding is written, and before the next NFS window.
- B13 of `check` is not true while a run directory or a keep directory of any other canary, or the marker of a pin,
  is in `/var/tmp` of f3 or Rocky, and it names the directory and who removes it. A finished window's directories
  stay, as its W0 accepts them.

## Decisions

Defaults taken for open points (safest first; a review may change them).

| # | Question | Default |
|---|---|---|
| T1 | `plan` and a dry run | `plan` writes only with `--apply`; without it, status 3. It refuses no program: B4 to B6 are `check`'s |
| T2 | Where B4 to B6 get their values | `docs/lab/canary-values.json`, four values, all unset in the repository: so no canary passes `check` before a review set them |
| T3 | The record of the full suite (B4) | a text file with `commit:`, `command:`, `result:`; no such record had a fixed form |
| T4 | B6, "if the daemon changed since r9" | not asked: G1, G3 and G8 must have passed with exactly this program, always |
| T5 | Which journals `check` reads itself | the canaries', the windows' and the gates'. The committed journals of r3, r5 and r9 end without the later rule: accepted by folder name and SHA-256 |
| T6 | A read that ssh lost | tried three times, as the gate's reads; a tool's answer and a cut call are not tried again |
| T7 | The evidence of B1 to B3 and B7 | fixed names in the driver, read below the checkout that made the plan; a later run of one of them is a change of the driver |
| T8 | `check` after `prepare` | not true (B13, this run's own journal): `check` is for before `prepare`, `status` for after |
| T9 | Where `prepare` ends | before the daemon's first start. No `start`, no namespace, no mount: they belong to the step that also runs the watcher (CN6, CN7) |
| T10 | A changing call that was cut off or lost | not known: never tried again by `prepare`, nothing after it; `cleanup` first looks whether it still runs. ssh's 255 counts as cut for a changing call (for a read it is tried three times) |
| T11 | A volume at `cleanup` | never served: marked passed and removed. Served or marked failed: kept, with its dataset. The verdict over a served volume is CN6's |
| T12 | The hosts after `cleanup` | compared with the read before `prepare`; a difference stops, and only a person closes it (`kept`) |
| T13 | `kept` | a terminal and the typed run name; no argument or environment replaces them. It removes nothing and sets nothing read-only |
| T14 | A step in the journal that `canary-steps.sh` does not write | `cleanup` undoes nothing and stops |
| T15 | The wait for the snapshot job | 660 s in `prepare`, then `verify`. A shorter `CANARY_SNAP_S` is said in the last line as "not a lab run" |
| T16 | Rocky's bhyve older than 12 hours (B10) | not true; the restart is a person's or the window's operator's |
| T17 | A path in the removal list (finding 9) | refused if it begins with `/` or holds `..`. Not asked: that it begins with the run's directory; every caller's does |
| T18 | `closed-kept` (finding 10) | counts only with the SHA-256 of the `KEPT.md` that is in the folder |
| T19 | f3's listeners in the comparison | TCP only |
| T20 | The end time given to the watcher | `watch_hours` and one hour; `watch_hours` at most 25 here, though part 5 reads up to 48: the watcher takes at most 26 h |
| T21 | `min_rounds`, if the values do not give it | nine tenths of `watch_hours` at `pace_seconds`, at most 300 |
| T22 | What `look --apply` does after it ended the volume | it names `cleanup` and does not run it: one action, one thing. For a reason `host:` it says "at once" |
| T23 | A served volume after a clean `unwatch` | kept, as every served volume: no verdict in this step |
| T24 | A file taken a second time with other bytes | the first stays in the list; the later one lies beside it under a name the list does not have |
| T25 | The watcher fails to start, or its start is cut | the daemon is stopped at once by `nfs7-serve.sh stop`; the driver does not try the watcher again |
| T26 | A daemon that is dead, or lives and does not serve (review 5, F2, F8) | never GOOD: `DEAD`, or `ENDED`; an `ended` file with a daemon that serves is END IT |
| T27 | A reading in which something is only missing (F6) | NOT KNOWN for a `ps` without an answer; END IT for a missing watcher or dead-man only after a second reading |
| T28 | `look --apply` beside a `watch` or `unwatch` of the same run (F9) | reads only |
| T30 | A reading of `look` that is unclear (S1 to S7) | never acted on alone: firm, twice or unread per row; the lock is taken before the first reading |
| T29 | `watch` while another run owes, or long after `prepare` (F10) | refused as `prepare`; B9 and B10 are read again |

## Not checked

- `check` ran once on f3 and Rocky; its plays in the tests are those answers, with swap set to 0 and the sections
  added that the driver reads since (`== age`). `ps -o etimes=` on f3 was never read for real.
- **`prepare`, `cleanup` and `kept` ran on no host.** `nfs7-jail.sh`, `nfs7-rocky.sh` and `nfs7-serve.sh` are played
  as changes of files with the tools' last lines; the dataset tool runs on its model. The two state texts were read
  twice, 60 s apart, on the real hosts (2026-12-25): f3 the same, Rocky differed only in the reader's own session,
  which is left out since. Not shown: the same over a day (`state` is the command for it), that `jail rollback` and `rollback` answer a second call as the play does, how long `used` takes to fall.
- **`watch`, `look` and `unwatch` ran on no host.** `test_canary_watchsteps.py` plays both tools as files;
  `test_canary_review_seam.py` (review 5) runs the driver over the real `nfs7-serve.sh` and `canary-watch.sh` on
  this machine, with a fake program, `daemon(8)` and jail and short times, and stays in the tree for the seam. Not
  shown: FreeBSD, the real program's `NFSSTATUS` and how soon it has its hash, that `start` outlives a lost `ssh`
  on f3 as it does a closed pipe on Linux. Another run's debt in `driver.log` was not played.
- A kill is played at each changing call, before and after its effect. Inside a tool's own run: a staging with half
  of its input, and the three moments of a cut `create` (by lines taken out of the tool's journal, the reviewer's tests).
- The staging command and the four read-only actions ran on no host: `sha256 -q` on f3 and `sha256sum` on Rocky, the
  rename, and the command inside single quotes through f3's `tcsh` (the reviewer's test of that needs `tcsh`, which
  this machine does not have: skipped here).
- `check` does not run the judge; the joint verdict of B3 was made once, off the lab, from the committed evidence.
- What `ps -o rss=` shows for Rocky's bhyve on f3, and the real answers of `left` and of both lists of `/var/tmp`:
  first seen in the one real `check` (C8).
- B11 ran on the model of ZFS only (`canary_zfsmodel.py`), as the dataset tool's own tests.
- The test of a results folder that cannot be listed is skipped when the tests run as root, as they did here.
- A call that hangs past its `SIGKILL` (a suspended pool) was not played; B13's look for a running `zfs` is one line of `ps`.
- `kept` was played with a pseudo-terminal; that a person reads `KEPT.md` before the next run is not checked by anything.

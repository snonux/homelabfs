# Old workspaces on a local VM pair: run sheet (fl5, D6)

> **What:** the last condition of [old workspaces](../spec/Durability/06-old-workspaces.md#not-done) before
> `remove_old_workspaces` may be on by default: `nfs-serve` in a jail under `nfs-supervise`, on a full ZFS
> dataset, through clean restarts, a SIGKILL and a snapshot. **When:** before running or reviewing it.
> **Sections:** where, and what it does not show; what runs; the order; PASS; before the run; the run;
> after it; if it stops; what only the run can show. This summary is not normative; the text below decides.

**Run r4 of 2026-12-26 is the one that counts: it passed** ([its evidence](results/20261226-old-workspaces-pair-r4/README.md), [its review](../reviews/20261226-fl5-pair-r4.md)). Each
start with data served within 4 to 5 s of the signal, `second-kill` within 11 s, with a journal of 75 MB on a quiet laptop. It says nothing of a longer
journal or a slower disk, and no longer counts when the start or the removal changes again. It has all steps: two kills in a row, `first-kill` and `second-kill` (task 7m5, condition
E5 of [r2's review](../reviews/20261226-fl5-pair.md)), and a kill while Rocky writes, `room` to `clean-5`.
**What r4 did not play**, because a good run cannot: a start that is refused after two kills, with `LAST` after it (G3, G4), and a start over 15 s (`MIXED`, E4).
Of the write that failed at the kill it has a new file only, not a write over an older block (G2).
r3 of the same day, before the last change of the start, passed too. r1 and r2 do not have the new steps, and the judge says so of both; r1's times count for nothing.
It is a **local pair, not f3**: no lab host is contacted, and the scripts refuse a machine that is no VM guest.

## Where, and what it does not show

| | |
|---|---|
| FreeBSD 15.1 VM with ZFS, `10.99.0.1` | the daemon, in the jail `hfsoldpair`; a new dataset `POOL/hfs-RUN` with a quota of 256 MiB |
| Rocky 9.9 VM, `10.99.0.2` | the kernel's NFS client, with the hard mount of the [NFS6 profile](../NFS6-result.md) |
| The laptop | the driver, with one command prefix for each VM. The two VMs never talk about their turns |

**Decided (default, 2026-12-25): the pair counts as D6's lab window**, because the condition is about ZFS, restarts and
the time limits of `tools/lab/nfs7-serve.sh`. The reviewer of the evidence has the last word. **The key stays off by default**
whatever comes out. Not shown: **f3's disk speed** and its pool, which others use too; bhyve, `pf`, a VNET jail; a power cut
(task o55 has those); a full history; other sizes of volume; a start after a kill **and** a snapshot,
which the spec says is refused.

**Not shown either: a removal at the dataset's own quota.** "Full" here means that no command that grows the volume gets in: the disk
reserve is still free when each removal begins. The way for not one free block (the removal takes `progress` away first, since ZFS refuses the
rename) never runs. A step for it is not cheap: with 0 bytes free the next start needs the space of two old workspaces that may go, and
this run never has two. `TestZFSFullDatasets` has that way on ZFS, without the daemon.

## What runs

- The product's own `homelabfs`. Its supervisor serves a volume only for a CSI stage, so there is also a claim store and a
  guest that asks for the stage. Both are roles of the test binary `hfs-lab` (`TestGuestVMLab`), as in the
  [guest_vm window](Guest-vm-window.md). So **three files are built, not one**.
- The jail shares the VM's network stack and has only `10.99.0.1` and `127.0.0.1`. That is enough here: nothing filters the wire.
- The configuration is the run's own, with `"remove_old_workspaces": true`. Keys, records and claim store are outside the small dataset.
- **No shared secret decides whose turn it is:** the driver runs one command after the other, but for `writes`, which it runs beside Rocky's. The stage needs a client key.
  It is made for the run, ends after 24 h, goes through the driver's memory to Rocky, and is written neither on the laptop nor into the evidence.

## The order

Rocky mounts only for its own turn and unmounts before the next step, so each read comes from the daemon and not from its cache. In `writes` alone both run at once.

| Step | FreeBSD | Then Rocky |
|---|---|---|
| `begin` | dataset, jail, volume, supervisor, first start | takes the stage; writes files of 4 KiB to 1 MiB, each with `fsync`, until 4 KiB get `ENOSPC`, and keeps each SHA-256 |
| `full` | reads the space: the dataset must be what is full, and not the budget | reads all |
| `clean-1`, `clean-2`, `clean-3` | SIGHUP to the supervisor, its planned restart: SIGTERM, a clean end, a new daemon | reads all |
| `kill` | SIGKILL to the daemon; the supervisor refuses; SIGHUP starts the next one | reads all |
| `clean-4` | SIGHUP | reads all |
| `snapshot` | `zfs snapshot`, then SIGHUP: it serves, and the snapshot holds what this start removed | reads all |
| `held` | SIGHUP again. **It must be refused:** the space does not come back while the snapshot is there. The daemon waits 10 s and ends; the supervisor refuses | nothing: every call would get an I/O error |
| `freed` | `zfs destroy` of that snapshot, which the run made itself, then SIGHUP: it serves | reads all |
| `first-kill` | as `kill`: SIGKILL, refuse-all, SIGHUP. There is room for one more workspace, so the start is an ordinary one, and the killed one stays | reads all |
| `second-kill` | the same again at once: two killed workspaces, and room for no third. **The slowest start there is**, see below. If it is refused for want of space, that is written down and SIGHUP goes out once more | reads all |
| `room` | the quota grows by 384 MiB: a full volume takes no write | - |
| `writes` | **both at once:** after 80 s of Rocky's writes, SIGKILL to the daemon. The supervisor refuses, and stays so | mounts and writes, each write with `fsync`: over 64 blocks of one file, and each fourth a new file. The first error ends it |
| `written` | SIGHUP: the start after that. The older evidence goes, the workspace of the daemon that died in the writes stays | reads all, then each place that a write went to, also the one that failed |
| `clean-5` | SIGHUP: that workspace goes too | the same, gives the stage back |
| `end` | SIGTERM to the supervisor, which stops cleanly; claim store and jail go. The dataset stays | - |

**`clean-4` is one start more than the task asks for.** After `kill` a full dataset holds two workspaces. The rule lets the
evidence go at the start after the next clean stop, and only then is there room for another one. A snapshot before that holds both, and the next
start is refused, [as the spec says](../spec/Durability/06-old-workspaces.md#run-on-zfs). **`held` and `freed` are the review's one start later:**
the first start under a snapshot serves, and only the second shows what a snapshot job does to a full dataset. `clean-4` is also the hardest start: it has no room, removes the evidence first
and waits for ZFS to give the space back, all within the limits.

Every step records: the VM's boot time, the PIDs, the workspaces before and after with their markers, the free bytes at once and when ZFS has
settled, the seconds, the supervisor's states and the daemon's log. Each start also has the load beside it: once a second the daemon's age and CPU
time, the VM's CPU ticks and the free bytes (`CPU` lines), and `zpool iostat` with its waits (`DISK` lines). `begin` times SHA-256 of 256 MiB.
Both `facts` have the VM's clock and its own address.

## PASS

`old_workspaces_judge.py` says PASS only if the evidence shows all of this. What is missing is a FAIL.

1. **Each start but `second-kill` serves within the limits:** at most 15 s from the daemon's launch (`READY_S`) and, for a clean restart,
   at most 15 s from the signal to the end of the old one (`STOP_S`). The clock has whole seconds, so each time counts one second more than was read.
2. **No acknowledged file is lost:** after each start, and before the first, every file has its size and SHA-256.
3. **The volume was full by its disk:** Rocky got `ENOSPC` for 4 KiB, no more than 2 MiB over the reserve were free, and the budget was not used up.
4. **Old workspaces go:** after each clean restart only the new one is there, and the log names each one that went.
5. **The evidence of the kill stays as the spec says:** after `kill` the killed workspace is there with its marker `WORKSPACE`, its `progress` and
   all its files, and the log says why. After `clean-4` it is gone, and the log says so.
   After `first-kill` the same as after `kill`. After `second-kill` the older evidence is gone as the only one, and its removal began before the start (it may end beside the daemon, as `REMOVING`, if its 3 s cut it); the last killed one is
   there as the kill left it, also after a start that was refused.
6. **The snapshot holds the space:** after `snapshot` it is there, alone, with bytes of its own; `held` is refused for want of space and leaves the
   workspace that served last; `freed`, without the snapshot, serves with every file.
   **The space of an old workspace comes back:** what a start removed after it served is free when ZFS has settled, no less than the files had.
   `LAST` names the workspace that served last, before each step. The refused start of `held` left the last workspace its `progress`, its files and their bytes.
   **Nothing of the writes is lost:** `writes` has 100 acknowledged writes or more, the first of them 60 s or more before the kill, and then one that got `EIO` from the kill
   ([by which clock](#which-clock)). After `written` and `clean-5` each place has the bytes of its last acknowledged write. Where the write that failed went, `written` may read its bytes or what was there
   before (for a new file: none, or an empty one), and **`clean-5` must read the same**. The dead daemon's workspace stays whole in `written` and goes in `clean-5`.
7. **The log has nothing that nobody expected.** Every line of the supervisor's, the daemon's and the claim store's log must be one that
   `tools/lab/old_workspaces_log.py` names, in a step that may have it. An ERROR, a WARN, a panic or an unknown INFO is a FAIL. The only ERROR lines
   expected are those of the refusals in `kill` and `held`, and the claim store's own when it is told to end.
8. The VM did not boot in between, one supervisor lived through all, each daemon is another
   process, and it is the program of the plan. All of it is of one run and one dataset, the clocks of the VMs are at most 60 s apart, each
   time lies in its turn on the laptop, and each file's bytes are those that the run's name makes.

## What a red of the 15 s means

**Said before the run: `clean-4` may well be red, and that is then a finding and no fault of the scripts.** Without a disk a start took 9 to 10 of the
15 s. `clean-4` also has to remove the killed workspace first and wait until ZFS gives the space back. So:

- a red in `clean-4` alone says: **with the key on, a full volume may not come back within `READY_S` at the start after a kill's clean stop.** The verdict is
  FAIL, D6 stays open, the key stays off. It loses no data, and the daemon still served later if the step ended with `RESULT OK`;
- then either the start gets faster or the limit is decided anew, with a reason. The limit is not raised to make this run pass;
- a red in a `clean-1..3` or `begin` is about each start, and has nothing to do with the removal.

### Two kills in a row, said before the run

**A red of the 15 s in `second-kill` is expected with the program of r2, and may come with a faster one too.** With no room, and only killed workspaces there, a start
waits 7 s for late space before it takes the older evidence, and then up to 3 s for the space of that. Only then does it build its own, which took r2 about 8 s,
with the reading of the journal before it. So it reckons to 15 s before anything of ZFS or of the laptop is slow, and to 18 s with the whole wait.
6m5 makes the reading shorter and leaves the 7 s and the 3 s. Therefore, decided before the run:

- **the step measures.** Its time makes no FAIL. The judge's `TIME second-kill, measured` line has the seconds, and how many of them had gone when the older evidence was gone.
  A PASS with such a red reads `RESULT PASS ...; BUT over 15 s, as measured: second-kill`;
- **a start that is refused once** makes no FAIL either, and no data is wrong: the spec allows it when the space comes later than 3 s. But it is no slow start: the export
  answers I/O errors until somebody sends SIGHUP; on f3 that is a person. So the result line and the README name it: `RESULT PASS ...; BUT REFUSED once for want of space, and the export answered I/O errors
  until one more SIGHUP: second-kill`. If the second start is refused too, the run stops;
- what a red means for the key: **after two kills on a full volume the export is away for longer than the 15 s of `nfs7-serve.sh`**. No data is at risk. It says nothing against the product's own
  limit, `nfs_ready_timeout_ms` (120 s by default), which must hold the 10 s and the start. The owner reads the number before the key is on by default;
- what is a FAIL all the same, however fast it was: a file lost, the last evidence touched, the older one still there, or a refusal for another reason than space.

A start of more than a minute has the supervisor's ERROR `nothing may answer the export: the daemon is starting or ending`, once a minute. The judge counts it as time.

**The verdict has two halves**, for each run: `DATA AND EVIDENCE right` or `wrong`, and `TIME within` or `over`, with the steps. A FAIL by the time alone says so.

### The kill while Rocky writes

Before, each daemon that was killed had written nothing, so its index knew no more than the journal by construction. The rule's
[question 6](../spec/Durability/06-old-workspaces.md#the-rule), whether the journal has all that a workspace knows, was asked and could not fail. Here the index
has committed some of the writes: it does so once a minute, and Rocky has written for 80 s. `clean-5` then asks the question of that workspace. If the journal lacked its end, the log would
have an ERROR, the workspace would stay, and the run would be a FAIL. **What it does not show:** a journal that really lost its end. A kill alone does not take it, only a power cut can.

<a id="which-clock"></a>**By which clock.** The kill is read on FreeBSD, the first acknowledged write and the `EIO` on Rocky, and the two clocks may differ, up to 60 s. Both turns begin with a reading, beside the
laptop's own, so the judge sets both against the laptop's clock again there: what they slipped since `facts` (up to 30 s) does not count. **The margin for the rest is 5 s:** whole
seconds, the time of two connections, and a slip within this turn. So the `EIO` counts from 5 s before the kill to 30 s after it, and the first write must be 65 s before the kill, not 60. The
script kills 80 s after it saw the dataset grow, which leaves a good run 15 s.

On FreeBSD the judge compares the start and end of `begin`, `room` and `writes` with
the driver's corresponding timestamps. It also compares the first and last CPU samples
of the live daemon with the ends of `writes`, and the signal with the return of that turn.
All these offsets must fit inside one 5 s interval. On Rocky it checks the first reading
against both the error at the end of the turn and the next check's clock. A slow connection
or a slow return can cost the verdict. The samples cannot exclude a clock jump that
reverts between them. An `EIO` in the last 5 s before the signal can still pass.

The journal is a little longer in `written` and `clean-5` than before. Their 15 s count all the same, and a red of them alone says that length.

### Reading a slow start

The judge prints a `READS` line for each start over the limit. It is advice for the reader and never changes the verdict:

| Each second of the start in which | Reads as |
|---|---|
| the daemon used 0.6 s of CPU or more | the product's own work, which grows with the volume. Compare `cpu_of_sha256_256mib` with another machine |
| less, and on average a quarter of an operation or more waited for the disk | this VM's disk. It says nothing of the product; f3's disk decides |
| neither, in a start before which old workspaces went | the wait for ZFS to free the space: the design |
| neither, and none went | look at the lines, and at what else the laptop did |

It names each part that is a quarter of the start or more, and says `MIXED` if there are two. So told, r1's starts were half CPU and half disk: a start reads
the journal first and then writes the workspace.

**`LOAD` lines** say what else ran: before each step, and after the last, the driver writes the load of the laptop and of both VMs into `load.txt`, with the CPU
time that the laptop took from the VMs (`stolen` as Rocky counts it; for both, the time that QEMU's threads waited for a CPU). A number that is not there is
`unknown` and no fault. r1 and r2 have none of it.

## Before the run

In a clean checkout of the reviewed commit. The driver compares the commit in `homelabfs` with it.

```sh
mkdir -p /tmp/pair && export CGO_ENABLED=0
GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/pair/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.freebsd ./internal/daemoncli
GOOS=linux GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.linux ./internal/daemoncli
```

Do nothing else on the laptop during the run: a compiler beside it cost a start 3 s. The pool needs 1 GiB free, Rocky `nfs-utils` and `python3`. Each prefix must run one more argument as root in its VM, with stdin.

## The run

`POOL` is the pool in the FreeBSD VM. A run name is never used twice.

```sh
python3 tools/lab/old-workspaces-pair-drive.py --run old-pair-YYYYMMDD-rN --bin /tmp/pair --pool POOL \
    --freebsd 'ssh -o BatchMode=yes root@FREEBSD' --rocky 'ssh -o BatchMode=yes root@ROCKY'
```

It writes `docs/lab/results/YYYYMMDD-old-workspaces-pair-rN` and ends with `RESULT PASS old-pair-...` (exit 0) or `RESULT STOP ...` or
`RESULT FAIL ...` (1), or `REFUSED` (2: nothing was changed in a VM, and the run name is still free). Any other end is a STOP too.

**First the same line with `--facts` at its end:** it only looks. It names what is BAD: another release, no VM guest, `10.99.0.1` or `10.99.0.2` not on its VM or
not on one wire, a port in use, clocks more than 60 s apart. The run asks the same again before it makes anything.

## After it

A FAIL has a `README.md` too, with what is wrong. A STOP has none.

1. Copy the evidence, then clean the copy: `python3 tools/lab/evidence_scrub.py DIRECTORY`. Read it all the same: no names, addresses, serial numbers.
2. Judge the cleaned copy again: `python3 tools/lab/old_workspaces_judge.py DIRECTORY`. The verdict must be the same.
3. Commit it with its `README.md`, which the driver wrote, and with a line for that in `tools/docs/doc_index.py`.
4. An independent review reads the evidence and says whether the pair counts as D6's window. Only then "Not done" in the spec changes.

## If it stops

**Nothing is removed or repaired, and no step is repeated.** The dataset, the jail, the processes and Rocky's files stay for a person.
The evidence so far has the reason in its last file. If `writes` stops before its kill, Rocky writes on for at most 5 minutes; the driver waits for that, and it unmounts itself. It looks at that time only between two writes: one that
hangs on the hard mount has no end of its own. Then the driver gives up 15 minutes after it began, and the mount stays: see the next line but one. The next try takes a new run name, after the ports are free again.
A mount that is left on Rocky answers `EIO` as long as the supervisor lives: unmount it before anything on FreeBSD is ended.

When everything was read, a person removes it by hand, in this order. Rocky: `umount` of what is mounted from `10.99.0.1`, then the stage goes
back, or the supervisor refuses to end (`stop refused: a stage is recorded`):

```sh
ssh root@ROCKY 'exec python3 -I - unstage RUN' <tools/lab/old-workspaces-pair-rocky.py
```

FreeBSD: SIGTERM to the supervisor, the claim store,
`jail -r hfsoldpair`, `umount` of the jail's `dev`, `zfs destroy -r POOL/hfs-RUN`, then `/var/tmp/hfs-RUN` in both VMs.

## What only the run can show

Tried on 2026-12-25 without a VM: all of it with played hosts (`tools/lab/test_old_workspaces_pair.py`), and twice with the real `homelabfs`,
claim store and guest on Linux, with tmpfs in place of ZFS, stand-ins for the jail and FreeBSD's commands, and an NFS client in user space. Both
runs passed the judge: 294 and 295 files, 74 MB. On 2026-12-26 once more with `held` and `freed`, 295 files, PASS, also after the scrub; the space that the
snapshot holds was played there with open files, since tmpfs has no snapshots. **Each start with data took up to 10 s of the 15 s, and up to 13 s while a compiler ran beside it**,
without any disk. The time grows with the volume: with 137 MB in the workspace a start took 14 s.
A laptop's disk and ZFS come on top, so a FAIL of rule 1 is possible, and is then a finding and not a fault of the scripts.

Assumed of FreeBSD, and seen first in `begin` or `clean-1`:

- a jail that shares the stack binds and reaches `127.0.0.1` when that is in its `ip4.addr`;
- `daemon -p` and `jexec` keep the PID, and in the jail the supervisor finds its own program to start the daemon;
- `zpool iostat -y -H -p -l -T u POOL 1` has the columns that the judge reads: if not, the `DISK` lines are there and the rule on readings fails;
- in the jail `statfs` hides where the dataset is mounted. The removal's mount check must work there all the same: if it does not,
  `clean-1` keeps the old workspace, and the run fails.

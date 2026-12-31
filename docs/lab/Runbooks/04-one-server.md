# Runbook 4: the keys of one server, on the real host

> **What:** the lab steps that are left for one storage server: `remove_old_workspaces` (`7m5`, E6), `nfs_restart_after_kill` (`8m5`, K4, K5 and some K2
> runs), `trim` (`rc5`), the release for guest VMs (`qc5`) and the order of the 24-hour canary (`zk5`). For an agent with this repository and access to the
> lab. **When:** after [part 1](01-before-every-run.md), once the owner has named a host that is free. **Sections:** state; what you need; stop rules; A
> `7m5`; B `8m5`; C `rc5`; D `qc5`; E `zk5`; evidence and report. This summary is not normative; the text below and the linked specs decide.

## State on 2026-12-31

**Nothing of A to E has run on a lab host**, but for the window r6 that section C reads. All of these keys are off by default and stay off afterwards: a
passed section allows a key on one disposable volume of that host, no more. f3 is closed while it carries `r2` ([AGENTS](../../../AGENTS.md)).

A takes 1 h, B 1 h after part 3, C 30 min, E two days and a full suite before. A comes before B, which needs its start times. C needs Rocky stopped and
`hfs-test0` running; A and B need neither. E is last, on the final commit. A and B may run on another host than f3, if that is the one that shall get the key.

## What you need

- All of [part 1](01-before-every-run.md): access, the check that the host is free, the rules for evidence.
- Three programs of one clean, reviewed commit. Write the commit and the three hashes down:

```sh
mkdir -p /tmp/one && export GOTOOLCHAIN=go1.27.5 CGO_ENABLED=0
git status --short; git rev-parse HEAD                # the first prints nothing
GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/one/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o /tmp/one/hfs-lab.freebsd ./internal/daemoncli
GOOS=linux GOARCH=amd64 go test -c -trimpath -o /tmp/one/hfs-lab.linux ./internal/daemoncli
sha256sum /tmp/one/*
```

- `POOL` below is the pool that shall carry the volume, `RUN` a new name such as `one-20270110-r1`. Everything lies in the new dataset `POOL/hfs-RUN`.

## Stop rules for these runs

Beside those of part 1:

- **Do not work around a refusal of the pair scripts.** `old-workspaces-pair.sh` and `restart-pair.sh` refuse a machine that is no VM guest. That stays.
- `kill -9` goes to one PID that you have just looked at, only ever to `nfs-serve` of this run. Never to the supervisor, never by name.
- Stop if `vm list`, the swap or the load of the host changes while a step runs. A time that was measured beside other work is no measurement; say so.
- What failed stays: no `zfs destroy`, no restart, no second try in the same dataset, before the files are copied.

## A. 7m5: E6 of `remove_old_workspaces`

E6 is "f3's disk and CPU (L3), a dataset under its snapshot job (L2), and the guard for its guests (L1)" ([review](../../reviews/20261226-fl5-pair.md)). What
can be done today:

| Part | Today |
|---|---|
| L3, time on the disk and CPU, in a pool that others use | Steps A2 and A3, with the test binary. No client, jail or port |
| L2, a snapshot job | Step A4, and A5 with the real program on a nearly empty volume |
| The whole pair run (jail, NFS client, full volume, real program) on the host | **Not built.** A driver for a host would be a change of its own with a review. Do not turn the pair scripts into one by hand |
| L1, the guard | **Not built:** the scripts know a test VM by its address `10.99.0.1`, and `old-workspaces-pair-drive.py` does not refuse a lab host's name as `restart-pair-drive.py` does. Nothing to run |

**A1. The dataset and a look at the host** (root on the host):

```sh
zfs create -o quota=8G -o mountpoint=/var/tmp/hfs-RUN POOL/hfs-RUN && chmod 700 /var/tmp/hfs-RUN
mkdir /var/tmp/hfs-RUN/bin /var/tmp/hfs-RUN/scratch       # copy homelabfs.freebsd and hfs-lab.freebsd into bin, compare their hashes
zpool list POOL; zfs get -H -o property,value recordsize,compression,sync,copies POOL/hfs-RUN; uptime; swapinfo -k
```

`sync` must be `standard` and `copies` 1; swap used 0. The start with the largest journal needs 2.2 GB of memory and 1.5 GB of the dataset: leave its line out
of A2 if the host has not 4 GB free, and say so.

**A2. Time.** In `sh`. Each call makes a volume, stops it, starts it again with the key, prints a table and removes its folder in `scratch`:

```sh
cd /var/tmp/hfs-RUN && export HFS_START_DIR=$PWD/scratch TMPDIR=$PWD/scratch
T="bin/hfs-lab.freebsd -test.run ^TestStartTime\$ -test.v"
HFS_START_FILES=289,578 HFS_START_OUT=$PWD/start-mix $T
HFS_START_FILES=3500 HFS_START_SIZE=1 HFS_START_OUT=$PWD/start-small $T
HFS_START_FILES=13 HFS_START_SIZE=4194304 HFS_START_IO=4096 HFS_START_OUT=$PWD/start-4k $T
HFS_START_FILES=120 HFS_START_SIZE=4194304 HFS_START_OUT=$PWD/start-512mb $T
```

Each must end with `PASS`. In the table read the line `all` (`wall ms`), `index sync` in `journal pass 4`, and the line `memory:`. To compare:

| Volume | FreeBSD VM on a quiet laptop | Cloud machine, Linux, memory disk, 2026-12-31 |
|---|---|---|
| 289 files, 73 MB, 3832 frames | 1.65 s | 2.7 s |
| 578 files, 149 MB | 3.1 s | not measured |
| 3500 files of 1 byte, 21,020 frames | 3.8 s | 4.1 s |
| 13 files of 4 MiB by 4 KiB, 26,808 frames | not measured | 8.0 s |
| 120 files of 4 MiB, 503 MB | not measured | 13.0 s, 2.2 GB of memory |

Run the first call three times, once while the pool's other users are at work, each with another `HFS_START_OUT`. S is the slowest `all` of all calls.
`nfs_ready_timeout_ms` of a volume with this key must be at least 2 × S + 10 s ([rule](../../spec/Durability/06-old-workspaces.md#before-you-set-the-key)), by
default it is 120 s. **With S over 55 s the default is too short for this host:** this key stays off, and so does `nfs_restart_after_kill`, which allows no
more than 120 s.

**A3. The removal on a full ZFS dataset,** 24 cases, first without a snapshot. The dataset must not be under a snapshot job, or the step must fall between two
snapshots (look with `zfs list -t snapshot -r POOL/hfs-RUN` before and after it; `@full` below `run-TIME` is the test's own). It needs 4 GiB free:

```sh
zfs create POOL/hfs-RUN/el5
HFS_ZFS_FULL=POOL/hfs-RUN/el5 bin/hfs-lab.freebsd -test.run '^TestZFSFullDatasets$' -test.v >full.log 2>&1; echo "exit $?"
grep -E '^ *--- |more took|more was refused' full.log
```

Exit 0 and no `--- FAIL`. Lines `start N more took T with B bytes free before it, and K older workspaces were removed` are the measurement: T holds the wait
for the space, at most 10 s. `start N more was refused ... as a snapshot or copies allow` is right only in the cases with a snapshot or `copies=2`. A refusal
in another case without a snapshot in the dataset is **the finding that E6 looks for** (this pool gives space back too late): keep the dataset and stop
section A.

**A4. The same under the snapshot job.** On f3 the job `snap` covers every new dataset below `zroot` ([how it was
seen](../../design/Canary-plan/01-dataset-tool.md)), so nothing has to be set up; never edit `zrepl.yml` for this. On another host take your own snapshots:
`while sleep 600; do zfs snapshot -r POOL/hfs-RUN@hand-$(date +%s); done`, and end that loop yourself afterwards. Make sure that a snapshot falls into the
run, then run only the two cases that say it exactly, in a new child dataset:

```sh
zfs create POOL/hfs-RUN/el5s
HFS_ZFS_FULL=POOL/hfs-RUN/el5s bin/hfs-lab.freebsd -test.run '^TestZFSFullDatasets$/^last-block' -test.v >snap.log 2>&1; echo "exit $?"
```

`last-block-snapshot` must pass, with the line `refused, as a snapshot allows: ...`, and then open with a larger quota. That is the known behaviour, not a
fault: **a snapshot keeps the space of what was removed**, so on a full dataset the second start after any snapshot is refused. If the job's snapshot fell
into `last-block`, it can end red for the same reason; the list of snapshots says so. Then run it again.

**A5. The real program with the key under the job.** No client is needed, so the volume stays nearly empty: it shows the start, the removal and the log on
this host, not a full volume.

```sh
umask 077; D=/var/tmp/hfs-RUN/real; H=/var/tmp/hfs-RUN/bin/homelabfs.freebsd; mkdir -p $D/data
ifconfig -a | grep -F 10.254.254. ; ifconfig lo0 inet 10.254.254.1/32 alias      # the grep must print nothing
$H node-init --control $D/control                                                 # prints the node_id
cat >$D/config.json <<E
{"format_version":1,"node_id":"NODE_ID","volume_id":"NEW_UUID","control_dir":"$D/control","volume_dir":"$D/data/volume","mountpoint":"$D/mount",
 "nfs_listen":"10.254.254.1:32049","nfs_client":"10.254.254.2","nfs_logical_bytes":134217728,"remove_old_workspaces":true}
E
$H volume-init --config $D/config.json --disposable-validation                    # NEW_UUID is from uuidgen
$H nfs-serve --config $D/config.json --disposable-validation >>$D/out 2>>$D/log & P=$!
until $H nfs-status --config $D/config.json >/dev/null 2>&1; do kill -0 $P || break; sleep 1; done    # it fails until the start is done
$H nfs-status --config $D/config.json                                             # "serving":true
kill -TERM $P; wait $P; echo "exit $?"                                            # 0
```

Repeat the last four lines six times over at least two snapshots of the job, the fourth time with `kill -9` (exit 137). The sixth start then
removes two, the killed one with `marker=WORKSPACE`. The log must say:

| At | Line in `log` | `nfs-status` |
|---|---|---|
| the start after a clean stop | `INFO removed a workspace of an earlier start volume=... workspace=... marker=STOPPED files=4 bytes=...` | `"old_workspaces_removed":1,"old_workspaces_kept":0` |
| the start after the kill | `INFO a workspace of an earlier start stays ... reason="it did not stop cleanly: evidence until a later start has stopped cleanly or was killed too, or has no room"` | `"old_workspaces_removed":0,"old_workspaces_kept":1` |

`configuration: JSON file must be a private, singly linked, bounded regular file` means that the file is not 0600. An ERROR `the journal has lost its end` is
a STOP: restart nothing, copy the volume.

**The way back:** end your own loop and daemon, `ifconfig lo0 inet 10.254.254.1 -alias`, copy the logs, then `zfs destroy -rnv POOL/hfs-RUN`, read the names,
and only then the same without `n`. The snapshots of the job in this dataset go with it. After a finding nothing is destroyed.

**What E6 still lacks after a pass:** a full volume that a client filled, served by the real program under the job, and L1. The key does not become the default.

## B. 8m5: K4, K5 and K2 for `nfs_restart_after_kill`

Short form: [Deployment readiness](../../Deployment-readiness.md#3-before-the-automatic-restart-k4-and-k5). All conditions:
[design](../../design/Restart-after-kill.md#wait-or-io).

**B1. K2 with the build that gets the key.** Not on the host: a local pair of VMs with KVM, FreeBSD 15.1 and Rocky 9.9, by
[Restart-pair](../Restart-pair.md#before-the-run). Its three files are those of "What you need" (`BIN` is `/tmp/one`). First with `--facts` (exit 0, no line
`BAD`), then two or three runs of 15 to 25 minutes, each with a new name:

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-20270110-r1 --bin /tmp/one --pool hfsdata0 --steps k2 \
    --freebsd 'ssh -F CONFIG -p 2341 root@127.0.0.1' --rocky 'ssh -F CONFIG -p 2342 root@127.0.0.1'
python3 tools/lab/restart_pair_total.py docs/lab/results/20270110-restart-pair-r1 docs/lab/results/20270110-restart-pair-r2
```

No kind may be FAIL. The total says `PASS` (exit 0) once each kind has 20 kills inside a call; `NOT SHOWN` (exit 3) is enough here, as the 257 kills of
[2026-12-29](../results/20261229-restart-pair-k2/README.md) were the proof for the mechanism and these runs only look for a change since. Name a stopped run
under what was left out.

**B2. K4, on each worker** that will mount the volume, before and after a reboot of it (an isolated worker; never `r0` to `r2`):

```sh
sysctl kernel.hung_task_panic                       # kernel.hung_task_panic = 0
grep -rs hung_task_panic /etc/sysctl.conf /etc/sysctl.d /run/sysctl.d /usr/lib/sysctl.d /proc/cmdline       # nothing, or "= 0"
```

A 1 is a STOP for K5: the worker could panic while it waits for the daemon. Whoever owns the worker changes it.

**B3. K5, before the kill.** Precondition: a disposable volume that a pod on the isolated worker has mounted through CSI, by [part 3](03-csi.md), under
`nfs-supervise` started with `--textfile DIR`. `CONF` is its configuration, `LOG` the supervisor's log, `VOLUME` its `volume_id`. With [the service
script](../../../deploy/nfs-supervise/homelabfs_supervise) `DIR` is `homelabfs_supervise_textfile`. `DIR` must exist, must overlap no directory of the daemon,
and node_exporter reads it. Part 3 starts its supervisors by hand **without** `--textfile`: for this volume (there `CONF` is `/hfs/VOLUME_NAME/config.json`,
`LOG` `/hfs/VOLUME_NAME/log`) end the pod, end the supervisor with SIGTERM, start it again with `supervise HOST VOLUME_NAME DIR`, then the pod. Its case K01-probe-restart sets the
same key; do K5 on another volume.

1. In the place where the supervisor runs, so in its jail if it has one: `/sbin/zpool get -H -o value failmode POOL` says `wait`, for each pool of the volume.
   An error or `no such pool available`: the jail lacks [three things](../Restart-pair.md#a-jail-and-its-pool), and every restart would be refused. `continue`
   or `panic`: STOP, this pool is not made for the key; do not change it for the test.
2. `nfs_ready_timeout_ms` in `CONF` is absent or at most 120000. Above that the supervisor never restarts by itself. **Part 3 writes 600000:** put 120000 there together with
   the key in B4, and both back afterwards.
3. The largest `all` of A2 is well below 120 s.
4. The alarm: Prometheus has loaded [homelabfs.rules.yml](../../ops/alerts/homelabfs.rules.yml) and knows `HomelabFSDaemonKilled`. **It is installed in no
   Prometheus today:** a precondition for the owner of Prometheus. Without it do the rest, read the series by hand, and report K5 as "alarm not shown".
5. `grep restart_spent DIR/homelabfs-supervisor-VOLUME.prom` ends with ` 0`.

**B4. Set the key.** In this volume's `CONF` only: `"nfs_restart_after_kill": true`. Keep the file 0600. [Look at the
claim](../../spec/CSI-records.md#lost-claim-answers): the log does not say `the refusal of stage N cannot be recorded`, no other worker has a stage. Then
SIGHUP to the supervisor (`service homelabfs_supervise reload`). Wait for the line `the daemon serves the export under supervision` with a new `pid`; its
`start_ms` is the first number to write down. In the pod: `dd if=/dev/urandom of=/MOUNT/before bs=64k count=16 conv=fsync && sha256sum /MOUNT/before`.

**B5. The kill.** `PID` is the `pid` of the last such line. Look at it, then kill it, while the pod writes once a second:

```sh
ps -o pid,ppid,args -p PID            # args: ... nfs-serve --config CONF ...; ppid is the supervisor
date; kill -9 PID
```

In `LOG`, in this order (the [pair's log](../results/20261226-restart-pair-r2/m2-008-look.txt) is an example):

| Line | If it is missing or another |
|---|---|
| WARN `restarting the daemon by itself, once: it was killed from outside, and nothing speaks against it. ...` | WARN `not restarting the daemon by itself` with `because`: K5 is not passed. `because` names the condition. The export answers IO until SIGHUP |
| `the restarted daemon says that it is ready: it still has to serve the export` | After 120 s the supervisor ends it and refuses |
| `CSI stage readopted; the export serves` | Look at the claim store: it must answer within 10 s |
| `the daemon serves the export under supervision`, with `pid` and `start_ms` | WARN `this start was slow: ...` comes from 30 s on: too slow for this key with a history that still grows |

Then all of this must hold: the pod's calls waited and none got an error; `sha256sum` of `before` is the same; `killed.json` in the `dir` of the `nfs_csi`
file says `"verdict": "restarted"`; the series `homelabfs_supervisor_restart_spent` is 1; `HomelabFSDaemonKilled` fires (severity `page`) within one
evaluation of Prometheus. A `mkdir`, `rm` or `mv` that was open at the kill may report an error although it worked
([why](../../spec/CSI-supervisor.md#one-restart-after-a-kill)). **Do not kill a second time:** that is known to give IO.

**B6. Allow the next one.** Look at the claim as in B4, then SIGHUP. The log says `one automatic restart after a kill is allowed again`, the series is 0 and
the alarm ends. If it stays 1, a stage is recorded that is not served, or the new daemon does not serve.

**The way back:** remove the key from `CONF`, SIGHUP, and end the volume as part 3 says: unstage first. A stop while a stage is recorded is refused with `stop
refused: a stage is recorded, ...; unstage it first`; that is right. A refusal that stays: [CSI supervisor](../../spec/CSI-supervisor.md). Do not edit or
remove `killed.json`.

## C. rc5: `trim`

[Five conditions](../Power-cut-trim-window.md#9-result-r6-of-2026-12-25) stand before the key. Condition 1 is met. Condition 2 (the cuts again on the canary's
build) was met with `a80ac077`: **for a later build the twelve cuts in a VM are due again** ([Power-cut](../Power-cut.md), section 5.3; no lab needed). C1 is
condition 3, C2 condition 4, C3 condition 5.

**C1. Read the twelve logs of r6. Before anything removes them:** `--clean power-cut-20261225-r6` in a power-cut window destroys them, and there is no second
copy. They are in the guest `hfs-test0`, dataset `hfsdata0/pc-power-cut-20261225-r6`, and not in the [committed evidence](../results/20261225-power-cut-r6/).
f3 must be free of `r2`: the guest needs 6 GiB, and Rocky stopped.

```sh
bash tools/lab/power-cut-window.sh owed                     # names no run
bash tools/lab/vms.sh --dry-run start-guest0                # only checks; with Rocky running it refuses for that
bash tools/lab/vms.sh --approved-action stop-rocky          # a clean stop, never forced
bash tools/lab/vms.sh --approved-action start-guest0
```

`start-guest0` also wants swap 0. If a stop or a start is refused, go no further; Rocky is started again as below. In the guest (its [ssh
command](../../Lab-operations.md), pinned key):

```sh
zfs list -r -o name,mounted hfsdata0/pc-power-cut-20261225-r6     # all yes
cd /pc-power-cut-20261225-r6/vol && ls r??-daemon/daemon.log | wc -l      # 12
for f in r??-daemon/daemon.log; do echo "== $f"; grep 'fsservice: start: reuse' $f | tail -n 2; done
grep -hE 'level":"ERROR"|panic|incomplete journal|damaged' r??-daemon/daemon.log | sort | uniq -c
```

The logs for the reviewer, from your machine and into the private folder: `GUEST_SSH 'cd /pc-power-cut-20261225-r6/vol && tar -czf - r??-daemon/daemon.log' >~/hfs-evidence/RUN/r6-logs.tgz`.

The last two start lines of each log are the two starts after the cut. Compare their time with `boot_after` in that round's `cut.json` in the evidence (mind
the two time zones). A good line, from a run here:

`2026/12/31 14:21:24 fsservice: start: reuse reused=true refused="" fallbacks=0 redo_unverified=0 last_redo_unverified=0 records=[]`

| Seen | Means |
|---|---|
| 24 lines with `reused=true refused=""` | Condition 3 is met |
| `reused=false`, or a text in `refused` | A finding. The volume had lost the start of its journal and could not be rebuilt from it. Keep everything, copy that round's volume, tell the owner. No canary with `trim` |
| Fewer than two lines after the cut | That round is not measured; it does not count as good |
| `redo_unverified` over 0 | Write down the number and `records`; the reviewer decides |

**Way back:** `bash tools/lab/vms.sh --approved-action stop-lab`, then `start-rocky`; `vm list` as before. Leave the dataset until the reviewer has the logs.

**C2. Does f3's own disk honour a flush?** That a guest's flush becomes a sync of its image is shown (r6: 204 syncs for 200 appends, 4 without `fsync`). For
the disk below it only the request can be read, on f3, without a change:

```sh
zpool status zroot                                   # the names of its disks; da0 is a stick with keys: never read or list it
sysctl vfs.zfs.nocacheflush                          # 0
zfs get -H -o value sync POOL/DATASET                # standard, for the dataset of the volume
sysctl -n kern.geom.disk.DISK.flags                  # for each disk of the pool: has CANFLUSHCACHE
```

All four as said: ZFS asks and the disk says that it has a flush. **It does not show that the disk obeys.** That needs the host's power cut during writes; a
tool for it is **not built**, and it must never be done on a host that carries production. What can be done instead: the maker's statement on power-loss
protection for exactly this model, a test of the same model in a spare machine, or the owner's written word that a disposable canary may run without it.
Record which.

**C3. The canary with `trim`: not possible today.** `nfs7-serve.sh` gives a canary only the key `metrics`, and plan, driver and evidence check know no `trim`.
That change is a task of its own. The order: C1 and C2 reviewed; that change reviewed; the final build through the full suite and the twelve cuts in a VM; the
canary without `trim` (section E); then [the check list](../../spec/Durability/03-reuse-trim-performance.md) "before the key is set anywhere" and the
[Trim runbook](../../Trim-runbook.md), with a snapshot from before the first trim. `trim` and `remove_old_workspaces` exclude each other.

## D. qc5: nothing to run

Ten of twelve conditions are met. Left are the owner's word on the limit of 128 VM restarts for each volume ([TODO](../../../TODO.md)) and the review of the
change that sets `guestVMReleased`.

## E. zk5: the order of the 24-hour canary

[Canary-run](../Canary-run.md) has every command and is followed letter by letter. **Only the owner starts the 24 hours.** Before its section 2 all of this is
true, in this order, for **one** commit:

1. All code is merged, and the final commit of `main` is reviewed. A later change of the program begins the list anew.
2. `homelabfs` is built from it as its section 1.1 says: `GOTOOLCHAIN=go1.27.4 GOEXPERIMENT=nodwarf5`. Not the build of A and B: those bytes are others, and
   `check` compares the hash.
3. The full suite is green on exactly it, with the lab tools' tests. The record is the file of three lines `commit:`, `command:`, `result: PASS`.
   `tools/cloud/suite.sh` runs the large packages in parts and prints `SUITE GREEN COMMIT`, but does not write that file. The sheet names one `go test ./...`
   with 55 minutes for each package instead. Whichever ran, its exact text goes into the record and into `FULL_SUITE_COMMAND`, letter by letter.
4. The guest gate with **this** program on f3 and Rocky, on another day, by [Guest-gate-run](../Guest-gate-run.md): `run --gate G1 --apply` first, then G3 and
   G8 (or `--gate all`, about 2 hours). `RESULT G1 PASS`, `RESULT G3 PASS` and `RESULT G8 PASS` are needed.
5. The four `null` values in [canary-values.json](../canary-values.json), in one reviewed change: `HOMELABFS_COMMIT` (40 characters), `HOMELABFS_SHA256`,
   `FULL_SUITE_COMMAND`, `SMOKE_GATE` (the folder of step 4, such as `20270104-guest-gate-r1`). Until then `canary-window.sh check` says that B4, B5 and B6
   are not true.
6. The [one-hour rehearsal](../Canary-rehearsal.md) on two local VMs with this program: the short VM scripts first, then `canary-rehearse.sh`, about 2 hours.
   Good is status 4, `RESULT PASS WITH SKIPS: ...`, with only the steps that the sheet marks `on=lab`, and in it `RESULT VERDICT PASS`.
7. The owner has given the day. On f3 only Rocky runs, and **no VM that is not the lab's is configured, not even a stopped one**: else F3 is refused and the
   best verdict is `INCONCLUSIVE`. `r2` is never removed for it.
8. The snapshot job leaves `zroot/hfs-canary` out ([how](../../design/Canary-plan/01-dataset-tool.md)). f2 is gone, so nothing has a second copy.

## Evidence and report

By [part 1](01-before-every-run.md). Into `docs/lab/results/YYYYMMDD-RUN/`, after `python3 tools/lab/evidence_scrub.py DIRECTORY` and a look by eye, go: for A
`start-*/start-N.txt`, `full.log`, `snap.log`, `real/log`, the snapshots with their times and the load; for B the folders of K2, the lines of `LOG` from B4 to B6,
`killed.json`, the series before, between and after, and the times of the alarm; for C the twelve pairs of start lines. The twelve logs stay private.

In [TODO](../../../TODO.md) change the task's lines "State" and "Next", and add one dated line to its note:

| Task | Write |
|---|---|
| [`7m5`](../../todo-notes/7m5.md) | Host, build, the slowest `all`, the longest `more took`, what the snapshot did; that a full served volume and L1 are open |
| [`8m5`](../../todo-notes/8m5.md) | K2 runs with build and total; K4 for each worker; K5 with both `start_ms`, the time from kill to `serves`, alarm seen or not |
| [`rc5`](../../todo-notes/rc5.md) | Twelve logs: how many `reused=true`; which answer C2 got; that condition 5 is open |
| [`zk5`](../../todo-notes/zk5.md) | Which of the eight points are true, and for which commit |

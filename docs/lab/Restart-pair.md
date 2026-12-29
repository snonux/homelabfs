# One restart after a kill, on a local VM pair: run sheet (mc5, M1 to M8; 8m5, K2)

> **What:** the steps M1 to M8 of [one restart after a kill](Guest-gate-run.md#addition-mc5-one-restart-after-a-kill) for two VMs
> on a laptop: a supervisor in a FreeBSD jail on ZFS, and Rocky's kernel as NFS client. **When:** before running or reviewing it.
> **K2** is a run of its own: kills that land inside a call. **Sections:** what the pair answers and what only the lab can; where; a jail and its
> pool; the steps; PASS; K2, over several runs, and how to judge a run again; before the run; the run; after it; if it stops; the way back; what was tried. This summary is not normative; the text below decides.

**Run on a laptop on 2026-12-26:** [r1 FAIL by a fault of the script, r2 PASS](results/20261226-restart-pair-r2/README.md). **K2 on emulated pairs, to 2026-12-29:** [PASS, 257 kills in 38 runs](results/20261229-restart-pair-k2/README.md). It is a **local pair, not f3**: no lab host is contacted. The driver refuses a prefix that names `f0` to `f3`, `r0` to `r2`,
`hfs-test*` or `rocky.lan`, or any jump host. Both scripts refuse a machine of such a name (Rocky's also plain `rocky`: give the pair's VM another) and one that is no VM guest; FreeBSD's also one with `vmm` loaded or with
VMs in `/dev/vmm`, Rocky's a node of a k3s cluster. They end only processes in the run's own jail.
`nfs_restart_after_kill` is on in the run's own files only, and stays off by default whatever comes out.

## What the pair answers, and what only the lab can

What decides these steps is the client's kernel, FreeBSD's kernel and ZFS, and the supervisor. The pair has the real ones of all three.

| Step | On the pair | What only the lab can show |
|---|---|---|
| M1 | **Yes.** When a client of kernel 5.14 connects again is its own timer | - |
| M2 | **Yes**, also that no byte is lost when a process is killed | How long the gap is on f3: its disk, a pool that others use too, a volume with a long history. No limit of M2 depends on it |
| M3 | **Yes**, that no name is lost. No kill of r1 or r2 is known to have hit a call that the server was working on: that is K2 | - |
| M4 | **Yes** | - |
| M4a | **Yes.** `starting` lasts for as long as a start does, which is enough on both | - |
| M5 | **Yes** | - |
| M6 | **Yes**, that the second volume goes on, and what its slowest `fsync` was here | That number on f3, with its pool under other load |
| M7 | **No: always INCONCLUSIVE.** There is no kubelet. The mount's half is shown: calls wait, get `EIO` when the 120 s are over, processes end, `umount` works | What kubelet does with the pod and its probe. [Shown in VMs with k3s](results/20261229-csi-probe/about.txt) on 2026-12-29: kubelet ends the container, cannot start it again while there is IO, and the pod is well again after SIGHUP |
| K2 | **Yes.** What a call gets that was under way at the kill and comes again, and what the program sees | - |
| M8 | **Yes**, that Rocky ends by itself inside a gap. The pair reboots it instead of switching it off, because nobody could switch it on again | A shutdown with k3s and its pods, and how long f3's guest takes under `vm-bhyve` |

Not shown by either step here, and no condition of M1 to M8: `pf`, a VNET jail, bhyve's network, a power cut, a kill of the supervisor.

**So the pair can close M1 to M6, M4a and M8. M7 is closed by [two CSI cases with k3s](../design/Canary-plan/10-csi-cases.md#k01-something-crashes)**. **Decided (default, 2026-12-26):** this sheet does
not say that mc5 is closed. The independent review of the evidence says whether the pair counts, and what to do about M7.

## Where

| | |
|---|---|
| FreeBSD 15.1 VM with ZFS, `10.99.0.1` | the jail `hfsmc5pair`, its root the new dataset `POOL/hfs-RUN` (quota 6 GiB); volumes `a` and `b`, each with its supervisor and claim store |
| Rocky 9.9 VM, stock kernel, `10.99.0.2` | hard mounts with `hard,timeo=600,retrans=2`; writers in Python |
| The laptop | the driver, with one command prefix for each VM. The two VMs never talk about their turns |

The jail shares the VM's network stack. Only the **daemon** ever gets SIGKILL: never Rocky, and never a supervisor. Data is synthetic.

## A jail and its pool

**In a plain jail the restart is always refused**, because the supervisor asks `/sbin/zpool` for the pool's `failmode`, and there the pool
does not exist ("no such pool available"). Seen on 15.1 on 2026-12-26. That is the safe side, but the key then does nothing. The jail needs:

1. `/sbin/zpool` in its root. The scripts copy `/rescue/zpool`, which needs no library;
2. `/dev/zfs`: a `devfs` in the jail with ruleset 4 has it;
3. the pool made visible: `zfs jail JAIL DATASET` on the host. The dataset may keep `jailed=off`, and the host may keep it mounted.

`begin` looks from inside the jail and stops if the answer is not `wait`: the last line of its file is then `RESULT STOP begin: ... failmode`. **The jail of the [NFS7 window](NFS7-r8-jail.md) has none of the three.**

## The steps

`plan()` in `restart_pair_judge.py` has every turn. A writer has 5 s before the first kill. Each step begins with `up`, a stage and a mount, and ends with
`umount`, the end of the stage and an accepted stop of the supervisor.

| Step | Turns |
|---|---|
| M1 | No supervisor. A writer runs; the daemon is stopped, nobody listens for 5, 30, 120 and 300 s, it starts. Three times each |
| M2 | A writer with `fsync` after each record and one without; `kill`; both go on for some seconds; new mount; read back with O_DIRECT |
| M3 | The same with a loop of `O_EXCL`, `O_CREAT` and `mkdir` |
| M4 | 20 times: `kill`, `umount` at once, SIGHUP, mount. Then once more, where the stage is given back **before** SIGHUP: the alarm must end there too |
| M4a | `kill`; the new daemon gets SIGSTOP, so that it cannot serve before the supervisor has SIGUSR1, then SIGCONT; a new call; SIGHUP |
| M5 | `kill` twice without SIGHUP; a new call; SIGHUP |
| M6 | `b` is written, with `fsync` after each record, while `a` is killed and its new daemon held for 60 s with SIGSTOP; once with a small writer on `a`, once with 16 MiB of dirty pages |
| M7 | `kill`, the new daemon held until the supervisor ends it; what the writer got; `umount`; SIGHUP; new mount; what was synced before is read back |
| K2 | 40 times: writers of five kinds without a pause, and a kill in the middle of their calls. [Its own section](#k2-kills-that-land-inside-a-call) |
| M8 | The same with a writer of dirty pages, and Rocky is told to reboot inside the gap (`systemctl reboot`). Afterwards the new boot mounts and reads, and gives back the old boot's stage |

A held daemon stands in for one that hangs: it lives, and neither serves nor ends by SIGQUIT. The supervisor ends it by SIGKILL. It is held before it
can serve, however fast the machine is: the script looks for it without a pause. If it was too late all the same, the run stops and says so.

**In M8 Rocky does not end before the export answers.** A process that waits for the pages of a hard mount cannot be killed, and systemd waits for it without a limit
("A stop job is running for Session ..."). Up to about 190 s of that are right; do not help it. Then the calls get `EIO` and Rocky goes on.

**A writer goes on a little after it was asked to stop**: it begins three calls more. So a call that waited for the server is never its last one,
however long Rocky takes to connect again. If no call returns, `finish` stops the run after 300 s; if one returns too late, the judge says so.

**No watchdog runs**, unlike in the sheet for f3: nothing else uses these VMs, and every turn has a limit of its own.

## PASS

What is missing is a FAIL, and so is a value that is no number. For **every** step:

- its turns are those of the plan, each once, with exit 0 and with its own name in the last line; the FreeBSD VM did not boot meanwhile;
- each `umount` took at most 15 s, without `-f` or `-l`;
- after each SIGHUP one daemon serves, `killed.json` is gone and the alarm says 0;
- each file names the run, and each turn began after the one before it;
- the clocks of the VMs were at most 2 s apart before the step and after it, because the next rule compares times of both. No answer is no number.

**The writers really wrote across the gap** (M1, M2, M3, M6, M7): each began more than 2 s before it and wrote more than 2 s after it. A writer whose
every call needs an answer (`pulse`, `sync`, `names`) also had **one call that was under way for at least half of the gap and came back at its end**;
in M1 one for each of the 12 gaps. It came back **at most 60 s after the gap**, the limit of M1; no later call and no `close` took longer than that,
so a client that stays away is seen also where writes only fill its cache. For `flood`, alone on `a` in M6, the 60 s of the `close` count from the end of the gap. The others (`plain`, `flood`) only fill Rocky's cache, so what counts for them is that `close` said no error
and that every byte is there. What is read back must be as many records as were written, and
the writer's log must have a line for each.

**Beside the numbers stands the load**, also for a step that failed: of the laptop and both VMs at the start and the end of the step, the CPU time stolen
from Rocky, and how long the threads of both VMs waited for a CPU of the laptop. FreeBSD does not count stolen time, so the last number stands for it. It is
no rule, and "unknown" is no fault. Read it before a broken limit (`umount`, 60 s, 120 s to serve) is called a fault of the product.

| Step | Passed if |
|---|---|
| M1 | The first call comes at most 60 s after somebody listens, 12 times. No writer error; all records are there |
| M2 | One new process and one line "restarting the daemon by itself, once"; `killed.json` says `restarted`, the alarm says 1. No writer error, also not from `close`; every record is right |
| M3 | The same. No `O_EXCL` or `O_CREAT` fails, and every name is there once. "File exists" of `mkdir` is counted, not a failure |
| M4 | 21 restarts as in M2, 21 times `umount`; each `kill` hit the daemon that the turn before had seen |
| M4a | It never served; no daemon; `refused` and SIGUSR1 in `killed.json`; a new call gets `EIO` |
| M5 | The second kill gets no restart: no third daemon, `refused`; a new call gets `EIO` |
| M6 | Two gaps of 60 s or more that end with a daemon that serves. No writer on `a` or `b` got an error; all records are right. No call and no `close` on `b` took 60 s, in both rounds: it did not stand still with `a`. Its slowest `fsync` is recorded |
| M7 | INCONCLUSIVE, if IO came within 190 s of the kill, the state names the deadline and `killed.json` says "it was never ready"; the writer got `EIO` and nothing else, and ended. What it had synced is there. Else FAIL |
| M8 | Rocky was asked inside the gap and booted again by itself; IO came within 190 s; the writer wrote until the kill, got no error before it and no other than `EIO` after it, and what it had synced is there. Whether Rocky was up again before the IO is recorded |

## K2: kills that land inside a call

[The review of r2](../reviews/20261226-mc5-pair-evidence.md) (finding 1) asks for it before the key may be set, task `8m5`. The first whole run on the pair, `r3` of 2026-12-26, was a FAIL of `O_EXCL` (below). 40 kills. At each one
12 writers run without a pause, each in a folder of its own: 2 with `fsync` after each record, 2 with `O_EXCL`, 2 with `mkdir`, 3 that `rm` files, 3 with `mv`.
All folders, 4 files for each writer of `rm` and the first file of those of `mv` and `fsync` are made after the kill before; from the fifth on a writer of `rm` makes one for each. So the first call of each writer is one of its kind. In `r3` a writer of `rm` made each file itself, and mostly waited for that. **So each kill is a kill under all five kinds**, which keeps the run short; but it comes inside one call of one kind, so [several runs](#k2-over-several-runs) are needed.

| Turn | |
|---|---|
| `stock` | Once, before the first kill: the folders and files that its writers find |
| `arm` | `tcpdump` begins in the FreeBSD VM, then SIGHUP: every connection is in the capture from its first packet on, and the next restart is allowed |
| `strike`, `burst` | **Both at once.** The writers begin; SIGKILL comes as soon as the capture has 20 to 65 KB, another number each time. So the moment does not depend on the machine's speed, and the history stays short. Rocky sees the connection break in its own table; then each writer ends the call that waits, makes one more, and stops |
| `wire` | `tcpdump` ends; `killed.json`, the alarm. The driver reads the capture and keeps only what it says of the calls (`*.calls`). **The capture stays in the VM**, in the run's folder: it has hardware addresses and names |
| `audit` | Once, after the last kill, a SIGHUP and a new mount: the whole volume against the writers' logs on Rocky's own disk |

**A call counts only if** the server had begun it before the time read just before SIGKILL, no answer to it is in the capture, and the same call came again with the same XID on a
later connection. The server reads the calls of one connection one after the other, and Rocky has one connection. So **at most one call is hit at a kill**: the oldest without an answer, of whatever
procedure. A `MKDIR` or `CREATE` that waited behind it counts only if it had been carried out all the same: then its answer was written and never sent. A `REMOVE` or `RENAME` behind it never counts: "no such file" can also mean that the file was lost, and the table says how many said so. The table says how many waited. A call of a connection that had ended before the kill does not count. `CREATE` counts only in its exclusive form, for `fsync` a `WRITE` or a `COMMIT`. **Whether it had been carried out** is told by the server's second answer: "exists" for
`MKDIR`, "no such file" for `REMOVE` and `RENAME`, and for `CREATE` a file whose change time is before the end of the connection. For `fsync` nobody can tell. "Exists" for `CREATE` means **by half**: the file is there, and not as this call's own. If the server says "later" (`JUKEBOX`), the client asks again with
a new XID and the same arguments, and that answer counts; but "exists" or "no such file" then does not show that it had been carried out before the kill, since the server can do a thing and then say "later".

**The order must fit too:** if an older call that waited was not carried out, the server never had those behind it. "No such file" for a `rm` behind it then means that the file was lost: a FAIL.

**The table has a line for K2 and one for each kind.** K2 is what every kill needs: one restart, one daemon, `restarted` and the alarm, a capture without a gap and without a dropped packet (also none at the end: the server's FIN or RST has the number of its last byte), no call that never came back,
and writers that all wrote after it. One that had not begun before it is no fault: kills that came under no call of a kind are not counted for it, and the folders and first files that each writer makes do not count. The wire and the writers must also agree: Rocky lost its connection at the time of the kill, and as many calls of each
kind but `fsync` are on the wire as the programs made. So a call that was sent twice with two XIDs is seen too. If K2 is a FAIL, so is every kind. A kind is

- **FAIL** if a program saw what the [table of repeated calls](../design/Restart-after-kill.md#a-call-that-is-sent-again) does not allow: any error for `fsync` or `O_EXCL`; "File exists" for `mkdir`, or "No such file" for `rm` or
  `mv`, where the wire does not show that this very call had come before; any other error. Or if the volume differs from the logs: something acknowledged is not there, a name is there that should be gone,
  or a file has another inode than the program was told, so it was made twice;
- **NOT SHOWN**, never PASS, if the run stopped before the volume was read back, if no kill came inside a call of that kind, if fewer than 20 kills came while it was being written, or, but for `fsync`, if none of the calls had been carried out: then nothing says what a repeated one gets. The run
  then ends with `RESULT NOT SHOWN` and exit 3. It is no fault: run it once more, with a new name, and [add the runs up](#k2-over-several-runs);
- **PASS** else. The line has how many kills came inside a call, how many calls that were, how many of them had been carried out, and what the programs saw.

**When a start comes near 120 s** the supervisor would give up and refuse. So after a SIGHUP or a gap of 60 s or more the driver makes no more kills, reads the volume back and ends the run by plan. The verdict is
then of the kills that were; under 20 of them no kind is shown. If a run stops in another way, K2 is a FAIL, and the kinds still say what the whole kills before it showed, but never PASS.

**`O_EXCL` fails on a server from before task `8m5`,** and must not on one of today. The old one made the file and stored its verifier in two steps, so a kill between them
gave a program "File exists" for its own file: on the emulated pair in 2 of 8 kills (`r52`, stopped by hand), in 5 of 8 (`r53`) and in 2 of 8 (`r54`), on the real pair 17 times in 40 (`r3`). Today both are one frame of the journal.
If it hits the first file of a writer with `fsync`, that writer says so and goes on, so it is a FAIL of `O_EXCL` and not of all of K2.

**Not shown by it:** a file that was lost before its own `rm` (it would look like one that was carried out; the writers of `O_EXCL` alone would show it); another process that makes the name anew between the two calls, `ln`, `rmdir` and `symlink`; more than one kill without a SIGHUP (M5); a power cut.

**It takes 15 to 25 minutes** on a pair with KVM, by estimate: 40 rounds of SIGHUP (3 to 6 s, and up to 10 s until the restart is allowed), a gap of 3 to 8 s and the short turns between them. The starts get
slower with each round, as every start reads all that was ever done. The command is that of [the run](#the-run) with `--steps k2`; without `--steps` K2 does not run, since its names would make every later step slower.

### K2 over several runs

One run says PASS for a kind as soon as one kill came inside such a call. **Before the key may be set, each kind needs 20 such kills**, and a run has fewer: a kill hits one call, of
whatever kind. So make several runs of the same build, each with a new name, and add them up:

```sh
python3 tools/lab/restart_pair_total.py docs/lab/results/20270101-restart-pair-r1 docs/lab/results/20270101-restart-pair-r2
```

It judges each run anew, counts the kills inside a call of each kind over all of them, and says PASS (exit 0), NOT SHOWN (3: too few, or none that had been carried out) or FAIL (1). A FAIL of one run is a FAIL of the whole,
and so is a run that stopped. It prints the names of the runs, and of those of the same build that lie beside them and were not given: say in the report why one was left out. Runs of two builds are refused.

### To judge a run again

The captures stay in the FreeBSD VM until somebody removes the run's folder. So a run can be judged with later rules, also one that stopped. This changes nothing in the VM and nothing in the old evidence:

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-20261226-r3 --freebsd 'ssh -F CONFIG -p 2341 root@127.0.0.1' \
    --read-again docs/lab/results/20261226-restart-pair-r3 --evidence /tmp/pair-r3-again
```

The checkout must have the plan that the run had: for `r3` and all before 2026-12-27 that is commit `2f2889d7`, as for `r1` to `r3` of that day. It copies the evidence and makes each `*.calls` anew; `read-again.txt` has the hashes of the tools that did it. **`r3` stopped at "k2-147-wire: no reading dropped"**: the turn looked before `tcpdump`'s last words had come. The
same command asks for that number and keeps it in `k2-147-wire.dropped`. By hand: `F dropped $N k2-144-arm`, with the label of the `arm` before that `wire`; its answer is the whole content of that file.
**A copy of the run's folder in the VM takes the captures along,** with hardware addresses and names: never into the repository.

## Before the run

The commands are for a pair with these ports; `CONFIG` is its ssh configuration. For another pair only the two prefixes and the pool change.

| | |
|---|---|
| FreeBSD 15.1, root | `ssh -F CONFIG -p 2341 root@127.0.0.1`, wire `10.99.0.1`, pool `hfsdata0` with 6 GiB free and `failmode=wait` (do not change it for this) |
| Rocky 9.9, root | `ssh -F CONFIG -p 2342 root@127.0.0.1`, wire `10.99.0.2`, also after a reboot; `nfs-utils` and `python3` |

**Build** in a clean checkout of the reviewed commit; the driver compares the commit in `homelabfs` with it. It takes 2 to 5 minutes without a cache:

```sh
mkdir -p /tmp/pair && export GOTOOLCHAIN=go1.27.5 CGO_ENABLED=0
GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/pair/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.freebsd ./internal/daemoncli
GOOS=linux GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.linux ./internal/daemoncli
```

From here on nothing needs a network but the loopback. **Look first**; it changes nothing, takes seconds, and must exit 0 without a line `BAD`:

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-20270101-r1 --bin /tmp/pair --pool hfsdata0 \
    --freebsd 'ssh -F CONFIG -p 2341 root@127.0.0.1' --rocky 'ssh -F CONFIG -p 2342 root@127.0.0.1' --facts
```

`CONFIG` has no jump host: the driver asks `ssh -G` and refuses one, and a lab host. It needs `BatchMode yes`, so that nothing waits for a password. A shared connection (`ControlMaster auto`, `ControlPath`, `ControlPersist 600`) saves
some 250 logins; M8 ends Rocky's, and ssh then makes a new one. **Keep the laptop awake**: a suspended pair breaks the clocks and the limits.

## The run

The same command without `--facts`. A run name is `restart-pair-YYYYMMDD-rN` and is never used twice.

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-20270101-r1 --bin /tmp/pair --pool hfsdata0 \
    --freebsd 'ssh -F CONFIG -p 2341 root@127.0.0.1' --rocky 'ssh -F CONFIG -p 2342 root@127.0.0.1'
```

**It takes 42 minutes** on a pair with KVM (r2). Estimated before it: M1 26 (its gaps alone are 23), M2, M3, M4a and M5 one each, M4 7 to 10,
M6 4, M7 4, M8 5 to 7. Nothing is asked meanwhile. Each start reads the volume's whole history, so later steps start more slowly.

`--steps m2,m3` runs only some, each run with a new name, and the verdicts of several runs may be read together. M7 alone ends with
`RESULT INCONCLUSIVE` and exit 3: that is no PASS. It writes
`docs/lab/results/YYYYMMDD-restart-pair-rN`.

**The good end** is the table of verdicts with PASS for M1 to M6, M4a and M8 and INCONCLUSIVE for M7, then as the last line
`RESULT PASS restart-pair-20270101-r1, a local pair, not f3: ...` and exit 0. `RESULT STOP ...` and `RESULT FAIL ...` exit 1, `REFUSED` exits 2: nothing
was changed in a VM. Any other end is a STOP too. After a STOP the table has FAIL with the `RESULT STOP` line for the step that stopped, and "not run" for
each step after it.

## After it

1. Copy the evidence, then clean the copy: `python3 tools/lab/evidence_scrub.py DIRECTORY`. Read it all the same: no names, addresses, serial numbers.
2. Judge the cleaned copy again: `python3 tools/lab/restart_pair_judge.py DIRECTORY`. The verdict must be the same.
3. Commit it with its `README.md`, which the driver wrote, and with a line for that in `tools/docs/doc_index.py`.
4. An independent review reads the evidence. Only then the [design](../design/Restart-after-kill.md) and the spec say more than today.

## If it stops

**Nothing is removed or repaired, and no step is repeated.** The first command that fails ends the run; the last file of the evidence has the
reason. Read it before anything else. **Never force Rocky off**, also not in M8: if it does not come back within 30 minutes, look at the export first.

Then a person clears it: [the way back](#the-way-back).

## The way back

**After a run that passed**, only the dataset and the two folders are left. Look at the names before you press return:

```sh
ssh -F CONFIG -p 2341 root@127.0.0.1 'zfs destroy -r hfsdata0/hfs-restart-pair-20270101-r1 && rm -r /var/tmp/hfs-restart-pair-20270101-r1'
ssh -F CONFIG -p 2342 root@127.0.0.1 'grep hfs-restart-pair /proc/mounts || rm -r /var/tmp/hfs-restart-pair-20270101-r1'
```

**After one that stopped**, first the rest of the run has to end. `F ACTION...` and `R ACTION...` are, in the checkout that ran:

```sh
F() { ssh -F CONFIG -p 2341 root@127.0.0.1 "exec /bin/sh -s -- $*" < tools/lab/restart-pair.sh; }
R() { ssh -F CONFIG -p 2342 root@127.0.0.1 "exec python3 -I - $*" < tools/lab/restart-pair-rocky.py; }
N=restart-pair-20270101-r1
```

**Where to begin** is said by the last turn that ran, in `turns.txt`:

| The run stopped in | Begin with |
|---|---|
| `setup-freebsd`, `install-freebsd` | Nothing runs: the two commands above. A dataset or folder that is not there is only named |
| `begin-freebsd`, `setup-rocky`, `ready-rocky` | **Row 7.** The jail, its `devfs` and a claim store may be there, and nobody has a mount |
| a step | Row 1 |
| `end-freebsd` | Row 7, once more |

| | Do | If it does not |
|---|---|---|
| 1 | `R finish $N m2-sync a`, for each writer of the step that still runs. **Not in K2:** its writers end by themselves some seconds after 2 is done | It waits for an answer, and stops after 300 s: 2 first, then the same again |
| 2 | **Not if a start took too long** and the export refuses: calls get `EIO`, go on with 3. `F do $N x-hup hup a`: a daemon serves again, and calls that wait go on. M1 has no supervisor: if no daemon runs, `F do $N x-alone alone a` | [Nobody serves any more](#if-nobody-serves-any-more) |
| 3 | `R umount $N a` | Never `-f` or `-l`: 2 again. "Device is busy" in K2: the writers still end; the same again after a minute |
| 4 | `R unstage $N a`; after a reboot of Rocky `R unstage-booted $N a` | A supervisor refuses SIGTERM as long as a stage is recorded |
| 5 | `F do $N x-down down a`, also if the export refuses; for M1 `F do $N x-down alone-end a` | |
| 6 | The same for `b` if M6 had begun, with `b` instead of `a` | |
| 7 | `F do $N end end -`: the claim stores, the jail and its `devfs` go. What is not there needs no end | It names what is left in the jail (`LEFT`): end that first, then the same again |

One row after the other, each only when the one before said `RESULT OK`. Row 7 refuses as long as a supervisor or a daemon runs, because without the
claim store no stage can be given back.

Then the two commands above. The next try takes a new run name.

**What may be repeated:** `end`, every label that begins with `x-`, and `finish`. Each gets a new file (`x-hup-2.txt`), so nothing is overwritten. A label
of the run itself is `REFUSED` a second time ("ran already"): never use one of those.

`tcpdump` of K2 ends with the turn that stops, also if the driver is gone by then, and at the latest with row 7. `tcpdump` of a gap of M1 ends with its turn, also if that stops. After a driver that was killed, wait until the turn in the VM is over (at most 10 minutes).

### If nobody serves any more

Only if row 2 does not help: no supervisor is there and none can be started. Then every call gets `EIO`, and Rocky lets go:

1. In a second terminal `F rescue $N a`. It stays there and answers.
2. Rows 1 and 3, for `a`. **Not rows 4 and 5:** a rescue takes no stage back, and there is no daemon that could be sent `down`.
3. `F rescue-end $N a`. To end the second terminal's ssh is not enough: the program in the VM would go on.
4. The same for `b` if it has a mount. Then row 7. The stage that is still recorded goes with the dataset.

### The way back, tried once on purpose

A `begin` that stops half way, with the jail and the first claim store there. As soon as the run's folder is there, a
folder takes the place of the second one's PID file, so that it cannot start. **First terminal**, which waits for that and ends by itself:

```sh
ssh -F CONFIG -p 2341 root@127.0.0.1 \
    'until [ -e /var/tmp/hfs-restart-pair-20270101-r90/run ]; do sleep 0.1; done; mkdir /var/tmp/hfs-restart-pair-20270101-r90/etcd-b.pid'
```

**Second terminal**, while the first one waits:

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-20270101-r90 --bin /tmp/pair --pool hfsdata0 --steps m5 \
    --evidence /tmp/pair-r90 --freebsd 'ssh -F CONFIG -p 2341 root@127.0.0.1' --rocky 'ssh -F CONFIG -p 2342 root@127.0.0.1'
N=restart-pair-20270101-r90   # and F and R as above
F do $N x-hup hup a           # REFUSED begin did not end well
F do $N end end -             # RESULT OK end
F do $N end end -             # again: RESULT OK end
ssh -F CONFIG -p 2341 root@127.0.0.1 'jls; mount -p | grep r90; pgrep -fl hfs-lab; ls /var/tmp/hfs-restart-pair-20270101-r90/evidence'
ssh -F CONFIG -p 2341 root@127.0.0.1 'zfs destroy -r hfsdata0/hfs-restart-pair-20270101-r90 && rm -r /var/tmp/hfs-restart-pair-20270101-r90'
```

The driver ends within a minute or two; `begin-freebsd.txt` has `RESULT STOP begin: a command failed with ...`, the table has
"not run" for M5, and exit 1. After the end no jail is listed, no `devfs` and no `hfs-lab`; only the dataset is mounted. Rocky was not touched: it has no folder of that run.

## What was tried

**2026-12-26, an emulated pair, not the proof.** FreeBSD 15.1 with ZFS and a jail, and Rocky 9.9 with its stock kernel 5.14, ran under QEMU **without
KVM** in a cloud container, in a network that had the loopback only (all but M2, M3 and M5). The scripts, programs and mounts were the real ones. Its disks
ignored flushes, and it was many times slower than a CPU, so **no time below says anything about a laptop**. The evidence is not kept, except M5
as a test (`tools/lab/testdata/restart-pair-m5.json`). Each group of steps had fresh volumes. The scripts changed between the runs; the last run
of each step is named.

| Step | Verdict | Seen |
|---|---|---|
| M2 | PASS | Gap 7.1 s. The `fsync` that was under way waited 6.4 s and succeeded; 244 and 865 records, all right |
| M3 | PASS | Gap 31 s; 175 names, each there once |
| M4a | PASS | `EIO` for a new call |
| M5 | PASS | Gap 44 s; IO 0.8 s after the second kill |
| M6 | PASS | Gaps 70 and 73 s. Volume `b` went on: 772 `fsync`s, the slowest 0.8 s |
| M7 | INCONCLUSIVE | Nobody answered for 150 s; the waiting call got `EIO` after 153 s, and what was synced before was there |
| M8 | PASS | Nobody answered for 151 s. Rocky ended only after that, and booted again 175 s after it was asked to |
| M1 | PASS | Rocky's first call came 0 to 2.4 s after the daemon listened, 12 times, also after 300 s. The call that was under way waited 307.6 s |
| M4 | PASS | 21 `umount`s, the slowest 0.5 s; longest gap 9.1 s |

Found by it, and cured: the played VMs expected another text in `killed.json` for M7 and M8; M8 read the end of the gap only after Rocky was back;
a new daemon could have served before it was held; the second file of an `end` had the wrong number, since FreeBSD's `sh` expands a line first; a run that began with M1 stopped at once, because only `up` gave a new volume its claim.

The scripts changed once more after the fourth review. With them M5 passed again. M6 passed by the rules of that day; by today's it is a FAIL,
because the `close` of `flood` came back 76 s after the gap: tests kept the CPUs busy, and the table says that both VMs waited 287 s for one. The way back was played twice: after a `begin` that was stopped on purpose, as above, and with a rescue in M1.

**K2, the same day, in five short trials, not the proof** (3, 8, 8, 8 and 3 kills instead of 40; `r52` was stopped by hand, `r53` killed too early for some writers). The best, `r54`, with 2 of the 20 kills asked for a kind. **By the rules of then:** calls that waited unread counted too, so the numbers for `fsync` say nothing:

| Kind | Verdict | Seen |
|---|---|---|
| K2 | PASS | 8 kills, one restart each; longest gap 40.9 s; every call accounted for on both sides |
| `fsync` | PASS | 16 calls without an answer, sent again with the same XID; every one succeeded |
| `O_EXCL` | **FAIL** | 17 calls, 1 carried out, 2 by half: "File exists" for the program's own file |
| `mkdir` | PASS | 8 calls, 3 carried out: "File exists" 3 times |
| `rm` | PASS | 5 calls, 1 carried out: "No such file" once |
| `mv` | NOT SHOWN | 5 calls, none carried out; nor in the trials before. One more writer does `mv` since; `r55`, 3 kills, only shows that this runs |

Nothing acknowledged was lost and nothing was made twice. Each start took about 4 s more than the one before, so 40 kills would not fit under the 120 s here; on the real pair a start took 4.9 s after a longer history.

**After the review, with the server's change of `mc5-excl-one-step`** (8 kills each, 2 of the 20 asked for): `r61` with the tools of before, `O_EXCL` PASS, 2 calls carried out, none by half. Its captures read again by the later rules: all
15 calls of `fsync` had waited unread, so NOT SHOWN. `r62` with today's tools: `fsync`, `O_EXCL` and `rm` PASS, `mkdir` and `mv` NOT SHOWN. `r63` was stopped by hand, then killed twice, so that the export refused: rows 3, 4, 5 and 7 of the way back each said `RESULT OK`.

**Seen in the jail:** each start leaves a whole workspace behind, because `remove_old_workspaces` is off: ten starts made 88 MB of 8 MB of data. The
quota of 6 GiB has room for that.

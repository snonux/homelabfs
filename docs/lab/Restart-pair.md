# One restart after a kill, on a local VM pair: run sheet (mc5, M1 to M8)

> **What:** the steps M1 to M8 of [one restart after a kill](Guest-gate-run.md#addition-mc5-one-restart-after-a-kill) for two VMs
> on a laptop: a supervisor in a FreeBSD jail on ZFS, and Rocky's kernel as NFS client. **When:** before running or reviewing it.
> **Sections:** what the pair answers and what only the lab can; where; a jail and its pool; the steps; PASS; before the run;
> the run; after it; if it stops; what was tried. This summary is not normative; the text below decides.

**Not run yet on a laptop.** It is a **local pair, not f3**: no lab host is contacted, and the scripts refuse a machine that is no VM guest.
`nfs_restart_after_kill` is on in the run's own files only, and stays off by default whatever comes out.

## What the pair answers, and what only the lab can

What decides these steps is the client's kernel, FreeBSD's kernel and ZFS, and the supervisor. The pair has the real ones of all three.

| Step | On the pair | What only the lab can show |
|---|---|---|
| M1 | **Yes.** When a client of kernel 5.14 connects again is its own timer | - |
| M2 | **Yes**, also that no byte is lost when a process is killed | How long the gap is on f3: its disk, a pool that others use too, a volume with a long history. No limit of M2 depends on it |
| M3 | **Yes.** What a repeated `OPEN` or `MKDIR` gets | - |
| M4 | **Yes** | - |
| M4a | **Yes.** `starting` lasts for as long as a start does, which is enough on both | - |
| M5 | **Yes** | - |
| M6 | **Yes**, that the second volume goes on, and what its slowest `fsync` was here | That number on f3, with its pool under other load |
| M7 | **No: always INCONCLUSIVE.** There is no kubelet. The mount's half is shown: calls wait, get `EIO` when the 120 s are over, processes end, `umount` works | What kubelet does with the pod and its probe. It needs **k3s, not f3**: a Rocky VM with k3s would do, and has no sheet yet |
| M8 | **Yes**, that Rocky ends by itself inside a gap. The pair reboots it instead of switching it off, because nobody could switch it on again | A shutdown with k3s and its pods, and how long f3's guest takes under `vm-bhyve` |

Not shown by either step here, and no condition of M1 to M8: `pf`, a VNET jail, bhyve's network, a power cut, a kill of the supervisor.

**So the pair can close M1 to M6, M4a and M8. M7 stays open**, or the owner drops it. **Decided (default, 2026-12-26):** this sheet does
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

`begin` looks from inside the jail and stops if the answer is not `wait`. **The jail of the [NFS7 window](NFS7-r8-jail.md) has none of the three.**

## The steps

`plan()` in `restart_pair_judge.py` has every turn. Each step begins with `up`, a stage and a mount, and ends with
`umount`, the end of the stage and an accepted stop of the supervisor.

| Step | Turns |
|---|---|
| M1 | No supervisor. A writer runs; the daemon is stopped, nobody listens for 5, 30, 120 and 300 s, it starts. Three times each |
| M2 | A writer with `fsync` after each record and one without; `kill`; both go on for some seconds; new mount; read back with O_DIRECT |
| M3 | The same with a loop of `O_EXCL`, `O_CREAT` and `mkdir` |
| M4 | 20 times: `kill`, `umount` at once, SIGHUP, mount. Then once more, where the stage is given back **before** SIGHUP: the alarm must end there too |
| M4a | `kill`, SIGUSR1 while `starting`; a new call; SIGHUP |
| M5 | `kill` twice without SIGHUP; a new call; SIGHUP |
| M6 | `b` is written while `a` is killed and its new daemon held for 60 s with SIGSTOP; once with a small writer on `a`, once with 16 MiB of dirty pages |
| M7 | `kill`, the new daemon held until the supervisor ends it; what the writer got; `umount`; SIGHUP |
| M8 | The same with a writer of dirty pages, and Rocky reboots inside the gap (`systemctl reboot`). Afterwards the new boot mounts and reads, and gives back the old boot's stage |

A held daemon stands in for one that hangs: it lives, and neither serves nor ends by SIGQUIT. The supervisor ends it by SIGKILL.

**No watchdog runs**, unlike in the sheet for f3: nothing else uses these VMs, and every turn has a limit of its own.

## PASS

What is missing is a FAIL. For every step: its turns are those of the plan, each once and with exit 0; the FreeBSD VM did not boot; each
`umount` took at most 15 s, without `-f` or `-l`; after each SIGHUP one daemon serves, `killed.json` is gone and the alarm says 0.

| Step | Passed if |
|---|---|
| M1 | The first call comes at most 60 s after somebody listens, 12 times. The writer got no error, and all its records are there |
| M2 | One new process and one line "restarting the daemon by itself, once"; `killed.json` says `restarted`, the alarm says 1. Both writers wrote before and after the gap without an error, and every record is right |
| M3 | The same. No `O_EXCL` or `O_CREAT` fails, and every name is there once. "File exists" of `mkdir` is counted, not a failure |
| M4 | 21 restarts as in M2, 21 times `umount` |
| M4a | It never served; no daemon; `refused` and SIGUSR1 in `killed.json`; a new call gets `EIO` |
| M5 | The second kill gets no restart: no third daemon, `refused`; a new call gets `EIO` |
| M6 | Two gaps of 60 s or more that end with a daemon that serves. No writer on `a` or `b` got an error; all records are right. The slowest `fsync` is recorded |
| M7 | INCONCLUSIVE, if IO came within 190 s of the kill, the writer got `EIO` and nothing else, ended, and `umount` worked. Else FAIL |
| M8 | Rocky booted again by itself; IO came within 190 s; what the writer had synced before is there |

## Before the run

In a clean checkout of the reviewed commit. The driver compares the commit in `homelabfs` with it.

```sh
mkdir -p /tmp/pair && export CGO_ENABLED=0
GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/pair/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.freebsd ./internal/daemoncli
GOOS=linux GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.linux ./internal/daemoncli
```

The pool needs 6 GiB free and `failmode=wait`; do not change it for this. Rocky needs `nfs-utils` and `python3`, and must have
`10.99.0.2` again after a reboot. The clocks of the VMs must be at most 2 s apart. Each prefix must run one more argument as root in its
VM, with stdin. **Look first**, which changes nothing: the command below with `--facts`.

## The run

`POOL` is the pool in the FreeBSD VM. A run name is never used twice. All steps take about 70 minutes, M1 half of that.

```sh
python3 tools/lab/restart-pair-drive.py --run restart-pair-YYYYMMDD-rN --bin /tmp/pair --pool POOL \
    --freebsd 'ssh -o BatchMode=yes root@FREEBSD' --rocky 'ssh -o BatchMode=yes root@ROCKY'
```

`--steps m2,m3` runs only some, each run with a new name, and the verdicts of several runs may be read together. It writes
`docs/lab/results/YYYYMMDD-restart-pair-rN` and ends with `RESULT PASS restart-pair-...` (exit 0), `RESULT STOP ...` or `RESULT FAIL ...` (1),
or `REFUSED` (2: nothing was changed in a VM). Any other end is a STOP too.

## After it

1. Copy the evidence, then clean the copy: `python3 tools/lab/evidence_scrub.py DIRECTORY`. Read it all the same: no names, addresses, serial numbers.
2. Judge the cleaned copy again: `python3 tools/lab/restart_pair_judge.py DIRECTORY`. The verdict must be the same.
3. Commit it with its `README.md`, which the driver wrote, and with a line for that in `tools/docs/doc_index.py`.
4. An independent review reads the evidence. Only then the [design](../design/Restart-after-kill.md) and the spec say more than today.

## If it stops

**Nothing is removed or repaired, and no step is repeated.** The first command that fails ends the run; the last file of the evidence has the
reason. Read it before anything else. **Never force Rocky off**, also not in M8: if it does not come back within 30 minutes, look at the export first.

Then a person clears it, in this order. `F` stands for `ssh root@FREEBSD 'exec /bin/sh -s --` with the script on stdin, `R` for the same with
`exec python3 -I -` and `restart-pair-rocky.py`:

1. **Rocky:** `umount /var/tmp/hfs-RUN/mnt-a` (and `mnt-b`). If it hangs, nobody answers: SIGHUP to the supervisor, or if there is none,
   `F rescue RUN a`, which answers every call with `EIO`. Then `umount` again.
2. **Rocky:** `R unstage RUN a`. A supervisor refuses SIGTERM as long as a stage is recorded. After a reboot it is `R unstage-booted RUN a`.
3. **FreeBSD:** SIGTERM to the supervisor, then to the claim stores; `jail -r hfsmc5pair`; `umount /var/tmp/hfs-RUN/root/dev`;
   `zfs destroy -r POOL/hfs-RUN`.
4. `/var/tmp/hfs-RUN` in both VMs. The next try takes a new run name.

A run that passed leaves the dataset and both folders too: steps 3 (from `zfs destroy`) and 4.

## What was tried

@TRIED@

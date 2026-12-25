# Old workspaces on a local VM pair: run sheet (fl5, D6)

> **What:** the last condition of [old workspaces](../spec/Durability/06-old-workspaces.md#not-done) before
> `remove_old_workspaces` may be on by default: `nfs-serve` in a jail under `nfs-supervise`, on a full ZFS
> dataset, through clean restarts, a SIGKILL and a snapshot. **When:** before running or reviewing it.
> **Sections:** where, and what it does not show; what runs; the order; PASS; before the run; the run;
> after it; if it stops; what only the run can show. This summary is not normative; the text below decides.

**Not run yet.** It is a **local pair, not f3**: no lab host is contacted, and the scripts refuse a machine that is no VM guest.

## Where, and what it does not show

| | |
|---|---|
| FreeBSD 15.1 VM with ZFS, `10.99.0.1` | the daemon, in the jail `hfsoldpair`; a new dataset `POOL/hfs-RUN` with a quota of 256 MiB |
| Rocky 9.9 VM, `10.99.0.2` | the kernel's NFS client, with the hard mount of the [NFS6 profile](../NFS6-result.md) |
| The laptop | the driver, with one command prefix for each VM. The two VMs never talk about their turns |

**Decided (default, 2026-12-25): the pair counts as D6's lab window**, because the condition is about ZFS, restarts and
the time limits of `tools/lab/nfs7-serve.sh`. The reviewer of the evidence has the last word. **The key stays off by default**
whatever comes out. Not shown: **f3's disk speed** and its pool, which others use too; bhyve, `pf`, a VNET jail; a power cut
(task o55 has those); a kill while a client writes; a full history; other sizes of volume.

## What runs

- The product's own `homelabfs`. Its supervisor serves a volume only for a CSI stage, so there is also a claim store and a
  guest that asks for the stage. Both are roles of the test binary `hfs-lab` (`TestGuestVMLab`), as in the
  [guest_vm window](Guest-vm-window.md). So **three files are built, not one**.
- The jail shares the VM's network stack and has only `10.99.0.1` and `127.0.0.1`. That is enough here: nothing filters the wire.
- The configuration is the run's own, with `"remove_old_workspaces": true`. Keys, records and claim store are outside the small dataset.
- **No shared secret decides whose turn it is:** the driver runs one command after the other. The stage needs a client key.
  It is made for the run, ends after 24 h, goes through the driver's memory to Rocky, and is written neither on the laptop nor into the evidence.

## The order

Rocky mounts only for its own turn and unmounts before the next step, so each read comes from the daemon and not from its cache.

| Step | FreeBSD | Then Rocky |
|---|---|---|
| `begin` | dataset, jail, volume, supervisor, first start | takes the stage; writes files of 4 KiB to 1 MiB, each with `fsync`, until 4 KiB get `ENOSPC`, and keeps each SHA-256 |
| `full` | reads the space: the dataset must be what is full, and not the budget | reads all |
| `clean-1`, `clean-2`, `clean-3` | SIGHUP to the supervisor, its planned restart: SIGTERM, a clean end, a new daemon | reads all |
| `kill` | SIGKILL to the daemon; the supervisor refuses; SIGHUP starts the next one | reads all |
| `clean-4` | SIGHUP | reads all |
| `snapshot` | `zfs snapshot`, then SIGHUP | reads all, gives the stage back |
| `end` | SIGTERM to the supervisor, which stops cleanly; claim store and jail go. The dataset stays | - |

**`clean-4` is one start more than the task asks for.** After `kill` a full dataset holds two workspaces. The rule lets the
evidence go at the start after the next clean stop, and only then is there room for another one. A snapshot before that holds both, and the next
start is refused, [as the spec says](../spec/Durability/06-old-workspaces.md#run-on-zfs). `clean-4` is also the hardest start: it has no room, removes the evidence first
and waits for ZFS to give the space back, all within the limits.

Every step records: the VM's boot time, the PIDs, the workspaces before and after with their markers, the free bytes at once and when ZFS has
settled, the seconds, the supervisor's states and the daemon's log.

## PASS

`old_workspaces_judge.py` says PASS only if the evidence shows all of this. What is missing is a FAIL.

1. **Each of the seven starts serves within the limits:** at most 15 s from the daemon's launch (`READY_S`) and, for a clean restart,
   at most 15 s from the signal to the end of the old one (`STOP_S`). The clock has whole seconds, so each time counts one second more than was read.
2. **No acknowledged file is lost:** after each start, and before the first, every file has its size and SHA-256.
3. **The volume was full by its disk:** Rocky got `ENOSPC` for 4 KiB, no more than 2 MiB over the reserve were free, and the budget was not used up.
4. **Old workspaces go:** after each clean restart only the new one is there, and the log names each one that went.
5. **The evidence of the kill stays as the spec says:** after `kill` the killed workspace is there with its marker `WORKSPACE`, its `progress` and
   all its files, and the log says why. After `clean-4` it is gone, and the log says so.
6. The snapshot is there and holds space. The VM did not boot in between, one supervisor lived through all, each daemon is another
   process, and it is the program of the plan.

## Before the run

In a clean checkout of the reviewed commit. The driver compares the commit in `homelabfs` with it.

```sh
mkdir -p /tmp/pair && export CGO_ENABLED=0
GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/pair/homelabfs.freebsd ./cmd/homelabfs
GOOS=freebsd GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.freebsd ./internal/daemoncli
GOOS=linux GOARCH=amd64 go test -c -trimpath -o /tmp/pair/hfs-lab.linux ./internal/daemoncli
```

The pool needs 1 GiB free, Rocky `nfs-utils` and `python3`. Each prefix must run one more argument as root in its VM, with stdin.

## The run

`POOL` is the pool in the FreeBSD VM. A run name is never used twice.

```sh
python3 tools/lab/old-workspaces-pair-drive.py --run old-pair-YYYYMMDD-rN --bin /tmp/pair --pool POOL \
    --freebsd 'ssh -o BatchMode=yes root@FREEBSD' --rocky 'ssh -o BatchMode=yes root@ROCKY'
```

It writes `docs/lab/results/YYYYMMDD-old-workspaces-pair-rN` and ends with `RESULT PASS old-pair-...` (exit 0) or `RESULT STOP ...` or
`RESULT FAIL ...` (1), or `REFUSED` (2: nothing was changed in a VM). Any other end is a STOP too. `--facts` only looks at both VMs.

## After it

1. Copy the evidence, then clean the copy: `python3 tools/lab/evidence_scrub.py DIRECTORY`. Read it all the same: no names, addresses, serial numbers.
2. Judge the cleaned copy again: `python3 tools/lab/old_workspaces_judge.py DIRECTORY`. The verdict must be the same.
3. Commit it with its `README.md`, which the driver wrote, and with a line for that in `tools/docs/doc_index.py`.
4. An independent review reads the evidence and says whether the pair counts as D6's window. Only then "Not done" in the spec changes.

## If it stops

**Nothing is removed or repaired, and no step is repeated.** The dataset, the jail, the processes and Rocky's files stay for a person.
The evidence so far has the reason in its last file. The next try takes a new run name, after the ports are free again.
A mount that is left on Rocky answers `EIO` as long as the supervisor lives: unmount it before anything on FreeBSD is ended.

When everything was read, a person removes it by hand, in this order: Rocky `umount`; FreeBSD the supervisor, the claim store,
`jail -r hfsoldpair`, `umount` of the jail's `dev`, `zfs destroy -r POOL/hfs-RUN`, then `/var/tmp/hfs-RUN` in both VMs.

## What only the run can show

Tried on 2026-12-25 without a VM: all of it with played hosts (`tools/lab/test_old_workspaces_pair.py`), and twice with the real `homelabfs`,
claim store and guest on Linux, with tmpfs in place of ZFS, stand-ins for the jail and FreeBSD's commands, and an NFS client in user space. Both
runs passed the judge: 294 and 295 files, 74 MB. **Each start with data took up to 10 s of the 15 s, and up to 13 s while a compiler ran beside it**,
without any disk. The time grows with the volume: with 137 MB in the workspace a start took 14 s.
A laptop's disk and ZFS come on top, so a FAIL of rule 1 is possible, and is then a finding and not a fault of the scripts.

Assumed of FreeBSD, and seen first in `begin` or `clean-1`:

- a jail that shares the stack binds and reaches `127.0.0.1` when that is in its `ip4.addr`;
- `daemon -p` and `jexec` keep the PID, and in the jail the supervisor finds its own program to start the daemon;
- in the jail `statfs` hides where the dataset is mounted. The removal's mount check must work there all the same: if it does not,
  `clean-1` keeps the old workspace, and the run fails.

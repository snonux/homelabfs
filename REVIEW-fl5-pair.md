# Review: fl5, D6, the window on a local pair of VMs

Reviewed: `fl5-pair-window` at cd3404e4 against `main` (15e5d582). Tests: branch `fl5-pair-review-tests`. No product code changed.

## Verdict: PASS with conditions

**Nothing in the scripts blocks the run in the VMs tonight.** Four things are done by hand first, and one is decided first.

I ran the author's scripts on a real FreeBSD 15.1-RELEASE (ZFS) and a real Rocky 9.9, two throwaway VMs in the reviewer's container; no
host of yours was contacted. They were emulated without KVM, so **a start took about 100 s and the 15 s limit could not be judged**. A
full run (`r3`) had one line changed in a scratch copy, the smallest quota (70 MiB). It went from `begin` to `end`, and every
rule of the judge but the 15 s held: with that limit at 200 s its evidence gets PASS.

### Before the run in the VMs

| | What | Why |
|---|---|---|
| V1 | `date -u +%s` in both VMs: the same to some seconds | Certificates begin 1 h before they are made. With Rocky 2 h behind FreeBSD, `facts` said OK and `stage` failed: "not yet valid". A VM clock in local time does that |
| V2 | On Rocky `ip -br addr \| grep 10.99.0.2` and `ip route get 10.99.0.1` without `via` | `rocky facts` looks for neither. Without the address all facts were OK, the request left by the default route, and the run stopped at `stage` |
| V3 | A second shell in the FreeBSD VM with the two loops of [question 6](#6-the-15-s-limit), from `begin` to `end` | The evidence has no CPU or disk reading, and it cannot be had afterwards |
| V4 | Say now what a red of rule 1 will mean, above all in `clean-4` | It is likely, see question 6 |
| V5 | If it stops between `stage` and `unstage`: Rocky `umount`, then on Rocky `python3 -I - unstage RUN` with the script on stdin, then the sheet's order | The supervisor refuses SIGTERM while a stage is recorded, so the sheet's order hangs at its second point. Seen; with `unstage` first the rest of the order worked |

### Before the key

| | What |
|---|---|
| K1 | The judge: the gaps of [question 1](#1-the-judge). They can be mended after the run, and the kept evidence judged again |
| K2 | The sheet and the README that the driver writes say what "full" means here, and that no removal ran at ZFS's quota ([question 5](#5-full-with-2-mib-above-the-reserve)) |
| K3 | They also say that the start after a kill **and** a snapshot is refused, and so is **the second start after any snapshot** ([question 4](#4-clean-4)). Whoever turns the key on must know it |
| K4 | `unstage` in "If it stops"; Rocky's side asks whether it is a VM and has `10.99.0.2`; `sysctl` without an answer is a refusal; the driver does not say REFUSED, exit 2, once something was changed |

### Before a lab step

| | What |
|---|---|
| L1 | The guard "is a VM guest" does not keep the scripts off the lab: `hfs-test0` to `2` and the Rocky VMs are guests too. Only the addresses do. Another guard is needed before anything like this goes near f3 |
| L2 | No snapshot job may cover the small dataset, or it needs room for what snapshots hold: f3's job takes one every 10 minutes |
| L3 | The time limits on f3's disk and CPU |

## 1. The judge

**Seen, 13 of 13** (`Evidence.test_seen`): foreign steps by PIDs, foreign checks by hashes, cut files, doubled readings, evidence of the kill
that lost a file, a daemon that hangs, ENOSPC only for large files, numbers without an answer.

**Still PASS.** Each is a test marked `expectedFailure`; once mended it "passes unexpectedly", then the mark goes.

| Weight | Planted | Why it matters |
|---|---|---|
| High | **The verdict depends on Python's hash seed.** `kill` names a killed workspace that `clean-3` never left: 2 of 6 seeds said PASS | `old_go` takes "the other one" from a set, and never compares `kill`'s BEFORE with `clean-3`'s AFTER |
| High | An `ERROR` "the journal has lost its end", a `WARN` "goes on without its marker", a `panic:` in the daemon's log | The judge reads only the lines it looks for. A warning that nobody expected should be a FAIL, or at least be printed |
| Medium | `state.log`, `supervise.log`, `etcd.log`, both `facts` missing; facts of FreeBSD 14.4 | The sheet says that what is missing is a FAIL. The driver drops a log that it cannot fetch without a word |
| Medium | A check cut behind its files, or ending in `RESULT STOP`; a file that only fill's own count still has | Rocky's `RESULT` lines are never read |
| Medium | A plan or snapshot of another run, another quota, a step a day older than the one before | Nothing ties the FreeBSD side, Rocky's side and the plan together but PIDs and hashes |
| Low | The new workspace with 0 files | It serves, so the checks would fail first |

Two more, not planted. The script reads `launched` when it sees the line, so on a VM that stalls a start is measured too short: the supervisor's
log has milliseconds ("restarting the daemon", "serves the export"), and the judge should compare. And it does not ask that `clean-4` removed
the killed workspace **before** its start. It did in `r3`.

## 2. Hosts, variables, stops

- **No wrong word reaches anything** (`Variables`): 16 calls with empty, foreign or odd words end with 2 and make nothing; so do
  a link in place of the folder and another run's folder.
- The scripts destroy nothing: the only removals are `jail -r hfsoldpair` and `umount` of the jail's `/dev`, both at a clean end.
- f3 itself is refused twice (no VM guest, `vmm` loaded). For its guests see L1. **Rocky's side has no guard at all**, against the sheet's
  first paragraph. With a wrong `--rocky` it leaves a folder and a client key on that machine, and removes nothing.
- `kern.vm_guest` is compared with `none`, so no answer counts as a VM. The driver says REFUSED and exit 2, "nothing was changed",
  also when its prefix goes away in the middle.

Left after a stop, with the connection lost at each step (`Stops`), and seen in real stops at `stage`, `clean-1` and `kill`:

| Lost at | Dataset, folder | Jail, `/dev`, claim store, supervisor | Mount on Rocky | Stage |
|---|---|---|---|---|
| `install`, `begin` | yes | no (inside `begin`: what it got to) | no | no |
| `full` to `snapshot` | yes | yes | no | **yes: V5** |
| `end` | yes | yes | no | no |

If the laptop loses the connection, a FreeBSD step goes on to its end in the VM. Look at its file there before removing anything. Rocky's side
unmounts first. A mount stays only if `umount` itself fails, and the script says so.

## 3. The assumptions on FreeBSD

**All held on 15.1.** How to see each within a minute in your VM; `D=/var/tmp/hfs-RUN`:

| Assumption | Held | Look |
|---|---|---|
| Loopback in a jail that shares the stack | yes | `jls -j hfsoldpair ip4.addr` has both; `sockstat -4l \| grep 32379` shows `127.0.0.1`; `begin.txt` ends with `RESULT OK` |
| PIDs through `daemon -p`, `sh -c exec`, `jexec` | yes | `ps -axww -o pid= -o ppid= -o jid= -o args= \| grep nfs-`: the supervisor's PID is that in `$D/supervise.pid`, the daemon's parent is it, the jail's number is not 0. `daemon(8)` stays as a parent with jail 0 |
| The program finds itself in the jail | yes | `binary_sha256` in `begin.txt` is `homelabfs.freebsd` in `plan.txt` |
| The removal's mount check in the jail | yes | `clean-1.txt`: `LOG ... removed a workspace ... marker=STOPPED` and `"old_workspaces_removed":1` |
| It still protects there | yes, not part of the window | `statfs` gives name `[restricted]` and identity 0 for every mount, so only `st_dev` tells them apart. It does: nullfs of the same file system, tmpfs and a child dataset all stop the removal (`TestReviewPairMountsSeenFromAJail`, 7 of 7) |
| `ps`, `find -ls`, `sed`, `date +%s`, `kern.boottime`, `sockstat`, `tail -n +N` | yes | `begin.txt`: `boot`, `pid`, `launched` have numbers; `AFTER` has files and bytes over 0. `ps -o a=,b=` does **not** work; the script does not use it |
| Free space comes back, and 8 s without change say so | yes, after about 5 s | `settle_seconds` is 13 to 14 after a removal, 8 to 9 without one |
| Rocky, SELinux enforcing, runs `hfs-lab` from `/var/tmp`; `ENOSPC` reaches it for 4 KiB | yes | `rocky-stage.txt`, end of `rocky-fill.txt` |

## 4. `clean-4`

**Justified, and still it hides what matters in use.** The spec says that the evidence goes at the start after the next clean stop, and that a
snapshot over two workspaces makes the next start fail. `clean-4` also tests what no other step does: a start without room, which
removes the evidence first. In `r3` that happened, 25 s into the start. Keep it.

What it steps around, seen on real ZFS with a full volume (`r4`):

1. **Kill, snapshot, start: refused, the export answers IO.** The evidence of the kill was removed for nothing, since the snapshot holds its
   space. A second start was refused too. With the snapshot destroyed the next one served, and all 72 files had their hashes.
2. **No kill at all: snapshot, start, start.** The first serves, **the second is refused** (12.7 MB free, 24.4 MB needed). The window ends just between the two.

No data is lost, it is as the spec says, and without the key it is no better. But a dataset under a periodic snapshot job meets it. One more step
after `snapshot` would show it: SIGHUP, expect `refusing`, destroy the run's own snapshot, SIGHUP, check. If not that, K3.

## 5. "Full" with 2 MiB above the reserve

The measure is right for the volume: the readings were 35 to 270 KB over the reserve, and `ENOSPC` came for 4 KiB. **But the dataset is not full when the
removal runs.** The reserve is there for the start, which spends half to two thirds of it, and the rest was free: 12 of 70 MiB at each
removal, and about 40 of 256 MiB by the author's numbers. So each removal began with the rename to `REMOVING`, and the way without it, by `progress`, never ran.

That way is shown elsewhere, by the `last-block` cases of `TestZFSFullDatasets`, outside a jail and without the supervisor. The window
cannot easily do it: with nothing free, a start needs two old workspaces that may go. I accept it, if the text says so (K2).

## 6. The 15 s limit

**From this evidence alone it cannot be told apart.** Keep the readings of two loops (V3; both forms tried on 15.1):

```sh
zpool iostat -T u -l POOL 1 >/var/tmp/pair-disk.log &
while sleep 1; do echo "$(date +%s) $(ps -axww -o pid= -o time= -o args= | grep '[n]fs-serve --config') free $(zfs get -Hp -o value available POOL/hfs-RUN 2>/dev/null)"; done >/var/tmp/pair-cpu.log
```

Take the daemon's CPU time at `served` and compare it with `served - launched`:

| CPU time | Disk | A red is |
|---|---|---|
| Most of the start (here 78 to 84 of 96 to 102 s) | any | **On the product**: work that grows with the volume. No disk cures it. Give the VM's CPU with the result |
| Much less | busy, waits of many ms | **On the VM's disk**. Say nothing of the product; f3's disk decides |
| Much less | idle, `free` rises only at the end | **On the product's design**: the wait for ZFS to give space back |

**Expect red in `clean-4`.** The author's starts took up to 10 s on tmpfs, without a disk and with space that comes back at once. On ZFS it came
about 5 s later, and only `clean-4` has to wait for it. The spec gives removal and wait 10 s and leaves the start 5 s, which a volume of
74 MB does not meet. That would be a finding on the limit or on the product, not on the scripts. A red of rule 1 does not stop the run, so all other rules
are answered all the same; only a start over 2 minutes stops it.

## Not shown

The 15 s; the quota of 256 MiB with real speed; a VM with KVM; that each of Rocky's reads came from the daemon (it does remount for each
turn); the race suite. `golangci-lint` without limits names one `errcheck` in `supervise_refuse.go:134`, a file that this branch does not touch.

## What to attack first

Whoever reads the evidence: the daemon's log for `ERROR`, `WARN` and `panic`, since the judge does not; then the CPU time in each start.

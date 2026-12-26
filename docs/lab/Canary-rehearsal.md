# The canary's rehearsal in two local VMs

> **What:** how the canary's run sheet is rehearsed (task `xk5`, CN9): the two VMs, the hosts file, the commands,
> everything that differs from the lab, and what a VM cannot show.
> **When:** before the first canary, and after each change of the driver or of the sheet. The same script with other
> times is [24 hours on the laptop pair](../design/Canary-plan/09-laptop-pair.md).
> **Sections:** the commands; the network of the pair; the short scripts first; the hosts file; the two VMs; what differs; what is played; what it cannot show; C6; kills;
> after a run.

`tools/lab/canary-rehearse.sh` runs the blocks of [Canary-run](Canary-run.md) with their own words, in their order,
against the real driver. Its tests play both hosts. On real VMs only its reviewer has run it, in part (2026-12-26).

## The commands

At the root of a clean checkout. The program is built from it as in section 1.1 of the sheet, in a normal shell; all else
in **one** shell of the pair's own network, in which both VMs run too:

```
mkdir -p /tmp/canary-build
GOTOOLCHAIN=go1.27.4 GOEXPERIMENT=nodwarf5 CGO_ENABLED=0 GOOS=freebsd GOARCH=amd64 go build -trimpath -o /tmp/canary-build/homelabfs ./cmd/homelabfs
tools/lab/canary-pair-net.sh bash
for vm in freebsd rocky; do tools/lab/canary-pair-vm.sh ~/vms/$vm on; done
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs --dry-run
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs --lost-write
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs --kill rocky-stopped
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs --c6
tools/lab/canary-rehearse.sh --hosts ~/canary-vms.txt --bin /tmp/canary-build/homelabfs --day --i-may-stay-on
```

The dry run only reads and ends with 3. A whole run takes about 2 hours: `unload` is refused before the plan's one hour of watching
is over. `--c6` takes about 1 hour. **Before each run both VMs go back to their snapshot** (below): a run without a `PASS` keeps its volume,
and the next one is refused beside it. The good end is a canary with `RESULT VERDICT PASS` that leaves nothing, and status 4, `RESULT PASS WITH SKIPS: ...`, with only the steps that the sheet marks `on=lab`. The last line is for the day, and only
after a rehearsal that passed. Status 5, `RESULT INTERRUPTED`: the laptop did not run through. Each run has a new
directory below `/var/tmp` (`--work` names another; letters, digits and `/._+-` only, not on a `noexec` file system): `steps.tsv`, `steps/`, `played.log`, `c6/`, and the run's evidence in `checkout/docs/lab/results`.

## The network of the pair

`tools/lab/canary-pair-net.sh COMMAND` runs COMMAND in a network namespace that has the loopback and nothing else, without root.
From there the real f3, which is production, cannot be reached by the network, whatever `ssh` stands on `PATH`. QEMU's user
network and its forwarded ports work in it. **`canary-rehearse.sh` refuses to run beside any other link or route.** The
word `--f3-can-be-reached` lifts that and says what it means; then only the stand-in for `ssh` is between a step and f3.

- **Each call makes a new namespace.** Both VMs, the script and any `ssh` of yours to a VM belong into the same one, so begin one shell
  with it, inside `tmux` (a `tmux` typed in it joins the server outside). `ROCKY_START` starts Rocky in the script's own namespace.
- That shell is gone, the VMs still run: `nsenter -t PID --user --net --preserve-credentials bash`, with the number in `freebsd.pid`.
- **A socket file leads out of it.** An open `ControlMaster` connection to f3 answers from inside, tried on 2026-12-26: the script asks for
  one and refuses. libvirt's daemon is outside as well, and so are the VMs that `virsh` starts: they cannot be reached. Use `canary-pair-vm.sh`.
- Before each step the script also asks `ssh` who it is, as the driver calls it; no answer of its own stand-in, no step.

## First, the short scripts on the same VMs

They find in minutes what would end a rehearsal after an hour. On the FreeBSD VM, as root, in a copy of the checkout (each cleans up
after itself, but leaves files below `/var/tmp`), then on the Rocky VM; afterwards both go back to their snapshots:

```
sh tools/lab/canary-watch-vm.sh --jail --step-clock
sh tools/lab/canary-fail-vm.sh tools/lab/canary-fail.sh
bash tools/lab/canary-load-vm.sh
```

What they show: [part 6](../design/Canary-plan/06-watcher.md), [7](../design/Canary-plan/07-failures.md), [8](../design/Canary-plan/08-load.md).
`canary-fail-vm.sh` makes the bridge `vm-hfsnfs` itself: run it before that bridge is set up, or on a FreeBSD VM without it.

## The hosts file

Outside the repository, `KEY=VALUE`, exactly these six. The ports are examples:

```
F3_SSH=ssh -p 2201 lab@127.0.0.1
ROCKY_SSH=ssh -p 2202 root@127.0.0.1
ROCKY_STATE=/home/me/homelabfs/tools/lab/canary-pair-vm.sh /home/me/vms/rocky state
ROCKY_START=/home/me/homelabfs/tools/lab/canary-pair-vm.sh /home/me/vms/rocky on
ROCKY_STOP=/home/me/homelabfs/tools/lab/canary-pair-vm.sh /home/me/vms/rocky off
IMAGES=/home/me/vms
```

`IMAGES` is where the VMs' disks lie. `ROCKY_STATE` prints a line with `running`, or with `shut off`, `stopped` or `off`. `ROCKY_STOP` asks for a clean end;
`ROCKY_STOP=guest` is `systemctl poweroff` in the VM. A key or a host key belongs into `~/.ssh/config`; both logins work without a question.

**The three power commands must be of the very VM behind `ROCKY_SSH`. Nothing can check that before F3: with a wrong name F3
switches off ANOTHER VM of this machine**, cleanly, but in the middle of its work. The script sees it afterwards (`ROCKY_SSH` still
answers), writes `ANOTHER VM WENT DOWN` into `played.log`, and the run fails.

Refused: words behind the host, and an option that runs a command; a hypervisor on another host; `poweroff` and the like of this machine; a name of the lab (`f0` to `f3`, `*.lan`), a host that `ssh -G` does not resolve to the loopback, a jump host or
a proxy command, a stop by force. Then the VMs are read, for a tunnel on the loopback can lead anywhere: a
FreeBSD that is no VM or runs VMs itself (f3), and a Rocky under bhyve or with the address of the lab's Rocky, are refused.

## The two VMs

| | FreeBSD, for f3 | Rocky, the client |
|---|---|---|
| System | 15.1, 2 CPUs, 2 GiB, 2 GiB of swap, root on ZFS with the pool `zroot` and 20 GiB free | 9.9, 2 CPUs, 2 GiB, SELinux enforcing |
| KVM | **needed**: `sysctl kern.vm_guest` says `kvm`. Without it the daemon's start took 130 to 201 s, over the driver's 100 s and the dead-man's 120 s, and F1 ended as `NOT KNOWN` | **needed**: `systemd-detect-virt` says `kvm`, not `qemu` |
| Login | a user with `doas` without a password for everything, as on f3; its shell `tcsh` | `root` |
| First card | the user network with ssh forwarded to the loopback | the same |
| Second card, QEMU's UDP socket on the loopback | the private wire, no address; the only member of the bridge `vm-hfsnfs`, which has no address | the private wire, no address and no connection; its MAC address is `MAC=` in `tools/lab/nfs7-rocky.sh` |
| `/etc/hosts` | the line `10.0.2.2 pair-host`: its sshd looks up the caller's name and waits 30 s without a DNS; a call must take under 2 s | - |
| Installed | `doas`; `pf` loaded with a rule set that lets ssh in; no zrepl, no vm-bhyve | `nfs-utils`, `nftables`, `socat`, NetworkManager, `python3` |
| Clock | within 2 s of this machine's: the driver wants 3. `kern.timecounter.hardware` is `kvmclock`; set once, then no `ntpd`: a step of it ends the run | the same; `chronyd` with the laptop's clock (`refclock PHC /dev/ptp0`, module `ptp_kvm`), no server |

On the FreeBSD VM, once, as root (`vtnet1` is the second card): `sysrc cloned_interfaces="bridge0"
ifconfig_bridge0_name="vm-hfsnfs" ifconfig_vm_hfsnfs="addm vtnet1 up" ifconfig_vtnet1="up" pf_enable="YES"`, then a restart. The bridge gets no address. By hand one call makes one change: FreeBSD's `ifconfig` does
not take `addm X` and `inet A/30` together. `sysctl vfs.zfs.arc.max=536870912` after each start, or in `/etc/sysctl.conf`.
On the Rocky VM: `dnf install nfs-utils nftables socat` (`prep-net` proves its filter with `socat`; the cloud image has none), and a
file in `/etc/NetworkManager/conf.d` with `no-auto-default=*`. Packages need the internet: install them before the VMs move into the pair's network.

### Off, the snapshot, and back to it

`tools/lab/canary-pair-vm.sh DIR/NAME {on|off|state|save|back}` runs one VM by QEMU, without root. `on` refuses a `DIR/NAME.mon` over 107 bytes: no socket has a longer path. The disk is `NAME.qcow2`; `NAME.args` has the other arguments, one on each
line. For FreeBSD, with KVM; Rocky has port 2202, the two UDP ports the other way round, and `,mac=` with the `MAC=` of `nfs7-rocky.sh` in the last line:

```
-machine
q35,accel=kvm
-cpu
host
-smp
2
-m
2048
-netdev
user,id=n0,hostfwd=tcp:127.0.0.1:2201-:22
-device
virtio-net-pci,netdev=n0
-netdev
socket,id=n1,udp=127.0.0.1:7802,localaddr=127.0.0.1:7801
-device
virtio-net-pci,netdev=n1
```

Once, when both are set up: **`off` for both, then the snapshot.** A snapshot of a running VM brings back an old clock and a disk in
the middle of a write; `save` and `back` refuse a VM that runs.

```
for vm in freebsd rocky; do tools/lab/canary-pair-vm.sh ~/vms/$vm off && tools/lab/canary-pair-vm.sh ~/vms/$vm save; done
```

Before each run, after a look at what the last one left (`back` loses it):

```
for vm in freebsd rocky; do tools/lab/canary-pair-vm.sh ~/vms/$vm off && tools/lab/canary-pair-vm.sh ~/vms/$vm back && tools/lab/canary-pair-vm.sh ~/vms/$vm on; done
```

`off` presses the power button and forces nothing: a VM that hangs on a hard mount stays on, and a person decides.

## What differs

| On the lab | In the rehearsal | So it does not show |
|---|---|---|
| f3 is a machine of its own; Rocky is its guest under bhyve | Two VMs side by side; the workstation switches Rocky's off and on | that `vm stop` ends Rocky cleanly and in time, and what f3 does to a guest when memory is short |
| The wire is a virtio card on f3's own bridge | The bridge has the VM's second card as its member | bhyve's network device under load |
| f3's pf, with its real rules | A small rule set | that f3's rules let the jail's traffic pass |
| 15.7 GiB, swap, a ZFS cache with a limit | 2 GiB, a cache limit of 512 MiB; memory and swap are played for the driver | the memory rule, the limit of 1.5 GiB, swap that grows over a day |
| zrepl replicates to f2 every 10 minutes | None; its answer is played, the dataset tool finds no configuration | that the exclusion of `zroot/hfs-canary` works, and the snapshot job's part of `verify` |
| Rocky runs a cluster, iormesh, a VPN | An empty Rocky | F3 with real services: `boot-check`, `lan-check`, who is logged in |
| 24 hours, pace 300 s, 259 rounds | 1 hour, pace 300 s, 8 rounds | anything that grows with time: the history, the metadata, swap |
| The wait of 660 s for a snapshot | 20 s | - |
| The suite on the commit, a guest gate with the program | Both **planted** in the disposable copy, and named so there | B4 and B6 |
| The lock in the user's home, one for all runs | A home of its own in the work directory | a run that another session owes |
| The names `f3`, `rocky.lan` and their host keys | `ssh` on PATH turns them into the VMs and drops the driver's own options | the pinned host key |
| The driver from the day's own evidence folder | From a copy of the checkout | - |

Not shortened: the pace, the 900 s between two failures, the 60 s without the link, the watcher's times. A `RESULT VERDICT PASS` here is
the evaluator's word on one hour with these two VMs: **it is no canary's PASS**, and it does not look at the planted B4 and B6.

### What is played

By `tools/lab/canary_rehearse.py`; a test compares this list with it. All else is the VMs' own answer.

| Where | What | How |
|---|---|---|
| f3 | `vm list`, `vm switch list`, `vm stop rocky`, `vm start rocky` | a request in a file; the workstation switches the Rocky VM off and on |
| f3 | `/dev/vmm` | one entry `rocky` while that VM runs |
| f3 | `swapinfo -k` in the driver's reads | no swap in use; the watcher reads the real one |
| f3 | `sysctl` of the memory in the driver's first read and in `vms.sh`; not the cache's limit | 16 GiB; 6 GiB available, 14 GiB with Rocky stopped |
| f3 | the line of Rocky's bhyve in `ps` | 8 GiB held; its age is that of the last start |
| f3 | `zrepl status --mode dump` | idle |
| Rocky | `nfs7-rocky.sh lan-check` | passes |
| Rocky | `nfs7-rocky.sh boot-check` | passes |
| Rocky | `rocky-iormesh-check.sh` | clean |

## What a VM cannot show

- **bhyve**: Rocky's clean stop by ACPI, its time, its start with 12 GiB wired, a guest that f3 kills.
- **pf of f3**: its rules, and that it never sees the jail's traffic.
- **Replication**: that no job takes the canary's dataset, and that one at work holds F3 back.
- **The memory rule**: 13 GiB, swap 0 and the age of Rocky's bhyve pass here by played numbers. **On the lab it is the likeliest reason why F3 is refused.**
- **A day**: wear, growth, the night's jobs.

## C6: the client's calls

A run of its own, `--c6`: the sheet up to `watch`, then this on a mount of its own in the place of the workload, then `cleanup`. Only here ([part 2](../design/Canary-plan/02-workload.md)):
`tools/lab/canary_c6.py`. One real `paced` runs three rounds 305 s apart, the third with a check, in a directory of its
own. The task names two short measurements, the review five points; the two are the lists of its point 5, and all five are taken:

| | Where in `c6/` | Look at |
|---|---|---|
| Calls by procedure, `retrans` | `RESULT`: `plain_round`, `checked_round` | A plain round over 25 operations, one with a check over 40: status 1, **the pace must be lower** |
| The wire | `wire_round_2`, `wire_round_3`, `wire.pcap` | WRITE: `stable`, `over_old_data` (true: a write begins before the acknowledged end); CREATE `how`; SETATTR `sets`; `longest_wait_ms` |
| `operations` before, after, 335 s later | `before-round-2.json` and the others | `later`: the release of the handles |
| The mount as the kernel has it | `options` | `hard`, and no `nocto`; else status 1 |
| Lists | `lists`, `odd_check` | Is a new file seen in a directory held open? Is a removed open file `.nfsXXXX`, and is the check then `unknown`? |

For the smoke: `smoke/use.json` in the evidence is the use of the history. A C6 that does not pass ends the run as FAIL.
**A measurement on a VM counts for the client's calls, not for its times.**

## Kills of the driver

`--kill POINT` ends the driver and its calls with SIGKILL when the journal has `intent POINT`; `--kill POINT+20` 20 s later.
Then the sheet's way back must work: `rocky-back` if Rocky was being stopped or started, `cleanup` until it ends, `kept`,
`verdict`, and nothing is left. One point in each run, in this order of weight:

| Point | Why |
|---|---|
| `rocky-stopped`, `rocky-stopped+20`, `rocky-started` | Rocky is down, or on its way, and nobody waits for it |
| `F2-cut` | The link is down; only f3's own guard sets it up again |
| `F1`, `F3-daemon-stop`, `F3-daemon` | A hard mount without a daemon; a daemon without its watcher |
| `smoke-daemon+60`, `smoke-restart` | The driver gave the heartbeat: the dead-man must end the volume before Rocky can unmount |
| `daemon`, `watcher` | The daemon runs and the watcher may not |
| `load-mount-a`, `load-start`, `unload-stop`, `unload-umount` | A mount or a workload under the watcher, and nobody waits |
| `dataset`, `jail`, `net`, `stage-f3` | `cleanup` must end with `RESULT PASS cleanup` |
| `unwatch` has `watcher-stop`, `daemon-stop`; `cleanup` has `undo-net`, `undo-jail` | An end that is cut, and taken up again |

## After a run

FAIL: both VMs stay as they are, and the last line names the step. `steps/NNN-NAME.out` is its output, and
`checkout/docs/lab/results/*-canary-r901` the run's folder. Look first, then the snapshots. A run whose `C6` or a kill found something is
a finding for the driver's author: with the folder, the point and the commit. Nothing of a rehearsal is committed as a canary's evidence.

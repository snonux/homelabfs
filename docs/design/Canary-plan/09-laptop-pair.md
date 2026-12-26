# Canary plan, part 9: 24 hours on the laptop pair

> **What:** the canary's day in two local VMs on one laptop, while f3 carries production: the pair, what changes in
> the plan, what stays unproved, and what happens when the laptop sleeps, restarts or its clock jumps.
> **When:** before that run, and before anybody quotes its result.
> **Sections:** the name; the pair; the same script; what changes in the plan; the host profile; interrupted;
> before the start; how to begin again; **what stays unproved**; defaults taken.

**This is never "the canary on f3".** Task `zk5` stays open, whatever comes out here. Since 2026-12-25 f3 carries a
production node with 12 of its 16 GiB, so the canary cannot run there until its owner gives a day for it. The tool
writes this run's name into the evidence (`README.md`, run number `r924`) and before its last line.
**No whole run on VMs yet** (2026-12-26): the tests play both.

## The pair

| | Plays | System |
|---|---|---|
| FreeBSD VM | f3, with the jail, the daemon, the watcher | 15.1, ZFS pool `zroot`, 2 vCPU, 2 GiB, 2 GiB of swap |
| Rocky VM | Rocky, the client | 9.9, SELinux enforcing, 2 vCPU, 2 GiB |
| Private wire | the bridge `vm-hfsnfs` | a second card in each VM; QEMU's UDP socket on the laptop's loopback |
| The laptop | the workstation | ssh to both over its loopback |

Nothing of it goes over the Wi-Fi: the laptop may change networks. Both VMs and the script run in a network namespace
that has the loopback alone (`canary-pair-net.sh`), so the real f3 cannot be reached; the script refuses any other. How both are set up:
[Canary-rehearsal](../../lab/Canary-rehearsal.md).

## The same script

`tools/lab/canary-rehearse.sh`: the rehearsal takes about two hours, `--day` the plan's own times. Both run the blocks of
[the run sheet](../../lab/Canary-run.md) against the real driver.

| | Rehearsal | `--day --i-may-stay-on` |
|---|---|---|
| Hours, pace, rounds | 1 h, 300 s, 8 | [canary-values.json](../../lab/canary-values.json): 24 h, 300 s, 259 |
| F1, F2, F3 | as soon as the driver lets them | T0 + 21:00, 21:30, 22:00, as in the sheet |
| The end (`unload`) | T0 + 1:00 | T0 + 24:02; the watcher would end it at 25:00 |
| In between | - | the sheet's `look` every hour; "not known" is asked three times |
| `--kill`, `--lost-write`, `--c6` | yes, each a run of its own | refused: C6 is measured before |
| Run | `canary-DAY-r901` | `canary-DAY-r924` |

## What changes in the plan

| Point | On the pair | What stands in for it |
|---|---|---|
| B4 the full suite | `--suite RECORD` takes the real record of the program's commit; without it one is **planted** | nothing, if planted; the README says which |
| B5 the program | as on f3 | - |
| B6 a guest gate with exactly this program | **planted**: r9's folder with this program's hash | in part, below |
| B9 Rocky runs, every other VM is stopped | `vm list` is played: only Rocky runs | the look at the VMs refuses a FreeBSD that is no VM or runs VMs |
| B10 memory: swap 0, 13 GiB with Rocky stopped, bhyve under 12 h old | played numbers | the VM's own memory, swap and cache limit are read before the start; **the watcher reads the real ones all day** |
| B11 disk | as on f3, on the VM's pool | - |
| B12 switch, card, `nfs-utils`; B13 nothing left | the real reads | - |
| F1, F2 | as on f3 | - |
| F3 Rocky's clean restart | real for the client: a clean stop, a new boot, SELinux, the mount again. **Without the 13 GiB rule** | the hypervisor's power button in the place of `vm stop` |
| pf | the VM's own, a small rule set | - |
| The clock | the driver's limit of 3 s at `check` | the clocks of laptop and VMs are watched all day, below |
| The ZFS cache limit | `vfs.zfs.arc.max=536870912` on the VM, set after each start; not f3's 1610612736 | the script and the driver read the real one: the driver takes any limit up to f3's |
| The watcher's rule "pages out in five readings with under 1 GiB free" | as on f3 | with 2 GiB there is seldom 1 GiB free: **five minutes of paging end the run** as `host:`, INCONCLUSIVE |
| Replication | none | - |

**B6.** What of the gate this run does itself, with this program:

| Gate | Here |
|---|---|
| G1 mount | the smoke's `basic`, `rename`, `locks`, `mmap`, `ids`, SQLite, all read again after a restart |
| G3 kill | F1: SIGKILL while the workload runs, then a check. Once, not five times |
| G8 open | in part: the smoke's clean restart under two mounts, with no file open |
| G8 clean, G8 killed (`internal/nodemount`), G7 (pods and labels) | **nothing** |

`guestgate-rehearse.sh` runs on Linux with a soft mount and another build: no stand-in. `guestgate.sh` itself against the
pair would be the full answer; it was not tried through the profile.

## The host profile

`canary-window.sh` knows the hosts `f3` and `root@rocky.lan`. **No line of it was changed for the pair, so no check
for f3 is weaker.** The profile is a file of its own, `canary_rehearse.py`, which stands on `PATH` as `ssh` and only
in the run's own disposable copy:

- before each step the script asks `ssh` who it is; without the profile's own answer the step does not begin;
- it takes the two hosts from the hosts file, and refuses the lab's names, any address that is not the loopback by
  `ssh -G`, and a jump or proxy, at **every call**;
- it passes on only calls to those two names; the driver on f3 without it reaches f3 with all its checks;
- what it plays is one list, which a test holds against the page.

An option `--profile` in the driver was not built: it would be a switch in the tool that touches f3.

## Interrupted

A laptop that sleeps, loses its power, restarts or gets another time ends the run. **The result is then INTERRUPTED**
(status 5): not a FAIL of HomelabFS, and never a PASS. The rest of the day proves nothing: the leases, the heartbeat
and the 24 hours all rest on time.

The driver and the watcher cannot tell it: both see a heartbeat that is too old or a clock set back, and end the volume,
rightly (`INCONCLUSIVE`, or a step that fails). So `canary_pair.py` watches beside them, and has the last word:

| Seen | By | Reason |
|---|---|---|
| boottime gains over 2 s on the monotonic clock | the laptop, every 5 s | it slept |
| no sample for over a minute | the laptop | it stood still |
| the wall clock moves over 5 s against boottime | the laptop | its clock was set |
| a VM's time since boot moves over 5 s against the laptop's | both VMs, every minute | the VM was stopped or restarted. FreeBSD: `date` less `kern.boottime`, which a step of the clock leaves |
| a VM's wall clock moves over 5 s against the laptop's | both VMs | its clock was set |
| no end line, and another boot id | `--after DIR` | the laptop was restarted or lost its power |

- Rocky's restart in F3 is planned: each `intent rocky-started` of the journal explains one, no more.
- **A step that had failed before the last good sample stays a FAIL.** What fails after it is INTERRUPTED.
- A check that says `fail` is named first even then: an interruption may lose no acknowledged write.
- A VM that does not answer is noted: that may be HomelabFS, so it excuses no failed step. But a good end wants both clocks read
  all along: a VM that nobody read for over 10 minutes, or never, makes it INTERRUPTED. Rocky may be down for an hour in all while the driver has it down.
- A look that took over 2 s says nothing of the VM's clock, for a pause may lie in it, and counts as none. A pause under about 10 s can go by here;
  the evaluator is INCONCLUSIVE from 10 s on.
- A clock that drifts slowly over 5 s is noted, not interrupted; the evaluator allows 5 s.
- A step that runs is let end by itself, for F3 may have Rocky down. No further step begins.

**Kept:** the whole work directory (`pair/host.jsonl`, `guests.jsonl`, `interrupted`, `notes`), the run's evidence, and,
if the VMs answer, `pair/f3-1.tar` (watcher) and `pair/rocky-1.tar` (workload). Both VMs stay as they are.

## Before the start

The script refuses to begin when:

- `--day` comes without `--i-may-stay-on`: the laptop's owner agrees to 26 hours. The rehearsal needs no such word;
- no `systemd-inhibit` holds: the script runs itself below one (`sleep:idle:handle-lid-switch`, `block`) until it ends;
- the laptop runs on its battery. Pulled out later, that is noted;
- less than 5 GiB of memory are available, 10 GiB free where the VMs' disks lie, or 2 GiB at the work directory;
- the FreeBSD VM has no cache limit or one over 512 MiB, less than 1 GiB of swap, or swap in use.

An inhibitor does not stop an empty battery, a restart for an update, or a person who chooses "suspend" as root.
Turn automatic restarts off for the day.

## How to begin again

1. After a restart of the laptop: both VMs on again, as they are, then
   `tools/lab/canary-rehearse.sh --after DIR --hosts FILE`. It says why, and takes the VMs' files.
2. Look at a `LOOK FIRST` line, if there is one, before anything is reset.
3. Both VMs `off`, `back`, `on` with `canary-pair-vm.sh`; the cache limit set.
4. The same command. **A day is never continued:** 24 hours begin anew, in a new work directory.

## What stays unproved

For the report, as it is, also after a run without a fault:

1. **HomelabFS on f3**: its hardware, its disks, its kernel's memory with 16 GiB. `zk5`.
2. **bhyve**: Rocky as f3's guest, its clean stop by ACPI, its network card, a guest that f3 kills for memory.
3. **The memory rule**: 13 GiB with Rocky stopped, swap 0 after a day, the cache limit of 1.5 GiB (B10, D77).
4. **pf of f3** and its real rules.
5. **Replication**: the exclusion of the canary's dataset, a job at work beside it.
6. **B6**: no guest gate ran with this program; G7 and both `nodemount` cases have no stand-in.
7. **B4**, if no `--suite` was given.
8. **Rocky with its real services**: cluster, iormesh, VPN; `boot-check`, `lan-check`.
9. **The network between two machines**: the wire is one laptop's memory; its times are no measurement for the lab.
10. **A loss of the server's power**: no part of this run ([Power-cut](../../lab/Power-cut.md) has it).
11. **A `RESULT VERDICT PASS`** says that this day held every rule of the evaluator on this pair. It judges neither B4 nor B6, nor
    any point above.

## Defaults taken

| What | Taken, because |
|---|---|
| A sleep of a few seconds | interrupted too: over 2 s. The watcher's limits are close to 120 s, but a day with a hole is no day |
| Going on after a short interruption | no: nobody could say what the volume lived through |
| Cleaning the VMs by the script after one | no: both stay for a look, and the snapshot is the way back |
| The inhibitor in the rehearsal | yes: it costs nothing |
| The record of `--suite` | its command is taken as it stands there; the driver compares commit and result |

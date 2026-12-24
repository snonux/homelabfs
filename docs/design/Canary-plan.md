# Canary plan: the first canary on one host (task yr3)

> **What:** the plan for the first HomelabFS canary: what it shows, what must be true first, the steps from
> installation to evidence with their tools and gaps, how it stays apart from production, and its tasks CN1 to CN12.
> **When:** before starting a CN task, before a canary run, or to see which part of a canary has no tool yet.
> **Sections:** The canary in short; What it shows; What must be true first; Steps; A person and the tools;
> Time and what is down; Apart from production; The run kind in the tools; Tasks; The dataset tool (CN2);
> Where older documents disagree; Decisions; Not checked.
> This summary is not normative; the text below decides.

2026-12-24, plan only: nothing in it has run on the lab. Read from `main` at `fd984a34`. Written since, off the lab:
the run kind in the tools (CN3, task `rk5`; see [The run kind in the tools](#the-run-kind-in-the-tools-cn3)) and the
dataset tool of CN2 ([below](#the-dataset-tool-cn2-task-qk5)).

## The canary in short

One disposable volume of 64 MiB on **f3**, served by the real `homelabfs nfs-serve` in the jail that the guest gate
uses, mounted by **Rocky** over the host-only network, used for 24 hours by a small paced workload that checks
itself, with three planned failures. Synthetic data only. At the end the volume is removed and the evidence stays.

It is a new kind of run, `canary`, with its own report. It is **never called a Stage 2 pass**:
[Stage 2](../Live-smoke-tests.md) needs 2 to 4 replicas, and the daemon that serves NFS has none today
([Live-smoke-runner](../Live-smoke-runner.md): a profile before slice A6 gets its own name).

The guest gate r9 already showed most single properties, each on a fresh volume for minutes. New here are: one volume
that lives for a day, a watcher on the host instead of a driver on the workstation, the health and metrics
commands on a real host, a cut network, a restart of the client host, and a quota.

## What it shows

| It shows | It does not show |
|---|---|
| One volume keeps every acknowledged write for 24 h, over the planned failures | Replication, commit by a majority, fencing, takeover: one node, no copy |
| The daemon's memory, history and disk use stay in their limits for a day | Growth over weeks; a volume that trims its journal (`trim` stays off, task `rc5`) |
| Rocky's stock client continues after `kill -9` of the daemon and after a cut network | A guest that crashes; several guests; NFSv4 |
| A clean restart of Rocky with the order of steps that a mount needs | f3 losing power or rebooting. The nearest evidence is the power cut of a guest VM ([Power-cut](../lab/Power-cut.md)) |
| Installation and removal leave the host as it was | Packaging (`tr3`), pods, CSI and its supervisor (K01 to K05), f0 to f2 |
| The checks and limits stop a bad run without a person | That an alert reaches a person: no Prometheus has the rules (`qr3`) |

A passed canary allows the next one (longer, trimmed, or with CSI). It allows no production data.

## What must be true first

All of it is read again by the run's own `check` (CN5); a point that cannot be read counts as not true.

| # | Point | Shown by | State today |
|---|---|---|---|
| B1 | The NFS window passed | [r8](../lab/results/20261223-nfs7-r8/README.md) | passed |
| B2 | The guest gate G1 to G10 passed (`b55`) | `guestgate_eval.py evaluate docs/lab/results/20261223-guest-gate-r9` | passed, 76 of 76; the command gave PASS again on 2026-12-24 |
| B3 | Acknowledged writes survive a power cut of the storage's machine | [Power-cut](../lab/Power-cut.md), r4 and r5 | passed, trim off |
| B4 | The full suite passed on exactly the commit whose program goes to f3 | [Test-automation](../Test-automation.md#which-tests-run-when-paul-2026-12-23-replaces-parts-of-task-445): `go test -race ./...` with the long tests, recorded with the commit | per run |
| B5 | The program is the reviewed one | reproducible build of [Guest-gate-run](../lab/Guest-gate-run.md#which-binary); SHA-256 in `plan.json` and in `nfs-status` (`binary_sha256`) | per run |
| B6 | That program passes the smoke gate | `guestgate.sh run --gate G1`, then `G3` and `G8`, if the daemon changed since r9 | per run |
| B7 | A truncate at the hard limit waits at most 1 s at 64 MiB | test 8.6b of [Storage-core](Storage-core/04-integrity-and-acceptance.md); over 1 s it blocks this canary by its own rule | passed on ZFS in a VM: [at most 0.29 s](../lab/results/20261224-truncate-wait-vm/about.txt) in five runs; not on f3's disks |
| B8 | No other run holds the lab or owes an end | `tools/lab/fence-window.sh owed` names no run; `~/.hfs-fence.lock` is free | per run |
| B9 | Rocky runs; the three lab guests, the iormesh VMs and any other VM on f3 are stopped | `vm list`, `rocky-iormesh-check.sh` (both only read) | per run |
| B10 | Memory: swap 0 on f3, and 13 GiB would be available with Rocky stopped | the W0 arithmetic of `nfs7-window.sh` | per run |
| B11 | Disk: the canary's dataset has its quota, and the pool keeps 20% free after all of it is used | `zfs get`, `zpool list`; the rule is in [Capacity-plan](../Capacity-plan.md) | **tool written (CN2), never on real ZFS**: `canary-dataset.sh verify` reads it |
| B12 | The switch, Rocky's second network card and `nfs-utils` are there | `nfs7-net.sh status`, `nfs7-rocky.sh status` | left in place by r8 |
| B13 | Nothing is left of an earlier run: no jail `hfsnfs7`, table, connection, mount or pin | `guestgate.sh check` does it for a gate; the same reads in CN5 | per run |
| B14 | The canary's own tools passed their rehearsal off the lab, and the run sheet its review | CN9, CN10 | **missing** |

Not needed: `rc5` (trim is off), `mc5` and `qc5` (no supervisor, no `vm-public`), `cw3` (see D2), `tr3`, `sr3`. But one
lab run goes at a time: the `rc5` window needs Rocky stopped, so it is either before the canary or after its cleanup.

## Steps

Hosts: **W** the workstation with the driver, **f3** the server (root through `doas`), **R** Rocky, the client. The new
driver is `tools/lab/canary-window.sh` (CN5). Each step writes "intent" before and "result" after to the run's journal,
as today's tools do. "The way back" can be repeated and works from a half-done step.

### 1. Installation

| | |
|---|---|
| Done | W: `plan` copies all tools into the evidence directory with their hashes; `check` reads B1 to B13. f3: the dataset; `nfs7-jail.sh apply` (jail, epair); the program is staged and its hash compared; `nfs7-serve.sh volume-init`, `start`. R: `nfs7-rocky.sh prep-net`; the client tools are staged; mount with `nfs7-client.sh` |
| Exists | All of the jail, network, volume and mount tools, run on f3 and Rocky in r8 and r9 |
| Missing | The dataset tool is written and not yet called by a driver (CN2, CN5). The driver (CN5). Built, off the lab (CN3): the tools take `canary-YYYYMMDD-rN`, the lock's rule knows a canary, and its written configuration has `metrics` |
| Good | One ready line of the daemon; `nfs-status` has `serving` true and the reviewed hash; `health --probe ready` is 0; Rocky's mount has exactly the options of the [profile](../NFS6-result.md); statfs shows 64 MiB |
| Stops it | Any point of B1 to B13 not true; a name, address or port in use; a wrong hash. Nothing is started after a refusal |
| Way back | The cleanup of step 5. A volume that failed is kept |

### 2. Smoke

| | |
|---|---|
| Done | R, on the canary's own volume, at most 15 min: `nfs7-client.py` `basic`, `rename`, `locks`, `mmap`; `guestgate-client.py` `ids`, `sqlite-paced`, `sqlite-check`; then a clean stop and start of the daemon on f3 and all data read again with O_DIRECT |
| Exists | Every workload, used in r8 and r9. The [Stage 2 adapter](../Live-smoke-runner.md) is **not** usable here, see below |
| Missing | One fixed list with an operation budget, and its evaluation (CN4, CN6) |
| Good | Every workload ends with its one RESULT line that passes; what was written is read back with the same hashes after the restart; at most 2,000 history operations used |
| Stops it | Any failed workload: no watching begins. A workload over its time: the watchdog ends the volume (SIGUSR1), I/O gets an error and Rocky can unmount |
| Way back | Unmount, stop the daemon, keep the volume, cleanup of the rest, a new run name |

Why not the adapter of `internal/smokeadapter`: it cannot finish a run today, by its own rules. `preflight` fails
(`health-before`: nothing reports a host's health before it has a volume), L01 fails (`replicas-ready`), L02 to L09 answer
"not built", and a real L10 keeps the volume. Its `create` also starts the daemon on the host itself, with no
jail. On f3 that daemon cannot be reached over the host-only switch, because f3's pf drops traffic to an address of
f3 there. These are gaps of `cw3` (A4 to A6), and of its use on f3; this plan does not repeat them.

### 3. Watching (24 hours)

| | |
|---|---|
| Done | R: a paced workload in a systemd unit with a time limit. Every 5 min it appends to a ledger file, writes a file of 4 KiB to a new name, fsyncs, renames it, removes the oldest, and reads one older file back with O_DIRECT. It notes each acknowledged write in a log **outside** the volume. f3: a watcher in the background looks every 10 s and records every minute |
| Exists | `nfs7-serve.sh heartbeat` and `deadman`: with no heartbeat for 120 s f3 itself fails the volume. `homelabfs health`, `metrics --textfile`, `nfs-status`, `status` (memory, swap) |
| Missing | The paced workload (CN4). The watcher (CN7): today the heartbeat comes from the driver, so a sleeping workstation would end the canary after 2 min |
| Good | No ledger entry missing or changed; memory under 512 MiB and not rising from hour to hour after the first; swap 0; history under 80%; the longest wait of one operation under 60 s outside planned failures; no line in the guest's log that the server does not respond |
| Stops it | A limit below. The watcher then stops giving the heartbeat, or ends the volume at once |
| Way back | As in step 2. The driver on the workstation can come back at any time and read `status` |

**The watcher must not weaken the dead-man.** It gives a heartbeat only while all its checks pass and the run's end time,
fixed at the start, is not over. If it dies or hangs, the dead-man fails the volume as today.

| Limit | Value | Then |
|---|---|---|
| Daemon memory / swap on f3 | 512 MiB / 0 | end the volume |
| History operations of 16,384 | 80% (`homelabfs_history_use`, limit `operations`) | the workload stops writing and only reads; at 90% end |
| Dataset used | 2.5 GiB of 4 GiB | end the volume |
| `nfs-status` without an answer | 30 s | no heartbeat; the dead-man acts at 120 s |
| Ledger check on Rocky | one wrong or missing entry | end, keep everything, no second try on this volume |

The history is the tight one: with trim off nothing is given back ([Trim-runbook](../Trim-runbook.md)). 288 rounds of at
most 25 operations are 7,200; with smoke (2,000) and the failures (1,000) that is 10,200, 62%. CN4 measures the real number
per round. If it is over 25, the pace is lowered, not the limit raised.

### 4. Planned failures

In the last hours of watching, one at a time, each with the workload running before and after it, 15 min of good
watching between two. The first one that fails ends the canary; the others are not tried.

| | F1: daemon killed | F2: network gone | F3: client host restarted |
|---|---|---|---|
| Done | f3: `kill9` of the run's daemon, then `start` | f3: the host end of the run's own epair is taken down for 60 s, then up | R: workload stopped, unmount, `pin-check`. f3: daemon stopped cleanly, `release` (ends the dead-man), `vms.sh stop-rocky`, `start-rocky`. R: `prep-net` again. f3: `start`. R: mount |
| Exists | `guestgate-f3.sh` `kill9`, passed in G3, G8 and G9 | Nothing: no tool in `tools/lab` cuts a link | `vms.sh`; the driver's 13 GiB admission; `boot-check` |
| Missing | Its call from the canary driver (CN8) | The step, with the way back armed on f3 **before** the cut (CN8) | The order as one step (CN8). `prep-net` keeps nothing over a boot, and a second one in the same run was not tried |
| Good | Exactly one daemon ended with status 137; the open files go on; every acknowledged entry is there; writes again within 2 min | No error in the workload; writes wait and go on within 2 min after the link is up; the daemon did not restart | Rocky is back with the same kernel; the volume mounts; every acknowledged entry is there |
| Stops it | A second daemon, no ready line in 100 s, a lost entry | The link is not up again after 90 s; an I/O error | `pin-check` is not clear: then Rocky is **not** stopped. Less than 13 GiB: wait, as after power cut r5 |
| Way back | `start`; else the dead-man answers with refuse-all | The armed step puts the link up without the workstation; else the jail's rollback after the unmount | Rocky's console; `vms.sh start-rocky`. Never by force |

- The watcher runs on f3, and F2 cuts only the pair `hfsnfs7h`/`hfsnfs7j`. The heartbeat goes on, so the dead-man does not
  end the volume. The LAN, `vm-public` and Rocky's first card are never touched.
- In F3 no daemon and no heartbeat exist for a while. Without `release` the dead-man would start refuse-all after 120 s, and
  Rocky's admission refuses while a server of the run lives. The watcher pauses with it, bounded by the end time.
- F1 leaves the restart to the driver. The supervisor's own restart (`nfs_restart_after_kill`) is task `mc5`, not this plan.
- **Restart of f3 is not done.** It takes Rocky and everything else on f3 with it, no reviewed tool does it, and a hard
  mount would be pinned. Stated as a limit; the storage side is in B3, and with the real daemon in the `rc5` window.

### 5. Cleanup

| | |
|---|---|
| Done | R: the workload ends, last full check, unmount, `pin-check`; `nfs7-rocky.sh rollback`. f3: daemon stopped cleanly; logs, metrics and the watcher's record are copied to W **first**; `mark` passed, `nfs7-serve.sh cleanup`; `nfs7-jail.sh rollback`; the dataset is destroyed only if it is the run's own and empty. W: a new read of everything |
| Exists | All rollbacks, and the order of `guestgate.sh cleanup` |
| Missing | The dataset's removal is written (CN2), and wants the run directory empty first; cleanup by the canary driver and its comparison with the state before (CN5) |
| Good | No jail, epair, table, connection, mount, pin, process, unit or dataset of the run; the lists of VMs, datasets, listeners and pf rules are as in `check`; `fence-window.sh owed` names no run |
| Stops it | A mount that is left or cannot be read: nothing on f3 is changed, exit 3. A volume without the mark "passed" is never removed |
| Way back | Run it again. By hand: [Guest-gate-run](../lab/Guest-gate-run.md#unmount-by-hand) |

A failed canary: the daemon is stopped, Rocky is unmounted, network and jail go, **the dataset stays** with the failed
volume, read-only, until a person has looked at it. A new run takes a new name and needs room for both (B11).

### 6. Evidence

| | |
|---|---|
| Done | W: `docs/lab/results/YYYYMMDD-canary-rN/` with `plan.json` and hashes, the reviewed copies, journal, driver log, state before and after, the outputs of the workloads, the log of acknowledged writes, the watcher's minutes, metrics, daemon logs, `SHA256SUMS`, `README.md` |
| Exists | The form of the gate's evidence, `guestgate_eval.py` for gate attempts |
| Missing | An evaluator for the canary (CN6) |
| Good | `PASS` computed from the files alone: every step has its result, the minutes have no gap over 3 min, every acknowledged write was read back at the end. The same answer on a second machine |
| Stops it | A missing, cut or changed file, or a gap: `INCONCLUSIVE`, never `PASS`. A lost or changed entry is `FAIL`, whatever else is missing |
| Way back | Nothing to undo. Binaries (`*.bin`) and anything that looks like a key are not committed |

## A person and the tools

| A person (or the agent for them) | The tools |
|---|---|
| Chooses the day, and that no other lab run is wanted | Refuse when another run holds or owes the lab |
| Reviews the tools, `plan.json` and its hash before the run | Run only what the plan names, and compare each script before it is sent |
| Starts `prepare`, `smoke`, `watch`, `fail`, `cleanup` | Do every step inside them, with time limits; no blind repeat |
| Looks at a failed volume and decides when it may go | Keep it; never remove it |
| Reads the report and decides on the next canary | Compute the verdict; nobody may change a FAIL to a PASS |

No step waits for an approval (standing approval, AGENTS.md). After `watch` has started nobody needs to be there.

## Time and what is down

Estimates from r8, r9 and the power cuts, not measurements.

| Step | Time | Down meanwhile |
|---|---|---|
| `check`, installation | 15 min | nothing |
| Smoke | 15 min | nothing |
| Watching | 24 h with the failures | **the lab**: no other window, no lab guest, no Rocky kernel reboot |
| F1, F2 | 5 min each | the canary volume, 2 to 3 min |
| F3 | 10 to 45 min | **Rocky**: 1 to 12 min to start, longer if it waits for memory |
| Cleanup, evidence | 20 min | nothing |

So: about 25.5 hours, Rocky once down for up to 45 min, and no production service down at any time.

## Apart from production

| What | The canary's | Never touched |
|---|---|---|
| Host | f3 with Rocky only | f0 to f2. They are not admitted: [Capacity-plan](../Capacity-plan.md) needs 19 GiB and more on hosts of 16 |
| Run name | `canary-YYYYMMDD-rN`, in the evidence, the lock, the journal and the unit on Rocky | another run's name or files |
| Dataset | new, `zroot/hfs-canary/RUN`, **outside** `zroot/bhyve/homelabfs-lab`, quota 4 GiB, no reservation | `zroot/bhyve/*`, `zdata/*`, `/data/nfs/k3svolumes`, the received sink on f2, any `zrepl` setting |
| Snapshots | none. `check` refuses if a snapshot job covers the dataset: a snapshot would keep removed data ([Lab-replication](../Lab-replication.md)) | the jobs themselves |
| Network | the host-only switch `hfsnfs`; jail 172.31.254.1, Rocky 172.31.254.2 | the LAN, WireGuard, CARP, f3's pf rules |
| Port | TCP 32049, in the jail only; one permitted client | 2049 and 111, which production NFS uses |
| Limits | 512 MiB memory, 64 MiB volume, 1 GiB evidence on W, end time fixed | - |
| Rights | root in a jail without devices, mounts and child jails; on Rocky a unit bound to the mount's path | firewalld, `sysctl`, packages, services |
| Data | generated by the workloads from a fixed seed | any real file, PV, claim, secret or key |

## The run kind in the tools (CN3)

Built in task `rk5`, tested on fake hosts only (`tools/lab/test_canary_kind.py`); nothing of it ran on f3 or Rocky.
A canary is a run named `canary-YYYYMMDD-rN` (N of 1 to 3 digits). For a run named `nfs7-*` every output, call and
written file of these tools is as before: recorded from `main` before the change, compared by the test.

| Place | For the run `canary-20270105-r1` |
|---|---|
| Run directory on f3, the jail's root | `/var/tmp/hfs-nfs7-canary-20270105-r1`: the same rule as a window's, `/var/tmp/hfs-nfs7-RUN`. The dataset of CN2 is mounted **there**, before `nfs7-jail.sh apply`, with mode 0700; `apply` keeps a directory that exists, and the jail's rollback leaves it |
| Kept journals on f3 and on Rocky | `/var/tmp/hfs-nfs7-keep/canary-20270105-r1/` |
| Run directory on Rocky | `/var/tmp/hfs-nfs7-canary-20270105-r1` |
| Evidence on the workstation | `docs/lab/results/20270105-canary-r1/`, with `journal`, and the driver's copy under `reviewed/tools/lab/` |

| Tool | With a canary |
|---|---|
| `nfs7-jail.sh`, `nfs7-client.sh` | every action, as for a window |
| `nfs7-serve.sh`, and `guestgate-f3.sh` on it | every action; `volume-init` writes the configuration with one more key, `"metrics":true` |
| `nfs7-rocky.sh`, and `guestgate-rocky.sh` on the client tool | `prep-net`, `rollback`, `status`, `pin-check`, `lan-check`, `boot-check`. Refused: packages, the LAN pin and the NetworkManager drop-in (they are the window's and stay), and `rollback --packages` |
| `nfs7-net.sh` | `status` only: the canary makes and removes no switch and no card |
| `fence-owed.sh` (the lock `~/.hfs-fence.lock`, `fence-window.sh owed`) | a canary's line is read and written. A driver takes the lock as the gate's `one_lock` does, with the canary's name. A canary, a gate, a window, a fence run and a power cut run keep each other out, while one runs and while one owes its end |
| `nfs7-window.sh` | only `close-line`, for a journal line of a canary that a full disk cut. `guestgate.sh` takes no canary: its driver is CN5 |

**What a canary owes.** From the first step in its journal (`intent NAME`, any name but `W0`) until its cleanup writes
`undone`, it owes that cleanup, also between two steps and after a passed one. `owed` then says `OWES CLEANUP RUN`
with the command `EVIDENCE/reviewed/tools/lab/canary-window.sh cleanup --run RUN --evidence EVIDENCE --apply`, and no
other run starts. So CN5 writes `undone` last, only after it saw everything gone, and journals nothing after it. A stop
of Rocky (F3) is journaled as the window does (`intent rocky-stopped`, `intent rocky-started`), so `owed` says it.

Not done here, so open for CN5 or later:

- `nfs7-window.sh` W0 judges `/var/tmp/hfs-nfs7-keep` and the run directories on f3 by window names. A later NFS window
  would refuse there ("not a run name") as long as a canary's keep directory exists. It fails closed.
- A checkout from before this change reads a canary's line in the lock as damaged and says `OWES FINISH ?`. It also
  fails closed, but a run from an old reviewed copy cannot start while a canary's line is in the file.
- After a passed cleanup the run directory still holds `bin/`, `bin.sha256`, `serve.journal` and `watchdog.log`. CN2
  destroys only an empty dataset, so CN5 copies these to the evidence and removes them first.

## Tasks

In this order. Each is one review. "Lab" means that it needs f3 or Rocky; all others run off the lab. CN1 to CN4
can go side by side.

| Task | Delivers | Proof | Depends on | Size | Lab |
|---|---|---|---|---|---|
| **CN1** Truncate at the hard limit | Test 8.6b at 64 MiB and the measured wait; if over 1 s, the task that spreads a truncate, which then blocks CN11 | The test, on FreeBSD/ZFS in a VM, five runs, numbers in Storage-core | - | S | no |
| **CN2** Dataset with quota | `canary-dataset.sh` `create`, `verify`, `destroy`, mounted where the jail tool wants its run directory; refuses a dataset it did not make or that a snapshot job covers | Tests with fake commands; a real run in a FreeBSD VM: a full quota gives ENOSPC to the client, and the volume opens again | - | S | no |
| **CN3** Run kind `canary` (built, `rk5`) | Jail, serve, Rocky and lock tools accept `canary-YYYYMMDD-rN`; `metrics` on in the written configuration; `owed` knows a canary | Their existing tests plus: two runs keep each other out both ways, an unfinished canary is owed, old names give the same bytes as before | - | M | no |
| **CN4** Smoke list and paced workload | The fixed smoke list; the 5-minute round with ledger, outside log and check | Tests that remove, change and swap an entry and are caught; operations per round measured against a real `nfs-serve` | - | M | no |
| **CN5** Driver, installation and cleanup | `canary-window.sh` `plan`, `check`, `prepare`, `status`, `cleanup`, with dry runs, on the functions of `guestgate.sh` | Cut off after each step, `cleanup` ends in the state before; every point B1 to B13 refused once | CN2, CN3 | M | no |
| **CN6** Evidence and verdict | The evaluator, the list of files, `SHA256SUMS` | Each file missing, cut or changed is INCONCLUSIVE; a lost entry is FAIL; the same result twice | CN4 | S | no |
| **CN7** Watcher on f3 | The background watcher: checks, limits, minutes, heartbeat with an end time; `watch` in the driver | Watcher killed, stopped (SIGSTOP), daemon hung, end time over: the volume is failed in 130 s each time; the workstation is gone for an hour and nothing ends | CN5 | M | no |
| **CN8** Planned failures | `fail F1`, `F2`, `F3`; F2 with its way back armed on f3 first | F2 in a FreeBSD VM: the driver is killed during the cut and the link comes back; F3 refuses with a pin, with too little memory, and a second `prep-net` after a boot works | CN5, CN7 | M | no |
| **CN9** Rehearsal | The whole canary, shortened to 1 h, with a FreeBSD VM and a stock Rocky VM off the lab, in the manner of `guestgate-rehearse.sh` | One passed run, and one with a planted lost write that is FAIL; F3's order included | CN1, CN6, CN8 | M | no |
| **CN10** Run sheet | `docs/lab/Canary-run.md`: commands, last lines, faults, by hand | A reviewer who did not write it follows it on the rehearsal | CN9 | S | no |
| **CN11** The canary run | The run on f3 and Rocky, its evidence and report | `PASS` from the evaluator, cleanup with nothing left; or a kept volume and a finding | CN10, B1 to B14 | M | **yes** |
| **CN12** Old text put right | The places of the next section | `check_links.py --live`, `check_doc_size.py`; a reviewer compares each with the code | - | S | no |

Covered by open tasks, so no new one:

| Point | Task |
|---|---|
| Stage 2 adapter: probes L02 to L06 and L09, a failed run, replicas | `cw3` (A4, A5, A6) |
| Cut of the machine under the real daemon; then `trim` on | `rc5` |
| Restart by the supervisor after a kill, on Rocky | `mc5` |
| The daemon with `guest_vm` on `vm-public` | `qc5` |
| Alerts in a Prometheus, numeric profiles | `qr3`, `jv3` |
| Packaging; restore; isolated exercises | `tr3`; `nv3`, `or3`, `t15`; `ov3`, `pv3` |
| Budget and places for more volumes | `fv3`, `gv3` |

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
  line number is printed. (The [NFS window plan](../lab/NFS7-window-plan.md) lists that file among those it never reads;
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
`create` refuses there today. A person, not a tool, changes `zrepl.yml` and keeps what each step printed:

1. In `/usr/local/etc/zrepl/zrepl.yml`, under `filesystems:` of **every** job that covers `zroot` (each `push`, `snap`
   or `source` job with `"zroot<": true` or `"<": true`), one line more, with the indent of the entries beside it:
   `"zroot/hfs-canary<": false`. Without `<` it excludes only the parent. One job without the line still covers.
2. `zrepl configcheck`: it must end with 0. A wrong indent is no YAML, and zrepl would not start with it.
3. `service zrepl restart`: zrepl reads its file when it starts; without the restart the old filter goes on.
4. For each job: `zrepl test filesystems --job JOB --input zroot/hfs-canary/canary-YYYYMMDD-rN` must say that the
   dataset is not selected (the options are from memory: `zrepl test filesystems --help` on f3 decides).
5. `canary-dataset.sh create --run RUN` as a dry run: it must not print `a zrepl job selects the dataset`.
6. The crontabs of root and of every user, and `/etc/crontab`, for a job that snapshots `zroot` (K7).

The replication to f2 ([Lab-replication](../Lab-replication.md)) uses the same file: only the one line is added.

## Where older documents disagree

Done by CN12 (task `0l5`, 2026-12-24): the nine statements listed here were compared with the code and with r9, and
corrected in their documents. Two rows of the list were too strong: Canary-volumes already called its volumes
planned and not admitted, and the smoke adapter, not the daemon, holds create and removal.

## Decisions

Open points, each with the safest default taken. A review may change them.

| # | Question | Default |
|---|---|---|
| D1 | Where | f3 with Rocky; f0 to f2 not before they are admitted |
| D2 | With the Stage 2 adapter? | No. The gate's reviewed tools; `cw3` goes on by itself |
| D3 | CSI, pods, supervisor | Not in the first canary |
| D4 | `trim`, `nfs_unpinned_reads`, `nfs_restart_after_kill` | all off; a second canary with `trim` after the `rc5` window |
| D5 | How long | 24 h. Longer needs `trim`, because the history fills |
| D6 | Restart of f3 | not done, stated as a limit |
| D7 | How the network is cut | the run's own epair, 60 s, way back armed on f3 first |
| D8 | Workstation asleep | the watcher on f3 carries the run, with an end time; the lock stays as "owes a cleanup" |
| D9 | Alerts | none; the limits act by themselves, and metrics are only recorded |
| D10 | A failed volume | kept with its dataset until a person has looked; no automatic repair |
| D11 | CN1 finds more than 1 s | the canary waits; no exception |
| D12 | Where the run directory lies (CN2, CN3) | `/var/tmp/hfs-nfs7-RUN` with the canary's name, by the rule the tools have; no second rule |
| D13 | Which steps of a canary are a debt (CN3) | every journaled step but `W0`, until `undone`: the driver is not written, and a step the lock does not know must not read as nothing owed |
| D14 | What a canary may do on Rocky and to the switch (CN3) | only what step 1 names; W1's packages, pins and the switch are refused |
| D15 | The usage line of the tools (CN3) | unchanged; it names the canary's form only for a name that begins with `canary` |

## Not checked

- Nothing was read on f3, f2 or Rocky, and the task list was not read. The state of a task is what documents say.
- A snapshot job on f3 covers `zroot/hfs-canary` today (`"zroot<": true`, read on 2026-12-25); CN2 refuses until the line of L1 is in.
- Whether the jail tool accepts a run directory that is already a mounted dataset: with a directory that exists it passes
  on the fake host (CN3); a real ZFS mount there was not tried.
- CN2: the changes of the second look (L2 to L4) ran on the model only, and no real `zfs` was ever ended by the time
  limit. On f3 only the reader ran, read-only; the crontabs are not read. Not measured: M10 (a power cut around
  `zfs create` and `zfs destroy`) and `used` after very many small files.
- Estimated times and the operations per round are not measured. No test of the code was run for this plan but the quick set.
- What `sr3` is: documents only refer to it.
- An unexplained failure of a storage crash test on small cloud machines, seen twice ([Progress-report](../Progress-report.md)), is
  open. It counts as a possible fault: the full suite of B4 must pass without it.

# Canary plan: the first canary on one host (task yr3)

> **What:** the plan for the first HomelabFS canary: what it shows, what must be true first, the steps from
> installation to evidence with their tools and gaps, how it stays apart from production, and its tasks CN1 to CN12;
> and where its built parts are described.
> **When:** before starting a CN task, before a canary run, or to see which part of a canary has no tool yet.
> **Sections:** The canary in short; What it shows; What must be true first; Steps; A person and the tools;
> Time and what is down; Apart from production; Tasks; Parts: as built; Where older documents disagree; Decisions; Not checked.
> This summary is not normative; the text below decides.

2026-12-24, plan only: nothing in it has run on the lab. Read from `main` at `fd984a34`. Written since, tested and
reviewed off the lab only: the tools of CN2 and CN4 and the run kind of CN3; written and tested: CN6 ([as built](#parts-as-built)).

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
| Missing | The dataset tool is called by the driver's `prepare` and `cleanup`, off the lab only (CN2, CN5). A run of the driver's `prepare` and `cleanup` on the lab (CN5; all of its actions are built and played off the lab, `check` ran once for real, [part 4](Canary-plan/04-driver.md)). Built, off the lab (CN3, [part 3](Canary-plan/03-run-kind.md)): the tools take `canary-YYYYMMDD-rN`, the lock's rule knows a canary, and its written configuration has `metrics` |
| Good | One ready line of the daemon; `nfs-status` has `serving` true and the reviewed hash; `health --probe ready` is 0; Rocky's mount has exactly the options of the [profile](../NFS6-result.md); statfs shows 64 MiB |
| Stops it | Any point of B1 to B13 not true; a name, address or port in use; a wrong hash. Nothing is started after a refusal |
| Way back | The cleanup of step 5. A volume that failed is kept |

### 2. Smoke

| | |
|---|---|
| Done | R, on the canary's own volume, at most 15 min: `nfs7-client.py` `basic`, `rename`, `locks`, `mmap`; `guestgate-client.py` `ids`, `sqlite-paced`, `sqlite-check`; then a clean stop and start of the daemon on f3 and all data read again with O_DIRECT |
| Exists | Every workload, used in r8 and r9. The [Stage 2 adapter](../Live-smoke-runner.md) is **not** usable here, see below |
| Missing | A run on a real host. Built, off the lab: `canary-window.sh smoke` ([part 8](Canary-plan/08-load.md)); the fixed list with its budget and its verdict are `tools/lab/canary_smoke.py` (CN4) |
| Good | Every workload ends with its one RESULT line that passes; what was written is read back with the same hashes after the restart; at most 2,000 history operations used |
| Stops it | Any failed workload: no watching begins. A workload over its time: the watchdog ends the volume (SIGUSR1), I/O gets an error and Rocky can unmount |
| Way back | Unmount, stop the daemon, keep the volume, cleanup of the rest, a new run name |

Why not the adapter of `internal/smokeadapter`: since 2026-12-30 it can finish a run, but by its own rules only on a volume of three nodes
([what a real run needs](../Live-smoke-tests.md#what-a-real-run-needs)), and only VMs have seen one. The canary has one node: there L01
fails (`replicas-ready`), and L07 to L09 too. Its `create` also starts the daemon on the host itself, with no
jail. On f3 that daemon cannot be reached over the host-only switch, because f3's pf drops traffic to an address of
f3 there. These are gaps of its use on f3; this plan does not repeat them.

### 3. Watching (24 hours)

| | |
|---|---|
| Done | R: a paced workload in a systemd unit with a time limit. Every 5 min it appends to a ledger file, writes a file of 4 KiB to a new name, fsyncs, renames it, removes the oldest, and reads one older file back with O_DIRECT. It notes each acknowledged write in a log **outside** the volume. f3: a watcher in the background looks every 10 s and records every minute |
| Exists | `nfs7-serve.sh heartbeat` and `deadman`: with no heartbeat for 120 s f3 itself fails the volume. `homelabfs health`, `metrics --textfile`, `nfs-status`, `status` (memory, swap) |
| Missing | A run on a real host. Built, off the lab: the unit, its start and its end, `canary-window.sh load` and `unload` ([part 8](Canary-plan/08-load.md)). The paced workload is `tools/lab/canary-client.py` (CN4, built). The watcher is `tools/lab/canary-watch.sh` ([CN7, built](Canary-plan/06-watcher.md)); the driver starts it with the daemon, looks at both and ends both ([part 4](Canary-plan/04-driver.md#the-daemon-and-its-watcher), off the lab only) |
| Good | No ledger entry missing or changed; memory under 512 MiB and not rising from hour to hour after the first; f3's swap under 75%; history under 80%; the longest wait of one operation under 60 s outside planned failures; no line in the guest's log that the server does not respond |
| Stops it | A limit below. The watcher then stops giving the heartbeat, or ends the volume at once |
| Way back | As in step 2. The driver on the workstation can come back at any time and read `status` |

**The watcher must not weaken the dead-man.** It gives a heartbeat only while all its checks pass and the run's end time,
fixed at the start, is not over. If it dies or hangs, the dead-man fails the volume as today.

| Limit | Value | Then |
|---|---|---|
| Daemon memory | 512 MiB | end the volume |
| f3's swap in use (the operator, 2026-12-25) | 50% / 75%, or pages going out for 5 min with under 1 GiB free | a warning / end the volume cleanly, before FreeBSD kills the largest process (Rocky's bhyve); `INCONCLUSIVE`, not `FAIL` |
| History operations of 16,384 | 80% (`homelabfs_history_use`, limit `operations`) | the workload stops writing and only reads; at 90% end |
| Dataset used | 2.5 GiB of 4 GiB | end the volume |
| `nfs-status` without an answer | 30 s | no heartbeat; the dead-man acts at 120 s |
| Ledger check on Rocky | one wrong or missing entry | end, keep everything, no second try on this volume |

The history is the tight one: with trim off nothing is given back ([Trim-runbook](../Trim-runbook.md)). CN4 measured
**16 operations a round** at the pace of 5 minutes ([CN4 as built](Canary-plan/02-workload.md)); the plan had assumed at
most 25. 288 rounds are 4,608. Every twelfth round also runs the full check, which reads the ledger and every kept
file: **28 operations** for such a round in the review's sample, 12 more than a plain one, so the 24 checks of a day
add about 290. With smoke (2,000) and the failures (1,000) that is about 7,900, 48% of 16,384 (before the measurement:
7,200 and 10,200, 62%). The budgets are 25 for a plain round and 40 for a round with a check, and tests hold both. If
a kernel client is seen to need more, the pace is lowered, not the limit raised.

The volume itself refuses growing commands from 14,336 operations (87.5%, its `growth_limit`), so the 90% of the
table is reached only by removals and releases; the workload reads only from 80% and never gets there by writing.

### 4. Planned failures

In the last hours of watching, one at a time, each with the workload running before and after it, 15 min of good
watching between two. The first one that fails ends the canary; the others are not tried.

| | F1: daemon killed | F2: network gone | F3: client host restarted |
|---|---|---|---|
| Done | f3: `kill9` of the run's daemon, then `start` | f3: the host end of the run's own epair is taken down for 60 s, then up | R: workload stopped, unmount, `pin-check`. f3: daemon stopped cleanly, `release` (ends the dead-man), `vms.sh stop-rocky`, `start-rocky`. R: `prep-net` again. f3: `start`. R: mount |
| Exists | `guestgate-f3.sh` `kill9`, passed in G3, G8 and G9 | `canary-fail.sh` (CN8) | `vms.sh`; the driver's 13 GiB admission; `boot-check` |
| Built | All three by CN8, off the lab only ([part 7](Canary-plan/07-failures.md)) | The way back is armed on f3 **before** the cut | `prep-net` keeps nothing over a boot, and a second one in the same run was not tried |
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
| Missing | The dataset's removal is written (CN2), and wants the run directory empty first; a run on a real host. Built, off the lab: cleanup by the driver, its comparison with the state before, and the verdict that lets a served volume go ([part 8](Canary-plan/08-load.md#cleanup-and-the-served-volume)) |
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
| Missing | A run on a real host. The writers of the files are built (CN5, CN7, CN8), and `canary-window.sh verdict` puts them together ([part 8](Canary-plan/08-load.md#the-evidence)). The evaluator, the list of files and their forms are `tools/lab/canary_eval.py` ([CN6, built](Canary-plan/05-evidence.md)) |
| Good | `PASS` computed from the files alone: every step has its result, the minutes have no gap over 3 min, every acknowledged write was read back at the end. The same answer on a second machine |
| Stops it | A missing, cut or changed file, or a gap: `INCONCLUSIVE`, never `PASS`. A lost or changed entry is `FAIL`, whatever else is missing |
| Way back | Nothing to undo. Binaries (`*.bin`) and anything that looks like a key are not committed |

## A person and the tools

| A person (or the agent for them) | The tools |
|---|---|
| Chooses the day, and that no other lab run is wanted | Refuse when another run holds or owes the lab |
| Reviews the tools, `plan.json` and its hash before the run | Run only what the plan names, and compare each script before it is sent |
| Starts `prepare`, `smoke`, `watch`, `load`, `fail`, `unload`, `unwatch`, `cleanup`, `verdict` | Do every step inside them, with time limits; no blind repeat |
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

## Tasks

In this order. Each is one review. "Lab" means that it needs f3 or Rocky; all others run off the lab. CN1 to CN4
can go side by side.

| Task | Delivers | Proof | Depends on | Size | Lab |
|---|---|---|---|---|---|
| **CN1** Truncate at the hard limit | Test 8.6b at 64 MiB and the measured wait; if over 1 s, the task that spreads a truncate, which then blocks CN11 | The test, on FreeBSD/ZFS in a VM, five runs, numbers in Storage-core | - | S | no |
| **CN2** Dataset with quota | `canary-dataset.sh` `create`, `verify`, `destroy`, mounted where the jail tool wants its run directory; refuses a dataset it did not make or that a snapshot job covers | Tests with fake commands; a real run in a FreeBSD VM: a full quota gives ENOSPC to the client, and the volume opens again | - | S | no |
| **CN3** Run kind `canary` (built, `rk5`) | Jail, serve, Rocky and lock tools accept `canary-YYYYMMDD-rN`; `metrics` on in the written configuration; `owed` knows a canary | Their existing tests plus: two runs keep each other out both ways, an unfinished canary is owed, old names give the same bytes as before | - | M | no |
| **CN4** Smoke list and paced workload | The fixed smoke list; the 5-minute round with ledger, outside log and check | Tests that remove, change and swap an entry and are caught; operations per round measured against a real `nfs-serve` | - | M | no |
| **CN5** Driver, installation and cleanup (built, `tk5`, [part 8](Canary-plan/08-load.md); only `plan` and `check` ran on the lab) | `canary-window.sh` `plan`, `check`, `prepare`, `status`, `smoke`, `load`, `unload`, `cleanup`, `verdict`, with dry runs, on the functions of `guestgate.sh` | Cut off after each step, `cleanup` ends in the state before; every point B1 to B13 refused once | CN2, CN3 | M | no |
| **CN6** Evidence and verdict | The evaluator, the list of files, `SHA256SUMS` | Each file missing, cut or changed is INCONCLUSIVE; a lost entry is FAIL; the same result twice | CN4 | S | no |
| **CN7** Watcher on f3 | The background watcher: checks, limits, minutes, heartbeat with an end time; `watch` in the driver | Watcher killed, stopped (SIGSTOP), daemon hung, end time over: the volume is failed in 130 s each time; the workstation is gone for an hour and nothing ends | CN5 | M | no |
| **CN8** Planned failures ([built](Canary-plan/07-failures.md), not run) | `fail F1`, `F2`, `F3`; F2 with its way back armed on f3 first | F2 in a FreeBSD VM: the driver is killed during the cut and the link comes back; F3 refuses with a pin, with too little memory, and a second `prep-net` after a boot works | CN5, CN7 | M | no |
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

## Parts: as built

| Part | What |
|---|---|
| [1](Canary-plan/01-dataset-tool.md) | CN2, `canary-dataset.sh`: the dataset with its quota; the run on real ZFS; **what a person does on f3 before the first apply** |
| [2](Canary-plan/02-workload.md) | CN4, the smoke list and the paced workload: the round, its log, the verdicts, the cost, what CN5 and CN9 keep to |
| [3](Canary-plan/03-run-kind.md) | CN3, the run kind `canary` in the lab tools and the lock: where its directories lie, what a canary owes, what an old checkout does with its line, what is left for CN5 |
| [4](Canary-plan/04-driver.md) | CN5, `canary-window.sh`: `plan`, `check` and `status`; how each point B1 to B13 is read; calls that were cut off; `prepare`, `cleanup` and a cut call; the canary that is kept and its end by a person (`kept`); **who removes a canary's keep directories** |
| [5](Canary-plan/05-evidence.md) | CN6, `canary_eval.py`: what a run's evidence holds, **the form of every file that CN5, CN7 and CN8 write**, and how the verdict is computed |
| [6](Canary-plan/06-watcher.md) | CN7, `canary-watch.sh`: the looks, the limits, f3's swap and memory, not known, time, who gets the signal, **the calls the driver must make**, what only a real FreeBSD can show |
| [7](Canary-plan/07-failures.md) | CN8, `fail F1`, `F2`, `F3`: what each step does in order, what it refuses, **the way back from every point**, the workload's names, what only a real host can show |
| [8](Canary-plan/08-load.md) | CN5, `smoke`, `load`, `unload`, `verdict`: **the whole run in commands**, what each step does and refuses, the way back from every point, the served volume that may go, what only a stock Rocky can show |
| [9](Canary-plan/09-laptop-pair.md) | 24 hours on the laptop pair, while f3 carries production: what changes, INTERRUPTED, **what stays unproved** |
| [10](Canary-plan/10-csi-cases.md) | CSI cases K01 to K05 with several workers (`ya5`, `zb5`): expected answers, the run in four VMs, **the lab step for Paul** |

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
| D12 | A round that was cut off (CN4) | `unknown`, for this check and every later one of the volume; CN6 and CN8 decide what a canary with a cut round is. The clean stops of F3 and of the unit (SIGTERM) end after the round and cut nothing |
| D13 | Rounds on one volume (CN4) | at most 300 that write; then, and while the watcher's flag file exists, a round only reads |
| D14 | Smoke without a measured use of the history (CN4) | `unknown`: the estimates in the list are not a measurement |
| D15 | A start with neither `--first` nor `--resume` (CN4) | the identity file beside the log decides; CN5 never relies on it |
| D16 | A failed check at the start of a lifetime (CN4) | nothing is written, also not `FAILED`: a wrong `--dir` must not spoil the log. A failed check in a lifetime is written and stays |
| D17 | A log line that is damaged right before a `START`, or cut at the log's end (CN4) | taken as torn while written. In an open round: the round is cut, `unknown`. With no round open: the run is `unknown` for good, since the line may have been a `FAILED`. Anywhere else it is `fail` |
| D19 | A log whose identity file is missing or of another run (CN4) | `unknown`, and nothing more is written: not a loss of the volume, and not shown to be this run |
| D20 | A file of the evidence that is not the one `SHA256SUMS` names (CN6) | not read: `INCONCLUSIVE`, also if it would have said `FAIL`. Never `PASS` |
| D21 | A damaged line of the log in the evidence (CN6) | `INCONCLUSIVE`, though the workload's check calls it `fail`: there the log is the witness, here a changed file |
| D22 | Memory "rising from hour to hour" (CN6; see D31) | the mean of the last full hour more than 32 MiB over the second hour's: `INCONCLUSIVE`, for a person to look at |
| D23 | Skipped rounds (CN6; Paul, 2026-12-25) | outside a planned failure more than one for fifty that ran, or three in a row: `INCONCLUSIVE` |
| D24 | A canary with a cut round (D12) (CN6) | `INCONCLUSIVE`: the last check is `unknown` |
| D25 | The log cannot take the `CHECK` line before a check or a read-back (CN4) | nothing is checked or read; the lifetime ends as `unknown`. The review's test wanted `fail` for wrong bytes there; they are never seen |
| D26 | "Gone" is proven (CN4) | by `check`, which opens the directory anew: its list lacks the name and the open says ESTALE. Other errors of the open stay `unknown` |
| D27 | What a planned failure excuses (CN6, review uk5 E4) | `began` to `ended` of f3's own record inside the journal's step, at most 300 s for F1 and F2 and 1,800 s for F3; the journal's step excuses nothing |
| D28 | A record that would excuse cannot be used (CN6) | what only it could excuse is `INCONCLUSIVE`, not `FAIL`; a limit of memory, history or dataset stays `FAIL` (swap: D37) |
| D29 | The three clocks (CN6, review uk5 E2) | compared once at `check` (`clocks.json`); more than 5 s apart is `INCONCLUSIVE`; every comparison across two allows 5 s, the differences are not applied |
| D30 | An output of the workload whose run cannot be shown because `plan.json` is unreadable (CN6) | what it tells still counts: a loss in it is `FAIL` |
| D31 | Memory "rising" with a restart in the run (CN6, review uk5 E5) | judged for each daemon by itself: before F1 and after it; a series under four hours is not judged, and the output says so |
| D32 | An operation's wait in a check, which has no time of its own (CN6, review uk5 E6) | at most 60 s and the seconds of planned failures inside its lifetime |
| D33 | The hours of a run (CN6) | `watch_hours` in `plan.json`; a shorter watching is `INCONCLUSIVE`; the output always says how long |
| D34 | The evaluator fails on a file (CN6, review uk5 E7) | a gap of that part; outside every part exit status 4 and no verdict |
| D35 | A line of the log that lacked only its line break (CN4, review sk5 D11) | the next lifetime ends it with ` ~` and a line break: torn, never a whole line |
| D36 | Values the watcher cannot read (CN7) | no heartbeat at that look; 120 s of such looks end the run by the dead-man, for every value |
| D37 | f3's swap and memory (CN7; the operator, 2026-12-25) | read once a minute; 50% of swap warns, 75% or five paging minutes with under 1 GiB free end the canary; `INCONCLUSIVE` unless something else failed; "swap 0" as a limit of the run is gone, B10 is unchanged |
| D38 | `watcher/ended` (CN7) | never `PASS`; `FAIL` if its reason is memory, dataset or history, else `INCONCLUSIVE` |
| D39 | The clock on f3 during a run (CN7) | set back by 5 s or more ends the volume; the end time counts by the clock and by the time since boot, whichever is first |
| D40 | A value the watcher did not read, in the evidence (CN6, review uk5 E11) | each value of a line is judged by itself; lines with a value not read, all values together: at most one of fifty and never two in a row (the operator, 2026-12-25), else `INCONCLUSIVE`; an unknown or missing field is `INCONCLUSIVE`, once |
| D41 | A new daemon in the watcher's lines (CN6 and CN7, review uk5 E14) | every line has the daemon's PID and start time; a new one outside a planned failure is `FAIL`; inside: one in F1, none in F2, one in F3, more is `FAIL`, fewer `INCONCLUSIVE` (review vk5, W10); memory is judged for each by itself |
| D42 | A planned failure without a usable record (CN6, review uk5 E12) | it can excuse only its own step of the journal, at most its limit long; none if the step never began; replaces D28's "not known" for every time |
| D43 | Names and outputs beside the run (CN6, review uk5 E8) | a name not in the list, an output without all its operations or not beside its own `START` and `STOP`, and a `driver.log` that does not end in `RESULT PASS` are `INCONCLUSIVE` |
| D44 | Files that name no run (CN5 and CN6, review uk5 E9) | the driver writes `taken.list`, `TIME RUN SHA256  NAME`, when it takes one; a file not in it, of another run, other bytes or another time is `INCONCLUSIVE` |
| D45 | When F1 and F2 begin (CN8, review uk5 E15) | in the last 60 s before a round is due; CN8 does not write by itself; the limits (300 s, 120 s) stay |
| D46 | The evaluator cannot run or write (CN6) | exit status 5, as 4 no verdict; `sums` that cannot write is `REFUSED`, 2 |
| D47 | Skipped rounds in a rehearsal of one hour (the operator, 2026-12-25) | none without its reason: the rule of one in fifty gives that for 12 rounds, unchanged |
| D48 | Time without a round, and skips behind a failure (CN6, review uk5 E10) | `pace_seconds` in the plan; three rounds' time without one outside the failures is `INCONCLUSIVE`; a failure explains its own seconds' rounds and one more |
| D49 | One operation's wait (CN6, review uk5 E13) | 60 s and the longest single planned failure in its lifetime, not their sum |
| D50 | When a process began (CN7, review vk5 W1) | seconds since boot (time since boot less `ps -o etimes`), 2 s of tolerance, or the same `lstart`; a lock whose owner cannot be judged stays |
| D51 | The dead-man gone or blind (CN7, W7, W8) | not seen in 3 looks, or the volume's lock with one holder for 300 s: the canary ends, `INCONCLUSIVE`; `start` refuses without a dead-man |
| D52 | An end that the tool cannot make (CN7, W8) | after 60 s the watcher's own SIGUSR1 to the proven PID of a lifetime with `fail_for_good`; unproven in 12 looks: `watcher/not-ended`, exit 1 |
| D53 | The run's end after a clock set back between two watchers (CN7, W2) | the end in time since boot is written once, by the run's first watcher (`watcher/end.since-boot`) |
| D54 | The last line of a run that the watcher ended (CN6, W13) | its missing heartbeat is the end's own, in the last line only (X6); the reason in `watcher/ended` decides |
| D55 | A run that ends by the host's memory (CN7, W6; the operator, 2026-12-25) | cleanup follows at once: ending the volume frees no memory; swap is read at every look; `start` refuses at 75% |
| D56 | The heartbeat and the daemon's answer (CN7, W4, W5) | the daemon is asked last; no heartbeat on an answer older than 30 s; "late" only if the volume's heartbeat file is 120 s old too |
| D57 | The evaluator's output (CN6, W12) | a reason once with its number; 20 of a kind in a part, and the number of the others |
| D58 | `driver.log`, `reviewed/`, `taken.list` (CN6, W11) | the log's last line names the run and no line another; an unnamed file under `reviewed/` and a taken file that is missing are `INCONCLUSIVE` |
| D59 | A signal on f3 (CN7 and `nfs7-serve.sh`, review vk5 X1; the operator's requirement of 2026-12-25) | only after one `ps` call shows the PID's start since boot, jail, user and command line of this run; any reading that fails: no signal; in both tools |
| D60 | A heartbeat of a time to come (CN7, X2) | more than 5 s ahead is not fresh |
| D61 | A reading of the watcher's own that failed (CN6 and CN7, X5) | the line's `guard` is `null`: "not read", under D40's rule, no `FAIL` |
| D62 | Who guards the volume (CN7, X4) | `status` says it in one line, `GUARD`; the driver says `GUARD nobody` loudly and ends the canary |
| D63 | The dead-man's own lock (CN7, X3) | one holder and one time of taking it for 300 s ends the canary, whoever the holder is |
| D64 | The volume's lock at the edge of the quota (`nfs7-serve.sh`, X9) | a lock that cannot be signed is removed; the dead-man looks without the lock when it cannot sign it or cannot take it from a dead holder |
| D65 | A proof that fails for a moment (`nfs7-serve.sh`, Y2) | not "hangs": no mark, no SIGQUIT; the dead-man asks again at every look and says so in `watchdog.log` |
| D66 | A start that cannot be read (Y3) | five readings; then the proof goes by the launch's time (`launched.since`, 15 s wide); never refuse-all over a living daemon |
| D67 | A slow `ps` (Y5) | the start must fit between the readings of before and after `ps`, with 2 s; over 30 s is no reading |
| D68 | `guestgate-f3.sh kill9` (Y1) | SIGKILL only through `send` and its proof |
| D69 | `alive` (`nfs7-serve.sh`, Z1) | three answers; "no reading" refuses an action and is asked again by the dead-man; without a PID, gone needs an exit status or a free port in a jail that is up |
| D70 | The start that is written down (Z3) | only from readings of the time since boot at most 1 s apart around `ps`; else nothing is written and the launch's window decides |
| D71 | The order of the failures (CN8) | F1, F2, F3, each once; the first that is open or did not pass ends them. A free order would need rules for every pair |
| D72 | The 900 s between two (CN8) | from the later of the record's `ended` and the journal's result, as part 5 has both |
| D73 | A failure near the watcher's end (CN8) | refused with less than 900 s (F1, F2) or 2,700 s (F3) left: its limit, and time to end the canary |
| D74 | The last 15 s before a round (CN8, to D45) | not used: 60 to 15 s before; f3 itself refuses a call that comes later |
| D75 | F2's way back (CN8) | a process on f3 that counts 60 s itself; it and the cut take one directory, so no cut begins without it. No `at` or cron: they are f3's own configuration |
| D76 | The workload's unit, log and directory (CN8) | the names in part 7; transient, so that nothing of it is left after a boot |
| D77 | f3's swap in F3 (CN8) | must be 0 before Rocky is stopped and before it is started, as in every window. If f3 always swaps, F3 is refused and the canary is `INCONCLUSIVE`: the rule is not weakened here; CN9 decides |
| D78 | F3 cut with Rocky down (CN8) | `fail F3 --apply` again only starts Rocky, by the same memory rule; `cleanup` starts no VM. That canary is over |
| D79 | What gets no record (CN8) | what is not known, and what the host kept from being made. `ok: false` is only for a volume that did not survive |
| D80 | A VM that is not the lab's on f3 (review of CN8) | no F3 as long as one is configured there, running or stopped: started while Rocky is down it leaves Rocky no way back. F1 and F2 do not ask. If B9 is ever relaxed for such a VM, this is not |
| D81 | A round that meets the kill of F1 (review of CN8) | "not known", no record: which round is the first after the kill cannot be said, and a later one would come too late for the limit |
| D82 | Who sets the link down in F2 (review of CN8) | the guard itself, on request, then up again: one process, so no cut comes after its way back ended |
| D83 | The smoke's restart (CN5) | `stop --pin held --restart` with both mounts kept: a client that lives through a clean restart is what the smoke asks, and the tool starts refuse-all itself if no daemon comes |
| D84 | Who gives the heartbeat in the smoke (CN5) | the driver, from its own process: the watcher begins with `watch`. A driver that dies leaves the volume to the dead-man after 120 s |
| D85 | How late `load` may come (CN5) | three paces less 120 s after `watch`: later the evaluator cannot say `PASS`, so the hours are not spent. `watch` itself does not ask for a smoke, but no workload starts without one |
| D86 | The workload's end without a driver (CN5) | 1,800 s before the watcher's end: room for its last round, systemd's own limits, `unload` and `unwatch` |
| D87 | A served volume may go (CN5) | only if `canary_eval.py` says `PASS` on the evidence as it would be after this cleanup. Else it stays, and only `kept` ends the run |
| D88 | The program in the evidence (CN5) | its hash, not its bytes: binaries are not committed |
| D89 | The kernel's log in the evidence (CN5) | the lines about NFS, hung tasks and the marks, and how many others there were: they can hold addresses |
| D90 | f3's ZFS cache (the operator, 2026-12-25) | its limit is read, never set: missing, 0 or over 1.5 GiB is "not true" in B10 and for F3. Swap 0 stays |
| D91 | What the steps know of the hosts (CN5) | one file, `canary-hosts.sh`, copied and hashed by `plan`; a rehearsal replaces that file, no step |
| D92 | A replication whose target is gone (review 2 of CN8, X3) | no reason to wait: the wait before a stop or start of Rocky is for a running transfer, and `planning-error` has none. It is said each time. W0 still wants the replication `done`, and a `zrepl` that does not answer still stops |
| D93 | A time by f3's clock that is over its limit (review 2 of CN8, X6) | a failure only after the clocks were compared; one that was set gives "not known". A lost entry or an I/O error needs no clock and stays `ok: false` |
| D94 | What a call writes on stderr (first trial on the pair) | is no answer: it lies in `NAME.err` beside `NAME.txt` and is named when the call fails. OpenSSH 10 warns there at every call to Rocky, and readers took it for findings. A tool's own `FAIL` and `REFUSED` lines are read from both files |
| D95 | The hosts' tools (same trial) | `check` asks with `command -v` for every tool that a canary's own steps use (B12), before anything is made. A tool that the answer does not name counts as missing. The driver installs nothing |
| D96 | The folder `hfs-nfs7-keep` (same trial) | it is every run's: the comparison of `/var/tmp` leaves out its bare name and keeps every name in it. Removing it when empty would take it from a run of another driver that is just making its own |
| D97 | A printed command (same trial) | begins with `bash` and the full path: the plan's copy is no executable file |
| D98 | Reading the history's use in the jail (second trial, review A4) | `--textfile` gets the jail's own path, `/use` and `/watcher/metrics`: `/var/tmp/hfs-nfs7-RUN` is a link in there, and the program is right to refuse a path with a link. Its words are kept: in the read's `.err`, and in `watcher.log` once for each new reason. The smoke's way back undoes only what the journal says was begun |
| D99 | A step of f3's clock in the middle of the day (review V1) | each line of the watcher has `boot_at`, `kern.boottime`: over 5 s from one line to the next is `INCONCLUSIVE`, and a daemon that a planned failure began is no `FAIL` for it. Rocky's clock shows a step by the log's rounds, as before |
| D100 | Rocky after its restart in F3 (third trial) | `lo` and `wg0` get a new UUID from NetworkManager at every boot: the pair showed the first, the lab's evidence of nfs7 both. A connection that NetworkManager holds in memory only (its file is below `/run`, or it has none) counts by name and type, every other one by its UUID; connections and tables are compared sorted. A read that fails still counts as failed |
| D101 | A volume that failed for good (second look at 3m5, V2) | `nfs-status` says `"serving":false` then, so `watch`, `look`, the watcher and the live smoke all see it with the rule that they have; `watch` asks once more after its watcher is up. No new word: older readers would pass over it |
| D102 | `load` that stops, in the rehearsal's script (R1) | it is tried again for 780 s after `RESULT STOP load` and `RESULT NOT KNOWN load` only (`again=` in the sheet); a refusal ends the day at once. After the last look each VM is asked until one look comes in time, else `UNREAD` (P3); a power word of this machine counts wherever it stands, but behind the name of a VM manager (H3) |
| D103 | A dead-man that had no reading (review of the watcher) | `watchdog.log` is evidence, taken before the cleanup, empty if f3 has none. Over 3 words in a row that it has no reading, each at most 600 s after the one before, are `INCONCLUSIVE`, in a planned failure too: the last guard saw nothing then |
| D18 | A read error in a round that only reads (CN4) | that lifetime is `unknown`; a later check that reads everything decides anew |

## Not checked

- Nothing was read on f3, f2 or Rocky, and the task list was not read. The state of a task is what documents say.
- A snapshot job on f3 covers `zroot/hfs-canary` today (`"zroot<": true`, read on 2026-12-25); CN2 refuses until the line of L1 is in.
- Whether the jail tool accepts a run directory that is already a mounted dataset: its code keeps an existing directory, not run.
- CN2: the changes of the second look (L2 to L4) ran on the model only, and no real `zfs` was ever ended by the time
  limit. On f3 only the reader ran, read-only; the crontabs are not read. Not measured: M10 (a power cut around
  `zfs create` and `zfs destroy`) and `used` after very many small files.
- Estimated times are not measured. The operations per round are measured with the test client, not with a kernel
  client: which calls Rocky's client really sends for a round, and what the smoke uses, is first seen in CN9 or on the lab.
  No test of the code was run for this plan but the quick set.
- What `sr3` is: documents only refer to it.
- An unexplained failure of a storage crash test on small cloud machines, seen twice ([Progress-report](../Progress-report.md)), is
  open. It counts as a possible fault: the full suite of B4 must pass without it.

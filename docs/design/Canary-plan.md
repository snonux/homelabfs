# Canary plan: the first canary on one host (task yr3)

> **What:** the plan for the first HomelabFS canary: what it shows, what must be true first, the steps from
> installation to evidence with their tools and gaps, how it stays apart from production, and its tasks CN1 to CN12;
> and what CN4 built and measured.
> **When:** before starting a CN task, before a canary run, or to see which part of a canary has no tool yet.
> **Sections:** The canary in short; What it shows; What must be true first; Steps; A person and the tools;
> Time and what is down; Apart from production; Tasks; CN4 as built; Where older documents disagree; Decisions; Not checked.
> This summary is not normative; the text below decides.

2026-12-24, plan only: nothing in it has run on the lab. Read from `main` at `fd984a34`. Of its tools, CN4 is written
(task sk5, [CN4 as built](#cn4-as-built-task-sk5)) and the run kind of CN3 (task rk5,
[part 3](Canary-plan/03-run-kind.md)); the others are not.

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
| B11 | Disk: the canary's dataset has its quota, and the pool keeps 20% free after all of it is used | `zfs get`, `zpool list`; the rule is in [Capacity-plan](../Capacity-plan.md) | **dataset missing: CN2** |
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
| Missing | The dataset with its quota (CN2). The driver (CN5). Built, off the lab (CN3): the tools take `canary-YYYYMMDD-rN`, the lock's rule knows a canary, and its written configuration has `metrics` ([part 3](Canary-plan/03-run-kind.md)) |
| Good | One ready line of the daemon; `nfs-status` has `serving` true and the reviewed hash; `health --probe ready` is 0; Rocky's mount has exactly the options of the [profile](../NFS6-result.md); statfs shows 64 MiB |
| Stops it | Any point of B1 to B13 not true; a name, address or port in use; a wrong hash. Nothing is started after a refusal |
| Way back | The cleanup of step 5. A volume that failed is kept |

### 2. Smoke

| | |
|---|---|
| Done | R, on the canary's own volume, at most 15 min: `nfs7-client.py` `basic`, `rename`, `locks`, `mmap`; `guestgate-client.py` `ids`, `sqlite-paced`, `sqlite-check`; then a clean stop and start of the daemon on f3 and all data read again with O_DIRECT |
| Exists | Every workload, used in r8 and r9. The [Stage 2 adapter](../Live-smoke-runner.md) is **not** usable here, see below |
| Missing | Its call from the driver (CN5) and its place in the evidence (CN6). The fixed list with its budget and its verdict are `tools/lab/canary_smoke.py` (CN4, built) |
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
| Missing | The unit and its start (CN5). The paced workload is `tools/lab/canary-client.py` (CN4, built). The watcher (CN7): today the heartbeat comes from the driver, so a sleeping workstation would end the canary after 2 min |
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

The history is the tight one: with trim off nothing is given back ([Trim-runbook](../Trim-runbook.md)). CN4 measured
**16 operations a round** at the pace of 5 minutes ([CN4 as built](#cn4-as-built-task-sk5)); the plan had assumed at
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
| Missing | The dataset's removal (CN2); cleanup by the canary driver and its comparison with the state before (CN5) |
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

## CN4 as built (task sk5)

Off the lab, 2026-12-24. Nothing here starts by itself, and both tools refuse a directory that is not the run's NFS mount.

| File | What |
|---|---|
| `tools/lab/canary_smoke.py` | The fixed smoke list (step 2): six workloads, the clean restart, three checks after it; 15 min and 2,000 operations. `list`, `commands`, `evaluate` |
| `tools/lab/canary-client.py` | `paced`: the round every 5 min (step 3). `check`: the volume against the log outside it |
| `tools/lab/test_canary_smoke.py`, `test_canary_client.py` | Their tests, with the real workloads on a local directory |
| `tools/lab/test_canary_review.py` | The review's attacks (`REVIEW-sk5.md` on the branch `sk5-review-1`), ordinary tests since its conditions C1 to C5 were met |
| `internal/daemoncli/canary_round_test.go`, `review_canary_round_test.go` | The cost of a round, and of a round with a check, in history operations, against `nfs-serve` |

Tests: `python3 -B -m unittest discover -s tools/lab -p 'test_canary_*.py'` (15 s); the quick set does not run them. The
Go tests of the round's cost run with their package; the two that wait for the idle release take 17 and 11 min and need
`HFS_CANARY_IDLE=1`.

**The round.** In a directory of its own on the volume: append one line to `ledger` and fsync; write 4 KiB to `tmp-N`,
fsync, rename to `f-N`; remove the oldest when more than 8 files are kept; read one older file back with O_DIRECT. The
4 KiB come from the seed and N alone. A ledger line carries N, the name, the SHA-256 of the 4 KiB and a hash over
itself and the line before, so a line that is removed, changed or moved breaks the chain. The chain starts from a
random identity of the run, so no two runs have the same ledger, whatever their seed.

**Never beside the mount.** The directory and the root of its mount are opened once and held. Every call goes to the
held directory and follows no symbolic link. Before each round both are compared, by device and inode, with what the
paths lead to now; if they differ, the lifetime ends as `unknown` before the round begins. `--dir` may not be the mount
point itself, and of two mounts on one point the later one counts.

**The log outside the volume** begins with the run's identity. It gets `INTENT` before a round, `ACK` after each step
that the volume acknowledged (ledger, file, remove), `END` after the round, and `FAILED` when a check in a lifetime
fails; every line has its own checksum, every lifetime begins with `START`. Beside it, `LOG.run` keeps the identity and
`LOG.lock` is held by the workload: a second one on the same log is refused (exit 2) before it writes anything.

**Starts.** `--first`: the run begins, no log may be there. `--resume`: the run goes on, and a missing log is a lost
one. With neither, the identity file decides, which does not help if log and file are lost together: **CN5 always gives
one of the two.** A lost log is `unknown`, and nothing is written.

**The pace.** A round whose time has passed, because the one before it waited, is not run late: it is skipped,
counted (`skipped_rounds`, `SKIP` in the log) and taken off the lifetime's rounds.

**The verdict** of `check`, and of `paced` at its start, every 12 rounds and at its end:

| Verdict, exit status | When |
|---|---|
| `fail`, 1 | An acknowledged entry or file is missing from the volume, changed, or in another place; so is a file that a later line read back, and an entry that the next round went on from. The volume has an entry or a file that the log does not know. The directory is gone. The log has a damaged line, a gap in the rounds, a round without its lines or its `END` inside a lifetime, a read-back of other bytes, or a `FAILED` of an earlier check |
| `unknown`, 3 | A round was cut off before its `END`: what it had not acknowledged may or may not be on the volume. No round was completed. The log is lost, or it, the ledger or a file cannot be read. An I/O error ended the workload. The directory is no longer the one that was opened. The log changed each time the volume was read |
| `pass`, 0 | Everything else. A cut round is never counted as passed, and a failure outweighs unknown |

After `fail`, after a volume that cannot be read and after a cut ledger line `paced` writes nothing more. After a cut
round the next lifetime goes on, and the cut stays `unknown` in every later check. A round removes the old file only
after `ACK file`, so a round cut before it leaves the old file certain: its loss is `fail`, not hidden by the cut.
None of these is a failure of the volume, and none is told as one: a log line torn while it was written and ended by
the next `START`, an error while a round only reads (`RERR`), a check beside the running workload (it reads the log
before and after the volume, and again if it changed), a second workload. Smoke: a workload whose operations took
longer than its limit is `fail`; `pass` needs exactly one
`RESULT` line per workload, the last, with `"ok": true`, the hashes read after the restart equal to the written ones, and
the measured use of the history within 2,000; a missing or cut output and a use that was not given are `unknown`.

**Measured** (`uname -n`: `vm`; a cloud machine without an NFS client in its kernel, so no mount). The client of the Go
tests sent the calls that a Linux NFSv3 client is assumed to send for the round; the use of `operations` was read from
the status of a real `nfs-serve` with `metrics`:

| | Operations |
|---|---|
| CREATE unchecked / exclusive with SETATTR | 3 / 5 |
| WRITE (unstable or file_sync), SETATTR, RENAME | 1 each |
| REMOVE | 2 |
| COMMIT, LOOKUP, READ | 0 |
| A round, rounds without a wait (`TestCanaryRoundHistoryCost`, 80 rounds) | 10 to 11 |
| A round after 335 s without a call (`TestCanaryRoundAfterIdleRelease`, rounds 9 to 11) | **16** |

The difference is the front end's idle release: it keeps a handle for 300 s, the pace is 300 s, so every round pays
for the release of the last round's handles and opens the ledger again. The quick test adds these 6 to what it measures.

The review sent the calls it expects of Linux' client instead (GETATTR and ACCESS at each open, the ledger's WRITE
from the start of its last page, SETATTR with the times, two READ of 64 KiB): at most 11 without a wait as well, 0
for a check right after the rounds, and **28 for a round with the check after 335 s of quiet**
(`TestReviewCanaryKernelRound`).

**For CN5 and CN9.** Names and lists may come from the client's memory while the directory's times do not change, so
the **last check of a run uses a fresh mount** (unmount, mount, `check`), and one check follows a restart of the
daemon. CN6 asks for `"direct": true` in the result. The unit's stop time must be longer than one call may wait on a
hard mount, or SIGKILL cuts the round. CN8 kills the daemon between two rounds: a REMOVE or RENAME whose answer is
lost is sent again and gets ENOENT, which ends the workload with a cut round.

CN9 measures on Rocky's kernel client, for one round after 300 s of quiet, one round with a check, and the smoke:

1. The calls by procedure, from `/proc/self/mountstats` before and after; also `retrans` and the longest wait.
2. A packet capture on the host-only interface of one round: offset, length and stability of each WRITE, the mode of
   CREATE, the fields of SETATTR, the count of READ. A WRITE that begins before the end of the acknowledged ledger?
3. `operations` from `homelabfs_history_use` before the round, after it, and 335 s later.
4. The mount options as the kernel has them (`/proc/self/mountinfo`): `hard`, no `nocto`.

A plain round over 25 or a round with a check over 40 lowers the pace.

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
| D17 | A log line that is damaged right before a `START` (CN4) | taken as torn while written: the round is cut, `unknown`; anywhere else it is `fail` |
| D18 | A read error in a round that only reads (CN4) | that lifetime is `unknown`; a later check that reads everything decides anew |

## Not checked

- Nothing was read on f3, f2 or Rocky, and the task list was not read. The state of a task is what documents say.
- Whether a snapshot job on f3 would cover `zroot/hfs-canary`: unknown from this repository. CN2 refuses if it does.
- Whether the jail tool accepts a run directory that is already a mounted dataset: its code keeps an existing directory, not run.
- Estimated times are not measured. The operations per round are measured with the test client, not with a kernel
  client: which calls Rocky's client really sends for a round, and what the smoke uses, is first seen in CN9 or on the lab.
  No test of the code was run for this plan but the quick set.
- What `sr3` is: documents only refer to it.
- An unexplained failure of a storage crash test on small cloud machines, seen twice ([Progress-report](../Progress-report.md)), is
  open. It counts as a possible fault: the full suite of B4 must pass without it.

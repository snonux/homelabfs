# Runbooks for the tests on real hosts

> **What:** which tests are left for real hosts, in which order, by which runbook, and what blocks each today.
> **When:** first, before any lab work, for a person or an agent that has only this repository. Not needed for work in VMs.

Paul, 2026-12-31: here everything runs in VMs only. The tests on real hosts run later, outside of the cloud, by another agent. These runbooks are for that agent.
They are written from the code, the scripts and the runs in VMs. **None of them has been followed on a real host.** Each says in its section "State" what of it was tried and where.

## Begin here

1. Read [AGENTS.md](../../AGENTS.md), this page and [part 01](Runbooks/01-before-every-run.md). Then only the runbook of your run.
2. **Have Paul's word that names the host and the run.** Without it only the stages in VMs are open. No host is open today: f3 carries production (`r2`), f2 is out.
3. Look at the table below whether something blocks the run. Check each block again: it may be gone, or there may be a new one.
4. If something is missing or a page is wrong: stop, write it into the task's notes and `TODO.md`, and correct the page. Do not improvise on a host.

## The runs, in this order

"By hand": commands from the runbook, on any host that Paul names. "Driver": a script in `tools/lab/`, which knows only f3 and its VMs.

| # | Run | Task | Runbook | Way | Today |
|---|---|---|---|---|---|
| 1 | All suites in VMs at full speed | `205` `ad5` `m15` `n15` `cb5` `or3` `o15` `tr3` | [02, stage 1](Runbooks/02-three-nodes.md#stage-1-the-suites-with-kvm) | scripts | **Can run**, on a Linux machine with KVM that is no lab host |
| 2 | The CSI cases in VMs at full speed | `ya5` | [03, stage A](Runbooks/03-csi.md#stage-a-the-tool-on-a-machine-with-kvm) | script | **Can run**, as 1 |
| 3 | Keys of one server: old workspaces, restart after a kill | `7m5` `8m5` | [04, A and B](Runbooks/04-one-server.md) | by hand | Waits for a host |
| 4 | Trim: what is left of its conditions | `rc5` | [04, C](Runbooks/04-one-server.md) | by hand | Waits for f3 |
| 5 | Filter rules on the real mesh | `o15` | [05](Runbooks/05-mesh.md) | by hand | Waits for Paul's word, for each host by name: it changes a production host |
| 6 | Two hosts and two k3s workers | `ya5`, a part of `8m5` | [03, stage B](Runbooks/03-csi.md#stage-b-what-the-lab-run-needs) | by hand | Waits for two hosts |
| 7 | Three guests, window 1 of the native suite | `205` | [02, stage 2](Runbooks/02-three-nodes.md#stage-2-window-1-on-the-lab) | driver | Blocked: f3, and the driver wants a replication to f2 that has no target |
| 8 | A takeover | `ad5`, T16 | [06](Runbooks/06-takeover.md) | - | Blocked, above all by a host with two storage devices and a network to an etcd outside of it; [the whole list](Runbooks/06-takeover.md#state-blocked) |
| 9 | Windows 2 and 3 of `205`, and the lab steps of `m15`, `n15`, `cb5`, `br3`, `jr3`, `aw3`, `u15`, `sr3` | the same | [02, stage 3](Runbooks/02-three-nodes.md#stage-3-what-has-no-lab-driver): what is missing for each | - | No driver for the lab; some tasks are not started |
| 10 | Take a set, keep it apart, get the files back without the hosts | `nv3` | [07](Runbooks/07-backup-and-restore.md) | by hand | Blocked: needs three nodes on real hosts (run 7) and a store apart from them |
| 11 | Power the three nodes off and on again in order | `mv3` | [08](Runbooks/08-power-off-and-on.md) | `hfs-lab` | Blocked as run 8, which has to pass first |
| 12 | Each node out for maintenance and back, while a client writes | `mv3` | [10](Runbooks/10-one-node-away.md) | `hfs-lab` | Blocked as run 11, which has to pass first |
| 13 | The first canary, 24 hours | `zk5`, `qc5` | [04, D and E](Runbooks/04-one-server.md), then [Canary-run](Canary-run.md) | driver | At the very end, on the final commit. Only Paul starts the 24 hours |
| 14 | The later canary | `pv3` | [09](Runbooks/09-canary-exercises.md) | `hfs-lab` | Needs runs 8, 10 and 11, and `sr3` and `zk5` first |

1 and 2 need nobody's word and nothing of the lab. **Do them first**: they are the first runs in real time, and what they find costs no host.
3 to 6 do not depend on each other. 6 is needed before Kubernetes, 5 before the first replication between hosts.

## Other sheets that exist

| Sheet | State |
|---|---|
| [Guest gate](Guest-gate-run.md) (`b55`) | Passed on f3 on 2026-12-23. Run again only for a change of the NFS path |
| [Fence exercise](Fence-exercise-sheet.md), [Fence store](Fence-store.md) | Parts of 06, section 2 |
| [Live smoke test](../Live-smoke-tests.md#what-a-real-run-needs) (`cw3`) | Nothing left in VMs. Needs a passed Stage 1, an etcd and a host |
| [Emergency E01 to E04](Emergency-E01-E04-runbook.md) | For a [later version](../../TODO.md#6-a-later-version). Do not run |
| Package (`tr3`): `tools/cloud/package-vm.sh` | In 02, stage 1. To publish it is Paul's step |

## Parts

| Part | Holds |
|---|---|
| [01-before-every-run.md](Runbooks/01-before-every-run.md) | The rules, access, is the host free, the commit, the second reader, one run at a time, when to stop, evidence, report |
| [02-three-nodes.md](Runbooks/02-three-nodes.md) | The suites with KVM; window 1 of the native suite; what has no driver |
| [03-csi.md](Runbooks/03-csi.md) | The CSI cases, by the tool in VMs and by hand on two hosts |
| [04-one-server.md](Runbooks/04-one-server.md) | The keys of one server, and the canary's order |
| [05-mesh.md](Runbooks/05-mesh.md) | The filter rules, with a way back that comes by itself |
| [06-takeover.md](Runbooks/06-takeover.md) | What a takeover on the lab needs, its order, the rows |
| [07-backup-and-restore.md](Runbooks/07-backup-and-restore.md) | A snapshot set with its recovery bundle, and the restore on a machine that knows nothing of the volume |
| [08-power-off-and-on.md](Runbooks/08-power-off-and-on.md) | The whole cluster off and on again in order, by `hfs-lab` |
| [09-canary-exercises.md](Runbooks/09-canary-exercises.md) | Deployment, takeover, power, restore and removal of one disposable volume, by `hfs-lab` |
| [10-one-node-away.md](Runbooks/10-one-node-away.md) | One node at a time out for maintenance and back, by `hfs-lab` |

A run changes this page too: its line in the table, in the same pull request as its evidence.

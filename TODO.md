# Open tasks

> **Summary (not normative; the text below decides).** What: every open task of
> HomelabFS, exported from the task database on 2026-12-27; from now on this
> file is the task list. When: to choose the next piece of work. Sections: How to
> use it, Milestone M1, Questions only Paul can answer, 1 to 5 the tasks by
> group, 6 a later version, Done.

## How to use it

- Work from the top. "Needs" names open tasks that come first; tasks without it
  can run side by side.
- Each task has its whole history in `docs/todo-notes/ID.md`. Read the newest
  notes there before you start it; `docs/todo-notes/9d5.md` is long, begin at its end.
- **lab** marks tasks whose last step only real hosts can do. Everything before it
  is done in VMs ([Start here](docs/Cloud-handoff.md)). The last step is done later, outside of the
  cloud (Paul, 2026-12-31), by [the runbooks](docs/lab/Runbooks.md): order, commands, and what blocks each run today. What he has to do before real use is
  collected in [Deployment readiness](docs/Deployment-readiness.md#before-use-on-the-real-machines).
- Change a task's state and next step here, in the commit that changes them. Add
  longer notes at the end of its notes file. A finished task moves to Done.
- A new finding gets a line on the task of its area. It becomes a task of its own
  only if it can lose data, or if it blocks other work.

## Milestone M1: three servers, one volume, one client

**This comes first** (Paul, 2026-12-27: progress was too slow). Three `homelabfs`
daemons run as normal programs from their configuration files and share one
disposable volume:

**Reached on 2026-12-27**, on one Linux machine (`TestLabNFSThreeProcesses`) and in three
FreeBSD VMs with a Rocky VM as the client (`tools/cloud/three-nodes.sh`).

1. What a client writes through node C, it reads through node A, and the other way round.
2. Node B stops, and both directions still work.
3. First as three processes on one Linux machine, then in three FreeBSD VMs.

A clean start with an empty volume is enough. No restart with data, no takeover,
no trim, no snapshots. A node that cannot rejoin stays out and says so. The key
is off by default. After M1, in this order: a kernel mount instead of the test
client, restart with data, takeover (`ad5`), resync (`hb5`), the suite `205`.

Before new work: `tools/cloud/suite.sh` on `main`, see
[Handoff state](docs/Handoff-state.md).

## Questions only Paul can answer

None of them blocks M1. Do not wait for an answer; take the default.

| Question | Default until then |
|---|---|
| Which hosts are for the tests on real hosts, and when? (That they run later, outside of the cloud, is decided: Paul, 2026-12-31.) | No lab work here, VMs only. The [runbooks](docs/lab/Runbooks.md) are ready. |
| `qc5`: is a limit of 128 VM restarts for each volume acceptable? Suggested: yes for test volumes. | The flag stays off. |
| `cl5`: does he accept the six named losses of the repair tool? | Disposable data only. |

## 1. The distributed core: M1 and what it opens

### 9d5: Client reads and writes through the distributed core in the real daemon (M1, then the rest)

[notes](docs/todo-notes/9d5.md)

- State: Started, large parts on `main`, off by default. Three daemons pass a restart, a rejoin with data and reads and writes in tests with real connections. With `all_origin_nfs_lab` three normal programs on one Linux machine serve the M1 test client in both directions, also after B stopped; three FreeBSD VMs do the same, so [the M1 plan](docs/design/Core-client-io.md#m1-for-one-disposable-volume) is done.
  A stock Linux kernel mounts the volume in VMs, and node C comes back with its data after a power cut under load, again and again, and ends the change that it had open, at whatever step ([Lab mount](docs/design/Lab-mount.md)). With retirement beside the mount the volume goes on after 63 or 255 changes, [for some thousands](docs/design/Lab-mount.md#a-volume-that-goes-on), also [with that return](docs/design/Lab-mount.md#on-a-volume-that-goes-on).
- Next: a return of A or B, which needs `ad5`. From the audit (D1): A takes no write of its own clients, by choice. With `all_origin_nfs_lab_partner` (off) B has a mount too, and clients at A and B [go on without C](docs/design/Lab-mount-without-C.md); if C dies within a write, they wait for a new partner set. Two guests [mount the volume](docs/design/Lab-mount.md#two-guests), each from its own address.

### hb5: Resync: a node that fell behind starts from a snapshot and catches up

[notes](docs/todo-notes/hb5.md)

- State: Started, off by default. An operator can have a lagging replica [fetch A's checkpoint](docs/spec/Checkpoints.md#ask-a-replica-to-resync) (`all_origin_replica_resync`), also while clients write through the lab mount. The replica's daemon builds its view from that checkpoint, goes on to A's newest change and gives the digest (`all_origin_replica_inspect`), the same as A's; shown with three real daemons. The digests can also be compared behind a takeover, a cold start and the return of a node, and the lab mount goes on after a restart of C or of all nodes, by `takeover-start`.
- Next: A resync beside a takeover (`all_origin_takeover`) stays refused; it is needed with the first trim. Beside a node C that comes back (`all_origin_nfs_lab_restart`) a resync is refused, since only A keeps C's data there. A resync cures lag, not a copy that stopped on a disk error. Before the first trim: see the notes; their last entries list what is open.

### ad5: Takeover: another node takes over when the owner fails

[notes](docs/todo-notes/ad5.md) · needs `9d5`

- State: Built and reviewed, off by default: with `all_origin_takeover_fence_dir` and `all_origin_takeover_guest_launch` one `takeover-start` at C, and an approval for each stop, goes from a dead A to B and C serving the successor (T3 to T13, T18, T19). Shown with three real daemons, a real etcd and the broker's state machine over a host that only pretends to run guests. Without the two keys it stays `TAKEOVER_NOT_BUILT`.
- Also: A comes back and keeps copies, and a second takeover follows (T14, 2026-12-30). A takeover, the return of A and a second takeover ran to their ends in three FreeBSD VMs with a real broker (`tools/cloud/takeover.sh`). A mounted volume goes on over a takeover with `all_origin_nfs_lab_takeover` (off by default; also with a Linux client in VMs).
- Also: a cold start (T15, 2026-12-30): after a power cut of all three nodes, or of the whole host, one `takeover-start --cold` at C brings the volume back with every confirmed write; both ran in three FreeBSD VMs. A write that was cut in the middle does not stop it, nor does the end of a node just as the new authority begins (`I4` to the first write; C cut there in VMs, 2026-12-31).
- Next: T16, by [runbook 06](docs/lab/Runbooks/06-takeover.md), which names what is missing for it. [What is open before a real use](docs/todo-notes/ad5.md#open-on-2026-12-30). Fail closed without proof of a fence.

### r15: Transactions, permissions, locks and handles in the file service

[notes](docs/todo-notes/r15.md)

- State: Slices up to 5d (the handoff after a run, `ExportTransfer`) on `main`, the mixed capture of a chain with A's own work, the proof of a checkpoint of any authority (handoffs in a row), the proof with the captured view of any authority, a recovery that starts at a proven checkpoint (5e, [part 11](docs/spec/Transactions/11-start-at-a-checkpoint.md)), and the durable store for what a recovery must keep (`keepstore`); no caller. The conditions K1, S1, U1, R1 to R3 and W1 of the key (part 6, item 8) are met.
  A recovery proves a 3.5 checkpoint that A made while it went on, also with A's own view (5f, `CheckpointInside`, off, no caller). The history up to a slot of an A that still runs is read without a seal (6a, `RecoverPrefix`, off, no caller), and a recovery can begin there and read only what lies behind it (6b, version 3 of the start with its images, and one behind the other in the same authority, off, no caller). What a takeover began from is one record that A keeps on B's disk and its own before it serves (6b2, `keepstore.Takeovers`, off; the way to a third node waits for `9d5` and `ad5`). A start keeps its table of operations outside its frame, up to 2^20 of them (6c, off). A node makes such a start from its own frames, finds the same one as every other node, and keeps it with its images (6d, `startproof`, `normalnode.startProver`, `keepstore.Starts`). The catch-up joins the nodes: A makes one start at a time, each node proves it from its own disk, and that all agree is durable.
- Next: The steps of [part 12](docs/spec/Transactions/12-a-checkpoint-while-a-runs.md), the trim below a start on which all nodes agree (6e), are built, off: a recovery begins at such a start (item 16), and each node trims its journals and copies below it (item 17). Old starts, records of takeovers and journals of an authority that is over go too ([part 13](docs/spec/Transactions/13-what-goes-behind-a-start.md)). A's view gives up what lies below an agreed start, so it no longer fills for good ([part 15](docs/spec/Transactions/15-memory-below-a-start.md), off), and so do the phase frames in the memory of A and B. A node with a new disk or store takes a start and the evidence of the takeover from another one ([part 14](docs/spec/Transactions/14-a-start-for-another-node.md), off, no command yet). A handoff behind a start stays refused until `lz3` needs it. In a daemon both survivors run a recovery (`ad5`), and a takeover with transactions, and the way of its evidence to a third node, are built, off ([part 16](docs/spec/Transactions/16-the-takeover-of-a-daemon.md)): a B that lives writes what it kept in memory into its journal before its report (7a, off), and both nodes of the pair make the evidence without the disk of A (7b, first half, off) and choose, write and check by it what the successor begins with (7c, off), serve behind the takeover, and the plan refuses only what no successor could be made of (7d, off), and `takeover-base` brings the third node what it needs (7e, off); all of it works behind a trim too, from the later agreed start of the two nodes (7b, second half, off). The key `all_origin_transactions` ([part 17](docs/spec/Transactions/17-the-key.md)) turns this on, off by default: three real daemons decide transactions between the writes of two nodes and go on over agreed starts. `all_origin_takeover` goes with it: three real daemons and etcd take over, twice, and the lost node comes back between. While a third node is away, also behind a takeover, writing goes on up to a bound, by starts that A and B alone keep ([part 18](docs/spec/Transactions/18-one-node-away.md)); also if it was cut off right behind a write of its own; but if A waits for its word at that moment, all writing waits until that node is back or a takeover (its item 8). A volume also comes back once B's daemon was started again, or behind a power cut of all nodes: `takeover-journals` at the lost node writes the file that B needs ([part 19](docs/spec/Transactions/19-the-disk-of-the-lost-node.md)). The daemons trim their journals below the agreed starts ([part 20](docs/spec/Transactions/20-the-trim-in-a-daemon.md)), so a volume that took more than 256 MiB can still be taken over. A person at A asks with the command `homelabfs transaction` ([part 21](docs/spec/Transactions/21-the-command.md)), and NFS clients can mount such a volume at A and at C (part 17, item 9); the mount at C goes on over a takeover with `all_origin_nfs_lab_takeover` (part 16, item 11). If B is lost for good, C becomes the partner of the A that runs ([Takeover part 23](docs/spec/Takeover/23-a-new-partner.md#with-transactions)). Next: nothing within one volume. To ask from another node waits for `8w3`: within one volume a rename of a client is one write already, and NFS has no call for more.
- Removed and replaced files give their room back with `all_origin_nameless_end` beside the key, for a new volume ([part 22](docs/spec/Transactions/22-removed-files.md), 2027-01-01, off by default). Without it a lab volume of 64 KiB is full for good after about 45 of them.
- Known limit: a volume takes 32,768 changes in its whole life, about 10,900 saves. With both keys above it is 32,768 until the next restart or takeover, and then as many again. What is left to lift it is step 4 of [part 23](docs/spec/Transactions/23-no-end-of-the-ledger.md).

### 9b5: Snapshot barrier in the daemon

[notes](docs/todo-notes/9b5.md)

- State: Started. Coordinated captures and the refusal while held are tested. The storage acknowledges by itself: `homelabfs snapshot hold` ([the hold tool](docs/spec/Backup-policy/05-hold-tool.md)), tested with three daemons on real ZFS in one emulated VM.
- Done too: `all_origin_snapshot_checkpoints` (off by default) starts the checkpoint producer in `replication-serve` ([the key](docs/spec/Checkpoints-W3-producer.md#the-key)). With `all_origin_client_io` too, a client's write waits up to 3 s while a snapshot is taken ([how](docs/spec/Checkpoints-W3-producer.md#beside-clients)). The kernel mount (`all_origin_nfs_lab_mount`) runs beside it: changes come again after the release, and reads can wait behind them.
- Next: A restart with data, which waits for `9d5`.

### 8r3: Journal retention that respects every replica, and resync of lagging ones

[notes](docs/todo-notes/8r3.md) · needs `hb5`

- State: Its parts are the tasks `hb5` and `rc5`.
- Next: Close it when `hb5` is done; check its goal in the notes first.

### mb5: Launch guard: a VM starts only where its volume is allowed

[notes](docs/todo-notes/mb5.md)

- State: G1 and G2 merged; the guard is off. The variant `mb5-5c-on` is parked for good (needs a second disk, which f3 does not get).
- Next: A real host with two storage devices, which Paul names. `broker-run`, which stops a guest for an approval, `grant`, which lets it start again for another one, and what tells each guest its launch at boot are built (2026-12-31), off by default, tried in VMs only. `store-check` now sees whether the two pools are on two disks. Not on f3. Nothing is left for VMs.

### 205: Native suite: failures, recovery and durability with three real nodes

**lab** · [notes](docs/todo-notes/205.md) · needs `9d5`, `ad5`, `hb5`

- State: Driver and judge done ([run sheet](docs/lab/Native-suite.md)); its 8 parts held on three FreeBSD VMs. With writing clients, a takeover and a resync, seventeen rows have tests that run in VMs (`tools/cloud/rows.sh`): all of R, F and D04 and D05 but F01's own (`tools/cloud/takeover.sh`), each within the limits that the run sheet names.
- Next: Of F05 a fourth node is left (`nr3`); a dead one comes back on a new disk (row `NewDisk`). The last step is the lab, by [runbook 02](docs/lab/Runbooks/02-three-nodes.md). Before it, `repl_done` in `tools/lab/nfs7-window.sh` needs a reviewed change or f2's zrepl job a target, else no driver passes `facts`.

## 2. One server: features that are built and wait for their last proof

### 7m5: Before `remove_old_workspaces` may be set

**lab** · [notes](docs/todo-notes/7m5.md)

- State: Pair run r4 passed and is reviewed; the clock check of the judge and the warnings are merged. The power cuts on ZFS (D2 of `6m5`) passed in VMs on 2026-12-29.
- Next: E6 on a real host (time on its disk, on a pool that others use, under a snapshot job), by [runbook 04, A](docs/lab/Runbooks/04-one-server.md). Small, later: bind the admin socket before a start makes its workspace, so that a full `control_dir` cannot stop the removal half way. A change of start or removal makes r4 void. A mount test failed once on a busy lock (`gl5_review_2_test.go:118`); if it returns, capture who holds the lock.

### 8m5: Before `nfs_restart_after_kill` may be set

**lab** · [notes](docs/todo-notes/8m5.md)

- State: The "File exists" fault after a kill is fixed on `main`. [Kill test K2 passed](docs/lab/results/20261229-restart-pair-k2/README.md) on emulated VMs: 257 kills, 20 and more inside each kind of call.
- K3 is measured too: [a start with the longest history](docs/spec/Durability/06-old-workspaces.md#how-long-a-start-takes) takes 6 to 16 s on Linux, of the 120 s.
- K1 passed in VMs with k3s: [a pod with a liveness probe](docs/lab/results/20261229-csi-probe/about.txt) through a short and a long gap.
- Next, by [runbook 04, B](docs/lab/Runbooks/04-one-server.md): K5, the real host, with its own `start_ms`, and there `kernel.hung_task_panic` of the real node (K4), and some K2 runs with the build that gets the key.

### rc5: Trim: give back the space of the journal

**lab** · [notes](docs/todo-notes/rc5.md)

- State: Conditions 1 and 2 of five are met, and D3 of `6m5` (cuts in the first starts with trim) in a VM on 2026-12-27; the key stays off.
- Next: Nothing left in the cloud but the twelve cuts again for the build that gets the key. On f3, by [runbook 04, C](docs/lab/Runbooks/04-one-server.md): read the twelve kept logs of run r6, check disk and flush; last a canary with trim.

### cl5: Repair tool `journal-repair-tail`

[notes](docs/todo-notes/cl5.md)

- State: Slices A and B on `main`. Tried on FreeBSD's ZFS in VMs, with power cuts ([results](docs/spec/Checkpoints-W3-noted-disks.md#on-freebsds-zfs)). For disposable data only until Paul accepts its six named losses in writing.
- Next: Paul's answer. Without it nothing is left to do here.

### qc5: Release for guest VMs (`guestVMReleased`)

**lab** · [notes](docs/todo-notes/qc5.md)

- State: Ten of twelve conditions met. One lab tool test failed once and never again.
- Next: Condition 11 is a question for Paul (below); 12 is the review of the change that sets the flag.

### cw3: Adapter for the live smoke test

[notes](docs/todo-notes/cw3.md)

- State: Every step of a smoke run can pass on a [volume of three nodes](docs/Live-smoke-tests.md#a-volume-on-three-nodes), off by default, up to its removal from all three. In VMs a whole run passes with the real runner; only its Stage 1 is made up.
- Next: Nothing without a real host. [What a real run needs](docs/Live-smoke-tests.md#what-a-real-run-needs): a passed Stage 1, an etcd, and Paul's word on which hosts.

### tr3: FreeBSD package with rc script and boot order

[notes](docs/todo-notes/tr3.md) · needs `aw3`

- State: Done in VMs: install, start, stop, upgrade, reboot, power cut and removal pass (`tools/cloud/package-vm.sh`).
- Next: Publishing it is Paul's step. A host needs its own boot check first.

### ya5: CSI acceptance K01 to K05 with disposable volumes

**lab** · [notes](docs/todo-notes/ya5.md)

- State: Plan written, all 19 cases passed in four VMs with k3s ([17](docs/lab/results/20261229-csi-vms/about.txt), [2](docs/lab/results/20261229-csi-probe/about.txt)). Those runs do not show SELinux (G7).
- Next: The lab step, by [runbook 03](docs/lab/Runbooks/03-csi.md): two hosts and two isolated worker VMs.

## 3. Later phases, each waits for the core

### m15: Rolling upgrade: version negotiation and refusal of unknown formats

**lab** · [notes](docs/todo-notes/m15.md) · needs `205`

- State: **Three nodes get a new build one after the other, with one pause for the clients** ([Upgrade](docs/Upgrade.md), `TestLabUpgradeThreeVMs`, 2027-01-01): B without any, C and A by one takeover. With transactions it is one pause for all three. Behind the takeover the way back to the older build is the same again, with one more pause, if that build reads all. The three are never all down. `--version-gate` works on such a volume too. Later formats and another volume are refused by name and left as they are (`tools/cloud/mixed-versions.sh`).
- Next: The lab (M03), behind T16 of `ad5`. Not possible today: an upgrade without any pause, as a C that started again gets its right only by a takeover.

### n15: Move a volume's replica to another node: wiring

**lab** · [notes](docs/todo-notes/n15.md) · needs `205`

- State: **If B is lost, C becomes the partner of the A that runs** (`takeover-start --owner-stays`, [Takeover part 23](docs/spec/Takeover/23-a-new-partner.md), off by default, 2026-12-31; with transactions on the volume too since 2027-01-01), by the steps of a takeover and with its pause. That is all that three nodes need. A move to a fourth node is not wired: A can stop its new grants and answer `I6` (`Replication.Quiesce`), and nobody asks it. The conditions are in the last table of [Takeover part 17](docs/spec/Takeover/17-moving-a-replica.md#conditions-for-n15); N1, N2, N7 and N8 are kept, the last three in the library.
- Next: A fourth node, in the [slices of its design page](docs/design/Fourth-node.md), with `nr3`: slices 1 to 3b are built (`authority-first --d`, a write of D waits for the disk of B or C, a takeover of four nodes; 2027-01-01), next is slice 3c: D serves clients again behind a takeover. Behind them N3 to N6 and N9, and the [places that know three nodes only](docs/spec/Takeover/17-moving-a-replica.md#where-the-code-knows-three-nodes-only). Judged 2027-01-01: weeks of work, not before 2027-01-05. A dead node does not need it.

### nr3: Admit a new node and change a replica set

[notes](docs/todo-notes/nr3.md) · needs `n15`

- State: Specified and modelled ([part 3](docs/spec/Takeover/03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3), and [part 17](docs/spec/Takeover/17-moving-a-replica.md) beside the rules of a takeover). An unwired controller and its simulations exist (`internal/recovery/placement`); no daemon calls them. **A dead disk is replaced without them** (2027-01-01, off by default): the node keeps its ID and comes back on a new, empty disk, by `takeover-base --new-disk` or `disk-fill --new-disk` ([part 24](docs/spec/Takeover/24-a-new-disk.md)).
- Next: A fourth node with an ID of its own, by the [slices](docs/design/Fourth-node.md) (1 to 3b are built), with `n15`; conditions N1 to N9 of part 17. Smaller, of part 24: the third node on a volume with transactions, and a new guest or host, which needs a new store of the broker. N2, N7 and N8 are kept in the unwired code since 2026-12-27; the table there says what the wiring still owes them.

### o15: Security: event log, recovery level for admins, tests SEC01, 03, 09, 10

[notes](docs/todo-notes/o15.md)

- State: Built 2026-12-29, off by default: `all_origin_security_log` ([events](docs/Security.md#security-events-em22)), `all_origin_admin_recovery_dir` with `homelabfs recovery` ([entrance](docs/Security.md#the-recovery-administrators-entrance)), and the [security suite](docs/lab/Security-suite.md) on three VMs with a real WireGuard mesh.
- Next: The real mesh of f3s, with its filter rules, by [runbook 05](docs/lab/Runbooks/05-mesh.md). **Found 2026-12-31:** on a host whose rules keep state the `block` rules alone stop nothing; the runbook has the lines that do. The security suite has no part for it yet.

### pr3: Harden replication and admin access, SEC01 to SEC10

[notes](docs/todo-notes/pr3.md) · needs `o15`

- State: Each row compared with its tests on 2026-12-29, what was missing for the wired daemon added ([map](docs/Security.md#sec-coverage-map-em22)). `all_origin_replication_interface` ties replication to the [WireGuard interface](docs/Security.md#the-interface-of-the-replication), off by default.
- Next: What is open waits for others: a removal without a restart for `nr3`, SEC05 in a daemon for `lr3`, `mr3` and `e65` (a [later version](#6-a-later-version), so it stays open in this one), the real hosts for a lab step.

### u15: Transaction tests on real FUSE with several mounts

**lab** · [notes](docs/todo-notes/u15.md) · needs `r15`

- State: Done in VMs, over real NFS mounts instead of FUSE, since the guest path is NFS: 19 of 27 cases pass and 8 are skipped with a reason, the 4 cases between two file systems pass
  Also the ordinary `rename` and `link` between two mounts, which answer `EXDEV`.
- Next: Nothing in VMs. On real hosts by [runbook 02, stage 3](docs/lab/Runbooks/02-three-nodes.md#stage-3-what-has-no-lab-driver). Two volumes wait for `8w3`.

### or3: Snapshot from outside: barrier, checked restore, rollback

[notes](docs/todo-notes/or3.md) · needs `8r3`

- State: The barrier is built (`9b5`, `cb5`), and the check of a set (nothing calls it). The rollback is built and reviewed, off by default (R1 to R6 of [the design](docs/design/Rollback-in-the-daemon.md)): with `all_origin_restored` three new daemons begin with the files of a set, by `rollback-check`, `-state`, `-plan`, `-approve`, `-run`, `-shut`, `-retire` and `-install`. Shown in three VMs with real ZFS and a Linux client, also behind an older etcd ([seen](docs/design/Rollback-in-the-daemon.md#seen-in-vms)).
- Also: `snapshot pack`, `seal` and `key` [make a set to keep](docs/spec/Backup-policy/06-pack-and-seal.md) out of a held one, and the rollback takes it.
- Next: Nothing that is ready. A set with transactions is refused. `8r3` is only a check. Small, and with a review of its own: a rollback when the disk of the partner is gone and no takeover is possible (`nr3`, last note), and `rollback-state` at a node with a new disk, which can refuse for the name in an old promise ([part 24](docs/spec/Takeover/24-a-new-disk.md#what-it-does-not-cover)).

### nv3: Snapshot, restore and recovery bundle for the canary

[notes](docs/todo-notes/nv3.md) · needs `or3`, `tr3`

- State: Built, off the daemon: a kept set gets a signed [recovery bundle](docs/spec/Backup-policy/07-recovery-bundle.md), its files come out of it without a host, a daemon or etcd, and the daemon forgets it by a written request. Shown in five VMs: three nodes and a Linux client, then all of them off, and a FreeBSD VM that never knew the volume had every file back with contents, owners, modes and times (`TestLabRecoveryBundleVMs`).
- Next: Nothing in VMs. On real hosts by [runbook 07](docs/lab/Runbooks/07-backup-and-restore.md), which needs three nodes and a store apart from them.

### lv3: Fencing, for test targets only

[notes](docs/todo-notes/lv3.md) · needs `mb5`

- State: Built by `mb5` and `ad5`, off by default: exact test guests, a signed proof before anything opens, no return without a grant; tried in VMs only.
- Next: Nothing in VMs. A real host with two storage devices, as for `mb5`, by [runbook 06](docs/lab/Runbooks/06-takeover.md). It no longer holds `mv3` or `ov3`.

### mv3: Power-off and start of the cluster in order, and one node away

[notes](docs/todo-notes/mv3.md) · needs `lv3`, `tr3`

- State: The harness is built and tried in three VMs: `hfs-lab power-off` and `power-on` for the whole cluster ([page](docs/Power-cycle-harness.md)), and since 2027-01-01 `node-down` and `node-up` for one node while the others serve ([page](docs/One-node-away.md)), each also with several volumes on the same guests. It stops and starts nothing without a manifest.
- Next: The runs on real hosts ([runbook 08](docs/lab/Runbooks/08-power-off-and-on.md), then [10](docs/lab/Runbooks/10-one-node-away.md)). Nothing is left in VMs.

## 4. Runs in Paul's lab

### br3: Replication with fixed owners

**lab** · [notes](docs/todo-notes/br3.md)

- State: Each case has a test that passed in VMs ([run sheet](docs/lab/Native-suite.md#8-rows-in-vms)): owners on three nodes, stops, cut links, a full, broken or slow disk, a damaged journal, and file operations through the mounts.
- Next: The lab, by [runbook 02](docs/lab/Runbooks/02-three-nodes.md), whose window driver has no clients and no disk faults yet.

### jr3: Protocol and recovery suites

**lab** · [notes](docs/todo-notes/jr3.md) · needs `205`, `br3`

- State: Each row of R and F has a test in VMs ([run sheet](docs/lab/Native-suite.md#8-rows-in-vms)), and `tools/cloud/takeover_times.py` gives the time of each part. They ran one by one, on several commits. Clients at B and C, and mounts at all three nodes, change the same names, and `sim.CheckConcurrentHistory` judges each history of all of them (audit, D5).
- Next: All of them on one commit (`tools/cloud/rows.sh` and `takeover.sh`), and the times from that. Then the lab, by [runbook 02](docs/lab/Runbooks/02-three-nodes.md).

### aw3: Transactions

**lab** · [notes](docs/todo-notes/aw3.md) · needs `jr3`

- State: The suite of `u15` beside two mounts, and a takeover in the middle of a transaction (`TestLabTakeoverTransactionsCutThreeVMs`), passed in VMs.
- Next: Once more in the run of `jr3`, then the lab. It also needed `9w3`, now in a [later version](#6-a-later-version): this covers transactions within one volume only.

### cb5: Snapshot barrier S01 and S02

**lab** · [notes](docs/todo-notes/cb5.md)

- State: Started. Steps 1 to 3, 5 and 7 of S01 and all of S02 pass in VMs with real ZFS, the first three with a real Linux client ([result](docs/lab/results/20261229-snapshot-s01-vm/README.md)), the end of a set after a crash of A by a [takeover beside the barrier](docs/spec/Checkpoints-W3-producer.md#a-set-beside-clients) ([notes](docs/todo-notes/cb5.md)).
- Also: step 4, a C with an older disk. A takeover refuses it before anything is stopped, and [`disk-fill`](docs/design/Fill-an-older-disk.md) brings it to where C was ([review](docs/reviews/REVIEW-cb5-disk-fill.md)), in VMs with `zfs rollback` too.
- Also: step 6, the refusals, and a partner or a sequencer on an older disk, which [comes back without a fill](docs/design/Fill-an-older-disk.md#the-disk-of-the-partner-or-of-the-sequencer) behind a takeover without it.
- Next: Nothing for S01 and S02. Open: a partner that started on an older disk, with a sequencer that ended since.

### sr3: Emergency, membership, snapshot, security and operations

**lab** · [notes](docs/todo-notes/sr3.md) · needs `jr3`, `nr3`, `or3`, `pr3`

- State: Not started.
- Next: After the tasks it needs. It also needed `lz3` and `mr3`, now in a [later version](#6-a-later-version): the emergency cases (E01 to E04, that part of M02, SEC05) and moving the preferred owner stay "not run".

### zk5: First canary on f3 with Rocky, 24 hours, synthetic data

**lab** · [notes](docs/todo-notes/zk5.md)

- State: All code done; the one-hour rehearsal passed on an older commit.
- Next: At the very end, when all code is complete: final commit, full suite, one-hour rehearsal again ([the order](docs/lab/Runbooks/04-one-server.md#e-zk5-the-order-of-the-24-hour-canary)). Only Paul starts the 24 hours.

### pv3: Later canary with fencing, power, restore and takeover

**lab** · [notes](docs/todo-notes/pv3.md) · needs `sr3`, `zk5`

- State: Not started. Its tool is there, `hfs-lab canary-*` (`ov3`, done), and [runbook 09](docs/lab/Runbooks/09-canary-exercises.md).
- Next: Last of all runs. It also needed `lz3`, now in a [later version](#6-a-later-version): this canary keeps its preferred owner.

## 5. Closing

### mz3: Check that every finding of the audit of 30 October is repaired

[notes](docs/todo-notes/mz3.md) · needs `lz3`, which is in a [later version](#6-a-later-version)

- State: [First pass](docs/reviews/REVIEW-mz3-first-pass.md) on `7cfdb707b` (2027-01-01): B1 to B5 repaired; D2, D5 and D6 closed within named limits; D1, D3 and D4 in part; D7 open.
- Next: It cannot close in this version: D7 waits for `lz3`, parts of D3 (emergency mode) and D4 (`8w3`) are in the later one too. At the end look again at what [the pass lists](docs/reviews/REVIEW-mz3-first-pass.md#what-to-look-at-again), on the final code.

### nz3: Set the audit marker after `mz3`

[notes](docs/todo-notes/nz3.md) · needs `mz3`

- State: Not started.
- Next: Waits with `mz3` for the later version. Start tag `audit/2026-10-30`; ask Paul before the tag is pushed.

### u35: Reminder for Paul: undo the temporary hold of package updates

**lab** · [notes](docs/todo-notes/u35.md)

- State: Waits for the end of the project.
- Next: Only Paul can do it, in his own configuration repository; the reminder also stays in his task list.

## 6. A later version

Paul, 2026-12-31: transactions across volumes, moving a volume's preferred owner and the emergency
mode wait for a later version. The time until then goes to the failure tests. Do not start these
before this version is done. What is merged of them stays as it is, off by default.

### 8w3: Transactions across volumes

[notes](docs/todo-notes/8w3.md) · needs `r15`

- State: Not started.
- Next: After `r15`.

### 9w3: Suite for transactions and aliases over several mounts

[notes](docs/todo-notes/9w3.md) · needs `8w3`, `u15`

- State: Not started.
- Next: After `8w3` and `u15`.

### lz3: Move a volume's preferred owner to the node that uses it most

[notes](docs/todo-notes/lz3.md) · needs `205`

- State: Not started. Five facts it needs have no source yet (branch `gap-qr3-lz3`).
- Next: After `205`.

### rw3: Emergency mode: record formats

[notes](docs/todo-notes/rw3.md)

- State: The parts EM01 to EM06 are done.
- Next: Reader and upgrade gates on top of `m15`.

### lr3: Emergency mode: switch it on when most nodes are gone

[notes](docs/todo-notes/lr3.md) · needs `rw3`

- State: Not started as a command.
- Next: After `rw3`. Never without proof of a fence, never by itself.

### mr3: Emergency mode: let nodes back in and leave it

[notes](docs/todo-notes/mr3.md) · needs `lr3`

- State: Not started.
- Next: After `lr3`.

### e65: Emergency mode: local writes, boot gate and controllers in the daemon

[notes](docs/todo-notes/e65.md) · needs `205`

- State: C1 to C5 merged, off by default.
- Next: C6 to C9 after `205`.

## Done

766 tasks were finished before 2026-12-27; the Git history and `docs/` have their results.

- `6m5` (2026-12-29): a start of 3,500 files takes 3.8 s instead of 16.5 s, and [real power cuts](docs/lab/Power-cut-starts.md#6-result) on ZFS at a start, a stop and a removal lost nothing.
- `zb5` (2026-12-29): readers on two workers at once, several volumes and certificates, tried with a real Kubernetes in VMs ([results](docs/lab/results/20261229-csi-vms/about.txt)); subtree views stay unbuilt.
- `rr3` (2027-01-01): every format and protocol has a version and a rule for what a reader does with another one ([Versioning](docs/spec/Versioning.md)); mixed builds run in one cluster, and a later or foreign state is refused and left as it is. The upgrade itself is `m15`.
- `ov3` (2027-01-01): deployment, restore, a cut-off owner with takeover, and removal of a disposable volume by plans that a person approves: `hfs-lab canary-*`, off by default ([its page](docs/Canary-exercises.md)). All passed in VMs, with the power-off too (`tools/cloud/canary.sh`, 28 and 23 min). The run on real hosts is `pv3`.

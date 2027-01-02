# Runbook 06: a takeover on the lab (T16)

> **What:** the last step of `ad5` (T16): the guest of A dies or is cut off on a real host, a person approves, and B and C go on; the rows F01, F02, F04, R01 and R09, and a part of F05, of the [test matrix](../../Integration-tests.md).
> **When:** not yet: some things are missing. What to do today is section 1; the rest is the frame for the sheet that has to be written then; for an agent that has only this repository.
> **Sections:** State: blocked; 1, what can be done today; 2, the order from nothing to a first takeover; 3, one takeover; 4, the rows; 5, a new partner beside an A that runs; 6, a node on a new disk; Limits and stop rules; The way back; Evidence and report.
> This summary is not normative; the text below decides, and for the protocol the [specs](../../spec/Takeover/19-the-successor.md) decide.

Read [01, before every run](01-before-every-run.md) first. It is not repeated here.

## State: blocked

Every row below has passed or is covered in VMs (`tools/cloud/takeover.sh`, `tools/cloud/rows.sh`). There a test program plays the host that stops guests. **On a real host a takeover cannot finish today**, and no trick makes it: without the signed word of the fence broker the attempt waits, with the volume closed.

| Missing | Why it is needed | What removes it |
|---|---|---|
| **A host with two storage devices** | The broker keeps its store and a copy on two pools. f3 has one device and gets no second one (Paul, 2026-12-25). A second pool on a partition or in a file does [not count](../Fence-store.md#f3-has-one-device), and `da0` of f3, the stick with keys, is never one | Paul names another host |
| **A network from the guests to an etcd outside of their host** | An etcd on the host whose guest is stopped is no witness. The lab's switch `hfslab` has no uplink and no NAT, and the guests have no default route | A reviewed change of the lab's network. No route or NAT by hand for a run |

The commands that run the broker and let a stopped guest start again, and what [gives each guest its launch file at each boot](../../spec/Takeover/11-broker-process.md#how-a-guest-learns-its-launch), are built since 2026-12-31: [`broker-run`](../../spec/Takeover/11-broker-process.md#broker-run-as-built) and [`grant`](../../spec/Takeover/11-broker-process.md#grant-as-built), tried in VMs only. A person carries `ask/` and `answer/`, [as it says there](../../spec/Takeover/11-broker-process.md#broker-run-as-built).

**So an agent that comes here first checks this table.** If one line still holds, do section 1, write down which line, and stop.

## 1. What can be done today

On a machine with KVM, not on a lab host: `tools/cloud/takeover.sh`, as in [runbook 02, stage 1](02-three-nodes.md#stage-1-the-suites-with-kvm). It gives real times, which section 3 needs: how long the pair is stopped, how long each step takes.
Without KVM one takeover takes about 20 minutes. Write the times with KVM to `docs/todo-notes/ad5.md`, also of one run with `HFS_TAKEOVER_WRITES=600`: a takeover takes longer with more writes, and `tools/cloud/takeover_times.py LOG` says where.

## 2. The order from nothing to a first takeover

Each line is a sheet of its own with a second reader. Do not begin one before the one above has passed.

1. **The host's own proof that it can stop a guest**: the [fence exercise](../Fence-exercise-sheet.md) (`7b5`) on this host. Its helper has to be removed afterwards.
2. **The store, its copy, the key and the launch guard**: [one window for all of it](../Fence-store.md#one-window-for-all-of-it), steps 1 to 12. From then on a guest starts only through the guard. `store-check` says `ok` on every line.
   The pages name f3. For another host the tools and the enrolment need a reviewed change first.
3. **etcd with roles**, reachable from all three guests, on a machine that is **not** the host whose guest will be stopped, with access control on: [the first authority in etcd](../../spec/Static-cluster.md#the-first-authority-in-etcd). The daemon, the controller and the operator have different users and certificates.
4. **The guests**: 2 GiB of memory each, a pool each with 145 MiB free or more at B and C behind everything that they hold; that is for a small volume, and [up to 401 MiB](../../spec/Takeover/21-a-node-that-comes-back.md#the-free-space) at the limits. All three clocks right.
5. **What the host hands into each guest**, before the first start of its daemon:
   - `FENCE/allowlist`, for the daemon's user alone (0700, the file 0600), the exact bytes of the broker's allowlist. `FENCE` lies outside of `control_dir`. The daemon makes `ask`, `answer` and `approval` itself.
   - the launch file comes by itself, root's and readable for all: the [package](../../Packaging-and-rollout.md#boot-order-and-refusal) is installed in each guest, for its service `homelabfs_launch`, with `sysrc homelabfs_launch_enable=YES`, `all_origin_takeover_guest_launch` is `/var/db/homelabfs-guest/launch`, and the guest is started by `hfs-fence launch`, never otherwise.
     **Nobody has seen this on a real bhyve yet. So look first, in each guest behind its first start by the guard:** `service homelabfs_launch onestart`, then `cat /var/db/homelabfs-guest/launch`. It must have the `launch` and `incarnation` that `hfs-fence launch` printed.
     *The host handed in no launch*: stop here, start no daemon, and note what it says and what `dd if=/dev/mem bs=4096 skip=241 count=2 | strings` shows (`kenv` has nothing of it in such a guest, also if all is well). Do not write the file by hand for a run that is to count.
6. **The configuration, the same keys on all three, from the first start on.** They cannot be added later:

   ```
   all_origin, all_origin_authority (an absolute path), all_origin_cluster, all_origin_port,
   all_origin_etcd_endpoints, _ca, _cert, _key (the daemon's own etcd user, never the controller's),
   all_origin_client_io, all_origin_checkpoints, all_origin_retirement, all_origin_readiness, all_origin_admin,
   all_origin_retention, all_origin_promises (with all_origin_promise_generation), all_origin_etcd_gate,
   all_origin_takeover (with all_origin_takeover_etcd_cert and _key),
   all_origin_takeover_fence_dir and all_origin_takeover_guest_launch
   ```

   With clients over NFS also `all_origin_nfs_lab_takeover`: [how](../../design/Lab-mount.md#over-a-takeover).
7. **The first start** in the order of [Static cluster](../../spec/Static-cluster.md#daemons-that-can-be-taken-over): `node-init`, the registry, three daemons with `--ordered-formation-dir`, `authority-first-identity --ordered` on each, `authority-first --ordered --from-identities` on one, then **`authority-register` once, before** `authority-install` on each. The other way round the formation never begins.
   `authority-first-identity` and `authority-first` need `--disposable-validation`; the others do not know it. The formation directory is empty, 0700, and has the same new UUID as its name on all three. **Then carry the files between the nodes:** each node's
   `NODE.attestation.json`, and after that each node's `NODE.receipt.json`, unchanged into the directory of the other two, 0600, written under another name and then renamed
   ([ordered first launch](../../spec/Replication-protocol-W1-config.md#ordered-first-launch)). Without them it never ends. `status` says when it has formed.
8. **`takeover-floors --config FILE --volume UUID --new-guests`, once on each node, while all three run.** Forgotten, no takeover is possible.
   If the disk of one node is gone for good, `--node-gone NODE` settles it from the third one: [what that means](../../spec/Takeover/21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker). `--new-guests` only for a new cluster: it is a person's word that no broker ever stopped these guests.
9. **`takeover-plan` on B and on C**, exit code 0 and no block. Give it with the three names: `--volume`, `--lost-node` (A's node), `--authority` (they stand under `found` if you leave them out). Under `not_known` is what it cannot see; it is never to be taken for fine. It does not see either whether the allowlist is the broker's: give `sha256 -q FENCE/allowlist` on each node, and the same for `STORE/allowlist.bin` of the broker. All must be equal. A node with another file learns it at step `C3` only, and then the volume is closed.
10. **The inventory, while all runs:** `homelabfs fence-statement` in each guest, the statements to the host at once, and there `hfs-fence inventory`, first as a trial and later with the run of the plan:
   [the steps](../../spec/Takeover/11-broker-process.md#who-writes-the-inventory). Again for each guest that started again, and behind each change of a configuration. Without it the broker stops nothing, and with A lost it is too late.
11. **The enrolment, while all runs,** by `hfs-fence preflight`: it says which process of the host is which launch. Again after each start of a guest. Bring it to the host, for root alone.
12. **On the host, three folders for root alone** (0700), outside of the store and with no guest's name in their path: one for the asks and answers (`CALLS`), one for the approvals, one for the plans and inventories. Then one run of `broker-run` with nothing asked, over the trial inventory of step 10 and a plan from it by `hfs-fence plan` with an attempt that nobody has, both thrown away afterwards:
    it must say *nothing is open, and nothing is asked*.

## 3. One takeover

Clients write at B and C all the time, each with a list of what was confirmed. A serves no clients of its own.

| Step | Do | Must show |
|---|---|---|
| 1 | The fault of the row at A (section 4) | Clients at B and C wait. Nobody gets an error for a confirmed write |
| 2 | At C: `takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH` | JSON with `attempt`. A refusal names its reason: read it, change nothing |
| 3 | Status, every few seconds: `echo '{"version":1,"operation":"replication-lag"}' \| nc -N -U CONTROL/replication-admin.sock`, part `takeover.controller`: `step`, `state`, `detail`, `needs`. FreeBSD's `nc` | The steps go on to `C3`. From here B and C confirm nothing |
| 4 | `state` is `WAITING(approval:NODE)`: `approval` has the file, the guest and whether it is for a stop. **Compare the VM and the node with the sheet.** On the host: a new run UUID, `hfs-fence inventory` for it, then `hfs-fence plan` for it and this attempt; read what it prints for the guest. A person writes the approval with its `run` and `plan_sha256`, first into the folder of the approvals on the host, then the same bytes on the node | One approval for one launch, never for two. **Before the first one no file is in `ask/`** |
| 5 | From now on, until the end, again and again: the files in `ask/` go to the host, [`hfs-fence broker-run`](../../spec/Takeover/11-broker-process.md#broker-run-as-built) `... -apply` there, and the answers come back into `answer/` under the same name, written under another name first and then renamed. The carrier never brings an approval. Another approval may be asked for, one for each guest launch: the next number, with the same run and plan | An answer for each question. The run ends with 0, or says what is missing |
| 6 | The broker stops A's guest and signs | `vm list` on the host: A's guest `Stopped`; `broker-run` says `signed` |
| 7 | Wait | `over` true and `state` `FINISHED`. Then C takes writes again |
| 8 | Read every file at C | Each has the last confirmed write of its client, or a later one that was sent |

**The approval** is strict JSON, one line, written by the daemon's user as `approval/tmp` (0600) and then renamed to `approval/ATTEMPT-NUMBER`:

```json
{"version":1,"attempt":"UUID","number":1,"run":"UUID","plan_sha256":"HEX","target":{"vm":"UUID","node":"UUID","incarnation":"UUID","launch":"UUID"}}
```

`run` and `plan_sha256` are what `hfs-fence plan` printed; everything else stands in the status. It counts once. If it did not count, the status says why, and the next one has the next number.
A question to the broker needs an approval too; then `stop` is false, and it stops nothing.

**After it, A comes back**, as root on the host, and only once the status says `FINISHED` ([`grant`](../../spec/Takeover/11-broker-process.md#grant-as-built)):

1. `hfs-fence grant -store DIR -copy DIR` shows what A's guest needs. *Nothing proves that launch … has ended*: stop here. That takeover did not end as it should; do not write `"without_proof":true` for a run that is to count.
2. A person looks that A's guest is `Stopped` in `vm list` and no process names it, puts the printed approval into a new file for root alone, with a name in `"by"`, in a folder without a guest's name in its path.
3. `hfs-fence grant -store DIR -copy DIR -approval FILE -apply`. It must say that the guest *may start as launch …*. Keep what it prints **and the file**: the audit has only its SHA-256. After a kill or an error give it again with the same file. Never give a grant ahead, for a stop that is still to come.
4. The daemon in the guest must not start by itself (`homelabfs_enable=NO`; see to it before the guest is ever stopped), as step 5 comes first. Type the printed line of `hfs-fence launch` in a root shell. In the guest `/var/db/homelabfs-guest/launch` must then have the launch that the grant printed. If it is not there, `service homelabfs_launch onestart` says why; start no daemon without it.
5. `takeover-base` at C, copy its two files beside the authority file of A, take `--ordered-formation-dir` out of the daemon's start, and only then start A's daemon: [the return](../../spec/Takeover/21-a-node-that-comes-back.md#the-return). Then steps 10 and 11 of section 2 for this guest.

An attempt that shall not go on: `takeover-end`, and the next `takeover-start` names it with `--supersede`.

## 4. The rows

The row's text in the [matrix](../../Integration-tests.md) decides what a PASS is. No driver and no judge for the lab exists for any of them; both need a review before a run counts.

| Row | The fault | What must be seen beside section 3 | In VMs |
|---|---|---|---|
| R01 | A dies hard with a write open: the daemon, later the guest (below) | Every confirmed write is there; the open one is there whole or not at all | `TestLabTakeoverThreeVMs` |
| F01 | A lives, but its network to B, C and etcd is cut by a filter **inside A's guest** | A's process answers no read and no write after the transfer, also not once the filter is gone | `TestLabTakeoverCutOffThreeVMs` |
| F02 | A's daemon, then A's guest is paused and goes on later with its old messages | **A guest that cannot be stopped leaves the takeover waiting. `FINISHED` with a hung A is a FAIL, not a success** | `rows.sh PausedOwner` |
| F04 | etcd loses its leader, then its majority, and comes back | Leader: goes on. Majority: B and C close, and no takeover begins | `rows.sh EtcdAndLinks` |
| R09 | All three guests go down at once, hard (below); they start in another order, A last | One `takeover-start --cold` at B or C; each earlier launch needs a proof ([the cold start](../../spec/Takeover/21-a-node-that-comes-back.md#the-cold-start)) | `TestLabTakeoverColdThreeVMs`, `rows.sh AllRestart` |

Begin with R01, then F01. F02 last: it can leave a guest that hangs.

**How to pause a guest (F02) and how to end one hard (R01, R09) is not decided.** No rule here [allows a hard stop](../Native-suite.md#2-a-hard-node-loss-and-what-replaces-it) of a guest. Until a reviewed sheet decides it, R01 is done with the daemon alone
(SIGKILL of our own process), and a clean stop of a guest is neither R01 nor R09. For the pause: a signal to its process is what the broker's host has to survive, and nobody has tried it there.

## 5. A new partner beside an A that runs

B is lost, A and C are well (a part of F05 and R03). The command goes to A, and A's guest and daemon run on ([Takeover part 23](../../spec/Takeover/23-a-new-partner.md)). Sections 1 and 2 hold as they are, with the same blocks. In VMs: `tools/cloud/rows.sh NewPartner`, and `NewPartnerTransactions` with `all_origin_transactions`.

Do it on two volumes, one after the other: one with the keys of section 2, and one with `all_origin_transactions` in place of `all_origin_checkpoints` and `all_origin_retirement`, on all three nodes from the first start on ([the key](../../spec/Transactions/17-the-key.md)). On the second one also ask for transactions at A while B is lost:
`homelabfs transaction --config FILE --volume UUID --number N rename /FROM /TO`, each from the name that the one before left. **An answer `unknown`, `pending`, or `refused` with `"claimed":false`: the same command with the same number again, never a new number.** Write down each number with its answer.

| Step | Do | Must show |
|---|---|---|
| 1 | B's daemon ends by SIGKILL, with its clients in the middle of writes (a hard end of its guest is not decided, section 4) | With transactions all writing stops, also C's. Without them it stops only if a write of B's own was open |
| 2 | At A: `takeover-plan` with B's node as `--lost-node` | No block. `OLDER_BUILD`: C needs the build of A, before anything else |
| 3 | At A: `takeover-start --config FILE --volume UUID --lost-node B --authority HASH --owner-stays` | JSON with `attempt`. **From now on never start A's or C's daemon or guest again.** With A's launch the attempt is over, and then only B's disk opens the volume |
| 4 | The approval and the broker, as steps 4 to 6 of section 3, with the status read at A. The target is **B's guest** | A status that says `WAITING(restart)` at A meanwhile is right, and no reason to start A: read its whole text |
| 5 | Wait for `FINISHED` in the status of A | A's guest has the launch of before. C's clients go on without a new mount |
| 6 | With transactions: each number again at A, with the same words | The same answer as in the list. One that was under way may say `aborted`, which is final. If each stays `unknown` with `no_authority`, read `transactions` in the status of A: with `off` there no transaction goes on before another takeover. Write down its text, and report it as a fault |
| 7 | B comes back as A does in section 3, with `takeover-base` from A or C, **and with the build of A and C**: an older one cannot read what the base has | B is no member of the pair; its copies fill |
| 8 | Then the takeover of section 3, with A as the lost node and the command at B | Every confirmed write and every answer is there. With transactions ask each number again, now at C, which is the A of this authority |

Stop and report if A or C ends between steps 3 and 5: [what is left then](../../spec/Takeover/23-a-new-partner.md#if-something-else-fails-meanwhile).

### The third node instead of B

The same command gives C up, when it is gone and writes stand still because of it ([Takeover part 25](../../spec/Takeover/25-a-third-node-given-up.md)). In VMs: `tools/cloud/rows.sh ThirdGivenUp`. Take the volume with transactions. The table above holds with B and C exchanged, and with these differences:

- *Step 1:* C's daemon ends by SIGKILL in the middle of its clients' writes. Writes of B that go on are right, until 48 MiB later; if they stop at once, `replication-lag` at A says `WAITING(slot-holder)` with C's ID. Write down which of the two it was.
- *Before step 3:* C's guest is off, or runs and answers. One that hangs, as with a disk that fails, cannot be stopped by the broker, and [who may end it hard is not decided](#4-the-rows): then this row waits.
- *Step 3:* `--lost-node C`. `LOST_NODE_NEVER_JOINED`: C did not run under this authority, and has to come back first. The target of the approval is **C's guest**. A's and B's daemons are not started again.
- *Step 7:* C comes back with `takeover-base`. Once do it on a new disk: steps 2 and 7 to 9 of the next section.
- *Step 8:* the command is given at C.

## 6. A node on a new disk

The disk of a node is gone for good, and the node comes back under its old ID on a new, empty one ([Takeover part 24](../../spec/Takeover/24-a-new-disk.md)). Sections 1 and 2 hold, with the same blocks. In VMs: `tools/cloud/rows.sh NewDisk NewDiskInATakeover`.

**On the lab only the datasets inside of the guest are made anew.** The guest, its virtual disk and its datasets on the host stay, as the broker knows them by name: another one is [a new store of the broker](../../spec/Takeover/21-a-node-that-comes-back.md#a-lost-floor-and-a-new-key-of-the-broker). Destroy nothing but the two datasets that the sheet names (`control_dir` and its `normal-journal`), on a disposable volume of this run, and only once the evidence of the row before is saved.
`DIR` is `control_dir`, `NODE` the ID of the node, as it was. Before step 2 take a last snapshot of the old datasets off the guest, as evidence; it is never mounted as a `control_dir` again.

**A, B and C are the roles at that moment, and they move with each takeover.** Before each *destroy*, `takeover-plan` at another node says who A and B are. A node that is one of them keeps its disk until a takeover without it is `FINISHED`. Begin on a volume that was never taken over.

| Step | Do | Must show |
|---|---|---|
| 1 | *C, the third node.* Its daemon and its guest end, and the broker records that. A and B run on | `takeover-plan` at B: C is neither A nor B. No takeover is under way: else go by [the table below](#the-disk-of-c-is-lost-within-a-takeover) |
| 2 | *New datasets,* in C's guest (started with the grant, its daemon not): destroy both and make them again with the same mount points, 0700, for the user of the daemon. `homelabfs node-init --control SOMEWHERE --node-id NODE`, and copy its `node.json` to `DIR`, with owner and mode | `DIR` has `node.json` and the empty `normal-journal`, nothing else |
| 3 | Pictures of B first and then of A, `disk-fill ... --new-disk`, and again with `--confirm` ([how](../../design/Fill-an-older-disk.md#for-the-operator), step 3) | *Everything is there that these disks can show*. A certified frame is on none: make new pictures, of B first |
| 4 | Start C's daemon, without `--ordered-formation-dir`. **At C: `homelabfs takeover-floors --config FILE --volume UUID`, while all three run,** without `--new-guests` | *each guest of the allowlist has a floor at this node* |
| 5 | *The sequencer dies, with its disk.* Section 3 with the command at the third node, here C, up to `FINISHED`. The first time add `--stops-recorded`, as C was started again under this authority | every confirmed write is at the node that gave the command. **The old partner is the sequencer now, here B, and the node that gave the command its partner** |
| 6 | The guest of the dead node starts with the grant, as in section 3. **Its daemon does not start.** Step 2 for this node | `takeover-plan` at the node of step 5 says before the *destroy*: the dead node is neither A nor B |
| 7 | At the node of step 5: `homelabfs takeover-base --config FILE --volume UUID --new-disk` | 4 names, or 5 from the second takeover of the volume on. Copy all into `DIR` of the node with the new disk, same names, 0600, the user of the daemon |
| 8 | Start its daemon as in step 4. `takeover-floors` there, with all three up | `replication-lag` at the other two: nothing behind at this node after a while. An error that names *predecessors* or *activation*: a file of step 7 is missing |
| 9 | There: `takeover-plan`, with the sequencer of now as the lost one | exit 0, no block. `NO_FLOOR` or `floor-lost`: step 8 was not done to its end |
| 10 | Steps 10 and 11 of section 2 for its guest. Then steps 5 to 9 once more: the sequencer of now dies, here B, and the node that has just come back gives the command | it has every confirmed write, on its new disk, and the next node is back |

Stop and report if a node that got a new disk says `disk-set-back` or `no-selected-slot`: it was the third node, and got the files of step 7 without the fill of step 3. Nothing was stopped. End its daemon, and begin again with step 2. If C's disk is lost again before the takeover of step 5 is `FINISHED`, the next table is the way on.

### The disk of C is lost within a takeover

C led a takeover, and its disk is gone for good before `FINISHED`. Nobody serves then, and that takeover cannot go on. **First save** the last status of C, if somebody has it, and the three logs: the ID of the attempt and its last step are in them.

| Step | Do | Must show |
|---|---|---|
| 1 | C's guest ends, and the broker records that. B's guest and daemon run on: do not touch them | `vm list`: C is off, B runs |
| 2 | If A's guest is off (the takeover had it stopped, or A was the dead node): start it with the grant, as in section 3, and then its daemon, with its own disk | A's daemon answers `replication-lag`. That nobody serves is right |
| 3 | Step 2 of the table above: new datasets for C | `DIR` has `node.json` and the empty `normal-journal` |
| 4 | Pictures of B first and then of A, both from behind step 1. `disk-fill ... --new-disk` | *The takeover ID was under way*, for each one that A or B answered: write the IDs down. None: the takeover came no further than `D2` |
| | `takeover-plan` at B names the lost C as the partner, or `disk-fill` says *has to be that of node …* or *from before a takeover*, or step 6 is refused by `SUCCESSOR_ACTIVE`: the takeover came to its commit. Go on with the table below. It says *came to its I2* or *is no report*, or names a frame of this node's journal that is nowhere: once more with new pictures, of B first. The same again: **stop and report.** No command opens this volume again. What is left are the files of a set that was packed and sealed before, in a new volume ([how](#the-volume-stays-closed)) | nothing was written |
| 5 | The same with `--confirm`, then start C's daemon and give `takeover-floors` there, as in step 4 above | *each guest of the allowlist has a floor at this node* |
| 6 | At C: the `takeover-start` of section 3 with `--stops-recorded`. It is refused with `ATTEMPT_LIVE` and the ID of the attempt that has the volume: again with `--supersede` and **that ID alone**, also if step 4 printed more (another one is refused by `NAMED_ATTEMPT_NOT_LIVE`) | a new attempt. It asks for approvals of its own: **never use those of the lost one.** A's guest runs again, so it asks for its stop |
| 7 | Wait for `FINISHED` | every confirmed write is at C. Go on with step 6 of the table above for A, but A keeps its disk: [`takeover-base`](../../spec/Takeover/21-a-node-that-comes-back.md#the-return) without `--new-disk` |

### The disk of C is lost behind the commit

The takeover came to `I4`, `I5` or `V1`, and C's disk is gone. B is the sequencer now, C its partner and A the third node ([why](../../spec/Takeover/24-a-new-disk.md#behind-the-commit)). **B is not started again before step 5 allows it:** if a client was served, B's running launch is the only way on. With transactions: steps 1 and 2, then section 5 at B (`--owner-stays`), and no fill; if B is still under the old authority at step 2, the volume stays closed: stop and report.

| Step | Do | Must show |
|---|---|---|
| 1 | C's guest ends, and the broker records that. A's guest starts with the grant and then its daemon, on its own disk as it is | A's daemon runs, and serves nobody. It has the word of B's launches that B waits for |
| 2 | `replication-lag` at B. *B is still under the old authority:* nobody was served, go to step 6. *Under the new one:* `homelabfs takeover-base --config FILE --volume UUID` at B, both files to A beside its authority file, and A's daemon again | A is under the new authority too |
| 3 | C's guest starts with the grant, its daemon not. Step 2 of the first table: new datasets for C | `DIR` has `node.json` and the empty `normal-journal` |
| 4 | Pictures of A first and then of B. At C `disk-fill --config FILE --a PICTURE-OF-B --b PICTURE-OF-A --new-disk`, without `--confirm` | a refusal, and nothing written |
| 5 | It says *shows that the volume served*: section 5 at B (`takeover-start --owner-stays`). It asks for two approvals; the second one stops C's new guest. Then C comes back as the third node, steps 6 to 9 of the first table. **The rest of this table is not for you** | It says *may have served since that picture*: go on. Anything else: stop and report |
| 6 | B's guest ends, recorded, and starts again with the grant; then its daemon. If step 2 was left out: its `takeover-base` now, and A | A and B are under the new authority. Both serve nobody |
| 7 | If step 3 was left out, do it now. New pictures of A and then of B, both from behind step 6. `disk-fill` as in step 4 | *Nobody was ever served under this authority*. *Shows that the volume served*: B had ended by itself before; go to [the volume stays closed](#the-volume-stays-closed) |
| 8 | The same with `--confirm`, then start C's daemon, and `takeover-floors` there with all three up | *each guest of the allowlist has a floor at this node* |
| 9 | At C: `takeover-start --cold` with B as the lost node, as in section 3 | `FINISHED`, and every confirmed write is at C. `SUCCESSOR_ACTIVE`: C was filled under the old authority; begin again with step 6, with new datasets for C |

### The volume stays closed

B served, C's disk is gone, and B's launch ended before `--owner-stays` was given. Each command refuses, also the rollback. Only files come back, and only from a set that was packed and sealed **before** the loss. So on a run that may end like this, do step 1 right after each capture.

| Step | Do | Must show |
|---|---|---|
| 1 | *Before any loss:* `homelabfs snapshot pack` at all three nodes, with `--papers` at the sequencer, and `homelabfs snapshot seal` ([how](../../spec/Backup-policy/06-pack-and-seal.md#use)). Keep the sealed set off the nodes | a sealed set of three parts |
| 2 | End the daemons of A and B for good. Keep their disks | nobody serves |
| 3 | `homelabfs snapshot files --set-dir SET --signer HEX --out OUT` ([how](../../spec/Backup-policy/07-recovery-bundle.md)) | the files of the set, and `files.jsonl` |
| 4 | A new volume by section 2, with a new cluster, volume and node IDs and new control directories. Its broker needs a new store if it ever stopped one of these guests | it serves, and is empty |
| 5 | Mount it, copy the files in, compare with `files.jsonl`, then move the clients | what was written behind the set is lost. Report it |

## Limits and stop rules

Beside those of runbook 01:

- **f3 stays out of it, and `r2` is never stopped.** A cut of the whole host (a part of R09 in the VMs) is never done on a host that carries anything else.
- **Never end a guest by hand to help the takeover**, and never write a word of your own into `answer/`. Only the signed answer counts. A person who looks may know that a guest is dead ([how](../Fence-store.md#f3-has-one-device)); the takeover does not take that word, by design.
- **No approval twice and none by a script.** After the attempt, take its approval and its asks away from the host. `-end-unproven` only if the inventory of a recorded exit is lost for good: it gives the proof up.
- Never write an approval for a target that is not on the sheet. The broker stops the machine that the file names.
- Do not start the daemons of B and C again, and do not reboot their guests, between `takeover-start` and the first confirmed write behind `FINISHED`.
- A volume with more than about 15,000 small writes under one authority gets no takeover (256 MiB of work, of which a small write takes 17.5 KiB), nor one with 3,584 changes behind its last checkpoint
  ([limits](../../spec/Takeover/13-building-the-messages.md)). Let the clients write slowly, and look at `takeover-plan` during the run, before the fault.
- An attempt that waits longer than an hour at one step: copy the status and all three logs, then read `needs`. **It is not a reason to remove a file** in `ask`, `answer`, `approval` or the store.
- A lost or doubtful record in the broker's store is an [incident](../Fence-store.md#incident). Create nothing again.

## The way back

- **Before `D2`** (the status says the step): `takeover-end` gives the attempt up. A node that it stopped stays stopped.
- **After `D2`** there is no way back to the old authority. The volume serves again only behind an attempt that finishes. It is a disposable volume: if nothing helps, preserve all three pools and the store, and end the run as failed.
- The guard, the store and the key are not removed after the first proof ([why](../Fence-store.md#close-the-guests-configurations)). So the window of section 2 needs Paul's word for a lasting change of that host, not only for a test.

## Evidence and report

- From each node: the configuration without certificates and keys, the daemon's log, the audit `replication-admin.audit.jsonl`, the status of each step with its time, the authority files and their hashes. From the host: `vm list` and the output of `broker-show` before and after. Of the store **nothing**: it holds the key.
- The clients' lists of sent and confirmed writes, and the comparison behind the takeover.
- Times: fault, command, pair stopped, approval, guest stopped, `FINISHED`, first write. Beside them those of the VMs with KVM.
- `docs/todo-notes/ad5.md` and `205.md`: one dated line for each row. T16 in [the plan](../../design/Takeover-in-the-daemon.md) is done only with all five rows.

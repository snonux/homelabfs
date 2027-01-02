# A fourth node

> **What:** the order in which a fourth node is built, each slice useful or at least safe alone, and what each one leaves closed. Tasks `n15` and `nr3`.
> **When:** before work on a cluster of four nodes, `authority-first --d`, `ADMIT` or `PLACEMENT`.
> **Sections:** What a fourth node is; The order; Slice 1; Slice 2; Slice 3a; Slice 3b; Slice 3c; Slice 4; Slice 5; Slice 6; How a node is taken in; What a takeover needs of D; Open. The text decides; the rules of a move are in [Takeover part 17](../spec/Takeover/17-moving-a-replica.md).

*Decided 2027-01-01 under the owner's delegation, the safest default each time; the owner may override.* It is not said yet whether this belongs to the first version, so nothing else waits for it. A node that is dead, or a machine that is to be replaced, **needs none of this:** the new one takes over the ID ([Takeover part 24](../spec/Takeover/24-a-new-disk.md)).

## What a fourth node is

The roles: **A** sequencer, **B** its partner, **C** the third node, **D** the fourth. The volume keeps *three* copies, at A, B and C. D is admitted, so its clients read and write, and it keeps no copy. A write of D is acknowledged once it is on D's own disk, in A's memory, **and on the disk of B or C** ([slice 3a](#slice-3a)). From there it goes to the other copies.

So D brings clients on a fourth machine, and no more safety by itself. But a copy can move to it ([slice 6](#slice-6)): then it is C that keeps none, and a machine can be taken out of the volume or replaced by one with an ID of its own. *"D" always means the node that keeps no copy now.*

## The order

Each slice is merged alone. Until its own slice comes, each thing refuses four nodes by name, and before anything is stopped or written.

| # | Slice | What refuses until then |
| --- | --- | --- |
| 1 | **Built.** The core with four nodes, and the commands that make a first authority of them | - |
| 2 | **Built.** The ordered formation, and the registration in etcd | - |
| 3a | **Built.** A write of D counts only once B or C has it on its disk | - |
| 3b | **Built.** A takeover of four nodes, and by it a C that starts again with its data | - |
| 3c | **Built.** D takes writes again behind a takeover | - |
| 4 | **Built.** The lab mount at D | - |
| 5 | **Built.** `ADMIT`: D is taken into a volume that has three nodes and runs, if its place was prepared | - |
| 6 | **Built.** `PLACEMENT`: a copy moves to D | - |

*Why in this order, and not the admission first:* an admission of a node with which nothing else works would take a healthy volume into a state that has no takeover. Whoever begins with four nodes on a disposable volume risks nothing, and each later slice is tried on it.

## Slice 1

- **Nothing in the core had to change.** With four real daemons on one host D writes and reads, its journal is byte for byte at A, B and C, and it keeps no copy of anybody. If D or B is away between two writes, the others go on (`fourth_node_test.go`).
- `authority-first` takes `--d`, a fourth configuration or identity file. The static registry has to have four nodes then. Three files of such a registry would have passed for all of it, so a node there writes its identity file in format 3, and each command takes only the format that fits the number of its files.
- **Such a volume is for trials only.** It has no transactions, a mount only as [slice 4](#slice-4) says, and retirement and checkpoints only beside the keys of a takeover: `authority-first` refuses a daemon with such a key (`checkFourthKeys`).
- *As with three nodes:* a D that is cut off in the middle of its own write stops the writes of all, since its slot stays open. Without a takeover that is for good.

## Slice 2

- `authority-first --ordered --d` and `authority-first-identity --ordered` take the fourth node, `authority-register` writes a registry of four nodes and three copies to etcd, and the formation by the exchange directory has four members. Nobody serves before **each of the four** has given its word, D too: D may have data of an earlier life like any other. An identity file of such a node has format 4.
- **Its use comes with slice 3:** a formation through etcd is what a takeover needs. Until then such a volume takes no client at all, as the ordered port without a lab mount never did.
- **No return by the ordered port.** With three nodes C comes back by it without a takeover ([part 20](../spec/Takeover/20-return-above-a-floor.md)). A seals the history of C's old launch there, and that seal accounts for each slot of the volume: those of C, and under narrow conditions those of B. With four there are two nodes that write and keep no right of the pair, so each slot of the other one would be a contradiction. A trial showed it: A refused, and the returning node stayed out. Since a failed return is final, A now takes no such return, for C or for D (`restartScopeLocked`). The node that starts again writes its first note of a return, waits with the reason `exclusion`, and says nothing of the fourth node as the cause.
- *Decided:* not to extend that seal. It is the way of volumes without a takeover, and the two exclude each other. Where a takeover is possible, a node that starts again gets its right by an attempt, also if A and B are healthy ([part 23](../spec/Takeover/23-a-new-partner.md)). So slice 3 gives it to D and C.

## Slice 3a

D alone keeps no copy of the volume. By the rule of C a write of D could be on D's disk and in A's memory only, and then a takeover without D would lose it. So D waits for one disk more:

- **D sends its choice (COMMIT or DECLINE) to A only once B or C has confirmed it,** by a receiver checkpoint, which is a frame in that node's own journal. The fragment with the data lies before the choice in D's journal, and a copy has no gaps, so it is there too. A selects no slot without the choice. So every choice of D that was ever selected is on the disk of B or C (`origin/covered.go`, `normalnode/second_disk.go`).
- **The price is small while B is there.** D delivers at once when it has chosen, and B confirms at once. Without B the confirmation is C's, with its next tick, so a write of D then takes about a second. It also takes up to some seconds after a session begins, since no node confirms on a new one sooner. A write of D costs B one frame more in its own journal.
- **D needs a second node besides A.** While it has no READY session with B or C it asks for no slot, and its clients hear `UNAVAILABLE`, as when A is away. *What stays open:* if both break away after A gave D a slot, or the sessions live and no frame gets through, the slot is open until one is back, and the writes of all nodes wait for it. With C's rule they would not. That is the price of the rule; the cure, an A that hands D's frames on to B, is not built.
- A node that answers nothing does not hold up the other one: D's dials run beside its deliveries (`delivery/dial.go`, only at a node that keeps no copy).
- *What is in the way of it:* a full disk at B and at C. Then neither takes a frame of D. Its writes wait until one has room.
- It is no key. Every node that keeps no copy does it, if its catch-up service runs and knows the other nodes (the mesh). By the ordered port without a takeover it knows A alone, and there the rule of C stays. **No takeover may build on the rule there,** so with the keys of a takeover such a node does not serve at all (`errNoSecondDisk`).
- B's checkpoints come with each write of D, not once a second. They go to D alone at once, and B keeps its last 64 to tell A of them before its next DURABLE (`keptOwn`). If D writes more than that within a delivery, then B writes once and its disk is lost before the next delivery, within a second, A's copy of B's journal stays behind that write, and `--owner-stays` is refused for good.

## Slice 3b

A takeover with four admitted nodes, off without the [keys of a whole takeover](../spec/Takeover/19-the-successor.md#the-keys-of-a-whole-takeover). The rules are [below](#what-a-takeover-needs-of-d); this is how they are built.

- **Which authority it takes** (`takeover/copies.go`): one volume with a copy at three nodes, A and B among them, and at most one node more. Not with transactions.
- **Who leads and who is asked:** the two nodes with a copy that are left. D leads none: its plan says `NOT_IN_S`, and `takeover-floors` says that it needs none.
- **The survey** has a proof of its own for a launch without a copy, `FrontierNoCopy` (`selection/no_copy.go`): it is accepted only for such a node, only if the attempt excluded it, and a slot of D that is selected and has no choice at the disks that are read is a contradiction, so the attempt waits. 1,200 random histories with a live D, a lost D and cut links lose no write that a client was told of. Without the rule of the second disk 103 of them do.
- **Which launches of D there are:** C3 has to stop each one, and nobody asks D. So a launch of D serves only once *two* of the three nodes with a copy have its [join record](../spec/Takeover/11-broker-process.md#the-join-record-at-the-nodes). Any two that a takeover leaves have it then at one of them. *The price:* D starts only while two of A, B and C answer. Behind the promise of B or C no new launch of D joins under the old authority, like one of the lost node.
- **Nobody waits for D behind a takeover** (`goneOf`), also if it stayed away over several. Such a D has no launch that the next survey could name.
- **A node with a copy is a witness only if it has all that it confirmed.** Before `C1` each one holds its own receiver checkpoints against its copies (`compareWords`), and a disk that lost frames makes its report UNKNOWN. The survey cannot look at that again for D: a frame of A may name frames that D had alone.
- **With `--owner-stays`** A brings D's journal to its own disk too before it promises, from its memory (`keptByLost`). So B can be given up, and since [slice 6](#slice-6) [C](../spec/Takeover/25-a-third-node-given-up.md) too: A brings the same journals whichever of them is lost.
- **The fence broker** takes an allowlist of four guests, the fourth with the name `hfs-test3`. A broker of an older build refuses such a list. *The lab has no such guest:* its launch guard, its helper and its scripts know three (`EnrolledNames`).

**What the operator does otherwise than with three nodes:**

1. `authority-first --ordered --d` with the keys of a takeover at all four, then `authority-register`, the installs and the exchange as with three.
2. An allowlist with all four guests, a statement of each of them (`homelabfs fence-statement`), and `takeover-floors` at A, B and C. Not at D.
3. Each node writes one file, D too. Until then A makes no checkpoint, and the writes of all stop at 63 changes ([why](Core-client-retirement.md)).
4. `takeover-start` as always, also with D healthy. **The status asks for two approvals, the lost node's guest and D's:** D's clients have a pause, and its guest is stopped.
5. `takeover-base` at a node of the new pair, and its files to the lost node and to D, as in [part 21](../spec/Takeover/21-a-node-that-comes-back.md). D starts and serves, **but only in its first start behind this takeover** ([slice 3c](#slice-3c)). So start it again only if it has to be. **A D that missed two takeovers** does not follow by these files, as any node ([limit](../spec/Takeover/21-a-node-that-comes-back.md#the-base)). Nobody needs its disk: give it a new, empty one with its ID by `takeover-base --new-disk` ([part 24](../spec/Takeover/24-a-new-disk.md)).
6. If D was started again in a *new* guest before the takeover, `takeover-start` needs `--stops-recorded`, as for any node.

**Shown** with four real daemons, a real etcd and the real state machine of the broker (`takeoverfourth_linux_test.go`): A lost under a D that lives and writes; A and D lost together; B and D lost together while A stays, with writes of D that only B had confirmed; two takeovers in a row; a cold start with and without D; a D that stays away over two takeovers, and comes back on an empty disk; a D that started again before, or in the middle of the attempt, in the same guest and in a new one; links of D cut at random under writes, and then A, or B and D, lost at once (`review_fourth3b_linux_test.go`); the formation by the operator's commands. Each write that a client was told of is there. **In VMs (row [`FourthNode`](../lab/Native-suite.md#8-rows-in-vms), 2027-01-02):** the broker's state machine with four real guests, of which each takeover stops two. **Not shown:** more than some 100 writes behind a takeover, all the keys that are allowed beside each other.

*Refused with four nodes, by name:* transactions, the return by the ordered port, `disk-fill`, snapshot sets (`all_origin_snapshot_holder`, [why](#slice-4)), a volume that begins with one (`all_origin_restored`), and `all_origin_replica_resync`.

## Slice 3c

A successor gives rights to its own pair and keeps the other nodes as keepers of copies ([part 21](../spec/Takeover/21-a-node-that-comes-back.md)): a node that was given up may come back in any launch, and nobody can tell then which one wrote last. C is in the pair after most takeovers, so with three nodes that costs the returned A its clients. **D can never be in the pair,** so behind the first takeover it would serve nobody for good.

**The rule: the first launch of D that joins under a successor serves,** from an empty journal (`normalnode/successor_fourth.go`). The takeover has decided each write of the launches before, and no launch of D wrote under this authority yet.

- **Who knows that it is the first one:** the sequencer. D brings its join record there, and asks for all records that are there. Another launch of D among them is a no for good, for each later one too. *Why one node is enough:* the sequencer has one launch under its authority and keeps its disk as long as anybody serves, no record ever goes, and each launch that serves was there before. The two records that [slice 3b](#slice-3b) wants are for the next takeover, and D needs them as before.
- **The sequencer holds D to it:** it takes requests only of the first launch that says that it looked at its disk. Only one with a right says so.
- **D needs the base** (`takeover-base`), which has the root of the volume and the answers to earlier requests. Without it D waits and says so, and joins only then: a start without the base does not use up the right.
- **A later launch of D** installs the authority and serves nobody (`UNSUPPORTED`), writes no frame and has no origin. It brings the frames that the one before left on the same disk, so the writes of the others go on. It serves again behind the next takeover. *As under a first authority:* a D that ends in the middle of its own write leaves the slot open. **Under load that is the usual case, and then the writes of all wait for a takeover.**
- **The next takeover** finds the launch of D by its join record and stops its guest. A write of D counts once a node with a copy has it, and that can be the former A, which then is in the next pair.
- **D takes each launch of the former A,** as the pair does. That node may be started again at any time, and D needs it: without C it has the only other disk.
- *Not done, possible:* the same for the returned A. What it writes would rest on its own disk, which the survey behind the next loss does not read as that of a node with rights. So it is a change of the survey and not only of this rule.

**Shown** with four real daemons (`takeoverfourth_linux_test.go`): D serves behind a takeover, also while the former A starts again, more writes than the sequencer has room for without checkpoints; its last ones, on the disk of the former A alone, are there behind the loss of B and D at once; it serves behind the second takeover too, beside an A that stays, and on a new, empty disk. A second launch of it serves nobody, and C writes on. **In VMs too** (row `FourthNode`): a node without a copy serves behind two takeovers in a row.

## Slice 4

D has an export of the [lab mount](Lab-mount.md), like C. Guests mount there, read and write, and see what the clients of the other nodes did.

- **Only with a mount that goes on over a takeover:** `all_origin_nfs_lab`, `_mount` and `_takeover` at all four nodes, with what they need. `all_origin_nfs_lab_partner` may be there too. Each node has its own listen address. `authority-first` refuses `all_origin_nfs_lab_restart` and `_large` beside them, as with three nodes.
- **D serves its own clients and nobody else's.** A hands the calls of its clients to C, or with the partner key to C or B, never to D (`labC`, `passesOn`). D could take them under the same rules; it would bring nothing while C or B is there, and without both D takes no write either.
- D opens its export after C: the first change of the volume, the mode of its root, is C's.
- **A sync of D** is what a sync of C is, a frame on D's disk and in A's memory. It needs no second disk: each change that it covers had one before it was acknowledged ([slice 3a](#slice-3a)). A has room for the open syncs of one node more.
- **D is cut off in the middle of its own write or sync:** the writes of all wait, as with C. A daemon that is *stopped* ends it first, **but not while D has neither B nor C:** then its choice waits for a second disk. So heal the link first, or give a takeover.
- **Without B and C** D reads and takes no change. Its `status` says `SERVING` all the same.
- **Over a takeover.** D's guest is always stopped, so a mount at D is not served until D is back with the files of `takeover-base`. A hard mount waits so long, and goes on with the same handles. A call that was under way is repeated by the kernel at the new start, which knows nothing of it: one that was done can be told `EXIST` or `NOENT`, as after a restart of any NFS server.
- **Another start of D under the same authority** opens no export, and D says so, in its log and in `status` (`BLOCKED`, with the reason). Under a first authority it asks for the files of `takeover-base` of a takeover that came meanwhile, or for one. Under a successor its *first* start opens it by itself, and a later one says that the right is used up ([slice 3c](#slice-3c)). Each of these takeovers gives up one of the other nodes too and stops its guest: so plan it, nobody else waits for D.

**Shown** with four real daemons and an NFS client of the tests (`labfourth_linux_test.go`): clients at all four nodes write beside each other, without C, and without C and D; the mount at D over two takeovers, with a later start of D between them; A and D cut off within writes and lost at once, with each change that D's client was told of; a D that starts again under the first authority. The independent review adds (`review_fourth4_linux_test.go`): syncs of D that only D and A had before A, B, or one of them and D are lost; links of D cut at random under writes at three mounts; D with B or C alone; a stale launch of D that sends a sync; the formation by the operator's commands. **Not shown:** a kernel client, VMs.

**No snapshot sets yet.** The review found that a set of four nodes ends `CAPTURED` and does not restore: the journal of D is no part of it, and the restore looks for D's stream in own journals only, not in the copies at B and C. So `all_origin_snapshot_holder` is refused with four nodes since then. The cure is a restore that reads the copies.

## Slice 5

`takeover-start --admit NODE`: the successor of that takeover admits one node more, which keeps no copy. Off as every takeover is, and refused before anything is stopped unless the place of that node was prepared.

**The prepared place.** The static cluster file, the policy in etcd and the allowlist of the fence broker name four nodes from the first start on, and the first authority admits three of them. D's machine has to be known by then, and its daemon need not run. *Why not later:*

- **The allowlist of a broker cannot grow.** A new one is a new store of the broker, with a new authority of the volume ([Takeover part 21](../spec/Takeover/21-a-node-that-comes-back.md)). A D that is admitted and not in the allowlist could never be stopped, so the volume would have no takeover any more.
- **Nothing raises the registry of a running cluster** ([part 12](../spec/Takeover/12-participant-messages.md#the-registry-revision)). With the place prepared there is nothing to raise.

*So a volume that began with three nodes and no place cannot take a fourth one in.* A new volume can, with the files of the old one copied by a client.

**How it is built:**

- **A place gives no right.** The transport admits who the *authority* admits. A daemon of D that runs before has no authority, no session and no client.
- **A node says which place it knows** (`TakeoverFacts.Spare`, `normalnode/spare.go`): the one node that its registry admits and its authority does not, and only if its own allowlist has a guest for it. Both nodes of the pair have to say the node of the command, else `NODE_NOT_ADMITTED`. A node of an older build says none. The policy in etcd has to name it too, as nothing changes a policy later, and each takeover compares it with the authority.
- **Each of the pair checks the successor by what it knows itself** (`resolved.CheckSuccessor`): the nodes of before, or those and its own place. So no controller can bring another one in, and none goes by that.
- **Nobody asks D for anything.** It has no launch under the authority that ends, and its guest is not stopped. What D does behind the commit is the rule of [slice 3c](#slice-3c): its first launch under the successor serves.
- **The policy may name one node more than an authority of three** (`takeover/etcd.go`). Its members stay those three.
- **Every daemon of a registry of four nodes refuses the keys that four nodes cannot have** (`checkFourthRegistry`), also before D is in: behind the admission it would be too late.
- *With transactions:* refused, as all of four nodes is.

**What the operator does:**

1. Write the static cluster file with four nodes, and the allowlist with four guests. The broker needs a statement of D's guest too (`homelabfs fence-statement`), so that guest exists. Its daemon may be off. **The file with the allowlist is byte for byte the same at the broker and at each node, and nobody edits it later to make a place:** a node cannot see that its file is not the broker's, and then an attempt waits at C3 with the volume closed ("allowlist digest"), with `--admit` or without.
2. `authority-first --ordered --spare D`, with the configurations or the identity files of A, B and C. Then `authority-register --spare D`. The rest is as with three nodes. Without `--spare` both refuse such a registry.
3. **To take D in, any takeover does:** one that is needed anyway, or `--owner-stays` with a healthy volume. Add `--admit D` to `takeover-start`. All clients have a pause, as in every takeover. **One of the others is given up, and its guest is stopped.** It comes back as [part 21](../spec/Takeover/21-a-node-that-comes-back.md) says, keeps copies, and serves no clients until a later takeover takes it into the pair. So with a healthy volume the clients of C move to D, and no machine is won. With `--copy-to D` beside it the copy moves too ([slice 6](#slice-6)), and then C serves its clients again.
4. Stop D's daemon if it runs. Give D an empty control directory with its ID (`node-init --node-id`), and the files of `takeover-base --new-disk` from a node of the new pair, mode 0600. Then start it. **That start is the one that serves;** a second one serves nobody until the next takeover ([slice 3c](#slice-3c)). Its place is used up: it is one of four now, with [all that is said of D](#slice-3b).

**Shown** with real daemons, etcd and the state machine of the broker (`takeoveradmit_linux_test.go`): A lost and D taken in by the same takeover, D writes, and behind the loss of B the next one stops D's guest and has each of its writes; an A that stays and gives C up for it, and C comes back; a first takeover without D and the second one with it, while D's daemon ran before; the commands of the operator; what is refused. The independent review adds (`review_fourth5_linux_test.go`): a controller that ends at each of several steps, and a next command with `--admit` the other way round; cold starts with `--admit` and behind the commit; a D that never comes over two takeovers; cut links under writes of D, and then the loss of D and the sequencer at once; files that are missing, old, or come to a daemon that runs; a long life with a place and no D; the lab mount at a D that was taken in. **Not shown:** VMs, an A that stays and dies in the middle of such an attempt.

## Slice 6

`takeover-start --copy-to NODE`: the node that this takeover gives up hands its copy to NODE. The volume has three copies before and behind it, at other nodes. Off as every takeover is, and not with transactions.

| Behind it | |
| --- | --- |
| The pair | leads and serves as behind any takeover |
| NODE | keeps a copy from now on. It serves no clients until a later takeover takes it into the pair, like any [node that comes back](../spec/Takeover/21-a-node-that-comes-back.md) |
| The node that was given up | stays admitted and keeps no copy. It is the "D" of this page now: **its first launch serves clients again** ([slice 3c](#slice-3c)) |

- **Who can get it:** the one admitted node without a copy, or the one that the same command takes in (`--admit D --copy-to D`, if its place was [prepared](#slice-5)). Anything else is `COPY_NOT_MOVED`, before anything is stopped.
- **Whose copy moves:** always that of the lost node. With a healthy volume `--owner-stays --lost-node C` moves the copy of C, and A and B stay what they are. That needed a change: an A that stays could give up C only without a fourth node. The reason was that C's disk may have the only second copy of a write of D. A has each such write in its memory and brings it to its own disk before it promises, whichever node is lost (`keptByLost`), so the reason is gone. 600 random histories for each of A, B and C lost together with D lose no write that a client was told of; where A brings nothing first, most of them wait, and none loses one (`survey/no_copy_test.go`).
- **The price: two copies for a while.** NODE gets its frames only behind the commit. Until it has them all, the volume has the copies of the pair alone, as behind every takeover. So see first that NODE's machine and disk are well, and bring it at once. *Why not before:* a node gets the frames of an authority that names it a copy. To fill it earlier is the joint set of [part 3](../spec/Takeover/03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3), which stays the plan for a later version.
- **Nobody waits for NODE's word** at the first write (`goneOf`), as it had no copy that could say anything. It may be away, or never have run.
- **The policy in etcd does not follow.** It names the members of the first authority for good, and nothing changes it. So each later takeover compares only that all of these nodes are admitted in both (`copyMoved`), and the activation says itself who has a copy (`ActivateRequest.Copies`), which both nodes of the pair checked by the authority. *What that gives up:* etcd alone no longer stops a pair with a node that the first authority gave no copy. The two reports of the pair do.
- **An older build is refused before anything is stopped** (`record.AsksLast`): it would refuse the successor only behind the close.
- **With the lab mount** NODE's export closes and that of the given-up node opens again, with the same handles. A node learns from the authority that it installed which of the two it is. In its first log line behind a move it can still name the other one; a second line corrects it, and `status` with it, once the node has the successor.

**What the operator does** to move the copy of C to D, with A and B healthy:

1. See that D runs the same build as A and B, and that its disk has room for a whole copy. `replication-lag` shows nothing that lags, **at A, at B and at C:** each node says it of its own journal only.
2. Stop C's daemon. At A: `takeover-start --config FILE --volume UUID --lost-node C --authority HASH --owner-stays --copy-to D`. All clients have a pause. Approve the stops of C's and D's guests, as the status asks.
3. Behind `FINISHED`: `takeover-base` at A, and its files to **D first**. Start D. `replication-lag` **at A and at B**, and at C once it serves, shows how far D is. The third copy is there when nothing lags at any of them. Then `takeover-floors` at D, once. Without it D cannot be in a pair later.
4. The same files to C, and start C. It serves. **Give C a new, empty control directory with its ID if its old copies are to go** (`takeover-base --new-disk`, [part 24](../spec/Takeover/24-a-new-disk.md)): nothing removes them from the old one, and nobody reads them.
5. To take C out for good, do not start it again. It stays admitted, and no takeover asks it for anything. Nothing removes a node from the authority yet.

**A dead machine, replaced by one with an ID of its own:** the takeover that its loss needs anyway, with `--admit D --copy-to D`. Without a prepared place it keeps its ID ([part 24](../spec/Takeover/24-a-new-disk.md)), which is simpler.

**If NODE never comes, or its disk dies:** the volume has two copies and goes on. Move the copy again, with NODE as the lost node: `--owner-stays --lost-node NODE --copy-to C`. NODE must have joined once, or the broker cannot say that it is over ([a node that never joined](../spec/Takeover/25-a-third-node-given-up.md#a-node-that-never-joined)). **If C was not started since the first move, it missed two takeovers** and does not follow on its old disk ([limit](../spec/Takeover/21-a-node-that-comes-back.md#the-base)): give it a new, empty control directory and the files of `takeover-base --new-disk`.

**If A is lost behind the commit before D has its files, and B's guest starts again too:** `takeover-base` at B says "this node does not have what this authority began with". B has to join first, and it asks only nodes that have a copy now: A, which is lost, and D. C does not count any more. Start D's daemon without the files: it records the join of B, and then `takeover-base` at B works. This holds for a D that has only its prepared place, too.

**Shown** with four real daemons, etcd and the state machine of the broker (`takeovercopy_linux_test.go`): the copy of C moves to D beside an A that stays, C serves without one, and then A and B are lost one after the other, so that D leads; D taken in and given the copy of a dead A by one takeover, and it is in the next pair; the copy moves back to C on an empty disk while D is away; C and D lost at once, with writes of D that only C had confirmed; mounts at B, C and D over a move; what is refused. The independent review adds (`review_fourth6_linux_test.go`): C's last writes on the disk of D alone, or of B alone, and then the loss of that pair of nodes that leaves one; the copy back at C on its old disk; attempts that are superseded by one with another `--copy-to` or `--admit`; a controller that ends at three of the steps; a cold start before D ever came; daemons that run before the files come. In the survey, 32,000 random histories with B or C lost, where A brings all, a part or nothing of the journals, lose no write. **In VMs (row [`FourthNode`](../lab/Native-suite.md#8-rows-in-vms), 2027-01-02):** C loses its power under writes, its copy moves to D beside an A that stays, and D leads the takeover when A loses its power. **Not shown:** a mount in VMs, a kernel client.

## How a node is taken in

Two ways were compared for slice 5.

1. *The steps `I6` to `I8` of [part 3](../spec/Takeover/03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3).* A stops new grants only, and there is nearly no pause. It needs five new messages, sessions with a node outside of S, and kinds 28 and 29 at a serving node.
2. *The steps of a takeover that exist, with an A that stays* (`--owner-stays`, [part 23](../spec/Takeover/23-a-new-partner.md)). It has a pause of minutes. The close, the survey, the successor and the new rights of an A in its running process are all there and reviewed.

**Chosen for a first version: the second.** D needs no session before the commit: it holds nothing that a survey could ask for. It gets the successor and its base as files, like a node on a new disk. What is new is that the successor has one node more. The first way stays the plan for a later version, as part 17 has it.

## What a takeover needs of D

*Decided; built in [slice 3b](#slice-3b).* Nothing. Two ways were compared.

1. *D is asked like a node of the pair:* for its promise, its stop and its report. Then a takeover cannot go on without D, each step has three nodes to ask in place of two, and the loss of A and D together loses writes of D's clients.
2. *D waits for a second disk before its write counts* ([slice 3a](#slice-3a)). Then B and C have every choice of D that was ever selected.

**Chosen: the second.** What follows from it:

- **D is excluded like the lost A,** if it lives too: the fence broker stops its guest (C3), and no report of it is waited for. D's clients have a pause, and D comes back behind the takeover, and serves ([slice 3c](#slice-3c)).
- **Both B and C have to be read,** or A and the one that is left. Either alone may be the one that did not confirm.
- **A slot of D without a choice at B and C** was never selected: it has no effect, and no client was told of it. If it lies at or below the highest slot that is selected, then a disk lost something, and the attempt waits with a contradiction.
- With `--owner-stays` the lost node is B, and B may be the one that confirmed. Then A, which lives, has the frame in its memory and has to bring it to its own disk before it promises. It does so for the writes of both (`takeover_selected_owner.go`).
- **The loss of A and D together loses nothing** that was acknowledged.

## Open

- A restore of a snapshot set that takes D's journal from the copies ([slice 4](#slice-4)).
- Whether D's journal on its own disk may be trimmed by the rule of the three copies. It looks so by the code (`retention.Trim` takes the replicas), and is not shown.
- `disk-fill` refuses four nodes. A node whose disk is gone is given up by a takeover and comes back on an empty one (`takeover-base --new-disk`); shown for D, for a former A, and for a C that `--owner-stays` gave up. What has no way is a disk of C that dies while A is lost.
- To take a node out of the authority, and the registry and the policy with it.
- The copies that a node without a copy still has on its disk are not removed.
- What is left that holds three: [the list](../spec/Takeover/17-moving-a-replica.md#where-the-code-knows-three-nodes-only).

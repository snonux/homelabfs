# Ownership, fencing and takeover, part 25: the third node is given up and comes back

> **What:** C is gone, A and B are healthy, and one command at A lets the volume go on with A and B alone. C comes back later as the third node, also on a new disk (task `hb5`).
> **When:** before changing `--owner-stays`, or what a volume with transactions does while its third node is away; and as the operator whose writes stand still because of C.
> **Sections:** Why it is needed; What is built; What differs from a lost partner; A node that never joined; The return; If something else fails meanwhile; For the operator; What it does not cover; What shows it. This summary is not normative; the text below decides.

*Decided 2027-01-01 under the owner's delegation; the owner may override.* Off by default: it needs the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover), and nothing begins it but the command.

## Why it is needed

A volume with [transactions](../Transactions/18-one-node-away.md) trims its journals, but never below the last start that all three nodes keep. So a C that is gone for good ends all writing:

- *at once*, if it went with a grant of A in its hands (item 8 there), as when its node dies or **its disk fails within a write of its own**. Without transactions the same;
- *after 48 MiB* of A's journal, or 2,688 slots (item 5), if it went between two writes.

The way back was a takeover with A as the lost node: it stops a healthy A, and it needs C. If C's disk is gone for good there was no way at all. A resync from a checkpoint does not help either: [nobody may trim past a node](../Checkpoints.md) without a recorded decision to go on without it, and it does not end an open slot of C's.

**Decided: that decision is an authority.** C is given up by a takeover in which A stays the owner and B stays its partner. The successor's start needs nothing of C, so both trim again behind it, and C's open slot is decided. C comes back by the base of that authority, as [every third node](21-a-node-that-comes-back.md#the-base) does, and is a full copy once it has the frames behind it. So a replica that fell behind what is kept goes to a whole state by an explicit, recorded step, and never skips a gap.

## What is built

The command, its steps and its survey are those of [part 23](23-a-new-partner.md), with C's node as `--lost-node`: `takeover-start --owner-stays` at the A that runs. The pair of the attempt is then A and B. A and B stay in the launch that they have, and B's clients wait over it and go on, those of a mount too, if B has one: from the second authority on, or [with A's](../../design/Lab-mount-without-C.md).

| | The lost node is B (part 23) | It is C (this part) |
| --- | --- | --- |
| The pair behind it | A and C | A and B, as before |
| Trigger in the request and the records | `TriggerReplace` (7) | `TriggerThird` (8) |
| In the manifest of the successor | `PARTNER` (2) | `PARTNER` (2) |
| In the evidence with transactions | `LostPartners`, version 3 | `LostThirds`, version 4 (`HFSTAKE\x04`) |
| The plan at A says of it | `WHETHER_B_RUNS` | `WHETHER_C_RUNS` |

A trigger of its own tells each node which node is the lost one, so the rules of part 23 hold for the other node by the same code: its launches are excluded by the broker, and **behind its promise neither A nor B lets a new launch of it join** (`JOINS_CLOSED`). A node that does not know trigger 8 is refused before anything is stopped (`OLDER_BUILD`, `AsksLast`).

*The rule of the survey* (`FrontierLostPartner`) is that of [part 23](23-a-new-partner.md#the-survey) with the nodes exchanged: no disk of C is in the survey and every launch of it is excluded; A and B have whole reports; A reports itself, in the launch that the authority names. Then a slot of C's that A never selected has no effect, one whose choice a disk here has is decided by it, and one that A selected and whose choice no disk here has **waits**.
For the last case A brings its copy of C's journal up to its own last selection before the promise, as for a lost B. *Why it is as safe as for B:* the rule rests on A alone. A makes each grant and each selection, in its own journal, before anybody hears of it, whoever the origin is.

## What differs from a lost partner

- **B was the partner and stays it.** `V1` gives it new roles in the same process. What it had in memory of A's work goes into its report, as at a takeover that it leads, though A has all of it: no rule has to tell which B it is.
- **B may have been started again** under this authority. It then has no memory of A's work, and for a takeover that *loses* A this is `OWN_LAUNCH_OVER`. Here A lives and lacks nothing, so it is no block.
- **A later launch of C can be up.** Its last words do not matter: the broker proves the end of each launch of it, as always.
- **A guest that hangs with its disk has to be switched off by hand.** The broker presses the power button, and a kernel that waits for a dead disk does not follow: the stop ends `UNKNOWN` after 120 s, and `C3` asks for another approval, for as long as the guest runs. A and B are stopped meanwhile. Once the guest is off at its host, the next approval goes through. This is the rule of every takeover (*a guest that cannot be stopped leaves it waiting*), but here it is the usual case.

## A node that never joined

The survey excludes launches, so it has to know them. The authority names the launches of A and B alone; those of C are known by their [join records](11-broker-process.md#the-join-record-at-the-nodes). **A C that has not joined once under the authority of now cannot be given up** (`LOST_NODE_NEVER_JOINED`), and the command says so before anything is stopped.

That happens to a C that was given up, never came back, and is to be given up once more: another 48 MiB later the volume stands still again. Nothing is lost. *The way on is the return of C*, on a new disk if need be: once its daemon ran under the authority of now for a moment, it has joined. Another host for it is [not built](24-a-new-disk.md#what-it-does-not-cover).

## The return

With transactions C needs a build that reads version 4, as A and B have. C comes back as [a node that comes back](21-a-node-that-comes-back.md) does: its guest with a grant of the broker, and the files of `takeover-base` from A or B. On its disk of before it takes them over what it has. If the disk is gone: [a new one](24-a-new-disk.md#for-the-operator), with `takeover-base --new-disk`. That is what brings a third copy back **on a volume with transactions**, where `disk-fill` refuses: first give C up, then give it the new disk.

From then on C **only keeps copies**, as every node that came back does: it serves no client until the next takeover takes it into the pair. Its clients move to B's mount. B opens its export by itself once the attempt is over, without a start of its daemon, also if it said before that it has none (with `all_origin_nfs_lab_takeover`). If its `all_origin_nfs_lab_listen` cannot be had then, its log says so and it tries again; do not start it again for that, as a new start serves only behind one more takeover.

## If something else fails meanwhile

| What | Then |
| --- | --- |
| C dies between `D1` and `D3`, and `D5` says `frame N is not in A's memory` | The [known wait of part 23](23-a-new-partner.md#what-the-owner-looks-at-first). So give the command once C is really down |
| C's node starts again too early | It stays out (`JOINS_CLOSED`), and comes back behind the end with `takeover-base` |
| B is lost too, and C is back with its disk | At A: `--owner-stays --lost-node B --supersede ATTEMPT`, with `--stops-recorded`. The attempt before closed the joins for C, and the promise of this one opens them |
| B starts again, before `I4` | The attempt ends by the name of B's launch. The command again, with `--supersede ATTEMPT`, and `--stops-recorded` once the broker has the stop of B's guest |
| The daemon of A ends, before `I4` | No attempt with `--owner-stays` is possible any more. A is the lost node then, and a takeover without it needs B and C, with C's disk: start C's node, and give `takeover-start --stops-recorded --supersede ATTEMPT --node-gone A` at C, which passes over its `JOINS_CLOSED`. With `--cold` only if B was started again too. So **give C up only if its disk is gone or it cannot be had soon** |
| A's disk is gone for good too, or with transactions A only ends | The volume does not open again by a command, since a takeover needs the disks of two nodes beside the lost one. What is left is [accepted loss](04-rc14-rc15-rc04-accept-loss.md) or a restored snapshot set. Before the attempt it was the same. Without transactions, if A only ended and its disk can be read, [`disk-fill --new-disk`](24-a-new-disk.md) for C and a takeover at C should do; nobody tried that behind such an attempt |
| One of the two ends between `I4` and the first write behind `V1` | As in [part 23](23-a-new-partner.md#if-something-else-fails-meanwhile) |

## For the operator

1. *Does it stand still because of C?* `replication-lag` at A says `WAITING(slot-holder): node C …`, or `WAITING(start)` with a full view. If C only lost its network for a while, wait for it: it ends by itself.
2. **See to it that C's guest is off at its host.** One that runs and answers the broker can stop; one that hangs it cannot, and then A and B, which could still read before, serve nothing until somebody switches it off. Do that before the command.
3. `takeover-plan` at A with C's node as the lost one. No block may stand there.
4. At A: `homelabfs takeover-start --config FILE --volume UUID --lost-node C --authority HASH --owner-stays`. If B or C was started again under this authority, add `--stops-recorded` [as at any takeover](22-nodes-that-start-again-under-a-mount.md), once the broker has recorded those stops. Do not stop the daemons of A and B until it is over.
5. Write the approval that `replication-lag` at A asks for.
6. Behind `FINISHED` writes go on with two copies. Bring C back soon, before the next loss: `takeover-base` at A, its files to C, then C's daemon. On a new disk by [part 24](24-a-new-disk.md#for-the-operator), step 2 on.

## What it does not cover

- It does not begin by itself, and A does not give C up after a time: a person decides that the volume goes on with two copies.
- A [fourth node](../../design/Fourth-node.md) cannot be the one that is given up (`LOST_NODE_NOT_B`): it keeps no copy, and each takeover stops it anyway. Beside one, C can be given up since 2027-01-02, and its copy can [move there](../../design/Fourth-node.md#slice-6).
- The key `all_origin_replica_resync` stays refused beside a takeover. It is for volumes with checkpoints, where nothing trims; and behind this part no volume needs it to go on.
- Nothing here helps if A is lost too.

## What shows it

- *The rule:* the model of all small histories with the lost node as B and as C (`internal/recovery/selection/square_test.go`), and the same in the survey (`lost_partner_test.go`).
- *The joins, the plan, the refusals:* `internal/normalnode` (`takeover_joins_closed_test.go`, `takeover_start_test.go`), `internal/recovery/takeover` (`partner_test.go`).
- *Transactions over simulated disks* (`internal/normalnode/successor_runs_owner_test.go`): C cut at random messages, and takeovers behind each other that lose B, A and C.
- *Three real daemons with etcd.* `TestAnOwnerGivesTheThirdNodeUp`: C is lost between two writes and within one, with and without transactions, comes back, and then A is lost. `TestTransactionsGoOnWithoutC`: its disk is gone within a write, and it comes back on a new one; it is away until A takes nothing more; it was started again before. `TestAnOwnerStaysThreeTimesAndIsLostThen`: one change after the other, the last with the node that was the partner before.
- *Three FreeBSD VMs* ([rows](../../lab/Native-suite.md#8-rows-in-vms)): `ThirdGivenUp`, and `ThirdDiesUnderMounts` with a Linux client. Both passed on 2027-01-02.

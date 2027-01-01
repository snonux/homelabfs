# Ownership, fencing and takeover, part 23: a new partner beside an owner that stays

> **What:** B alone is lost, A and C are healthy, and one command at A makes C the partner of the A that runs (task `n15`).
> **When:** before changing `--owner-stays`, the basis `FrontierLostPartner`, or who may join under an authority that ends; and as the operator of such a change.
> **Sections:** What is built and what not; The attempt; The survey; With transactions; What the owner looks at first; Who joins behind C1; If something else fails meanwhile; For the operator; What shows it. This summary is not normative; the text below decides.

*Decided 2026-12-31 under the owner's delegation; the owner may override.* Off by default: it needs the [keys of a whole takeover](19-the-successor.md#the-keys-of-a-whole-takeover), and nothing begins it but the command.

## What is built and what not

Without B the volume goes on (but if B died with a write of its own open, then [all writes stop](../../lab/Native-suite.md#8-rows-in-vms) until a takeover), and it does not bear the loss of A any more. The way back was a takeover at C, which stops a healthy A. The `PARTNER` attempt of [part 6](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b) with its 23 steps would do it with almost no pause, and none of its own steps (`I6` to `I10`) exists in a daemon.

**Decided: the takeover that exists, with A itself as the next sequencer.** The pair of the attempt is A and C, the lost node is B. The steps are those of a [takeover](18-building-the-controller.md), in their order, with the same records, asks and digests. A takes the place that B has in one, C becomes the partner as in one, and A leads the attempt itself, in the launch that the authority names. Its daemon and its guest run on.

| | This | `PARTNER` of part 6 |
| --- | --- | --- |
| Pause for the clients | from `D3` to `V1`, with the wait for a person in it | from `I8` to `V1` |
| The old B | its launches are excluded by the [fence broker](11-broker-process.md) (`C3`) | A's revocation alone |
| What is new in it | one rule of the survey, one of the joins | five steps with their messages |

*Why:* each rule of the longer way was proven on the running code, and a pause is what every takeover has. Part 6 stays as it is, for a later version. **Not here:** a fourth node (`PLACEMENT`, `ADMIT`, [part 17](17-moving-a-replica.md)), and an attempt that begins by itself.

In the code the trigger is `TriggerReplace` (7), since 2 is the unbuilt one ([8 for a lost C](25-a-third-node-given-up.md#what-is-built)). The manifest of the successor says `PARTNER` (2), which is what happened.

## The attempt

- **The place.** Only at A, and only in the launch that the authority names (`COMMAND_NOT_ON_A`, `OWN_LAUNCH_OVER`). A later launch of A does not know what the one before gave out from its memory. The lost node is the node of B, or, with three nodes admitted, [that of C](25-a-third-node-given-up.md); any other is `LOST_NODE_NOT_B`. `--cold` with it is refused, `--on-b` means nothing here.
- **A is asked like any node of a pair.** It stops its gates at `D3`, promises, closes, and reports its own journal. It gets no exception from [the rights of part 14](14-the-rights-of-a-serving-node.md) for being the one that goes on: its old view, its place in the order and its budget end with the old authority, and `I5` gives it new ones, as at a B that becomes A.
- **C keeps its clients.** Those of its mount wait, as [over a takeover](../../design/Lab-mount.md#over-a-takeover), and go on at `V1`. Clients of B's mount move to C. A serves none of its own, before and after.
- **B comes back** as [a node that comes back](21-a-node-that-comes-back.md) does, with `takeover-base` from A or C, and keeps copies. Behind a change with transactions it needs the build of A and C, as an older one cannot read that base. From then on the next takeover can lose A or C. *A B whose disk was set back* comes back on that disk, by [these steps](../../design/Fill-an-older-disk.md#the-disk-of-the-partner-or-of-the-sequencer).

## The survey

What can be missing without B's disk is one thing: the frames of B's own journal that reached nobody. `selection.FrontierLostPartner` says what stands for B's report. All of it must hold, else `S4` waits (`partner-not-proven`):

1. Every launch of B's node that has no report is excluded for good, the one of the authority among them, and no disk of that node is in the survey.
2. Every other admitted node has a whole report under this promise.
3. **The sequencer reports itself, in the launch that the authority names.** It closed its gates first. So each grant and each selection that ever was is in its own journal, and it makes no other.

Then a slot of B's that no certificate selects, and of which no disk here has the choice, **has no effect**. A client of B hears of its write only behind the selection, so nobody was told of it. A slot that *is* selected and whose choice no disk here has **waits**: it was promised, and only B's disk has it.
The rule rests on A's own journal being whole. An end of it that went silently would hide a selection. In a launch that lives the journal keeps its end in RAM, and a look finds [a disk that was set back](15-the-status-of-a-takeover.md#a-disk-that-was-set-back).

`selection` checks it once more from the records, and [the model](../../../internal/recovery/selection/squaretest/square.go) of all small histories finds no lost write and no second outcome. Two false rules fail there, as they should: one without point 3, and one that gives a selected slot up.

## With transactions

*Decided 2027-01-01 under the owner's delegation; the owner may override.* The rule above holds for an authority with [transactions](../Transactions/16-the-takeover-of-a-daemon.md) too. Until then the plan refused it (`TRANSACTION`), because B has frames in memory that no journal of B's has. That was no reason while A lives:

- **What B kept in memory of A's own work is never more than A's journal has.** A makes each grant, choice, result and phase of a transaction durable before it sends it. Only the data of a write of A's own goes ahead while its sync runs, and without its choice it decides nothing. B keeps them in case A is lost. Here A is not, so nobody has to write B's memory down (kind 34) or to read a disk for it (kind 35).
- **A alone selects and answers.** The certificate of each slot is durable in A's journal before B or a client hears of it. So A is the witness of its own work, and of what every other origin promised.
- **What can be missing is the end of B's own journal**, as without transactions, with the same three cases: a slot of B's is decided by its choice if a disk has it, has no effect if A never selected it, and waits if A did.

How the parts do it:

1. *The evidence.* The successor's evidence has the journals and the whole disks of A and C, the copies of B's journal, B's launches as ended, and the authority in a list of its own, `LostPartners`, beside `Lost`. `origintxn` holds the rest against that word (`lost_partner.go`): a disk of B in it, or both lost under one authority, is a contradiction; a missing disk of A or C waits. A's grants come from A's journal.
2. *The bytes.* Evidence with such an entry begins with version 3 (`HFSTAKE\x03`), all other with version 2 as before. A build of before refuses version 3 by its form. So that it does not come to that behind `C1`, a node says with its asks that it reads it (`AsksLast`), and one that does not is refused before anything is stopped (`OLDER_BUILD`).
3. *The start* is the later agreed one of A and C, by the same word as at a takeover.
4. *A goes on in its process, with new roles.* `V1` gives up the order, the view and the budget of the old authority also where a transaction was in the middle and had the view reserved. What became of it stands in the history that the successor begins with. A transaction that only waited had no effect and may be told so. One that was granted something is **not** told that: its caller gets no final answer from the old roles, asks again, and hears it from the new ones.
5. *The ordinary reader* of a survey (`survey.InputOf`) still gives no cut under an authority with transactions. Only `origintxn` decides there.

**What it is for.** Without B a volume with transactions stops all writing ([part 18 there](../Transactions/18-one-node-away.md), item 7). If B's disk is gone for good, this is the way on.

## What the owner looks at first

B's clients heard of a write once A had selected it. A read it from B's frames in its *memory* then, and its copy on the disk can be behind. So **before the promise A brings its copy of B's journal up to the last slot that it selected** (`selectedHere`), at `D5` and once more at `C1`, where it is stopped already. A copy that cannot be brought there refuses, and before `C1` nothing is closed for good.

- **A known wait.** If B was still up at `D1`, a frame can have left A's memory between that look and `D3`, because B had said that it was stored there. Then `D5` says `frame N is not in A's memory`, and the attempt waits with the gates stopped. Nothing is lost and nothing is closed for good. The way on is that of [an A that ends](#if-something-else-fails-meanwhile): B's node with its disk, and a takeover at C. So give the command once B is really down.
- **An A whose view contradicts the checkpoint on its disk** does not stay. The refusal names the takeover at C, which needs B's node up again.

## Who joins behind C1

A node that starts again [gets no right before its join record is at another node](11-broker-process.md#the-join-record-at-the-nodes), and at a takeover no new launch of the lost node joins behind `C1`. *The lost node here is B, not the sequencer.* If its new launch could join in the middle of the attempt, `C3` would not have it.

**Behind its own promise neither A nor C lets a new launch of B's node join under the authority that ends** (`JOINS_CLOSED`). As at a takeover, a record that is there is confirmed again, and a launch that this node told a controller of is let in.
A promises only for an attempt that it leads itself, so it knows which kind it is. C is not told by a field of a message: it makes the request of `D3` once more with trigger 7 and compares the digest with the one that its stored answer names (`participant.Store.ReplacesPartner`). So the message has not changed. A C with an older build is refused before anything is stopped (`OLDER_BUILD`).
A new launch of C may join, as before: a later command needs it. The rule is over at C once C promises a later attempt of another kind.

## If something else fails meanwhile

| What | Then |
| --- | --- |
| B's node starts again too early | It stays out, and its plan and status say `JOINS_CLOSED`. It comes back with `takeover-base` behind the end |
| C is lost too, and B is back with its disk | At A: `--owner-stays --lost-node C --supersede ATTEMPT`, [with B in the pair](25-a-third-node-given-up.md#if-something-else-fails-meanwhile) |
| C starts again, before `I4` | The attempt ends by the name of C's launch. Have the broker record the stop of C's guest, start it, and give the command at A again: `--owner-stays --stops-recorded --supersede ATTEMPT` |
| The daemon of A ends, before `I4` | The memory that made A the owner is gone, so no attempt with `--owner-stays` is possible any more. Bring B's node up. Then a [cold start](21-a-node-that-comes-back.md#the-cold-start) at C with A as the lost node: `--cold --supersede ATTEMPT --node-gone A`. It passes over the `JOINS_CLOSED` that B's node says of itself, as it names the attempt that closed the joins: with C's promise for the next one, C lets it join. If B still runs in the launch that the authority names, leave out `--cold`. With transactions a B that was started again also needs the file that `takeover-journals` writes [from A's disk](../Transactions/19-the-disk-of-the-lost-node.md) |
| One of the two ends between `I4` and the first write behind `V1` | etcd has the successor (`SUCCESSOR_ACTIVE`), and that is what a takeover ends then: B's node comes back with `takeover-base`, and the next command names the successor, and the node of A as the lost one ([part 21](21-a-node-that-comes-back.md#before-the-commit)) |
| A ends, and B's disk is gone for good | **No command opens the volume again.** A's node alone does not help, as its new launch is not the A of the authority. That was so before the attempt too. What is left is [accepted loss](04-rc14-rc15-rc04-accept-loss.md), which is no takeover |
| Etcd is away | It waits, as a takeover does |

## For the operator

1. Be sure that B is down and does not only hang. Know that behind `D3` the volume needs the daemon of A, or B's disk. If the pause does not suit now and the clients of C go on, wait: but the loss of A then costs an outage until B is back.
2. `takeover-plan` at A with B's node as the lost one. No block may stand there.
3. At A: `homelabfs takeover-start --config FILE --volume UUID --lost-node B --authority HASH --owner-stays`. Do not stop the daemons of A and C until it is over.
4. Write the approval that `replication-lag` at A asks for: the broker ends the guest of B, or proves that it has ended.
5. When it says `FINISHED`, bring B's node the two files of `takeover-base`, and only then start its daemon.

## What shows it

- *The rule:* the exhaustive model and the attacks in `internal/recovery/selection` and `internal/recovery/survey` (`lost_partner_test.go`).
- *Three real daemons with etcd* (`internal/daemoncli/takeoverowner_linux_test.go`): B lost under writes; the same change twice and then the loss of A; each refusal; a B that still runs; a C that was started again; A lost in the middle; a B that comes back too early; beside the snapshot barrier; and a mounted client that goes on. With transactions (`takeoverownertransactions_linux_test.go`): six under way as B is lost, more changes behind it than a view has room for, B's return and then the loss of A; and a mounted client.
- *Transactions over simulated disks* (`internal/normalnode/successor_runs_owner_test.go`): B cut at random messages, and four takeovers behind each other in which A stays or is lost.
- *Three FreeBSD VMs* (`TestLabRowNewPartnerThreeVMs`, row [`NewPartner`](../../lab/Native-suite.md)): B loses its power under writes, A stays, B comes back, and then A loses its power. With transactions: row `NewPartnerTransactions`, where a script asks for one after the other at A meanwhile.
- Independent reviews, two without and two with transactions. The first found that a new launch of B could join behind `C1`; the rule above is the cure.

**It does not show:** a lab host; how long the pause is on real hardware; several volumes in one closure.

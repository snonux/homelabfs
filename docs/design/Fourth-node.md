# A fourth node

> **What:** the order in which a fourth node is built, each slice useful or at least safe alone, and what each one leaves closed. Tasks `n15` and `nr3`.
> **When:** before work on a cluster of four nodes, `authority-first --d`, `ADMIT` or `PLACEMENT`.
> **Sections:** What a fourth node is; The order; Slice 1; Slice 2; How a node is taken in; What a takeover needs of D; Open. The text decides; the rules of a move are in [Takeover part 17](../spec/Takeover/17-moving-a-replica.md).

*Decided 2027-01-01 under the owner's delegation, the safest default each time; the owner may override.* It is not said yet whether this belongs to the first version, so nothing else waits for it. A node that is dead, or a machine that is to be replaced, **needs none of this:** the new one takes over the ID ([Takeover part 24](../spec/Takeover/24-a-new-disk.md)).

## What a fourth node is

The roles: **A** sequencer, **B** its partner, **C** the third node, **D** the fourth. The volume keeps *three* copies, at A, B and C. D is admitted, so its clients read and write, and it keeps no copy. A write of D is acknowledged by the same rule as one of C: it is on D's own disk and in A's memory. From there it goes to the three copies.

So D brings clients on a fourth machine, and no more safety. More safety against the loss of a machine comes only with the last slice, when a copy can move to D.

## The order

Each slice is merged alone. Until its own slice comes, each thing refuses four nodes by name, and before anything is stopped or written.

| # | Slice | What refuses until then |
| --- | --- | --- |
| 1 | **Built.** The core with four nodes, and the commands that make a first authority of them | - |
| 2 | **Built.** The ordered formation, and the registration in etcd | - |
| 3 | A takeover of four nodes, and by it a D or a C that starts again with its data | `all_origin_takeover` in `checkFourthKeys`; `COPIES` in `takeover-plan` and in the controller's look |
| 4 | The lab mount at D | the other keys of `checkFourthKeys`; `Authorizer.Install` with a frontend |
| 5 | `ADMIT`: D is taken into a volume that has three nodes and runs | there is no command |
| 6 | `PLACEMENT`: a copy moves from C to D | there is no command |

*Why in this order, and not the admission first:* an admission of a node with which nothing else works would take a healthy volume into a state that has no takeover. Whoever begins with four nodes on a disposable volume risks nothing, and each later slice is tried on it.

## Slice 1

- **Nothing in the core had to change.** With four real daemons on one host D writes and reads, its journal is byte for byte at A, B and C, and it keeps no copy of anybody. If D or B is away between two writes, the others go on (`fourth_node_test.go`).
- `authority-first` takes `--d`, a fourth configuration or identity file. The static registry has to have four nodes then. Three files of such a registry would have passed for all of it, so a node there writes its identity file in format 3, and each command takes only the format that fits the number of its files.
- **Such a volume is for trials only.** It has no takeover, no later start of a node, no mount, no transactions, no retirement and no checkpoints: `authority-first` refuses a daemon that has one of these keys.
- *As with three nodes:* a D that is cut off in the middle of its own write stops the writes of all, since its slot stays open. Without a takeover that is for good.

## Slice 2

- `authority-first --ordered --d` and `authority-first-identity --ordered` take the fourth node, `authority-register` writes a registry of four nodes and three copies to etcd, and the formation by the exchange directory has four members. Nobody serves before **each of the four** has given its word, D too: D may have data of an earlier life like any other. An identity file of such a node has format 4.
- **Its use comes with slice 3:** a formation through etcd is what a takeover needs. Until then such a volume takes no client at all, as the ordered port without a lab mount never did.
- **No return by the ordered port.** With three nodes C comes back by it without a takeover ([part 20](../spec/Takeover/20-return-above-a-floor.md)). A seals the history of C's old launch there, and that seal accounts for each slot of the volume: those of C, and under narrow conditions those of B. With four there are two nodes that write and keep no right of the pair, so each slot of the other one would be a contradiction. A trial showed it: A refused, and the returning node stayed out. Since a failed return is final, A now takes no such return, for C or for D (`restartScopeLocked`). The node that starts again writes its first note of a return, waits with the reason `exclusion`, and says nothing of the fourth node as the cause.
- *Decided:* not to extend that seal. It is the way of volumes without a takeover, and the two exclude each other. Where a takeover is possible, a node that starts again gets its right by an attempt, also if A and B are healthy ([part 23](../spec/Takeover/23-a-new-partner.md)). So slice 3 gives it to D and C.

## How a node is taken in

Two ways were compared for slice 5.

1. *The steps `I6` to `I8` of [part 3](../spec/Takeover/03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3).* A stops new grants only, and there is nearly no pause. It needs five new messages, sessions with a node outside of S, and kinds 28 and 29 at a serving node.
2. *The steps of a takeover that exist, with an A that stays* (`--owner-stays`, [part 23](../spec/Takeover/23-a-new-partner.md)). It has a pause of minutes. The close, the survey, the successor and the new rights of an A in its running process are all there and reviewed.

**Chosen for a first version: the second.** D needs no session before the commit: it holds nothing that a survey could ask for. It gets the successor and its base as files, like a node on a new disk. What is new is that nobody is lost in such an attempt, and that the successor has one node more. The first way stays the plan for a later version, as part 17 has it.

## What a takeover needs of D

*Read, not built (slice 3).* An acknowledged write of D can be on D's disk and in A's memory alone. If A is lost, the survey has to have D's journal up to its end, or that write is gone. So D is asked for its promise, its stop and its report like a node of the pair. D has no copies, so it never leads, and is never A or B of the successor. B and C are replicas: they bring themselves what their copies of D's journal lack, and both keep D's report.

- **If D is away in a takeover, the attempt waits.** It is not passed over: nobody can know what D alone had. A person can say that D is gone for good; then it is a second loss, by the rules of [accepted loss](../spec/Takeover/04-rc14-rc15-rc04-accept-loss.md).
- This is the price of a fourth node that the operator has to know: **the loss of A and D together can lose writes of D's clients,** and a takeover needs D's disk.

## Open

- Whether D's journal on its own disk may be trimmed by the rule of the three copies. It looks so by the code (`retention.Trim` takes the replicas), and is to be shown in slice 3.
- The bounds that hold three: the facts of a takeover and the allowlist of the broker ([list](../spec/Takeover/17-moving-a-replica.md#where-the-code-knows-three-nodes-only)).

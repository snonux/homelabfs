# One node away while the others serve: `hfs-lab node-down` and `node-up`

> **What:** the harness for the maintenance of one node of three: it gives the node's role away, stops its daemon and its guest in order, and brings the node back whole, while the other two serve; for disposable volumes only.
> **When:** before a guest or a host goes down for a while on purpose, and before you change that harness. On real hosts: [runbook 10](lab/Runbooks/10-one-node-away.md). To switch all off: [the power-off](Power-cycle-harness.md).
> **Sections:** State; Which node, and what its users see; What it does; The manifest; The next node; Several volumes; How a call ends; Decided; Not shown.

## State

Built 2027-01-01 (`internal/labrunner/powercycle`, `node.go`), on the parts of the [power-off](Power-cycle-harness.md): the same manifest with one field more, the same state file, the same endings. Nothing calls it by itself, and no daemon knows of it.
Tried with a fake cluster, and in three FreeBSD VMs with a Linux client that writes (`TestLabOneNodeAwayThreeVMs`). **Never on a real host.**

That test passed on 2027-01-01 in 76 minutes, in emulated VMs without KVM. Every node was away, and the client found each confirmed write. On real hosts only the order of these times says something:

| Away | As | Until it is down | Until all is whole again |
|---|---|---|---|
| second node | partner, by the first takeover of the volume | 9 min | 4 min |
| second node once more | third one, without a takeover | 3 min | 6 min |
| third node | partner | 24 min | 4 min |
| first node | sequencer | 8 min | 4 min |

Most of it is the takeover: 5, 20 and 5 minutes. In the long one every step took about four times as long, at both nodes that stayed. The client had written longer before it than before the two others (20 minutes since the last takeover, and 12 before the third one), and a takeover grows with the writes that it has to read. That this is the whole reason is likely and was not measured.

**Two volumes** on the same three guests, with their roles on other nodes (`TestLabTwoVolumesPowerThreeVMs`, passed on 2027-01-02 in 93 minutes): the second node went in 8 minutes and was whole again in 5, then the first one in 12 and 5, with one stop of the guest for both volumes each time. Then both were powered off together in 5 minutes, and served again 17 minutes after the start began.

## Which node, and what its users see

At any time the nodes have these roles. `power-status` and each report say them under `roles`.

| The node is | What has to happen first | Its clients | The others' clients |
|---|---|---|---|
| the **third** one, which only keeps copies | nothing: it ends and comes back | has none | notice nothing |
| the **partner** | a takeover in which the sequencer stays and the third node becomes the partner ([`--owner-stays`](spec/Takeover/23-a-new-partner.md)) | move to the third node | wait as long as the takeover takes |
| the **sequencer** | a takeover: the partner becomes the sequencer, and the third node the partner | move to the third node | those of the partner move too, as a sequencer serves none; those of the third node wait |

- **Before the first takeover of a volume, and before the first one behind a rollback, the third node cannot go first** (`found.taken_over` of `takeover-plan` is false). The authority names no launch of it, and a second one gets nothing until a takeover. `node-down` refuses it by name. Maintain another node first; from then on any order works.
- **A node that comes back is the third one.** So it can go again at once without a pause, as often as the work needs it.
- **While it is away the volume bears no other loss:** each write is on two disks, as always, and those are all that run. Losing the partner then stops the writes, and losing the sequencer needs the node back. So keep it short, and never begin with a second node before `NODE_WHOLE`. `node-down` refuses a cluster that is not whole.
- **A volume with transactions** can take no writes while a node is away ([why, and the bound](spec/Transactions/18-one-node-away.md)). `node-down` refuses it unless the manifest says `"writes_stop": true`.

**Only a new program, and no guest goes down?** Then [the upgrade](Upgrade.md) has a shorter order: the daemons of two nodes start again in their living guests, and one takeover serves for all three, with one pause. It has fewer whole copies meanwhile, which is right for minutes and not for hours.

## What it does

```
hfs-lab power-check  -manifest FILE                the SHA-256 of the manifest, once it is complete
hfs-lab node-down    -manifest FILE -sha256 HASH   [-remaining 90s] [-again NAME,...]
hfs-lab node-up      -manifest FILE -sha256 HASH   [-remaining 90s] [-again NAME,...]
hfs-lab power-status -manifest FILE                where the run is, and what runs; changes nothing
```

| Phase | What is done, and what must be so before the next one |
|---|---|
| `PLANNED` | Looks only. All targets run, the daemons have the volume of the manifest, no takeover is at work, no node has anything against itself in its status, and the `plan` has no block and names the roles of the manifest. If the node has a role, **both others are asked for a plan**: what stands against one of them shows in no other plan. And there has to be time for all of it, up to the end of the takeover |
| `QUIESCING` | The clients that have to move end their programs and unmount. The others go on |
| `DRAINING` | Waits until all that was written up to now is on all three disks. What the other clients write meanwhile is on two when they hear of it, as always. The daemons all run, whatever happens here |
| `NODE_STOPPING` | The roles, the status of each, the plans and the time once more, for every volume before the first stop: both others in the launch of the beginning, and no client that has to move is back. Then the daemon ends. **The guest stays up,** unless the node is the third one: then it is asked to shut down, with 120 s and without force, once the two others have said again that they serve |
| `RECOVERING` | `takeover-start`, once. A person approves, and the fence broker stops the guest of the node. A stop of anything else ends the call. Not for the third node |
| `OPENING` | The clients that had to move mount at the new partner, and look for what was confirmed to them. Not for the third node |
| `NODE_DOWN` | The daemon and the guest are down, the pair serves, its daemons name the new roles, and all clients run. **Now the work on the node can begin.** Its guest may be started and stopped as often as it takes, by the launch guard, with its daemon off |
| `NODE_STARTING` | The guest, in a new launch. One that the broker stopped needs the grant of a person. One that runs already is taken as it is |
| `RETURNING` | The files of `takeover-base` behind a takeover, the daemon, and the wait until all that the pair has is on this disk too. A disk that is older than at the stop ends the call, as far as the node names its journals |
| `NODE_WHOLE` | All three run and have their sessions, the pair still serves, and a plan at this node finds nothing against it but the old names in the command: it could have a part in the next takeover |

## The manifest

As for [the power-off](Power-cycle-harness.md#the-manifest), with these differences:

- `"maintain": "UUID"`, the node that goes. The roles of the daemons are `sequencer`, `partner` and `third`, those of today.
- A client has a `node`, where it is mounted now.
- **A target has only the commands that are used.** One that stays up has no command that stops it, and a manifest that names one is refused.

| Target | Commands |
|---|---|
| etcd, and the guests that stay | `observe` |
| a client that stays: one at the third node, and every one if the third node goes | `observe` |
| a client that moves | `observe`, `stop` at the old node, `start` **at the third node**, and `verify` if there is one |
| the daemons that stay | `observe`, `status`; `plan` too if the node that goes has a role |
| the daemon that goes | `observe`, `status`, `stop`, `start`, `plan`; if it has a role `join` too: the two files of `takeover-base`, from a node that serves |
| its guest | `observe`, `start`; `stop` only for the third node |
| the daemon that leads: the sequencer if the partner goes, the third node if the sequencer goes | `takeover` too |

- `takeover` for the sequencer: `homelabfs takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH --stops-recorded`. For the partner the same with `--owner-stays`.
  `--stops-recorded` is the word of a person that the broker recorded each end of a guest, or that its launch guard started the guest again. It is true as long as every guest starts through the guard. If it is not, the attempt waits with the volume closed.
- `plan` has the same three names at each node; if the third node goes, with the sequencer as the lost one. At the third node a plan about the partner says `LOST_NODE_NOT_A`, and that alone is no block here.
- `seconds` has to be enough for the limits of everything up to the end of the takeover. A call with less time left, also by `-remaining`, stops no daemon; one that goes on behind `PLANNED` may still close clients.
- `observe` of a client must not call the server, or it hangs while the pair is stopped: read `/proc/mounts`, and do not ask `mountpoint` or `df`.

## The next node

The roles and the authority are others then, so the next node needs a manifest of its own, with a new `run`, a new `state_dir` and the `roles` of the last report. The hash of the authority is `found.authority` of `takeover-plan`.
**The guest that came back has a new launch.** The fence broker needs it in its inventory, and its enrolment, before another node goes ([runbook 06, steps 10 and 11](lab/Runbooks/06-takeover.md#2-the-order-from-nothing-to-a-first-takeover)). The harness cannot see either, and without them the next takeover waits with the volume closed.
From A, B, C the three go in this order with two or three pauses:

| Goes | Roles before | Roles behind | A pause for the clients |
|---|---|---|---|
| B, the partner | A, B, C | A, C, B | yes |
| C, the partner now | A, C, B | A, B, C | yes |
| A, the sequencer | A, B, C | B, C, A | yes |

## Several volumes

With `also` and a `volume` at each daemon and client, as for [the power-off](Power-cycle-harness.md#several-volumes), one manifest takes all volumes whose daemons are on the node. Here they **may have different roles there**: only this one guest ends, so no volume loses another node by it.
First the daemons of all volumes on the node end. Then each volume for which it was the sequencer or the partner is taken over, beside each other, and the broker stops the guest once. If it is the third node for all, nobody is taken over.
`plan`, `takeover` and the clients that move are those of each volume by its own roles. A volume that is left out loses its node without a word, so a second reader compares `also` with what runs in the guest.

If one volume cannot go, as it is not whole or was never taken over and has its third node there, none goes. What changes in the seconds between the stops of two volumes can still hold the second one, and the first waits for it: the broker stops the guest of both.

## How a call ends

As [there](Power-cycle-harness.md#how-a-call-ends): `INCOMPLETE(deadline)`, `WAITING`, `NEEDS_OPERATOR`, and the same call goes on from what it finds. `drained: true` says that all that was written before the clients that move were closed was on all three disks before the stop. What the others wrote behind that was on two, as always.

| What happened | Then |
|---|---|
| Nothing was stopped yet, and the maintenance is off | Mount the clients that were closed again, by hand. The run needs no end |
| The guest of a node with a role ended by itself before the broker stopped it | The takeover waits, with the volume closed: an end that nobody saw proves nothing. Start the guest again through the launch guard, without its daemon, and give `node-down -again GUEST` |
| A plan says `WAITING(...)`, `DISK_HANGS` or that etcd did not answer | It is asked again for at most the limit of a daemon: one look at a disk can be too short for its journals, and the next one goes on from there. Any other block ends the call at once |
| The daemon ended and the takeover is refused | There is no way back: a daemon that ended gets its role never again. The report names what stands against the takeover; end that, and give the same call again. Both plans were clean right before the stop, so it is something new |
| The daemon ended only after its time, and a client was back by then | The run goes on and is not `drained`. At `OPENING` it names the client: it had no server to end with, so unmount it by hand, and call again |
| The daemon of the third node has ended, and then another node goes away | Its guest is left running, and `node-up` refuses too. Start the daemon again in its guest by hand, bring the other node back, and begin a new run |
| One of the pair went down in the takeover | [The table of part 23](spec/Takeover/23-a-new-partner.md#if-something-else-fails-meanwhile) for the partner, [runbook 08](lab/Runbooks/08-power-off-and-on.md#when-it-stops) for the sequencer |
| The node does not come back, or its disk is gone | The run stays at `NODE_DOWN` and the pair serves. [A new disk](design/Fill-an-older-disk.md), and then by hand |
| The daemon started with its guest, before its files were there | `node-up` refuses. End it, and call again |

## Decided

Under the owner's delegation, the safest default each time; the owner may override.

1. **The role goes first, and comes back to nobody.** The [spec](spec/Power-lifecycle.md#rolling-isolated-maintenance) allows no failback by itself. A takeover for each node with a role costs a pause each, and keeps three copies before each step.
2. **The broker ends the guest of a node with a role.** A guest that shuts down by itself is no proof, and the takeover would wait for one.
3. **The clients that stay go on through the drain.** So the drain has no one end for the whole cluster, as the one of a power-off has: it takes where each journal ended when the movers were closed, and waits until that much is everywhere.
4. **All of the cluster must be whole, or nothing begins,** also if the node that goes is the one that is ill. Such a node is a case for a takeover, and not for maintenance.
5. **All volumes of the node, or none.** What would stop one of them is looked for in all before the first effect.

## Not shown

- A real host, and how long a pause is there. The approval of a person is in each pause.
- etcd on a node that goes: the harness looks that each member runs, and knows nothing of a quorum without one.
- A volume with transactions, and more than two volumes.

## See also

[Upgrade three nodes without a full stop](Upgrade.md), where each daemon only changes its program.

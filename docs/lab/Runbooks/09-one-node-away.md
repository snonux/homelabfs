# Runbook 09: take one node out for maintenance and bring it back

> **What:** the drill on real hosts: each of the three guests goes down once, one behind the other, and a client writes meanwhile.
> **When:** once runbook 08 has passed on the same hosts; for an agent that has only this repository.
> **Sections:** State; What you need; The commands of the manifest; The run; When it stops; Evidence and report.
> This summary is not normative; the text below decides, and for the harness [its page](../../One-node-away.md) decides.

Read [01, before every run](01-before-every-run.md), [the page](../../One-node-away.md) and [runbook 08](08-power-off-and-on.md) first. They are not repeated here.

## State

**Nothing of it ran on a real host.** In VMs `TestLabOneNodeAwayThreeVMs` does the whole of it; run it first on a machine with KVM: the head of `tools/cloud/takeover.sh` says how. What blocks runbook 08 blocks this one. **Never on f3 while it carries `r2`.**

## What you need

- All of [runbook 08, "What you need"](08-power-off-and-on.md#what-you-need), on a volume that is whole: three nodes that run and have their sessions.
- The person who approves and gives the grant, for the time of each `RECOVERING` and each `NODE_STARTING`.
- A client that writes at C all the time, and one more mount at the node that serves clients beside C, if there is one.
- All volumes with a daemon in these guests are in the manifest ([several volumes](../../One-node-away.md#several-volumes)).
- The sheet says for each node in turn: who is the sequencer, the partner and the third one **before** it.

## The commands of the manifest

One manifest for each node, and only once the node before is `NODE_WHOLE`: the roles and the authority are others then. The scripts are those of [runbook 08](08-power-off-and-on.md#the-commands-of-the-manifest). What differs:

| Target | Command |
|---|---|
| client `observe` | from `/proc/mounts` alone. Anything that asks the server hangs in the takeover |
| client `start` | mounts at the node that is the **third** one in this manifest, and not where it was |
| `takeover` | `homelabfs takeover-start --config FILE --volume UUID --lost-node UUID --authority HASH --stops-recorded`, and `--owner-stays` too if the partner goes. The hash is `found.authority` of `takeover-plan`, asked today |
| `plan` | `takeover-plan` with the same three names, at all three nodes; if the third one goes, at that node alone |
| `join` | as there, but `takeover-base` is asked at a node that serves now: at the third one of this manifest |
| guest `start` | as there. For a guest of which `hfs-fence grant` says that it needs one it does nothing, and a person starts it |

## The run

Do this for B, then for C, then for A.

1. Write the manifest. `hfs-lab power-check -manifest FILE`; a second reader reads every command and every script, and writes the SHA-256 onto the sheet.
2. The client has written for five minutes. `hfs-lab node-down -manifest FILE -sha256 HASH`.
3. At `RECOVERING` the harness names each approval that is waited for. Approve and carry [as in runbook 06, section 3](06-takeover.md#3-one-takeover), steps 4 to 7. **Exactly one is for the launch in which the guest of this node runs, and one is enough:** the file of the first question, which still says `stop false`, serves for the stop behind it if it names this launch. So compare the launch of **every** file with `ran` in `power.json`, whatever `stop` says. One that is the launch of another guest that runs: do not approve, that is a FAIL.
4. It must end with 0, `NODE_DOWN` and `drained: true`, and `roles` as [the table](../../One-node-away.md#the-next-node) says. Look on the host: this guest is `Stopped`, the two others run.
5. The client writes for ten minutes more. That is the maintenance. Write down how long the client waited in step 3.
6. `hfs-lab node-up -manifest FILE -sha256 HASH`. It ends in `NODE_STARTING`, as the guest needs a grant: do steps 1 to 4 of [A's return](06-takeover.md#3-one-takeover) for it, then give `node-up` again, with `-again` and the name of the guest if it says that three tries showed nothing.
7. It must end with 0 and `NODE_WHOLE`. Then the inventory and the enrolment of this launch ([steps 10 and 11](06-takeover.md#2-the-order-from-nothing-to-a-first-takeover)): the next takeover needs them.
8. The client writes for five minutes, and compares all with its list.

Behind B once more, before C: `node-down` and `node-up` for B as the **third** node. No takeover, no approval; the client at C must not notice it at all. It may need the grant of step 6 again.

PASS is: each step as it says, for all three nodes; every confirmed write is there; the client waited only in step 3; one approved stop for each takeover; nothing ended by force.

## When it stops

- As in [runbook 08](08-power-off-and-on.md#when-it-stops), and [the table of the page](../../One-node-away.md#how-a-call-ends).
- **Never begin with the next node** because this one takes too long. A run that stays at `NODE_DOWN` has a volume that serves with two copies: bring this node back first.

## Evidence and report

As in [runbook 08](08-power-off-and-on.md#evidence-and-report), for each of the nodes, with the time of each pause. One dated line in `docs/todo-notes/mv3.md`, and the line of the table in [Runbooks](../Runbooks.md).

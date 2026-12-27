# Ownership, fencing and takeover, part 17: moving a replica beside a takeover

> **What:** what the rules of a takeover (parts 12 to 16, task `ad5`) mean for the admission of a node and the move of a replica (`nr3`). It completes the [nr3 section of part 3](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3) of 2026-12-13, which is older than they are.
> **When:** before wiring a `PLACEMENT` or `ADMIT` attempt (`n15`), or changing the right `SequencerGate`, the point of no return or a re-install. Roles as there: A sequencer, B its partner, X the node that leaves R(V), D the one that joins.
> **Sections:** What replaces what; What `I6` stops; The point of no return; Who runs the attempt; A restart of A; Between `I3` and `I4`; Transactions; What the model shows; Conditions for `n15`. This summary is not normative; the text below decides.

Specification and model, 2026-12-27. **Nothing here is built;** `internal/recovery/placement` is still as part 3 describes it, and nothing in a daemon calls it. *Decided 2026-12-27 under the owner's delegation; the owner may override.*

## What replaces what

| Text of part 3 | Now |
| --- | --- |
| "`I6`: A quiesces grants of all origins", without saying by which right | [What `I6` stops](#what-i6-stops): new grants only, not what `D3` stops |
| "From A's `I6` answer on the attempt only rolls forward"; a re-install only past a completed `I6` | [The point of no return](#the-point-of-no-return) is the INTENT of `I6` |
| "A controller crash at any step resumes by the failpoint table" | [Who runs the attempt](#who-runs-the-attempt): a restarted controller does not go on |
| `placement.Gate` "is in memory only; a wiring must persist it across a restart of A" | [A restart of A](#a-restart-of-a): it need not |

Where the two differ, this part decides. All else in part 3 stands.

## What `I6` stops

`D3` stops the rights of a launch for good, publication included ([part 14](14-the-rights-of-a-serving-node.md#the-sequencers-gate)). `I6` must not be that stop. A has to stay A: it still finishes the slot at the head (`I7`), and serves under the successor.

1. **`I6` stops one thing: a new grant.** From then on A reserves no slot and writes no grant, for no origin, its own included. It is a stop of its own beside `SequencerGate`, and it is asked in the same place: inside the stream lock, before the reservation.
2. **All else of A goes on** under its rights: acceptance, selection, publication, the repeats, answers and reads. A slot that has its grant so comes to its end. A request without a grant waits or hears `Unavailable`, never that it is done.
3. **The answer comes after the last grant.** A step that is granting when the stop comes ends first. Then A names its [issued frontier](14-the-rights-of-a-serving-node.md#the-issued-frontier) by the rules there, and the head slot. After a grant with an uncertain end there is no frontier and no answer. Only a restart of A ends that, and so the crash path.
4. **b is fixed when nothing is open:** every granted slot is published or resolved. No slot is published under the old authority after b.
5. **The old rights end at `I8`,** when A keeps the promise: its floor closes the old authority, with reads and choices. From there until A has installed the successor (`I3`) and `V1` has come, the volume answers nobody. This is the pause that users notice, so nothing slow may stand in it. `P1` and `P2` are over by then.
6. **`V1` lifts no stop.** The stop belongs to the old authority and ends with it. The successor has [rights of its own](14-the-rights-of-a-serving-node.md#the-rights-are-made-at-the-install), made at its install, and `V1` lets A grant under them. That holds for a re-install too: same R and S, but another authority. So nobody can lift a gate by a late message of an attempt that is over.

*Not chosen:* `D3` with a way back. It would break "nothing but a successor opens a gate" for each takeover, to spare one check here.

## The point of no return

**It is the INTENT of `I6` in the controller's log,** not A's answer. The answer can be late or lost while A has stopped granting.

- **Before the INTENT** an attempt may end by itself. No gate was touched, and the next plan can start.
- **From the INTENT on** it goes on to `V1` or is superseded: by the crash path, by `PARTNER`, or by a re-install. It never just ends. Else A's gate stays shut and no attempt is left whose `V1` could end that.
- **A re-install is admitted from the INTENT on,** against a `PLACEMENT` or an `ADMIT` attempt, whether D is lost or well.
- **Each superseder with a living A runs its own `I6`.** It finds the gate shut or shuts it, and takes its own b from A's answer to *it*, never from the older attempt.

*In the code:* `placement.PastQuiesce` and `Live.Quiesced` count a completed `I6` only, so a re-install after a lost answer is refused. `endsBeforeQuiesce` ends an attempt that has no answer yet. That one is harmless: it does so only if A or B is gone, and what follows then takes the gate over.

## Who runs the attempt

- **Only the daemon of A runs a `PLACEMENT` or `ADMIT` attempt,** a re-install included. Elsewhere the plan is refused before anything is written.
- **Why:** a node answers only the [launch that made the reservation](12-participant-messages.md#who-may-ask), so the attempt of a restarted controller goes no further. On X or D such a restart after `I6` would leave a healthy A that grants nothing, until a person comes. At A it costs nothing more: when A's launch ends, the crash path is needed anyway.
- **It starts by an operator's command,** never by itself. That is as in part 3.
- The controller asks its own node [through the same door](12-participant-messages.md#the-one-door) as every other.

*Not chosen:* any node of S, as for a takeover. There A is lost, so it cannot be A. Here A lives, or there is no move.

## A restart of A

**No restart makes a node A again** ([part 15](15-the-status-of-a-takeover.md#why-a-node-holds)): the authority names the launch. So the new launch grants nothing, whatever it remembers of a gate, and the stop of `I6` need not be on disk. What follows is the crash path from the *activated* authority:

| A's launch ends | Predecessor | R(V) |
| --- | --- | --- |
| before `I4` | the old authority | with X, without D |
| after `I4` | the new one | with D, without X; X still has its bytes |
| `I4` unknown | what a linearizable read of `activations/<volume>` says | as above |

`I4` and the reservation of a crash attempt cannot both win: `I4` commits only while the reservation still names its own attempt.

## Between `I3` and `I4`

A, B, D and others may have the successor installed while etcd still names the old authority. Such a successor gives nobody a right to be served, for A grants nothing under it before `V1`. But the node made rights for it.

- **A takeover that comes now names the old authority as predecessor,** since that is the activated one. A node must be able to answer for it although another one is installed. [Rule 3 of the door](16-the-steps-at-a-serving-node.md#the-door-of-a-serving-node) speaks of the installed authority only, so today it could not.
- **Its stop and its close cover both:** the rights under the old authority, and those under every successor that this node installed and that was never activated. Counting only the first would leave the choice right under the other one open.
- **On disk the successor stands beside the old one** and is used at a start only if etcd's activation names it. That is slice T18 of the [design](../../design/Takeover-in-the-daemon.md#slices), for moves too.

A takeover of its own meets the same if its second attempt comes between `I3` and `I4`.

## Transactions

A run of the [transaction service](14-the-rights-of-a-serving-node.md#the-transaction-service) has several slots, and a stop between two of its grants ends that service until A starts anew. That would turn a move into a takeover.

**First version: refused.** A plan for a closure whose A can have runs is refused before the reservation. Later `I6` has to wait for the end of a run that has a grant, let that run have its other grants, and begin no new one. A wait for a cache domain inside a run can last for ever, so that needs a limit *before* the INTENT.

## What the model shows

[`Placement.tla`](../../../spec/tla/Placement-results.md) has these rules since 2026-12-27: `I6` in three steps (asked, shut, answered), attempts that end before it, a re-install with D lost or well, and `PARTNER` with a cut of its own.

| Rule | Invariant | Without it |
| --- | --- | --- |
| No slot under the old authority after b | `CutSafety` | `NegativeReopen`: a superseded attempt lifts the gate, C writes, and the slot is missing in the successor's cut |
| A shut gate has a live attempt | `GateSafety` | `NegativeEndAsked`: an attempt ends after A shut the gate and before the answer |

The model has one step for a slot, so it does not show rules 2 and 3 of `I6`. It has no transactions, no restart of A, and no rights under an authority that was installed and not activated.

## Conditions for `n15`

| # | Condition | Before |
| --- | --- | --- |
| N1 | The stop of new grants is a stop of its own, asked at each place where A grants, phase grants of runs included; `TestWhoAsksTheStreamOfA` names it | `I6` has a caller |
| N2 | `PastQuiesce`, `Live.Quiesced` and the end before `I6` go by the INTENT; a test loses the answer of `I6` and re-installs | an operator's command exists |
| N3 | A plan is refused at every node but A, and for a closure that can have runs | the same |
| N4 | A node answers a takeover for the activated predecessor while an unactivated successor is installed, and closes the rights under both | `I3` of any attempt has a caller |
| N5 | Messages for `P1`, `P2`, `I6`, `I7` and `I8`. The takeover session knows four steps and the triggers 1 and 3 only. At `ADMIT` D is not in S, so it has no normal session with A | the first message |
| N6 | The pause from `I8` to `V1` is measured, with D slow and D gone | a lab window |

Open from part 3, unchanged: a receiver that stages outside R(V) while it checks against the predecessor, and the cuts of the streams in the request of `P2`.

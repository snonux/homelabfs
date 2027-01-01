# Ownership, fencing and takeover, part 17: moving a replica beside a takeover

> **What:** what the rules of a takeover (parts 12 to 16, task `ad5`) mean for the admission of a node and the move of a replica (`nr3`). It completes the [nr3 section of part 3](03-fr3-promotion-and-admission.md#joint-node-and-replica-set-admission-nr3) of 2026-12-13, which is older than they are.
> **When:** before wiring a `PLACEMENT` or `ADMIT` attempt (`n15`), or changing the right `SequencerGate`, the point of no return or a re-install. Roles as there: A sequencer, B its partner, X the node that leaves R(V), D the one that joins.
> **Sections:** What replaces what; What `I6` stops; The point of no return (and what is asked before it); Who runs the attempt; A restart of A; Between `I3` and `I4`; After `I4`; Transactions; What the model shows; Conditions for `n15`. This summary is not normative; the text below decides.

Specification and model, 2026-12-27, with the findings of an independent review of the same day. **Nothing in a daemon does this.** The unwired `internal/recovery/placement` keeps N2, N7 and N8 since the same day; else it is still as part 3 describes it. A's own node can stop its grants and answer `I6` since 2026-12-29 (N1, N7), and nobody asks it. *Decided 2026-12-27 under the owner's delegation; the owner may override.*

## What replaces what

| Text of part 3 | Now |
| --- | --- |
| "`I6`: A quiesces grants of all origins", without saying by which right | [What `I6` stops](#what-i6-stops): new grants only, not what `D3` stops |
| "From A's `I6` answer on the attempt only rolls forward"; a re-install only past a completed `I6` | [The point of no return](#the-point-of-no-return) is the INTENT of `I6` |
| "A controller crash at any step resumes by the failpoint table" | [Who runs the attempt](#who-runs-the-attempt): a restarted controller does not go on |
| `placement.Gate` "is in memory only; a wiring must persist it across a restart of A" | [A restart of A](#a-restart-of-a): it need not |
| "only the holder's `V1` reopens it", of A's gate | [What `I6` stops](#what-i6-stops), rule 7: nothing opens a stop. It ends with the authority that it belongs to |
| "`I3` is also offered, best effort, to every other reachable node" | [After `I4`](#after-i4): the offer is repeated |

Where the two differ, this part decides. All else in part 3 stands.

## What `I6` stops

`D3` stops the rights of a launch for good, publication included ([part 14](14-the-rights-of-a-serving-node.md#the-sequencers-gate)). `I6` must not be that stop. A has to stay A: it still finishes the slot at the head (`I7`), and serves under the successor.

1. **`I6` stops one thing: a new grant.** From then on A reserves no slot and writes no grant, for no origin, its own included. It is a stop of its own beside `SequencerGate`, and it is asked in the same place: inside the stream lock, before the reservation.
2. **All else of A goes on** under its rights: acceptance, selection, publication, the repeats, answers and reads. A slot that has its grant so comes to its end. A request without a grant waits or hears `Unavailable`, never that it is done.
3. **The answer comes when A's own open slot has ended too.** A step that is granting when the stop comes ends first. If the slot at the head is then one of A's own, A answers after it is published or resolved, not before: `I7` asks another origin only, and a move has no `L2`. So the answer names the [issued frontier](14-the-rights-of-a-serving-node.md#the-issued-frontier) by the rules there, and at most a head slot of another origin. After a grant with an uncertain end there is no frontier and no answer. Only a restart of A ends that, and so the crash path.
4. **b is fixed when nothing is open:** every granted slot is published or resolved. No slot is published under the old authority after b.
5. **The controller checks that.** The highest serial over the cuts of all member volumes must be the issued frontier (slots are numbered over the whole closure, so no other cut is higher). That holds after `I7` too: a slot without effect has a selection as well, and b names it. Without this check a write that A acknowledged after its answer would be missing on D and in the successor's base, and its serial could be given out again.
   **At `PARTNER` one slot is excepted from rules 3 and 5: an unretained head of A's own.** B can be lost with it open, and it is published only at the `V1` of `PARTNER`, so an A that waited for it would wait for ever. A answers with it still open; `L2` has settled it before, as [part 6](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b) says. All else in them holds there too, also that an uncertain grant gives no answer.
6. **The old rights end at `I8`,** when A keeps the promise: its floor closes the old authority, with reads and choices. From there until A has installed the successor (`I3`) and `V1` has come, the volume answers nobody. This is the pause that users notice. In an attempt that goes well nothing slow stands in it, for `P1` and `P2` are over by then.
   **If B is lost in it, the pause is long:** `PARTNER` copies the history to a new B before its own `I6`, and it counts on an A that serves meanwhile ([part 6](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b)). This A does not, and its normal sessions are over. No text says yet over which session the new B is filled then (N5).
7. **`V1` lifts no stop.** The stop belongs to the authority that the message of `I6` names, and ends with it. The successor has [rights of its own](14-the-rights-of-a-serving-node.md#the-rights-are-made-at-the-install), made at its install, and `V1` lets A grant under them. That holds for a re-install too: same R and S, but another authority. So a late message of an attempt that is over can neither lift a stop nor shut the gate of the successor.

*In the code* (N1, N7): the stop is part of the count of A's grants under one authority (`sequencer.Issued.Stop`), of which there is one for the life of the launch. So it ends with the authority, an install of the same one does not lift it, and there is no call that does. The one function through which each grant is counted, phase grants too, refuses after it; before that a request is denied before it is planned or staged. `Replication.Quiesce` is A's answer. It refuses three cases *before* it stops anything, and A goes on granting: an authority that is not the installed one, one under which nothing was granted, and an A that can have runs (N3). It looks and stops under one hold of the stream lock, so a first grant that is being written has ended by then. After any frame of A with an uncertain end, not only a grant, there is no answer, by the name that rule 3 has for it. At an A without the permanent ledger of operations a request that repeats a finished write hears `Unavailable` after the stop and not `Stale`; no origin of ours sends one. A slot that is published counts as ended, also if its origin has not heard of it. A's status says `WAITING(quiesce)` in the line of the writes. The narrower rule of `PARTNER` (the end of rule 5) is not built.

*Not chosen:* `D3` with a way back. It would break the rule of part 12 that nothing but a successor opens a stopped gate, for each takeover, to spare one check here.

## The point of no return

**It is the INTENT of `I6` in the controller's log,** not A's answer. The answer can be late or lost while A has stopped granting.

- **Before the INTENT** a move or an admission may end by itself. It touched no gate, and the next plan can start.
- **A re-install is past the point from its first record on.** The gate may be shut already by the attempt that it supersedes, and that one is over. So it never ends because of what it finds: without A or B, or in an emergency, it waits, and with a changed policy it is `NEEDS_OPERATOR(policy-changed)`. A next re-install can name it, also when it has reserved nothing yet. It ends only when another attempt took over.
- **From the INTENT on** it goes on to `V1` or is superseded: by the crash path, by `PARTNER`, or by a re-install. It never just ends. Else A's gate stays shut and no attempt is left whose `V1` could end that.
- **A re-install is admitted from the INTENT on,** against a `PLACEMENT` or an `ADMIT` attempt, whether D is lost or well.
- **`PARTNER` and a re-install each run their own `I6`.** It finds the gate shut or shuts it, and each takes b from its own `I6` and `I7`, never from the older attempt. The crash path has no `I6`: `D3` stops everything, also at an A that is only suspected.

*In the code* (N2): `placement.PastQuiesce` and `Live.Quiesced` go by the INTENT, and by the first record of a re-install. After it an attempt that does not see A or B alive waits (`WAITING(quiesce)`). Until 2026-12-27 both were wrong: **one look** without B, after A had shut its gate, ended the attempt, the gate stayed shut with all four nodes well, and a re-install was refused.

### What is asked before the INTENT

What can only fail later must be known before it, or a healthy volume stops:

- **A has published a slot of every member volume under the present authority.** The records of a move ([kinds 28 and 29](../Normal-format/03-placement-and-transaction-kinds.md#placement-transition-kinds-28-and-29-em20-addendum)) want a frontier of 1 or more and a cut of the predecessor itself. Right after an admission, a move or a re-install there is none until somebody writes. The review saw a move right after an admission stop past its `I6`, and the re-install refused too. So the attempt ends before the INTENT with `volume-without-slot`. Once it holds it stays true for this authority. A later version of the records may allow 0 and an older cut.
- **The policy revision is still that of the reservation.** `I4` commits under no other. **Any** change of the policy during a move stops it, also one about another node. From the INTENT until `I4` has committed such a change is `NEEDS_OPERATOR(policy-changed)`, which names the re-install, and not a wait. The controller first reads whether `I4` did commit: after it a change of the policy holds back nothing.
- A and B run in the launches that the authority names, as before.

*In the code* (N8): `placement.Check` refuses a plan with `volume-without-slot`; `D5`, each try of `P1` and a last look right before the INTENT (`transition.IntentGuard`) ask all of it again. `D2` ends too if the policy has left the revision that it was to reserve under. An attempt that ends so says `superseded` and no reason; the next plan is refused with one. A re-install waits or holds at `D1`, `D2`, `D5` and `I6` instead. A change between the last look and the INTENT is `policy-changed`. From `I6` to `I4` each step asks for the policy first, so a change is mostly found before `I8`, while A still answers reads. The policy is read *before* the activation: in the other order an `I4` that commits between the two reads would be missed.

*A re-install can itself bring about a case that only the crash path ends:* the `I4` of the stuck attempt commits after the re-install began and before that has reserved. The new authority is active, nobody is left for its `V1`, and without a slot under it no re-install is admitted. The re-install then says `NEEDS_OPERATOR(stale-authority)`; a restart of A starts the crash path. A wiring avoids it if it stops the controller of the attempt that a re-install names, and waits for its last request, before the re-install begins; also where that attempt is a re-install. (An `I6` or an `I7` that never gets its answer, after an uncertain grant or with W lost, is no work for a re-install either: rule 3, and part 6.)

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

**Once a crash attempt has the reservation, the older `I4` cannot commit** (it compares the reservation). Before that it can, also after the crash attempt's `D1`: a reservation does not compare `activations/<volume>`. So that attempt can hold the closure with a predecessor that is already replaced. **`D5` therefore reads the activation again,** and another predecessor than at `D1` ends the attempt. `placement` does so. For a takeover [part 6](06-rc02-steps-and-partner-trigger.md#transition-step-list-r10) asks only for the same members, and `D5` comes after `D3` and `D4`, so a stop may have gone out for nothing. There T9 should read the activation once more between `D2` and `D3`; `D5` stays the check before `C1`.

## Between `I3` and `I4`

A, B, D and others may have the successor installed while etcd still names the old authority. Such a successor gives nobody a right to be served, for A grants nothing under it before `V1`. But the node made rights for it.

- **A takeover that comes now names the old authority as predecessor,** since that is the activated one. A node must be able to answer for it although another one is installed. [Rule 3 of the door](16-the-steps-at-a-serving-node.md#the-door-of-a-serving-node) speaks of the installed authority only, so today it could not.
- **That rule protects something, and is not simply lifted.** It also stops an attempt whose predecessor was replaced before its `D2` (above). So the node answers for the old authority only after a linearizable read of `activations/<volume>`, made **after** it saw the reservation of the asking attempt, and only if that names the old authority. From then on no older `I4` can commit, so one read is enough. If it names the installed successor, the answer stays `PERSON(unknown-predecessor)`. If it cannot be read, nothing is stopped: `NOT_YET(coordination)`.
- **Its stop and its close cover both:** the rights under the old authority, and those under every successor that this node installed and that was never activated. Counting only the first would leave the choice right under the other one open.
- **On disk the successor stands beside the old one** and is used at a start only if etcd's activation names it. That is slice T18 of the [design](../../design/Takeover-in-the-daemon.md#slices), for moves too.

A takeover of its own meets the same if its second attempt comes between `I3` and `I4`.

## After `I4`

`I3` is needed at A, B and D only, so that one node that is away does not hold A up. But a node that runs on under the old authority is refused by A, and nothing makes it restart: its clients would stay stopped while all nodes are well.

- **The offer of `I3` is repeated** until each node of S' has installed the successor or has another launch, also after `V1`. The controller's status names who has not.
- **If A is lost before that, the crash path is stuck today.** It names the new authority as predecessor and needs the answers of the node that was left behind (C, say) to `C1`, `C2` and `S1`. C has only the old authority, so it answers `PERSON(unknown-predecessor)`, and the attempt holds with B, C and D well. The crash attempt must be able to hand C the activated authority first. [Part 7](07-rc09-rc12-rc01-promise-store.md) lets a close request carry it, but the message of `D3` to `C2` has no field for it.
- **D after a re-install is such a node:** `I8` closed the old authority there, and the re-install does not wait for D.

## Transactions

A run of the [transaction service](14-the-rights-of-a-serving-node.md#the-transaction-service) has several slots, and a stop between two of its grants ends that service until A starts anew. That would turn a move into a takeover.

**First version: refused.** A plan for a closure whose A can have runs is refused before the reservation. Later `I6` has to wait for the end of a run that has a grant, let that run have its other grants, and begin no new one. A wait for a cache domain inside a run can last for ever, so that needs a limit *before* the INTENT.

## What the model shows

[`Placement.tla`](../../../spec/tla/Placement-results.md) has these rules since 2026-12-27: `I6` in three steps (asked, shut, answered), attempts that end before it, a re-install with D lost or well, and `PARTNER` with a cut of its own.

| Rule | Checked by | Without it |
| --- | --- | --- |
| No slot under the old authority after b | `CutSafety` | `NegativeReopen`: a superseded attempt lifts the gate, C writes, and the slot is missing in the successor's cut |
| A shut gate has an attempt that can bring its `V1` | `GateSafety` | `NegativeEndAsked`: an attempt ends after A shut the gate and before the answer |
| A late `I6` does not shut the successor's gate | `GateSafety` | `NegativeLateGate` |
| The predecessor is the one activated under the reservation | `ObligationSafety` and others | `NegativeStale`: a write of the admitted D is no longer bound |
| A shut gate opens again, after one fault and without a person | `GateReopens` (`LiveMove`, `LiveAdmit`) | the first version, in which `PARTNER` did not count A's RAM as a source, failed it |

**It does not show:** rules 2, 3 and 5 of `I6`, for a slot is one step there; a suspected A that still lives, or a B that is away for a moment; what the records of a move allow; the policy; a node that has not installed the successor; transactions; rights under an authority that was installed and not activated. For the crash path `CutSafety` is true by construction. That B and D are needed at `I8` and `I3` is not checked either.

## Conditions for `n15`

| # | Condition | Before |
| --- | --- | --- |
| N1 | The stop of new grants is a stop of its own, asked at each place where A grants, phase grants of runs included; `TestWhoAsksTheStreamOfA` names it. **Done, 2026-12-29,** without a caller | `I6` has a caller |
| N2 | `PastQuiesce`, `Live.Quiesced` and the end before `I6` go by the INTENT; a test loses the answer of `I6` and re-installs, and one has a B that is away for one look only. **Done in the unwired code, 2026-12-27** | an operator's command exists |
| N3 | A plan is refused at every node but A, and for a closure that can have runs | the same |
| N4 | A node answers a takeover for the activated predecessor while an unactivated successor is installed, **only after the read of [this section](#between-i3-and-i4)**, and closes the rights under both; a test lets `I4` commit between `D1` and `D2` | `I3` of any attempt has a caller |
| N5 | Messages for `P1`, `P2`, `I6`, `I7` and `I8`. The takeover session knows four steps and the triggers 1 and 3 only. At `ADMIT` D is not in S, so it has no normal session with A; after `I8` A has none with a new B. Answers to `P1` and `P2` stop no right, so [the look before an install](12-participant-messages.md#a-stored-answer-holds-the-node) must not take them for a hold | the first message |
| N6 | The pause from `I8` to `V1` is measured, with D slow, D gone and B lost in it | a lab window |
| N7 | `I6` answers after A's own open slot, and the controller refuses cuts whose highest serial is below the issued frontier (rules 3 and 5; at `PARTNER` but for an unretained head of A's own); a test has a write of A open at `I6`. **Done in the unwired code, 2026-12-27,** and at A's own node, 2026-12-29. Left: the exception of `PARTNER` | `I6` has a caller |
| N8 | The questions before the INTENT, and `NEEDS_OPERATOR(policy-changed)` after it. **Done in the unwired code, 2026-12-27.** Left: the source of `View.Published`, the volumes with a slot that A published under the present authority | an operator's command exists |
| N9 | The offer of `I3` is repeated, and the status says who has not installed; a crash attempt can give a node the activated authority that it lacks, with a test in which A is lost right after `I4` | `I4` has a caller |

**What of `n15` is built without them** (2026-12-31): a new B beside an A that stays, [by the steps of a takeover](23-a-new-partner.md). It has no `I6` to `I8`, so none of these conditions concerns it, but for N3: a closure with runs is refused.
**And a dead node needs no fourth one** (2027-01-01): a new machine or disk takes over its ID, [part 24](24-a-new-disk.md). What is left for a node with an ID of its own is the whole table, and [what three nodes are taken for](#where-the-code-knows-three-nodes-only).

## Where the code knows three nodes only

**The order of the work** is in [A fourth node](../../design/Fourth-node.md) since 2027-01-01; `authority-first` takes a fourth node since then.

Found 2027-01-01, by reading. Each of these has to change before a daemon runs with four admitted nodes, beside N3 to N6 and N9:

- *The authority and its start:* `daemoncli/authority_first.go`, `normalnode/formation_scope.go`, `replication/authz` want three admitted nodes, each with a replica.
- *Who takes part:* `normalnode/takeover_plan_blocks.go` ("the first version knows three nodes, each with a copy"), `takeover_joins.go`, `takeover_fence_config.go`, `recovery/takeover/look.go`. The survey asks the two that are left, and a D outside of R(V) is an origin that it has to ask too.
- *The bounds:* the facts of a takeover (`journal/record/normal_takeover_facts.go`) and the broker's allowlist (`maxTargets`) hold three.
- *Around it:* the lab mount (`lab_origin.go`, `lab_endpoint.go`), the rollback plan, the emergency registry, and the runner of the smoke tests.

*The size of it:* five messages with both their sides, sessions for a node outside of S, records with another R(V), these places, a model check of the messages, and a suite with four VMs. That is a project of weeks with its reviews, and not of days. It was judged so on 2027-01-01, with the first version due on 2027-01-05.

Open from part 3, unchanged: a receiver that stages outside R(V) while it checks against the predecessor, and the cuts of the streams in the request of `P2`.

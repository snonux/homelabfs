# Ownership, fencing and takeover, part 14: the rights of a serving node

> **What:** part 14 of [Ownership, fencing and takeover](../Takeover.md) (task `ad5`): what of a node that serves hangs on the rights that `D3` stops, so that a stop is true. Slice 6e, the origin's choice; slice 6f-1, the sequencer's gate, the reads and what B answers to snapshots; slice 6g, what a serving node says of its frames, and A's issued frontier; slice 6f-2, transactions at A and at B. **When:** before touching a path that writes a frame of the origin or in A's stream, tells a client that a write is done, or answers a read.
> **Sections:** The rights are made at the install; The origin's choice; A stop in the middle; Every path of the origin; The sequencer's gate; A stopped gate in the middle; Who asks A's stream; Reads after a stop; Who answers a client; Who shows A's cut; What B answers to a snapshot; The issued frontier; The frames of a serving node; The transaction service. This summary is not normative; the text below decides.

## The rights are made at the install

- **With `all_origin_takeover` or ordered replica installation.** The latter requires the promise floor and separate restart port. It has no takeover door. Otherwise there are no rights and an origin asks nobody.
- With either option every way to an authority makes the rights of this launch under it (`participant.Rights`), before a role under it is built. A role whose right is missing is not built.
- **An authority keeps its rights as long as the launch lives,** also stopped ones: installed again it gets the same, whatever was installed or refused in between. Only a successor passes [the look before an install](12-participant-messages.md#a-stored-answer-holds-the-node) after a step.
- **`D3` and `D4` stop these rights since slice 6i-5b, and `C2` closes them since 6i-6,** [at a node with an authority too](16-the-steps-at-a-serving-node.md#the-door-of-a-serving-node); a daemon with the key reads asks since 6j. The steps have the rights since 6i-5a: they are the same objects for the roles and for the steps, also those of a node that was held before.

**While nothing is stopped the key changes nothing** in the bytes of a frame, in their order, in the locks and in the calls to journal and peer. What is added is one question to the right for each message, which reads the promise floor in RAM and waits for nothing. It is asked under the origin's own lock, and no other lock is taken in it.

## The origin's choice

The right is `OriginChoice`, at every node of S, at A too. The origin takes it (`Admit`) before it does any of the following, and gives it back when that has ended, syncs and sends included:

1. takes a grant, and writes the fragment for it;
2. writes the choice COMMIT;
3. writes a result;
4. says that an operation is done (`Replied`), which is the only thing that a client hears as success;
5. asks A for a new grant, since nobody would choose for it;
6. sends again what was chosen, after a lost session;
7. asks for a BARRIER, writes its frame and takes A's word that it is done. Only a test option routes remote Sync.

**A DECLINE does not need it** and `Drain` of the right does not wait for it: it only rules a COMMIT out ([part 8](08-rc01-close-and-notes.md#per-domain-close-handshake-p6) allows it after the close). A stopped origin writes one only where it did before, for a staged operation that is cancelled, also when the node stops. It takes no grant in order to decline it.
**Whatever else bars a DECLINE without a stop bars it after one too** (C47): a `Revoke`, a sync with an uncertain end, the end of the session. The origin notes it beside the stop, and nothing lifts it again under this authority. A return of the session takes the right too, so none happens after the stop, whether the origin heard of the stop or not (C74). The operation is then in doubt, and the successor decides. That holds for A's own origin as for the others, whose journal is fenced at the release besides. It does not matter which of the two came first.
**Whoever seals the journal for a report (`S1`, T8) ends these too:** the report includes them, so none may come after it.

A CANCEL, A's answer to it and A's denial of a request need no right either: they write nothing, and say only that there is no grant.

## A stop in the middle

- **What was chosen before the stop counts.** Its frame is synced in this node's stream, and a successor adopts it from there. What had taken the right goes on to its end, and `Drain` waits for it.
- **Nothing is chosen after it.** The next message that needs the right is refused, unwritten, and gates the origin for good (`ErrStopped`, a kind of `ErrBlocked`). No new session lifts that, and the status of the origin says it.
- **Whoever waits is woken by the stop itself,** not by the next message, which may never come. An operation that is not done is then **in doubt**, `IO` to the client: also one with a synced COMMIT or a synced result, for A's word would come too late. It is never called done, and never called without effect, unless A had said so.
- One that was done before the stop stays done, also for a caller that asks later.
- A new write is refused before it is sent, so it is known to have no effect: `Unavailable`.
- **What still holds a caller** is a sync of this node, or a send, that hangs, as without a takeover: nobody knows what it did, and the origin's lock is held. A send ends with the write deadline of the transport.
- A floor that closes the authority stops the origin in the same way at its next message, also if nobody stopped the right.

A refused message ends its session, as at every gated origin. The next session is READY for reads.

## Every path of the origin

**Who can choose.** A choice, a fragment or a result needs a payload of that kind, and an origin's frame has one writer. So the list is complete if it names everybody who makes such a payload, everybody who makes an origin, and every method of the origin:

| Path | Right |
| --- | --- |
| `HandleGrant`, `HandleAcceptance`, `HandleSelection`, `HandlePublished` | yes |
| `Submit`, `SubmitOn`, `Resume`, `SecondDisk` | yes |
| `SubmitBarrier`, `HandleBarrier`, `HandleBarrierDone` | yes |
| `Cancel`, `Drain` | no: they can write a DECLINE and nothing else |
| `HandleCancelReply`, `Refused` | no: *A holds no grant*. For a barrier that failed: *A holds no cut*, and it is dropped |
| `Wait`, `WaitBarrier` | they wake at the stop, and tell what the paths above noted |
| `Status`, `BarrierStatus`, `Outcome`, `Unresolved`, `Blocked` | no: they tell what was noted, and `Outcome` only what is done |
| `Own`, `Newest` (r15 4d-4g part 2: A's own origin beside A's Machine) | no: `Own` gives the bytes of frames that the origin synced before, as evidence for A's closure, and `Newest` the newest slot that was published to it. Neither writes, and neither is an answer; the Machine that they feed asks its own right |
| `AnsweredBelow` (r15, [part 23 of the transactions](../Transactions/23-no-end-of-the-ledger.md)) | no: it tells the A of one authority before which slot this origin awaits no answer of it. A word that comes late meets no round of that authority any more, or an A that is stopped |
| `Away`, `Return`, `Revoke`, `Forget`, `ForgetAnswered` | no: they write and tell nothing. `Return` lifts no stop |
| the origin of the transaction service (`origintxn.Origin`) | yes, for each step of the service, [below](#transactions-at-a). Its refusal of a grant that is not its own is a DECLINE, and has the right too |
| the successor's DECLINE for an old grant (`recovery.Machine`), and before it the fragment of a grant that never reached this disk (`stageFrame`), only for one that the seal has as unresolved | none: it acts under the successor. No daemon runs it |
| the client path (`Client.settle`), the only one that turns an outcome into an answer to a client | none of its own: it asks `Outcome` and `Status` |
| the mount that [goes on over a takeover](../../design/Lab-mount.md#over-a-takeover) (`LabMount.becameOf`, `Client.doubts`) | none of its own: it asks both only while the authority of the call is the installed one, and `Client.settle` makes the answer. Without an outcome it waits, or says IO. Behind a takeover it tells what the successor knows of the call, and with transactions, for one below the start of that history, the result on this disk (`Origin.OwnResult`; [part 16 of the transactions](../Transactions/16-the-takeover-of-a-daemon.md), item 11) |
| UNLINK, RMDIR and RENAME, which can end [with the answer of a read](#who-answers-a-client) | none of the origin's: the read hangs on `SequencerGate` |
| `allorigin.Adapter.Submit`, `LocalGate.Submit`: they hand on a `Status`, which has the result of a write that is done | yes, in `Submit`. Nobody calls them for a write |
| a barrier's body at A (`sequencer`), a barrier's trial frame for its room | none: they are no frames of an origin |

**How that is known.** Two tests hold the list (`TestWhoChoosesAndWhoTells`, `TestEveryMethodOfTheOrigin`): one finds each place in the product code that makes one of these payloads or an origin, or that gets an `Outcome` or a `Status` from one; the other has every exported method of the origin with its class. A new one fails until it is on the list. Besides, the one function that writes the origin's frames, and the one that notes *done*, refuse whoever did not take the right first, with or without the key; so a new path that forgets it writes nothing in any test.

**Other writers of the same stream** make no choice. The acceptances of M hang on [A's gate](#the-sequencers-gate); checkpoints of the receiver, releases and the trim have [no right, also at A](#who-asks-as-stream).

## The sequencer's gate

The right is `SequencerGate`, at A only. A takes it (`Admit`) before it does any of the following, and gives it back when that has ended, syncs and sends included, with the one exception at 8:

1. reserves a slot, writes a grant and sends it;
2. accepts a fragment, a choice or a result as the memory role M, and sends the acceptance;
3. writes the selection and sends it;
4. publishes, and says `PUBLISHED`;
5. sends any of these again;
6. writes the record of a snapshot in its stream, and asks B to keep one;
7. takes a cut for a snapshot or a checkpoint, moves the pointer to a checkpoint, and lets the view give claims up. The right is held from the last look to the end of the rename and its sync (C52), so no pointer moves after `Drain`. *No move is a repair:* a producer that finds the pointer damaged, or a rename that a disk lost, writes again what this launch had made current before the stop, and asks no right. *An open is none either* (C75): if the rename took effect and its sync failed, the next open of the store syncs the directory and takes that checkpoint as current, which can be after `Drain`. The pointer does not move by it: the rename was made under the right, the checkpoint is whole and true, and only now it is known to be durable;
8. answers a read, **but for the send** (C51): the right ends when the answer is made. So an answer from before the stop can still be on its way after `Drain`, and reach the client after the answer to the step. [That is allowed](#reads-after-a-stop), as only `C3` proves that nobody hears an old read any more; and a slow client does not hold a takeover up.

**The right is asked inside the stream lock,** once for a step, whoever began the step: a message, the sweep, a snapshot, a checkpoint or a retirement. So a step that still waits for the lock when the stop comes is refused, and writes nothing. A step that has the right goes on to its end, the messages that it sends after the lock included, and `Drain` waits for it.

**It is the rule, and the exception has another name.** `SerialStream.Sequence`, through which everybody goes who moves the Machine or the memory role, takes the right itself, and so does `Place`. Whoever needs none says so by calling another function (`quiet`, and `ownerStream` for A's own origin, which holds `OriginChoice` instead). In `quiet` the journal takes no frame, with or without the key. So a new path that knows nothing of rights is stopped with the rest.

**What needs no right** only says that there is *no* grant, or takes something back that was never granted: BUSY and DENIED for a request that was not granted, *withdrawn* as the answer to a CANCEL, and the requests of an ended session. The memory role lets a slot or a sync go that the copies on A's disk have, and writes nothing for it. The release of a closure closes the journal and the view.

## A stopped gate in the middle

- **What was published before the stop counts,** and so does a selection that is synced: a successor finds it in the stream. Nothing is reserved, granted, accepted, selected or published after it, and nothing of the kind is sent again.
- **A request that was never granted is denied:** `Unavailable`, known to have no effect. One that comes after the stop hears it at once. One that waits in A's queue, or at its head for room or for a plan, hears it at the next look of the sweep, half a second later at the latest (a tenth of the holder's wait). An operation that the ledger knows as done hears `Stale`, as before.
- **A message of a write that has its grant is refused,** and that ends its session, as at every refusal of A. So its origin wakes, and its client hears `IO`: in doubt. The same for a CANCEL whose operation has a grant: A would have to send the grant again.
- **An origin with an operation in doubt sends it again in each new session,** and A refuses it each time and ends that session. So as long as only A is stopped, sessions with that origin open and end at the pace at which its daemon dials. It is noise and no danger: nothing is written, and it ends when that origin is stopped too or an authority is installed.
- **An origin that has its grant and has nothing to say waits as it would without a takeover,** for its own cancel, for its own right to be stopped, or for the end of the session. `D3` goes to it too, if it can be reached.
- **What still waits** is a request at the head whose candidate is staged and whose grant could not be written: nobody knows whether that frame is there. It waits for the end of its session, as today.
- The status of A says it in the line of the writes, `WAITING(sequencer-gate)`, and before any slow holder.
- Snapshots and checkpoints end as after a promise: *the authority no longer holds*.
- A floor that closes the authority does the same at the next step, also if nobody stopped the right.

## Who asks A's stream

Everybody in the daemon's code who moves A's Machine or its memory role, or writes into its stream:

| Path | Begun by | Right |
| --- | --- | --- |
| `closure.serialSeal` checks the shared lock and gate | first restart, live only with an empty ledger | yes, `Sequence` holds the sequencer right and stream lock through `firstHistory`, `writeFirstSeal`, sync and readback. A stopped gate refuses both new seals and read-only reply replay. Replay checks the tip and never calls `writeFirstSeal` |
| `closure.publishedEvidence`, `closure.retainedReport` and `closure.neverSaved` check what is open, publication and retained frames of C and optionally B | first C report after serial writes, by tests and by a [lab mount](../../design/Lab-mount.md#node-c-comes-back) | `serialSeal` holds the same sequencer right and stream lock through the check and seal. Only a fully published history fits, but for one write or sync of the lab mount's C |
| `RestartSeal.applyPublished` verifies the published seal | A after C reads its report back, test caller only | Authority lease and `Sequence` through repeat verification, coverage and authorizer update. Only the in-process session path then updates the endpoint and lifts the latch under that lease |
| `closure.finishLeft`, `endWrite`, `endResult` and `step`, and `RestartSeal.Finish`: they adopt the write that the lab mount's C left open, accept its frames and those of C's new launch, select and publish | A, on the connection of the restart, before C's new launch is admitted | `Sequence`, the first four inside that of `applyPublished`, `Finish` in one of its own that checks the latch and the closure again. After a stop nothing of it happens, and C stays out |
| `RestartSeal.install` verifies the tip and seeds coverage of C | continuous A with the empty first seal and C’s synced report | `Sequence` holds the same gate through readback, `SeedCoverage` and the authorizer update. The transport pin and latch release follow outside the stream lock |
| `Replication.enqueue`: plan, reservation, grant | REQUEST | yes; a denial instead of it, none. Behind a closed etcd gate (`refuseGated`) a new request is only denied, inside the same step |
| `closure.accept`, with `repeat`: acceptance, selection, publication, and all of them again | DATA and DURABLE | yes, to the end of the send |
| `closure.answerAgain`: PUBLISHED and RESULT_ACCEPT of a published slot | DURABLE, again | yes, to the end of the send |
| `Replication.Quiesce`, `closure.quiesced`: it stops [new grants alone](17-moving-a-replica.md#what-i6-stops), denies what waits, and reads the frontier and the open slot | `I6` of a move; nobody calls it yet | yes. After a stop of the right there is no answer |
| `closure.cancel`: the grant again, and the next step | CANCEL | yes; *withdrawn* or *unknown* after a stop, none |
| `closure.checkHolder` dispatches or denies waiting requests, including `AnswerRoomWait` before a grant | the sweep | yes, including the timeout. After a stop only `denyLeft` answers, without the right |
| `Replication.lookAtOwnSlot` reads who holds the slot, for the status `PartnerWait` of a node with runs and without the client path | the clock | no: it reads under the stream lock (`SerialStream.quiet`), answers and sends nothing. At an A whose right is gone it starts the sweep of a stop instead; `PartnerWait` is silent there and `RestartWait` speaks |
| `snapshotGate.drainStep` | a snapshot, a checkpoint that closes the gate | yes |
| `SnapshotGate.cut`, `checkpointer.awaitCut` | a snapshot, a checkpoint | yes: they show a cut |
| `SnapshotLink.Place`, `SnapshotLink.send` | a snapshot | yes |
| `checkpointer.takeTurn` | a retirement | yes |
| the origin of A, through `ownerStream.Place` | A's own writes | `OriginChoice`, or none for a DECLINE |
| `closure.withdraw` | the end of a session | none |
| `closure.releasePublished`, `closure.releaseSyncs` | the sweep of finished slots and syncs, a retirement | none, and not the stream lock |
| `closure.release` | an install, the end of the node | none |
| `closure.sequence`, `closure.drive`, `roleState.reserve`, `closure.lockedOrder` | steps with runs | yes, as `Sequence` |
| `streamLock`: the transaction service | each of its calls | yes, and `OriginChoice` too: [transactions at A](#transactions-at-a) |
| `SharedJournal.Exclusive`: the receiver's checkpoints (`catchUpRound.flush`) and the reserve of releases (`CatchUp.reserve`), in the stream of each node | the catch-up | **none** (C50) |
| `SharedJournal.Exclusive`: the releases, the trim and its cleaning (`gcTrim`) | the trim | **none** (C50) |
| `SharedJournal.Exclusive`: the report of this node, and the one that it keeps of the other node (`nodeReport.write`) | `S1` and `S2` of a takeover | none, for all have ended: it comes after the promise, the drain of every right and the end of the writers above, which holds for the life of the launch. It writes close reports and forwarded ones, and no work |
| `Replication.submitBarrier` with `closure.keptSyncs`, `closure.barrierData`, `barrierDurable` and `finishBarrier` | remote Sync in tests | yes, `closure.sequence` covers submission, verification, retention, completion and the reply |
| `closure.checkSyncHolder` | the sweep while a barrier is queued or issued, denying waiting writes if overdue | yes, through `checkHolder` |
| `closure.withdrawEnded` | a closed session | none for cancelling a queued barrier. An issued cut stays |
| `closure.endSync` | CANCEL of a barrier | none: it gives up a queued barrier or an issued cut, which its origin has failed already. It writes nothing and tells nobody |

**The writers without a right go on after a stop, so A's stream can grow after `Drain`,** and whoever counts on "A writes nothing after `D3`" is wrong. It is safe, for none of them grants, accepts, selects or publishes: a checkpoint of the receiver says only what A has on its disk of *other* streams, a release takes only what a checkpoint and the other nodes have, and the trim deletes only that. A successor that finds them learns nothing false, and they end when the floor closes the authority.

**How that is known.** `TestWhoAsksTheStreamOfA` finds every place in the product code of `normalnode` that takes the stream lock, runs a step, places a frame, writes beside the roles (`Exclusive`), or sends one of A's frames or a PUBLISHED, and fails for one that is not on its list. Each is there with its class; **a change that adds a step, in the runs too, has to say there which class it is.**

## Reads after a stop

C37, decided 2026-12-25. After a `D3` the old A answers no reads: a successor may have newer writes.

- **The read server itself takes the right,** for the time in which it looks at the view and makes the answer. So nobody can read past it. Everybody's reads go there: those of the clients of B and C over their sessions, and those of A's own, as soon as A takes any (today it refuses them as `Unsupported`).
- **What a waiting read gets, at A, B and C alike: no data, and `Unavailable`,** which an NFS client hears as *try again later*. It never hears an old answer that was made after the stop, and never that a file is not there.
  - A read that A had begun is answered, at the cut that it had.
  - One that reaches A later, or that waits in the session, gets **no reply**, like every read that A cannot serve. The session stays. Its caller waits until its own limit ends (`ReadTimeout`, 5 seconds without a setting), or the session does. A `READ_REPLY` has to name a cut, so A sends none that only says no.
  - At A there is no message to wait for: the refusal is immediate.
- **It is no proof that nobody reads old data.** It closes no view domain: what a client or its kernel has cached goes on, and an answer that A made before the stop may still be on its way when `D3` is answered. **`C3` stays the only proof.**
- **Not at `PARTNER`.** There A goes on as sequencer and its view is carried on ([part 6](06-rc02-steps-and-partner-trigger.md#partner-trigger-step-scoping-rc02b)): reads and publication continue, and only grants of A's own origin stop, or all while the head slot is unretained. `SequencerGate` stops more than that, so **no step of a `PARTNER` attempt may stop it.** The steps refuse that trigger today; whoever builds it needs a narrower gate. The [new partner that is built](23-a-new-partner.md) is no such attempt: it stops A like any node, and `I5` gives A new rights.

## Who answers a client

C48. What a client hears comes from one of these. The list is in `TestWhoAnswersAClient`, which finds each step of the client path:

| Call | Ends with | After a stop |
| --- | --- | --- |
| a read | A's answer | the rules above |
| CREATE and every other write | the origin's outcome, or A's denial | [a stop in the middle](#a-stop-in-the-middle) |
| numbered mutation (test option) | `sendID` and `settle` as for other writes. An exact retry may return the answer already recorded under this install | replay makes no choice, sends no frame and cannot cross an install. Draining may return a recorded answer, including IO in doubt |
| remote Sync (test option) | GETATTR at A first, then `SubmitBarrier` and `WaitBarrier` | the read follows the rules above. Submission, the cut and DONE each need `OriginChoice`. A wait can tell an already completed outcome. A stop cannot complete an unconfirmed cut |
| **UNLINK, RMDIR, RENAME** | they look up the names at A first. **If A refuses that read, its answer is the result of the write, and the origin is never asked** | as a read. Once A is stopped: `Unavailable`, also for a name that is missing. If only this node's `OriginChoice` is stopped and A serves: `NOT_FOUND` for a missing name, `Unavailable` for one that is there |
| a call of the lab export (`LabOrigin.run`; for a kernel client `LabMount`; off by default) | the outcome of the read, write or Sync that it hands to C's client path | as the rows above. An outcome in doubt also ends the lab run |

So such a `NOT_FOUND` is a read and has its limits: an A that was not reached by a `D3` still gives it, and only `C3` proves that nobody hears it any more. Nothing was sent for it, so no write is lost.

## Who shows A's cut

Everything that reads A's committed view or its published history, and what becomes of it after a stop:

| Path | Shows it to | After a stop |
| --- | --- | --- |
| `closure.publishedEvidence` and `closure.retainedReport` compare each origin's last result with `machine.Coverage` | only A, inside the seal check | `Sequence` holds the sequencer gate |
| `RestartSeal.applyPublished` constructs `recovery.Coverage` | only A, from the rechecked report | `Sequence` holds the sequencer gate |
| `RestartSeal.install` constructs `recovery.Coverage` | only A, from the acknowledged report | `Sequence` holds the sequencer gate |
| `closure.quiesced` reads `view.Frontiers().Visible` | the attempt of a move, as the boundary of its `I6` | refused by the sequencer gate inside `Sequence` |
| `closure.firstHistory` reads `view.Frontiers().Visible` | only A, to check its issued and published history | refused by the sequencer gate inside `Sequence` |
| `closure.readConfig`, the read server | clients | refused |
| `SnapshotGate.cut`, `cutWish.take` | snapshot, checkpoint | refused |
| `checkpointEvidence.capture`, for a cut taken before | the disk | goes on, but the pointer does not move (rule 7; today it may, once) |
| `PublishedLog.again`, `closure.answerAgain` | the origin of the write | refused |
| `roleState.coverage`: the newest cut in the manifest of a new session | an origin that returns | **goes on.** It says what was published, which stays true. The origin only checks that A lost nothing, and no client is answered from it |
| `closure.repeated`, `isEvidence`, `refuseBehind`, `durable` | nobody: A compares a message with it | goes on |
| `checkpointer.due`, `gated`, `heal`, `unproven`, `leaving`, `compare`, `giveUp`, `makesRoom`, `releasePublished` | nobody: they decide whether a pass is due, or compare | goes on; what they would begin is refused |
| `roleState.reset`, `AnswersFault`, `ViewLedger`, the budget | the status, or nobody | goes on |
| the frames of A's stream that B and C copy ([durability](../Durability.md)) | a disk | goes on: frames, not a view |

**How that is known.** `TestWhoShowsACut` finds every use of the view, of the published history and of the Machine's coverage in `normalnode`, with the function that it is in, and fails for one that is not on its list.

## What B answers to a snapshot

The right is `PartnerMemory`, at B. B holds it for as long as its store works on an ask of A, from before it looks whether the authority holds to the end of its write. After a stop the answer is BUSY, which says nothing about what B has, so A's snapshot does not complete. A slow disk of B holds up `Drain`, and so the step, which has a limit of its own. The answer itself is sent after that: it only says what is stored.

B has no other memory role in a daemon: A takes no writes of its own clients. Those that it keeps for runs are [below](#bs-memory-of-transactions).

## The issued frontier

Slice 6g. `C2` closes the right `SequencerGate` with A's **issued frontier:** the highest serial that this launch granted under the predecessor. A successor that takes it too low can give a number out again whose write was acknowledged. One that is too high costs a wait: `L1` finds no grant at that number. So **what is not known counts as issued:**

1. **A slot counts from before its grant is handed to the journal,** not from its send, its choice or its publication. A grant that was written and never sent counts. So does one whose slot was published long ago.
2. **It is taken back only if the frame was refused unwritten** (no room, or it could not be kept): then nobody has the number, and the next grant gets it. **One refusal does not count as such** (C57): the journal of a role that was released, while a request that had found the role still waited for the lock. Nothing was written, but the Machine takes it for a write with an uncertain end, and the next rule holds. Whoever wants to take that grant back too has to prove that this journal refuses only before it writes.
3. **Any other end is uncertain, and then there is no frontier and no answer,** not even the number before it: the grant may be on the disk. That lasts as long as the launch, also after its role was released. The step ends with `PERSON(write-uncertain)`, which [only a restart of this daemon ends](15-the-status-of-a-takeover.md#what-ends-an-uncertain-write) (C55), and no answer of `C2` is stored. The promise that it kept stays, and what was stopped stays stopped.
4. **One count for each authority, for the life of the launch,** as for the rights: whoever builds a role of A, or asks for rights, gets the same. So a released role takes nothing with it.
5. **It is read after `Stop` and `Drain`.** A step that has the right may still grant; after it no path can: only A's Machine writes a grant, and [each of its steps](#who-asks-as-stream) asks the right first. What else may still be written to that stream grants nothing. **Or after the stop of new grants alone** (`Issued.Stop`, `I6` of a move): that stop is part of the count, so no grant can count after it, and the stream lock lets one that runs end first.
6. **A right of A without a count gives no answer,** and no role of A is built on it.

**What 0 says:** this launch granted nothing under this authority. It says nothing of the slots below the authority's base, which are of its predecessors, so whoever uses the number (`L1`, T9) takes the higher of the two.
**A `C2` without the right `SequencerGate` has no frontier at all.** That is so at every node but A, and at A's node in a later launch: it is unknown there, not 0. The number beside `OriginChoice` and `PartnerMemory` is always 0 and means nothing.
**The last frame of the same answer is no frontier** (C32), whatever it is: a checkpoint, a result or an acceptance can follow the last grant, and nobody may derive the one from the other.

A slot that is reserved and has no grant does not count: nobody was told of it. Phase grants of runs count in the same way.

## The frames of a serving node

The rules are those of [What a node says of its frames](12-participant-messages.md#what-a-node-says-of-its-frames), unchanged: a serving node has the same ledger. What makes them true there:

- **`D4` asks the ledger only after `Drain` of every right** of the launch under the predecessor. All that creates a frame of the origin, of A or of B's answers does so between `Admit` and its end, and each of these frames is synced in there. So once the drain has ended, each frame that this launch has told anybody of, or could still send again, is in its journal, and `D4` says *nothing was pending*.
- **Writers without a right go on:** a DECLINE, a checkpoint of a receiver, a release. `D4` and `C2` wait for one that runs, but no longer than the request. The last frame may be one of theirs, and a later one may follow it.
- **An append with an uncertain end** gives no answer at `D4` and at `C2`, whosever it was. If it was a grant, the frontier says so too. [What ends it](15-the-status-of-a-takeover.md#what-ends-an-uncertain-write).
- **It speaks of the node's own frames only.** What A or B keep in RAM **of another node's** (fragments, choices, results that they accepted) is for that node to keep: no write counts as done before that node has synced it too. `D4` neither names nor syncs it. Today B's memory role is not built in a daemon but for runs, [whose acceptances are frames of B itself](#bs-memory-of-transactions). **Whoever builds it for A's own writes** (task `9d5`) must first say how that RAM reaches a successor when A's disk is gone; *nothing was pending* is no permission to stop B.

## The transaction service

C36, C53, C56. Slice 6f-2. A run of the phase engine, a transaction or a setup record, goes past the origin above: `fsservice.TransactionService` has an origin of its own at A, and B is its memory. Only tests switch it on (`RoleConfig.runs`). **A node with rights builds it on them or not at all,** at A as at B: half of it would be a false stop.

### Transactions at A

1. **Every step of the service has both rights,** `SequencerGate` and `OriginChoice`, from before it looks at anything to the end of its sends: a call of the client path, a message of B, a turn that the Machine gives, the word of a cache domain, the resumption after a recovery. In one step it writes grants, choices, selections and results, and shows a transaction, so there is no smaller piece to hang on one of the two.
2. **The lock of the service is what takes them.** Nothing of it runs without the stream lock (`streamLock`), and that lock asks both rights once it is held. Without one of them it names no holder, and then the journal takes no phase frame. So a new way into the service is stopped with the rest.
3. **The stop ends the service for good,** as a failure of its journal does. It wakes the service itself; a floor that closes the authority does the same at the next step, half a second later at the latest.
4. **Whoever waits gets `INDETERMINATE`,** and so does everybody who asks from then on, also for a request that was never granted and for one that was answered before: the service does not say any more what it knows. It is never told *aborted*, and *refused* only in one case (C59): **its run had its turn and no grant,** as when the gate waited for the word of a cache domain. The stop shuts the gate, the run is refused inside its step, and the client hears `REJECTED` with `AUTHORITY_UNAVAILABLE`. That is true: nothing of it was granted or written, and it may come again with its number. The successor answers the same request, with the outcome that an earlier answer had.
5. **The Machine is not poisoned.** It goes on denying the ordinary requests that wait, as [a stopped gate](#a-stopped-gate-in-the-middle) does.
6. **Not held: the wait for the readers and the cache domains** in the barrier of a decided transaction. It is no step, can last for ever, and `Drain` does not wait for it. The stop ends it, and what a domain says afterwards is not looked at. The question whether a domain is clean, before a transaction, is asked inside a step; the stop ends that wait at once.
7. **Certificates for B need no right.** They say what was selected before the stop, which stays true and which B copies from A's stream too. B's word to a stopped A changes nothing, and A sends no message of a slot again. Neither ends the session with B, over which its copies go.

If only one of the two rights is stopped the service ends all the same. A run that has a grant then keeps the closure, and the writes of others wait behind it as behind each slot that nobody ends. `D3` stops both.

**What a stopped right means for a run,** by what is on A's disk when `Drain` has ended:

| The run | The successor (`Recover`) | May somebody have seen it? |
| --- | --- | --- |
| waits for its turn, or has it without a grant | knows nothing of it. The client may ask again, with the same number | no |
| has grants, and its COMMIT is not decided | ends it as aborted, or the client asks again | no |
| **its COMMIT is decided, its COMPLETE is not protected** (installs, the barrier) | **finishes it, once.** Until then nobody reads | no: the view of the old A is shut, and it answers no read |
| its COMPLETE is protected, its result is not | finishes it, or has it in its base | yes, before the stop |
| its result is protected | has it, and answers as the old service did | yes |

*Decided* is what [part 7 of the transactions](../Transactions/07-one-order-visible-cuts.md) says: the decision is on the disk with its choice. A stop inside of a step moves a run on to the end of that step and no further, so each row begins and ends between two steps.

**`WAITING(restart)` begins with the stop,** and not only with the next install: if the transaction has the view, nobody in this process can finish it, and this node cannot be A again before it starts anew. The same holds if the service had failed before the stop (C60). `RestartWait` says so beside the `WAITING(sequencer-gate)` of the writes. Nothing in the messages waits for that start.
**With transactions the successor does wait for the end of the old A** (C61, finding 59). `Recover` wants for each node's journal the copy of its memory holder, or the end of that holder, and for B and C the holder is the old A. Nothing gives its seal: `KeptPartners.Seal` knows B's roles only. So the install of the successor is refused until the old A was started anew. The refusal says so for the old A, once a takeover stopped it (T8), as `WAITING(restart)` does: an A of this build takes no phase of another node. For a B, whose memory is nowhere else, it still says *seal it, do not stop it*. In a daemon nothing of this can happen: transactions are switched on by tests only.
`Recover` asks nothing of the stopped service. It reads the disks, and what B kept.

### B's memory of transactions

1. **The right is `PartnerMemory`.** B takes it before it looks at a phase frame or at certificates, and gives it back when its answer is sent.
2. **After the stop B retains nothing, sends no acceptance and learns no certificate.** It says `Lost`: at once, to each message, and at each new session. That word means that B accepts no phase any more, and [part 6 of the transactions](../Transactions/06-one-order-joining.md) says what A does then: its waiters hear `INDETERMINATE` at once, its runs are off until a new authority, and the writes of others go on.
   So a stopped B does not end a session and does not hold A up. **It says so by itself,** for an A that hears it only with its next grant has opened a slot that nobody ends, and then the writes of all wait for a new authority. A grant that was on its way at the stop is still such a slot.
3. **What B retained stays,** and a recovery still gets it (`KeptPartners.Seal`). A decided COMMIT whose frames are gone with A's disk is there and nowhere else, so **a stopped B must not be started again before that,** if A's disk cannot be read.
4. **B's ordinary memory role,** for A's own writes ([part 8 of the transactions](../Transactions/08-one-order-own-writes.md)), hangs on the same right in the same way. `Replication.ownStep` takes it before B looks at a frame or a `DURABLE` of A and gives it back when the answer is sent. So a `PREPARED_ACCEPT`, a `COMMIT_ACCEPT` and a `RESULT_ACCEPT`, by either way to them, and a repeat that is answered as before, are out before `Drain` ends or never go.
   A stopped B takes no slot, answers nothing and says `Lost` instead; the session stays. A slot of A's that is open then stays open until a new authority, also one that B prepared: unlike after a seal, it does not end as usual.
   **Letting a slot go is a step of that role too** (r15 4d-4g part 2; decided fail closed). The catch-up's step asks B's own disk whether it has A's three frames of a slot, without a right and without B's lock: it reads only, and a hanging disk must not hold a `Drain` up. The step that forgets (`KeptPartner.forget`) then takes `PartnerMemory`, then B's lock, and looks there whether B was sealed. So a stopped B forgets nothing, what `D4` and a seal find at B is what was there when the drain ended, and a seal gives a slot once.
   **A's side of an own write** (`closure.ownAccepted`) keeps B's acceptance and A's own frames as evidence and steps the Machine (`Choose`, `Protect`) inside `closure.sequence`, which has `SequencerGate`: a stopped A keeps nothing of it and steps nothing. The stop is no error there (`closure.acceptedOwn`, and the hand-over of A to itself): the session with B stays, as it does at a stopped B, and `RestartWait` names the slot, which the sweep of a stopped A notes (`closure.denyLeft`).
5. **The install asks before it makes or takes a kept role** (`KeptPartners.For`): without its right there is none. A kept role outlives an install as its right does, so one that was stopped stays stopped.

**`D4` at B** (C56). The acceptances of B are frames of B itself, and no journal has them. What they stand for, the choices of A's own work, is in B's RAM too. So `D4` never says *nothing was pending* over a role that admitted a slot. **It says *lost*,** and names no frame: nothing here can be made durable by this step, and no asker may count on it. That is on the safe side: a successor then needs A's disk, or what `Seal` gives, which comes with the report `S1` (T8). A role that admitted nothing has nothing, and `D4` says *nothing was pending*.

**How it is known that nobody goes past.** `TestWhoRunsTheService` finds each place that calls the service or reaches B's roles, and fails for one that is not on its list.

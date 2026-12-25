# Ownership, fencing and takeover, part 14: the rights of a serving node

> **What:** part 14 of [Ownership, fencing and takeover](../Takeover.md) (task `ad5`): what of a node that serves hangs on the rights that `D3` stops, so that a stop is true. Slice 6e, the origin's choice; slice 6f adds the sequencer's gate, reads and the memory role of B. **When:** before touching a path that writes a frame of the origin or tells a client that a write is done.
> **Sections:** The rights are made at the install; The origin's choice; A stop in the middle; Every path of the origin; The transaction service. This summary is not normative; the text below decides.

## The rights are made at the install

- **Only with `all_origin_takeover`.** Without the key there are no rights, and an origin asks nobody. Nothing can stop them there: only a step does, and without the key there is no door.
- With the key every way to an authority makes the rights of this launch under it (`participant.Rights`), before a role under it is built. A role whose right is missing is not built.
- **An authority keeps its rights as long as the launch lives,** also stopped ones: installed again it gets the same, whatever was installed or refused in between. Only a successor passes [the look before an install](12-participant-messages.md#a-stored-answer-holds-the-node) after a step.
- Nobody can stop these rights yet: a node with an authority [has no steps](12-participant-messages.md#the-one-door) until 6i, which hands them to its steps.

**While nothing is stopped the key changes nothing** in the bytes of a frame, in their order, in the locks and in the calls to journal and peer. What is added is one question to the right for each message, which reads the promise floor in RAM and waits for nothing. It is asked under the origin's own lock, and no other lock is taken in it.

## The origin's choice

The right is `OriginChoice`, at every node of S, at A too. The origin takes it (`Admit`) before it does any of the following, and gives it back when that has ended, syncs and sends included:

1. takes a grant, and writes the fragment for it;
2. writes the choice COMMIT;
3. writes a result;
4. says that an operation is done (`Replied`), which is the only thing that a client hears as success;
5. asks A for a new grant, since nobody would choose for it;
6. sends again what was chosen, after a lost session;
7. asks for a BARRIER, writes its frame and takes A's word that it is done. No daemon routes barriers yet.

**A DECLINE does not need it** and `Drain` of the right does not wait for it: it only rules a COMMIT out ([part 8](08-rc01-close-and-notes.md#per-domain-close-handshake-p6) allows it after the close). A stopped origin writes one only where it did before, for a staged operation that is cancelled, also when the node stops. It takes no grant in order to decline it.
**Whoever seals the journal for a report (`S1`, T8) ends these too:** the report includes them, so none may come after it.

A CANCEL, A's answer to it and A's denial of a request need no right either: they write nothing, and say only that there is no grant.

## A stop in the middle

- **What was chosen before the stop counts.** Its frame is synced in this node's stream, and a successor adopts it from there. What had taken the right goes on to its end, and `Drain` waits for it.
- **Nothing is chosen after it.** The next message that needs the right is refused, unwritten, and gates the origin for good (`ErrStopped`, a kind of `ErrBlocked`). No new session lifts that, and the status of the origin says it.
- **Whoever waits is woken by the stop itself,** not by the next message, which may never come. An operation that is not done is then **in doubt**, `IO` to the client: also one with a synced COMMIT or a synced result, for A's word would come too late. It is never called done, and never called without effect, unless A had said so.
- One that was done before the stop stays done, also for a caller that asks later.
- A new write is refused before it is sent, so it is known to have no effect: `Unavailable`.
- **What still holds a caller** is a sync of this node that hangs, as without a takeover: nobody knows what it did, and the origin's lock is held.
- A floor that closes the authority stops the origin in the same way at its next message, also if nobody stopped the right.

A refused message ends its session, as at every gated origin. The next session is READY for reads.

## Every path of the origin

**Who can choose.** A choice, a fragment or a result needs a payload of that kind, and an origin's frame has one writer. So the list is complete if it names everybody who makes such a payload, everybody who makes an origin, and every method of the origin:

| Path | Right |
| --- | --- |
| `HandleGrant`, `HandleAcceptance`, `HandleSelection`, `HandlePublished` | yes |
| `Submit`, `Resume` | yes |
| `SubmitBarrier`, `HandleBarrier`, `HandleBarrierDone` | yes |
| `Cancel`, `Drain` | no: they can write a DECLINE and nothing else |
| `HandleCancelReply`, `Refused` | no: *A holds no grant* |
| `Wait`, `WaitBarrier` | they wake at the stop, and tell what the paths above noted |
| `Status`, `BarrierStatus`, `Outcome`, `Unresolved`, `Blocked` | no: they tell what was noted, and `Outcome` only what is done |
| `Away`, `Return`, `Revoke`, `Forget`, `ForgetAnswered` | no: they write and tell nothing. `Return` lifts no stop |
| the origin of the transaction service (`origintxn.Origin`) | **not joined**, [below](#the-transaction-service) |
| the successor's DECLINE for an old grant (`recovery.Machine`) | none: it acts under the successor. No daemon runs it |
| the client path (`Client.settle`), the only one that turns an outcome into an answer to a client | none of its own: it asks `Outcome` and `Status` |
| a barrier's body at A (`sequencer`), a barrier's trial frame for its room | none: they are no frames of an origin |

**How that is known.** Two tests hold the list (`TestWhoChoosesAndWhoTells`, `TestEveryMethodOfTheOrigin`): one finds each place in the product code that makes one of these payloads or an origin, or asks one for an outcome; the other has every exported method of the origin with its class. A new one fails until it is on the list. Besides, the one function that writes the origin's frames, and the one that notes *done*, refuse whoever did not take the right first, with or without the key; so a new path that forgets it writes nothing in any test.

**Other writers of the same stream** (acceptances of M, checkpoints, releases) make no choice. Those of A and B are for 6f; the rest holds [no right](12-participant-messages.md#what-a-node-says-of-its-frames).

## The transaction service

C36. The ordinary writes of the one order go through the origin above. The transactions beside them do not: `fsservice.TransactionService` has its own origin at A, and only tests switch it on. **It needs:**

1. `OriginChoice` around each GRANT, PREPARED_ACCEPT and selection that its origin takes, from before the fragment to after the send. Its refusal of a grant that is not its own is a DECLINE and needs none;
2. the stop to wake it: the service then ends as after a failure of its journal, which answers every waiter `INDETERMINATE`;
3. `SequencerGate` around its grants, decisions, selections and publications, and around the phase slots that the Machine gives it.

Half of that would be a false stop, and the third belongs to 6f, so 6e builds none of it. **Instead the two exclude each other:** roles with transactions are not built at a node that has rights. Whoever wants both joins them first.

# Disposable canary backup and restore policy: how a set ends

> **What:** how two sequencers in a row are kept from ending one snapshot set
> differently, and why B's record of the end delays no promise (task bb5).
> **When:** before changing `internal/snapshot/book`, `internal/snapshot/barrier`
> or the order of A's and B's writes. **Sections:** How a set ends; How a
> release takes effect (kind 26, task ab5). This summary is not normative; the
> text below decides.

A, B, the records and the book are those of
[Records in A's stream and on B](03-stale-clients-restore-sn09-sn10.md#records-in-as-stream-and-on-b-bb5).

## How a set ends

Status: implemented and tested in process, task `bb5`, 2026-12-22, behind
`all_origin_snapshot_holder`; not run on the lab. *Decided under the owner's
standing rule (fail closed): neither end is reported while the other is still
possible. The owner may override.*

`RELEASED` and `ABORTED` contradict each other, and A alone cannot know whether
another sequencer took over. So **every** end is first a durable **decision**
on B and on A: the epoch and hash of A's authority and the exact terminal
payload.

| Step | What happens |
| --- | --- |
| D0 | A chooses the end. A running barrier: `RELEASED` with all hold-acks, or an abort. A set left open by an earlier service: the end of the known decision with the **highest epoch**, else `ABORTED`. |
| D1 | B records the decision, or refuses. |
| D2 | A records it in its own book. |
| D3 | A writes the terminal record into its stream, which only the installed A can. |
| D4 | A reports the end and reopens admission. |

**What B refuses.** A decision that is not of the authority installed on B, or
of one that a promise closed; of an epoch below one whose sequencer already
read B's book; for a set with a terminal record; over a `CUT` or hold-acks that
B does not hold; and any end other than the latest one B knows, since A read
that one and has to keep it. Repeating a recorded decision always succeeds,
because the first answer may have been lost.

**Why one end.** Only one node of three is missing at a time, and each pair
keeps a node of the pair before it. Two pairs of three nodes always share a
node. Say A reported end *v* in epoch *e*. Then both nodes of its pair hold
*(e, v)*, and every other pair has at least one of them. By induction every
decision above *e* is *v* too:

- A later A reads both books after its install, so it finds *(e, v)* or
  something newer. Newer ones are *v* by induction. It picks the highest epoch,
  so it keeps *v*. An older, different decision on a node that comes back
  loses to it.
- The later A may have read the shared node **before** *(e, v)* arrived there.
  Then that node refuses *(e, v)* by the epoch rule above. This holds on A as
  well (D2), so an unaware A cannot complete a decision on a node that already
  serves a later one.
- In one epoch there is one sequencer, and B takes only one end from it. A
  never changes its choice after D0. B keeps the epoch of the last read only in
  memory: a restarted node is a new launch, so every authority that names the
  old one is void there, and the pair needs a new epoch.

**One epoch, one pair (ab5).** The last point needs every new pair, a restarted
A or B included, to get a higher epoch. The offline installer cannot check that.
Two pairs of one epoch could decide differently, and a pair that then holds both
decisions would refuse to serve for good. So B on A's first read, and A before
it serves, write the epoch and both launches durably into their books. A node
refuses another pair with an epoch that is not higher than the one it holds.
Any two pairs share a node, and nobody decides without both, so at most one pair
of an epoch can decide. The same two launches may get another authority in
their epoch. A refusal closes nothing for good: A admits nothing, the log of the
node that refused says `needs an authority with a higher epoch`, and such an
authority ends it. A node that lost its book lost this memory too.

An adopted decision is decided again in the current epoch, not just carried
out. Otherwise it would keep its old epoch, and a node outside the pair could
return with a different one of an epoch in between that nobody ever completed.

**Where A or B can die.**

| Lost | State | What the next pair does |
| --- | --- | --- |
| before D1 | no trace | decides `ABORTED`; nothing was reported |
| after D1, before D2 | only B holds it | with B: adopts it. Without B: may decide otherwise in a higher epoch, which later wins over B's. Nothing was reported |
| after D2 or D3 | A and B hold it | every pair adopts it, and writes the same end again if it lacks the record |
| after D4 | the same | the same; the report stands |

The pairs of nodes 0, 1 and 2: if {0,1} completed a decision, {0,2} reads it
from 0 and {1,2} from 1, and each repeats it, so its third node has it as well.
If {0,1} got only as far as D1, {1,2} adopts it, and {0,2} may decide
otherwise. If {0,2} completes that, both 0 and 2 hold the higher epoch, and a
later {1,2} or {0,1} prefers it to the older one on 1. If {0,2} does not
complete it either, nothing has been reported, and the next pair settles it.
With more than three nodes the argument needs each pair to keep a node that
took part in the last completed exchange, as the records themselves do.

**Slow disks and promises.** B's check and write are one step under the lock of
B's **book**, not of its promise store. The check asks the promise store for
its state, which waits for no write of the book. So a slow book delays no
promise. The race this must not reopen: B finds the authority open, promises it
away, and then writes the decision behind the successor's back. The promise
alone does no harm, because it reads nothing. What matters is when a later
sequencer reads this book. It does so after its install here, which comes after
the promise, and under the same book lock:

- If the read comes after the write, it finds the decision.
- If it comes before B's check, the check finds the authority replaced or
  closed, or the epoch below that of the read, and refuses.
- It cannot come between them.

A decision that is written after the promise but before that read is therefore
harmless. A promise still waits for another promise's own write, and that wait
has no limit: a caller whose time ran out gets its error only when the other
write ends, and has then changed nothing. Once a write to
the promise store has begun, it runs to its end whatever the caller does. Only
a real write error stops the store.

**While B does not answer.** A writes and reports neither end and asks again,
always for the same one. An operator's abort or a further hold-ack is refused
with `step-running` (a refused hold-ack stays `ack-refused`), and status shows
no outcome. Admission does not wait for B: with a pending `ABORTED` it reopens
at once, because A asks for no `RELEASED` any more; with a pending `RELEASED`
at `hold_ms`, because every hold is in hand and nothing later changes the set.
If B refuses for good, the next install ends the set.

**While B does not read.** An ask waits in the session's send queue as long as
the transport lets any message wait (30 s in the daemon). The 5 s for an answer
count from the end of the send. A caller with a shorter limit stops waiting, but
the ask is still sent: ending a queued send would close the session with
everything queued on it. A sends one ask at a time.

**While B's disk hangs.** B's store works on one ask at a time, beside the
worker that carries the session. Every other ask is answered `BUSY` meanwhile,
and data, votes, `READY` and every acknowledgement a peer waits for go on.

**When A's own write is uncertain.** If the write of a record into A's stream
fails, it may be there all the same. A then writes and decides nothing more,
and admission stays closed until the next install. The node's book keeps the
frame as **in doubt**. The failed write also ended the stream's writer, so the
answer no longer changes. Before the book is read again, as A or as B, it looks
the frame up in the stream: a frame that is there becomes a record like any
other, and one that is not is dropped. This holds for every kind of record. The
lookup reads the frame's own file. Only a stream without a directory, a
position past its last frame, a torn last frame or another frame there mean
"not written"; any other missing file, which a trim may have removed, leaves
the frame in doubt. While that lasts, the book lists nothing and answers `BUSY`.
After a restart the node reads all its earlier streams instead, before it serves.
An install of the identical authority does not reopen a stream that a failed
write ended; that takes a new epoch. A's error message says so.

**When A's stream has no room.** The stream refuses a record before it writes
anything, so nothing is in doubt and the stream goes on. The barrier service
still stops: A writes and decides nothing more until the next install.
Admission stays as it was: open if `REQUESTED` was refused, usually closed for
a later record. An install of the identical authority is enough here, but the
service needs room again, from a trim or in the new stream of a new epoch.

**When a set was requested twice.** A `REQUESTED` record that reached nobody is
unknown where the set is requested again, so a set can have several chains. Two
of them with a `CUT` are not known to be reachable: A needs B's copy of
`REQUESTED` before it closes the gate, so a later pair knows that request. The
order below covers that case too, as a guard. One chain counts:

1. the chain with a terminal record;
2. the chain that the known decision with the highest epoch follows;
3. a chain with a `CUT`;
4. any.

The first two cannot name different chains once an end was reported: the
decision is complete before the terminal record is written, and every later one
repeats its exact end, `Previous` included. Before a decision nothing was
reported, so either chain may count, and the set ends `ABORTED`. The hold-acks
of the other chains are ignored. Only chains that ended differently, or a
decision that follows a record nobody holds, refuse the service.

**Epochs across recovery generations.** Decisions are ordered by epoch alone,
so an epoch must never fall. Within a generation the coordinator and the promise
store ensure that. A recovery after a loss starts a new generation, and its
kind 19 is refused unless every volume's epoch exceeds that of each predecessor
authority (`record.VerifyNormalLoss`).

## How a release takes effect

Status: implemented and tested in process, task `ab5`, 2026-12-23, behind the
same key; not run on the lab. Today's daemon refuses every `RETIRE`, because it
has no survey. *Decided under the owner's standing rule (fail closed); the owner
may override.*

A kind 26 record changes a set's pins, so it has the same problem as an end and
the same solution. A set has two places for a release: the **first** (`REPLACE`
or `DISCARD`) and, after a `REPLACE`, the `RETIRE`. For each place the release
is a **decision** of the epoch: epoch and hash of A's authority and the exact
kind 26 payload. What the section above says about decisions holds for each
place by itself: what B refuses, the highest epoch counts, a later sequencer
decides an adopted one again in its own epoch, one payload per epoch.

| Step | What happens |
| --- | --- |
| R0 | A makes every check of the mode. B holds every earlier record. |
| R1 | B records the decision, or refuses. |
| R2 | A records it in its own book. |
| R3 | A writes the kind 26 record into its stream. |
| R4 | B holds the record. |
| R5 | A changes the pins in one step and reports the release. |

**Reported means recorded on both.** Until R4 the pins stay, status shows the
set as pinned and the answer is `release-pending`. After R4 every later pair
finds the record itself, and a decision of a place that has a record is over.

**No decision may be dropped.** A decision without a known record was never
reported, but the record may lie on the node that is away. So a later
sequencer never decides otherwise; it writes the same payload again.

<a id="surveyed-again"></a>**A `RETIRE` or `DISCARD` is surveyed again.** Before a
later sequencer completes a known decision of these modes it asks again whether
a restore, a catch-up or a transfer names the set. If one does, the decision
stays open and the pins stay; the service still opens. So a decision that only
an absent node knew cannot end a set that a restore began to use meanwhile. The
request can be repeated then, and is surveyed too. A `REPLACE` needs no survey:
its `BACKUP` pins are at the same floors. A `RETIRE` or `DISCARD` **record** is
not surveyed again. It is final, because it was written only after the decision
was on both nodes of its pair, so every pair of three nodes knew of the decision
since.

**Not done, required before wiring a restore, catch-up or transfer.** Today's
daemon has no survey (`barrier.Config.Referenced` is nil) and nothing in it uses
a set. Then a `RETIRE` stays open or refused, and a `DISCARD` takes effect
without a survey, a late one too. Whoever lets a node use a set must first
supply the survey on every node, and must start no use of a set with an open
`RETIRE` or `DISCARD` decision (`release_pending`).

**What an operator can see.** A `DISCARD` whose decision reached only B, which
then went away, takes effect late: when a pair with that B opens. Until then
another pair shows the set as pinned and `release_pending` as `false`, because it
knows of none. A pair that knows an open release shows `true`. A completion by a
later sequencer writes no `applied` audit event; the audit ends with the
`rejected` event of the request (`release-pending`). So `release-pending`
never means "refused", and the kind 26 record, not the audit, says whether the
set was released.

**What B's refusal blocks.** Once A asked B, it takes no other release for that
place until the next install, even if B clearly refused: A treats every answer
but a yes as "may be recorded". The next install reads both books and knows.

**Where a write fails.** An uncertain write of kind 26 stops A like any other
record ([above](#how-a-set-ends)). The next install looks the frame up and finds
the record or writes it, never a second one by the same launch; replay refuses
that. If A's stream has no room, nothing is written, the decision stands, and
the next install with room completes it.

# Ownership, fencing and takeover, part 12: the messages to a participant

> **What:** part 12 of [Ownership, fencing and takeover](../Takeover.md), written on 2026-12-25 (task `ad5`, T6 step 1): how a controller asks
> a node for `D3`, `D4`, `C1` and `C2`, who may ask, how a node refuses, and the session for it. **All of it is behind the key `all_origin_takeover`, which is off.**
> **When:** before building or reviewing any step of T6, or a controller that asks nodes (T9). **Sections:** Scope; The three messages; Refusals;
> Who may ask; A request at the node; The registry revision; Sizes; One request at a time; The takeover session; A restarted node; A stored answer holds the node; The one door; What a node says of its frames; Gates that stay stopped; What the asker does. [Part 13](13-building-the-messages.md) has the steps in which it is built, and what is open. This summary is not normative; the text below decides.

*Decided 2026-12-25 under the owner's delegation; the owner may override.* Where this part says that something is so today, the code was read for it.

## Scope

The steps, their effects and the stored answers are in [part 7 (T5)](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5); this part
only brings a request to `participant.Node` and its answer back. Triggers are `SEQUENCER` and `COLD`. Not here: `C3`, reports (`S1`, `S2`), frames,
installation, `PARTNER`, and the read-only query of `D1`. The controller asks its **own** node too, without a session, but with the same requests, checks, limits and refusals.

Everything is behind the key `all_origin_takeover`, off by default. Without it a node offers no takeover session, accepts none, and sends the bytes of before.

## The three messages

[Control bodies](../Normal-format/02-control-async-release-transition.md) (`HFSNCTL`), on a [takeover session](#the-takeover-session) only, on its control
connection. Kinds 49 to 57 are of this task; 52 and 53 are in [part 18](18-building-the-controller.md#9c-what-a-node-says-for-d1-and-d5), 56 and 57 in [part 11](11-broker-process.md#the-join-record-at-the-nodes). A kind that a session does not know, or one in the wrong direction, ends the session.

| Kind | Body after `ControlHeader` |
| ---: | --- |
| 49 `StepAsk` | `Ask uuid`; `Attempt uuid`; `Step u16 enum=19,20,33,34`; `To Launch`; `Trigger u8 enum=1,3`; `Closes []{Predecessor Hash; Promise bytes}` (min 1, max 32, strictly rising by predecessor). Controller to node |
| 50 `StepAnswer` | `Ask uuid`; `Answer bytes`: exactly the stored `HFSNTPA` record. Node to controller, as 51 |
| 51 `StepRefusal` | `Ask uuid`; `Attempt uuid`; `Step u16`; `Verdict u8`; `Reason u16`; `Predecessor Hash` (zero if it is about none); `Epoch u64`; `Term u64`; `Kept u64`; `Own u64`; `Waiting u64`; `Detail string` (max 1,024 bytes) |

- **Header.** `Authority` is the first predecessor of the request and `Closure` its closure. It is **not** the installed authority: the receiver may have none, or one
  that its floor closes. A node that knows the predecessor ends the session if the closure is another, but [only for an asker whose right is shown](16-the-steps-at-a-serving-node.md#the-session-at-the-node). Sender, receiver and session are those of the takeover session. Kinds 50 and 51 carry the same authority and closure.
- **`Ask`** is fresh for each message and only pairs it with its reply. The identity of a request is its key (attempt, step, node of `To`) with its bytes;
  a repeat is a new `Ask` with the same rest. A second reply to one `Ask`, or a reply to none, ends the session.
- **Cluster** is that of the session, and goes into the request's digest.
- **Who gives the answer** is the header's sender, who makes it is inside the stored bytes. The two may be [different launches](#a-restarted-node).
- **Promise** is empty at `D3` and `D4`, and the stored bytes of the controller at `C1` and `C2` ([bytes first](08-rc01-close-and-notes.md#t2-bytes-first)).
- `SUPERSEDED` and `CONFLICT` are **answers**: stored, and given in kind 50.

A body that does not decode, or a request that no controller sends (`ErrInvalid`), ends the session with a security event. Nothing was done.

## Refusals

A refusal is a reply. It is not silence, closes nothing, is not stored, completes no step and is no evidence. **It does not say that nothing was stopped:** rights that an
earlier or this request stopped stay stopped. `Waiting` is in milliseconds, by the node's monotonic clock. `Detail` is the last error for a person, UTF-8 without control characters; no program decides by it, and no key, token or
certificate goes into it. A field that the table does not name is zero, `Predecessor` too; for a verdict or reason of a later version nobody can check that.

| `Verdict` | Meaning | Fields |
| --- | --- | --- |
| 1 `BUSY` | The node is at another request, or still at an earlier sending of this one. **Nothing of the node was looked at.** | `Waiting`: for how long it has been at that one. `Detail` names its attempt and step |
| 2 `NOT_YET` | It may come by itself; the identical request may be sent again | `Reason`; `Waiting`: since when this node waits for it without a break; `Detail`: the last error |
| 3 `NEVER` | No launch of this node ever accepts this request | `Reason`, `Predecessor`; floor and `Kept` where the next table says so |
| 4 `PERSON` | Neither of the two is known. A person looks | `Reason`, `Detail`; `Own` at `revision-ahead` |
| 5 `OTHER_LAUNCH` | `To` is another launch of this node, and it left no answer. That launch needs its own [exclusion](08-rc01-close-and-notes.md#t2-close-per-launch) | the living launch is the header's sender |

**What the reader does not know is a refusal, never an answer and never a wait** (`StepRefusal.Read`). An unknown verdict is `PERSON`. So is an unknown reason of any verdict, as an old reader must not wait for what it cannot name; only `NEVER` stays `NEVER`: the attempt ends and a person looks.
The reason is then *unknown*, whatever its number, as the numbers are counted per verdict; at `NEVER` the number is shown. A known pair takes exactly the fields of the table, so a later version needs a **new reason** for a new field, and `BUSY` and `OTHER_LAUNCH` never get a reason.
`Kept` at `registry-revision` and `Own` at `revision-ahead` must be there: 0 is no revision, and the refusal is not taken. `OTHER_LAUNCH` from the very launch that was asked is not taken either.
One function makes the body from the error of the door, `participant.Refused`, and always one that the codec takes; an error that it cannot name is `PERSON(other)`, never anything milder. Only a request that no controller sends has no refusal: the session ends.
`Detail` is made from an error by `record.StepDetail` only: joined errors have line ends, and a body that the codec refuses would be silence.

### What an asker without the right is told

It is told that it is refused, and no more. The right of an asker is **shown** once the node has [found in etcd](#who-may-ask) that it is the controller of the attempt. Any other asker gets one of two things for **every** request, also for one that was answered, with every other field zero and no `Detail`:

| Refusal | When |
| --- | --- |
| `NOT_YET(not-shown)`, reason 5 | Etcd does not answer, or nobody looked, so nobody knows whose attempt it is |
| `PERSON(refused)`, reason 14 | Etcd names another controller or has no such attempt, denies the read, or its record cannot be read |

- **The right comes first** (slice 6d, C19): it is asked before anything of the node is looked at, so before an emergency, an install, `BUSY`, a stored answer and the names of the predecessors. Which of the two an asker gets, and on which way, depends on the request, the asker and etcd alone, **whatever the node's state is.**
  So nobody learns which attempt or launch a node is at, what it stored, promised, knows or has in its registry, or whether an attempt exists. A record that the node keeps in RAM serves its controller only; for anybody else etcd is read each time, else the reply would tell while etcd is away that this node had been asked for that attempt.
- **Only the look at etcd decides which of the two it is** (C42), and no error of the door shows in it. So a true controller waits while etcd is away, also where the node would refuse it for good.
- A request that no controller sends, whoever sends it, ends the session, as its bytes alone show that.
- The node's log has the refusal by name in every case, for [status](13-building-the-messages.md#the-slices-of-step-6) too.
- `NEVER(not-the-controller)` and `PERSON(attempt-unknown)` are not sent any more; their numbers stay taken. **At `PERSON(refused)` the asker reads etcd itself,** as it may: its attempt is gone, belongs to another node (it leaves it alone), or is its own from before a [restart](#gates-that-stay-stopped) (`NEEDS_OPERATOR(controller-restarted)`). If etcd names it as the controller, a person looks at the node.

### The reasons

**`NOT_YET`:** 1 `coordination` (etcd did not answer), 2 `startup-floor` (not complete, and etcd is what is missing), 3 `work` (rights are stopped, but admitted work or a sync has not ended [in time](#one-request-at-a-time)), 4 `no-room` (no space for an answer on the disk), 5 `not-shown` ([above](#what-an-asker-without-the-right-is-told)).
An endless wait looks the same at first, and no list of etcd's replies is complete: an empty user name, a damaged member and a server that is no etcd are all taken for a wait today.
So the node says since when and with which last error, and **status shows both at the node** ([built](../Replication-protocol-W1-config.md#not-installed-ad5-t6) for the startup floor) **and at the controller.** No time turns `NOT_YET` into another verdict or into a close.
`Waiting` starts again with a new launch; the controller therefore also keeps the time of the first `NOT_YET` of that key in its own log.

**`NEVER`:** the guest of a healthy node is not to be stopped for it.

| Reason | For the attempt | A later attempt |
| --- | --- | --- |
| 1 `registry-revision`, with floor and `Kept` | ends `SUPERSEDED` | only with a [registry revision of at least `Kept`](#the-registry-revision) |
| 2 `counters-exhausted`, with the floor | `NEEDS_OPERATOR` | does not help; only a new generation |
| 3 `retired`, 4 `invalid-promise`, 5 `answer-too-large`, 7 `two-predecessors-of-one-volume` | `NEEDS_OPERATOR` | may do better, after a person looked |
| 6 `conflict-too-large` | `QUARANTINED`, as after `CONFLICT` | as after `CONFLICT` |
| 8 `not-the-controller`, [not sent any more](#what-an-asker-without-the-right-is-told) | the **asker** stops. If another node is its controller, the attempt is left alone. If it is the asker's own from before a [restart](#gates-that-stay-stopped), it goes no further: `NEEDS_OPERATOR(controller-restarted)` | started by an operator, never by itself |
| 9 `attempt-differs`: etcd's record of the attempt has another predecessor, volume, trigger or counter | `NEEDS_OPERATOR` | may do better |
| 10 `not-reserved`: a volume is reserved by another attempt | ends `SUPERSEDED` | by the rule for [who may supersede](05-rc04-generations-rc02-entry.md#entry-into-the-transition) |

1 to 7 are the reasons of the code (`participant.Reason`), with the same numbers.

**`PERSON`:** 1 `damage`, 2 `newer-format`, 3 `store-full`, 4 `store-failed`, 5 `promise-gone`, 6 `other-request` (the key was answered for other bytes), 7 `unknown-predecessor` (P6's `UNKNOWN_PREDECESSOR`), 8 `coordination-denied`,
9 `coordination-unreadable`, 10 `revision-ahead`, 11 `attempt-unknown` (not sent any more), 12 `other`: every error without a name of its own, 13 `emergency` ([the door](#the-one-door)), 14 `refused` ([above](#what-an-asker-without-the-right-is-told)), 15 `write-uncertain`: [only a restart of this daemon ends it](15-the-status-of-a-takeover.md#what-ends-an-uncertain-write), as at 4. If an error has several names, the one that needs a person goes before the one that may pass. The controller holds with `NEEDS_OPERATOR(<node>:<reason>)`.
After the cause is gone the same request may be sent again; the node decides afresh.

*A refused certificate* is 8 only if **every** endpoint refused (review, finding 9; built with step 3). If some did, it is `NOT_YET(coordination)` and `Detail` says how many and why: one member with a wrong certificate passes by itself
when the others are back. An endpoint counts as refusing from its refusal until it takes a connection; each read that etcd did not answer brings a new client, which begins without any.

## Who may ask

`D3` stops the gates of a node for good (with `all_origin_etcd_gate`, `D2` ends its service [before that](08-rc01-close-and-notes.md#t2-detection)). So an admitted address is not enough. The node itself reads etcd, linearizably and with its own rights of a daemon (it may read `transitions/`
and `reservations/`, and writes nothing), and compares. The first two rows are **the right**, and they come before all else. The others name what the node has on its disk; they come right before the first effect of a request, and only for an asker who has the right:

| Against | Must hold | Else |
| --- | --- | --- |
| `transitions/<attempt>`, which exists exactly if the reservation was committed | it is there | `PERSON(refused)`. In the log: the attempt is unknown. A controller read it before it asked (`D2`), so an etcd was lost or put back |
| its `Controller` | is the launch, node **and** incarnation, that sent **this request**, by its header | `PERSON(refused)`. In the log: not the controller |
| its `Trigger`, `Predecessors` | equal trigger; every predecessor of the request is listed | `NEVER(attempt-differs)` |
| its `Members`, `Reserved` | every volume of each named predecessor, **as the node's own disk has that authority**, is a member; at `C1` and `C2` the promise has the epoch and term that are reserved for it | `NEVER(attempt-differs)` |
| `reservations/<volume>` of each of these volumes | names this attempt | `NEVER(not-reserved)` |

- **For each request,** and not once when the session opens: a session says who is at its other end, and never what that launch may do.
- **Etcd away:** `NOT_YET(not-shown)` at the first two rows, `NOT_YET(coordination)` at the others, and nothing is stopped. Denied, or a record that cannot be read: `PERSON(refused)`, and at the last row `PERSON` 8 or 9; the log has the cause.
- `attempt-differs` and `not-reserved` name the predecessor that is the cause; at a wrong trigger, the first.
- **Once per attempt and launch.** The attempt's record never changes, so a launch that found the right keeps the record in RAM and compares each later request with it, the sender too, without etcd; and so it keeps which reservations it found. So the steps after `D3` go on while etcd is away, as the
  [design](../../design/Takeover-in-the-daemon.md#crashes-and-lost-messages) says. A new launch of the node reads again, and so does the next request after a read that failed or named somebody else.
- **A reservation that is lost later** is not seen by this, and need not be: the later attempt has higher counters, and [part 5](05-rc04-generations-rc02-entry.md#entry-into-the-transition) says why the effects of the earlier one are safe to leave.
  At `C1` the order of the promises (P2) decides, not this check.
- **A stored answer** goes to the controller only, for the identical request, without the last three rows: that stops and writes nothing. Until 2026-12-25 whoever asked got it, also while etcd was away. But then the reply told an asker without a right what the node had answered.
  **The price:** a node that restarted while etcd is away hands on no answer until etcd is back (`NOT_YET(not-shown)`). It costs time and no answer; the same request gets the same bytes then.
- **What it is worth.** The transport knows a node by its address, and the incarnation is what that node says ([Transport](../Transport.md#address-identity-and-admission)). The check stops a wrong, old, lost or invented attempt and an asker that is not the controller. It does
  not stop an admitted node that lies; nothing in this cluster does.
- **A restarted controller** is another launch, so it gets `PERSON(refused)` for all, also for what was answered. Its attempt goes no further, and **only an operator starts the next one**; [what that costs](#gates-that-stay-stopped) is not little. [Part 7](07-rc09-rc12-rc01-promise-store.md#rc09-controller-skeleton-decisions) lets it go on with its log. That stays right for steps
  that ask no node. Here the stricter rule holds. With A lost, the controller is in the pair that `D1` recorded, so its restart ends the attempt anyway. At `COLD` it can be the third node: there the rule ends an attempt that could go on, which costs one attempt and no safety. The other choice, the same node with any incarnation, needs a rule against two controllers of one node.

## A request at the node

In this order. All before 10 has no effect.

1. The session is a takeover session, and the header fits it. Else it ends.
2. The body decodes, within its [size](#sizes), and is a request that a controller sends. Else the session ends.
3. **At all four steps, `D3` first of all: the right** ([who asks](#who-may-ask)). Else one of the two [bare refusals](#what-an-asker-without-the-right-is-told). Everything after this goes to the attempt's controller, by name.
4. [The door](#the-one-door) lets it in, and the place is free. Else `PERSON(emergency)`, `BUSY` or `PERSON(other)`.
5. The attempt is not blocked by an unreadable answer; if the key is answered, the request is the identical one; each promise that an answer says is kept is on disk. Else `PERSON`.
6. A stored answer is given. **End.**
7. `To` is this launch, else `OTHER_LAUNCH`. The predecessors are known, no two over one volume, the promise is that of the attempt's other step, the answer will fit, and the store can be written.
8. At `C1` and `C2`: the promise's registry revision is [not above the node's own](#the-registry-revision).
9. The rest of the [comparison](#who-may-ask): trigger, predecessors, members, counters, reservations. Then the door is asked once more for an emergency, as etcd was read meanwhile.
10. The rights under all named predecessors stop. The step runs. The answer is stored and synced, then sent.

At 4 it does not wait: `BUSY` comes at once, also [while an install waits](16-the-steps-at-a-serving-node.md#the-place-and-who-goes-first). The closure in the header is compared after 3, [and not at 1](16-the-steps-at-a-serving-node.md#the-session-at-the-node).

## The registry revision

A promise with registry revision R that a node keeps refuses every later promise with a lower one, for this volume and generation, for good (P2). One wrong, high R would so close the node for every attempt with the true revision, and
"rediscover" would find the same registry again without end; each round leaves two answers, so after 2,048 rounds the store is full (finding 11). Three rules:

1. **No node keeps a promise above its own registry.** `R > own` is `PERSON(revision-ahead)` with `Own`, before any effect. It is not `NEVER`, because the node's registry may rise. A correct controller never causes it: a session exists only between nodes with
   exactly the same registry revision. The same comparison belongs before every other way into the promise store (`I8`, `I3`), when they are built.
2. **The refusal names the kept revision.** `NEVER(registry-revision)` has in `Kept` the highest registry revision of a kept promise over all volumes of **all** predecessors of the request, not only the first that refused. A worse refusal at one of them [comes first](15-the-status-of-a-takeover.md#what-a-refusal-needs) (C43). If one of them cannot be read, the highest is not known, and the refusal is that `PERSON`.
3. **Rediscovery ends.** The attempt ends `SUPERSEDED`, and the controller syncs node and `Kept` in its log. No attempt over that closure is reserved while the registry of the controller's node is below the highest `Kept` that it knows: `NEEDS_OPERATOR(registry-revision:<node>:<Kept>)`. So
   there is no second round with the same registry. A controller on another node, which does not know it, makes one round and then knows.

**The way out, for an operator,** which whoever shows one of these two refusals has to tell with it (`participant.WayOut`, a list in the order in which it is done). In the end the registry revision is raised, in the policy in etcd and in the static configuration of **every** node; until all have it, there is no session between those that differ. `Kept` itself is enough.
**A raised registry cannot be taken back, and neither can a promise that a node keeps.** So it is raised only after the questions are answered and the guests are stopped (C44).
**This restarts every daemon,** because a daemon reads its registry only when it starts (`InstallRegistry` has no caller in it). Then each launch that had rights under the old authority is over, has closed nothing for a new attempt, and needs its own
[exclusion](08-rc01-close-and-notes.md#t2-close-per-launch). So whoever only restarts the healthy daemons learns afterwards that their guests must be stopped too. In practice the order is:

1. Read `Kept` at every node, and take the highest. With a lower one all guests stop once more. **Today it ends here, and not even this can be done** ([below](#what-is-missing-for-a-raised-registry)); stop no guest for it.
2. Stop the guests in order, under the guard, so that each stop is recorded. The volume is away from here on.
3. Raise the registry in etcd's policy and in the configuration of every node. Start the guests, **under the guard too**: it records each boot, and a later proof that a guest was stopped or followed by another boot hangs on that record.
4. Start a `COLD` attempt.

**After `PERSON(revision-ahead)` the controller's promise is looked at first.** A session exists only between equal registry revisions, so most likely the promise is wrong and the node is right: that is so if both registries are equal, or if the promise is above that of the controller's node too. Then the attempt ends, **nothing is raised**, and the fault is in the controller. [The daemons are left alone](#after-a-wrong-promise). Whoever raised the registry would make the node take the wrong promise and keep its revision for good.
Only if the node's registry is behind that of the controller's node, the list above holds, with the highest of every `Kept` and of the controller's registry.

At 2^64 − 1 this works once: the registry can never change again. Otherwise only an authorized new recovery generation helps. Never edit or remove the promise file.

### What is missing for a raised registry

C46. **There is no safe way to do step 3 today, so nobody begins with step 2.** The daemon and its configuration are inside the guest, and a member of etcd may be too. With all guests off nobody reaches them. Whoever starts a guest by hand to get at them makes a boot that the guard
has not recorded, and a later proof that a guest was stopped hangs on that record. It opens nothing, but costs the proof. What is missing, each with its own review:

- **A way to read `Kept` at a node** (C49). No command and no status shows it: it is in the binary promise file, and only a refusal names it, for the node that refuses.
- **A command that ends an attempt** (C49), for a wrong promise.
- **The launch guard in use.** It is built and off (`launch_guard=off`), so no start of a guest is recorded, nor its stop.
- **A guarded start with the daemon held back:** the guest runs, its configuration can be written, and it is certain that no daemon starts before every node has the new one. Nothing defines or checks that.
- **A tool that raises the policy.** `coord.Client.PutPolicy` compares and swaps, but no command calls it. Nothing compares the policy with the configuration of every node before a daemon starts.
- **A place for etcd** that is settled: with its members in the guests, the policy can be written only while enough of them run, so after the guarded start.

Until then the volume stays away in this case, and the attempt at `NEEDS_OPERATOR(registry-revision:<node>:<Kept>)`. `WayOut` says so, before the list. Whoever closes these gaps writes the steps here and in `WayOut`, and tries them on the lab, before the list is shown to anybody as something to do.

### After a wrong promise

C46. The attempt ended and nothing was raised, but its `D3` came before its promise. **So the gates that it stopped stay stopped, also at the healthy nodes: they still serve nothing.** [A stored answer holds the node](#a-stored-answer-holds-the-node), so only another attempt that installs a successor opens them.
**Restarting the daemons opens nothing,** and it costs each launch its [exclusion](08-rc01-close-and-notes.md#t2-close-per-launch): from a fault in one attempt it makes a stop of all guests. The daemons stay up, the fault in the controller is found, and the next attempt goes to the launches that live.

## Sizes

The daemon's connection takes messages of 1 MiB (1,048,576 bytes), with the envelope. A stored answer of 1 MiB could never be sent, so its limit went down.

| What | At most |
| --- | ---: |
| body of 49, 50 or 51 after the header, checked before any field is read | 1,044,480 bytes, as for kinds 47 and 48 |
| `Answer`, the whole stored record | 1,040,384 bytes (1 MiB less 8 KiB) |
| `Closes`, encoded, with all promises | 1,040,384 bytes |
| `Detail` | 1,024 bytes |

- **Answer.** The node checks the largest possible answer before it stops anything, as today (`answer-too-large`, `conflict-too-large`), but against the new number. That is the limit of the record too, since step 2. No store exists outside of tests, so nothing old gets unreadable.
- **Request.** The controller checks it before it writes the INTENT of the step. Too large: `NEEDS_OPERATOR(request-too-large)`, and nothing is sent. One promise with 4,096 exclusions has about 730,000 bytes and fits; two of them do not.
  A closure of so many predecessors is outside the first version (one volume).
- **No parts.** A message is never split: half a request or half an answer would be a state of its own at both ends.
- **Handshake.** Both ends must offer at least 1 MiB for a message, else there is no takeover session: a greeting with 18 and less does not decode.
- Lengths and counts are compared with the bytes that are left before room for them is made. A refused body is named by its field (`StepAsk.To: ...`).

## One request at a time

A node works on one request at a time, over all attempts and sessions. The place must not be held by an asker that is gone.

- **Limit.** The node replies within two thirds of the transport's read timeout, 20 s by default, counted from the receipt. A session has no PING, so a later reply could meet a closed connection. Reads of etcd count.
- **At the limit,** or when the session ends, the node stops waiting for etcd and for admitted work ([part 16](16-the-steps-at-a-serving-node.md#an-ask-and-its-time); built with 6i-2b). If the session is there it says `NOT_YET(work)` or `NOT_YET(coordination)`. A **sync** that has begun is never abandoned: it ends, and if the
  answer is then complete it is stored for the repeat. Until that sync has ended the place is not free, and others get `BUSY`. Admitted work does not hold the place: one write that is stuck must not keep the node from every other attempt. The real `Ledger` keeps the same rule for its syncs. What was stopped stays stopped.
- **`BUSY`** is said at once; nothing queues. The connection is read while a request runs, so a second ask gets its `BUSY`. One asker has one ask open per node.
- **Repeats wait** (C81): from 1 s after the reply or the lost session, doubling to 30 s, each with some chance in it, so that two askers do not keep step. **That holds after `BUSY` above all:** it comes at once, so an asker without a pause would ask as fast as the network lets it for as long as a disk hangs. It also gives an install that waits its turn. `BUSY` never ends an attempt, however often it comes. The asker takes no reply within the full read timeout as uncertainty, closes the session and repeats on a new one.
- **Two attempts at once** thus come in turn. Which one wins is decided by etcd (`D2`) and by the order of the promises, never by who got the place.

## The takeover session

A normal session cannot carry this. It needs an installed authority that no floor closes, on both sides; after `C1` there is none. And a node that restarted has another incarnation than the one that its peers have pinned.

**It is not the [recovery-only handshake](01-recovery-unit-and-restart.md#all-origin-restart-and-readiness-addendum-r17) of R17.** There, reaching the recovery-only state confirms that an old launch is revoked, after its discontinuity was recorded. The session here records and confirms
nothing of that kind, and nobody may read it as a revocation. When R17's handshake is built it needs a mark of its own.

- **Descriptor.** `HFSNCAP` with `features` = **18**: bit 1 (control) and bit 4 (value 16, reserved for this task). Without bit 0: no records pass. Without bits 2 and 3. Exactly 18 on both sides, never lowered. The value of normal sessions does **not** change, so nodes with and without
  the key keep their normal sessions, and the key can be set node by node.
- **An old node, or one without the key,** refuses the greeting: 18 is an unknown value to it, and that connection ends. Its normal session stays. The asker sees a node that offers no takeover session, and cannot tell why; status says so.
- **Handshake.** The 3.0 HELLO on the control class. Checked are cluster, address, admission, equal registry revision and local revocation, as for every session. **Not** asked for: an installed authority, `READY`, a manifest, a pin. A live or bulk connection cannot join it.
  The accepting side knows it by the 18 in the first frame. It offers it by the key alone, also when it has no authority and so no normal session to offer.
- **Launches.** Each side learns the other's incarnation from the greeting and **neither compares it with the pin nor moves the pin**. Nor does it order incarnations: they have no order. `ExpectIncarnation` stays what it is, and does not end a takeover session; under a closed authority it goes on refusing.
- **Beside the normal session.** A table of its own, at most one per peer **and direction**, that is, who dialled. Opening, replacing or losing a takeover session never closes, replaces or delays a normal one, and the reverse, except that `Close`, a new registry and a local revocation of the peer end both.
- **A newer one replaces the older** of the same peer and the same direction, never one of the other direction: two controllers that ask each other must not cut each other off. An asker that restarted must not wait for a dead connection. The [end of a session](#one-request-at-a-time) ends the waiting of its request.
  It replaces when its handshake is complete, not before: a greeting alone ends nothing. So a greeting that was given up in its last step can still replace the session opened after it, also that of a newer launch (review, finding 32). It costs a repeat, no safety. *For step 7:* a session that ends just after it was opened is an ordinary case.
- **Places.** It has two of its own per peer, one for each direction, outside of the connection limit, so that neither kind can take the other's. One dial to a peer is under way at a time.
  An accepted connection has no place yet: its first frame says which kind it is, and only then is a normal one counted, and refused at the limit. Until then there are at most four for each peer's address, one more than without the key.
- **Limits.** Its own and fixed: messages of 1 MiB, 4 messages and 2 MiB queued. The daemon's normal connections may already use all of the 128 MiB that they are allowed.
- **Who dials:** the controller. It closes the session when it has nothing open. Idle, it ends at the read timeout. It sends an ask only if the last frame that it received on the session is no older than a quarter of that timeout, and else opens a new one: its own read deadline counts from that frame, so on an older session a reply in time could come too late.
  With the two thirds that the [node may take](#one-request-at-a-time) a twelfth is left for the way there and back, 2.5 s by default. The session itself refuses the ask, by a name that says "open a new one", so no asker can forget it. All nodes have the same read timeout; it is no key.
- **Rights.** None come from it. It carries kinds 49 to 51 and nothing else, and no other session carries these. **An ask goes only the way of the dial, an answer or a refusal only back.** The transport itself holds these two rules.
  **The Authorizer is not asked and is told nothing of the session:** it decides under an installed authority, which this session must not need. So it binds no launch, declares no role and learns no revocation. Who may ask is [the node's](#who-may-ask) to check, for each request.
  *For step 6:* the emergency gate shuts a peer out by the Authorizer **and by a pin that no launch has**. This session sees neither: a barred peer gets in, and its session of before goes on. A node in an emergency [refuses by itself](#the-one-door) (C31).
- **Its own type.** The session is handed out by an accept of its own and is no `Conn` to its user. So no code that opens normal sessions can get it by mistake.

## A restarted node

1. C restarts. Its floor closes the old authority, or is not complete, or its disk holds earlier data: it installs nothing. It must still **run** (step 3 below), open its answer store, and know volumes and the old authority from its own disk.
2. The controller dials it as above. The greeting names the new launch, whatever the pin says.
3. Two launches are kept apart: the one **asked** (`To`) and the one **at the other end** (the header's sender).

| Asked is | At the other end | What happens |
| --- | --- | --- |
| the old launch, `C1` or `C2` stored | the new one | it hands the stored bytes on. They count and close the rights of the **old** launch only |
| the old launch, `D3` or `D4` stored | the new one | the bytes come, and the asker takes them as no answer (`ErrHandedOn`): that gate and RAM are over |
| the old launch, nothing stored | the new one | `OTHER_LAUNCH`. The old launch needs exclusion; time does not help |
| the new launch, key free | the new one | an ordinary request. It closes the rights of the **new** launch only |
| the new launch, key answered by the old one | the new one | `PERSON(other-request)`. The controller does not send it: one key, one answer. It starts another attempt |

A new launch before `C4` [enlarges the inventory](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5); that check is the controller's (T19). An answer that says it was made by a launch which was not asked is refused, whoever sends it.

## A stored answer holds the node

Slice 6a. Every answered step has stopped the rights under the predecessors that it names, and [nothing but a successor](#gates-that-stay-stopped) opens them. After `C1` the promise floor keeps such a node from its old authority; after `D3` and `D4` only this does.

- **Before every install,** at the start and later, the node looks at its stored answers. An answer of **any step and any outcome** holds the authorities that it names as predecessors. Another authority, so also the successor, is not held by it.
- **What cannot be read holds every authority:** a damaged file, one of a later version, a directory of another version or cluster, a strange name, an error of the disk. Nobody knows whether it was a `D3` and for whom. The same after a write of the store with an uncertain end. A temporary file holds nothing: its answer was never given.
- **The control directory is judged by names alone:** an entry `participant-v<number>` other than `participant-v1` holds the node, whatever it is, also a link or a socket. Another entry holds nobody, such as the socket of the running daemon, or a file that goes away meanwhile.
- **Without `all_origin_takeover` too,** whatever other keys are set: whoever takes the key away must not open the gates. There the node only looks: it makes no directory, takes no lock, syncs and changes nothing, and without a store it does what it did before. With the key it asks the store that it has open; a store that does not open refuses the start, as before.
- **The node runs on** as one without an authority. With the key the reason is `GATES_STOPPED` or `ANSWER_UNREADABLE`, and it completes its floor, so that it can take a promise. Without the key each try to install says why in the log, and the start touches no promise floor.
- What it could not read without the key it reads again at the next try; with the key it stays unread until the next start, as for the attempt that it blocks.

### No older build

C33. **A build before slice 6a knows nothing of stored answers.** On the control root of a node that answered a `D3` it installs the old authority and has all its rights again, with the key and without; no code can cure that. So:

- **Before the first ask,** every node of the cluster runs a build with 6a to 6j, and only then the key is set, on any node. That is the upgrade order.
- **After it** none of these nodes goes back to a build before 6a, not even for a try, as long as there is a directory `participant-v1` in its control directory. An older binary, an older image of the guest, and a copy of the control directory from before the answer all come to the same. Tried with real builds (6j-5): one before 6a installs the authority behind a `D3`, and holds behind a `C1`, whose promise it knows; the last one before 6j holds behind both. This build then finds its answers as they were.

## The one door

Slice 6b. Every ask goes to the steps through one door, `participant.Door`, whoever sends it: a session, or the controller at its own node. The door asks first [who asks](#who-may-ask), and none is made without a reader of etcd. Then, for the controller of the attempt, in this order:

1. **An emergency refuses** (C31), before anything of the node is looked at: all four steps, and stored answers too, on any session, also one from before. That is so while the boot gate found an active emergency, and while the gate's mode is not normal, so also while it denies all or has no policy yet. `PERSON(emergency)`.
   The mode is asked again before the first effect and before an answer goes out. A step that an emergency overtakes ends, and its answer is kept and not given.
   **One that begins while the daemon runs is seen too (C40, 6j-1):** at each of the three looks the node reads the [registry](../Emergency-daemon-wiring.md) from the disk, with the boot gate or without it. It must be normal, and the very record of the start: another one may mean that an emergency came and went. Pending, unreadable, or not read within a sixth of the read timeout counts as an emergency. Only the door does this. Normal frames and installs go by the gate, which has its policy from the start. A node without a registry knows of no emergency, and answers in one.
2. **An install shuts the door** (C28). Every way to an authority shuts it first, a transition too, then looks for a [stored answer](#a-stored-answer-holds-the-node), and only then installs. An ask in that time is refused before any look at the node: `BUSY`, with the install in `Detail`.
   The other way round, an ask that runs keeps the install out. Neither waits for the other: the node says `BEING_ASKED`, the install is tried again, and until then it [goes before every new ask](16-the-steps-at-a-serving-node.md#the-place-and-who-goes-first) (C39).
3. **A node with an authority answers all four steps** [as a held one does](16-the-steps-at-a-serving-node.md#the-door-of-a-serving-node). An install [brings its steps along](16-the-steps-at-a-serving-node.md#the-door-of-a-serving-node); after one that failed those of before are there again.
   From the look at its disk the node puts steps behind the door only if no authority is installed, and that is looked at under the lock that every install holds (C38): an install that failed may end after a transition put another authority in place.

**An ask that stopped rights holds its launch, also without a stored answer.** What was stopped stays stopped, so this launch does not install that authority again (`GATES_STOPPED_UNANSWERED`). The next launch asks the disk only: nothing was answered.

**Nobody goes round it.** Outside of its package the steps cannot be made or asked but by a `Door`, and none is made without a function that tells of an emergency. A test lists who makes a door, who opens the answer store, who uses the door of a node and who puts an authority in place, also at the authorizer itself; a slice that adds one has to change that list, in its review.

## What a node says of its frames

`D4` and the last frame of `C2` come from the node's `Ledger` (step 5). It reads RAM and the node's own streams, and writes no frame.

- **Nothing waits in RAM for a sync.** Every frame that a daemon creates today (grant, selection, acceptance of M, fragment, choice, result) is synced in the call that creates it, and nobody is told that it is durable before. (The bytes of a fragment are sent while they are synced; the DURABLE for it follows the sync.) A grant is so by way (a) of
  [G-13](../Replication-protocol/01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13), as built in `sequencer.StreamAllocator`. So once the admitted work has ended, `D4` answers *nothing was pending*, and the most frames that it can name is 0.
  One thing can be in RAM only: an acceptance for which A's stream had no room. It was sent to nobody and proves nothing, so `D4` does not name it. (B's memory of transactions is in RAM too, and [there `D4` says *lost*](14-the-rights-of-a-serving-node.md#bs-memory-of-transactions).)
  **Whoever moves a sync out of that call, as way (b) would, has to change this ledger in the same change:** `MaxPending` counts what can wait, and `Preserve` syncs and names it.
- **A write with an uncertain end** (an error of the disk, or a cancelled append) is neither pending nor absent. The journal then takes no frame until the next start, and the ledger gives an **error, no answer**, at `D4` and at `C2`. Only a new start can tell what is on the disk, and that is a later launch: [what a person does](15-the-status-of-a-takeover.md#what-ends-an-uncertain-write).
- **A running append of another writer** of the stream (a checkpoint, a release) is waited for, but not longer than the request. It holds no right, so nothing drains it.
- **A later launch** has written nothing and had no RAM under the predecessor. On the node of A or B the answer is *lost* whatever the ledger says ([T5](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5)); on another node *nothing was pending*.
- **The last frame.** Each launch writes a journal of its own, so a node has several streams under one authority, and no order between them is on the disk. `Last` is the last frame of the answering launch's own journal. If that launch wrote none, it is the last frame of **one** earlier journal of the node: of those that still have a frame, the last by the bytes of the stream, so that a repeat names the same.
  **It is a frame that is durably there, and no more:** not the newest of the node, no frontier and no upper bound, for no journal, not even its own (a writer without a right may go on). Another journal of the node can hold later, acknowledged frames. **What a node has comes from the report of `S1`, for every journal of it** (C32).
- *There is none* means that no journal of this node under the predecessor that is **in its place** has or had a frame. If all frames of all of them were trimmed, that would be false and no frame can be named: an error.
  **It proves no absence** and completes nothing by itself (C32): it is also said after a journal was set aside from its first frame on, or when the directory of the journals is gone, and the bytes of a fragment can be at A although its append failed here.
- **Every earlier journal must open,** also when another one could give the frame: opening verifies it and syncs file and directories, so a power cut takes back nothing that was named. One that is damaged, torn at its end, or has a strange name is an error. A torn end is set aside by the operator's command, as for every other use; `S1` is to read it (T8).
  A slow open ends with the request, and so does the wait for a lock that somebody else holds at the disk; the repeat goes on with the journals that are already open.
- **The errors** are `PERSON(write-uncertain)` for such a write and else `PERSON(other)`, with `Detail`, except the end of the request's time, which is `NOT_YET(work)`. Nothing of them is stored; what was stopped stays stopped.

**A serving node has the same ledger** (slice 6g): [why it holds there](14-the-rights-of-a-serving-node.md#the-frames-of-a-serving-node), and [A's issued frontier](14-the-rights-of-a-serving-node.md#the-issued-frontier), which `C2` gives beside it. Nobody can ask one before 6i.

## Gates that stay stopped

`D3` stops gates for good, with the etcd gate already `D2`, and nothing opens them again but the installation of a successor. An attempt that goes no further so leaves healthy nodes that serve nothing. The ordinary way there is a restart of the controller's **daemon**, with its guest running on:

1. The operator starts attempt X on B. `D3` is answered, and B's daemon restarts. X goes no further. **No part starts another attempt by itself** (decision 1 of the [design](../../design/Takeover-in-the-daemon.md#open-decisions)).
2. The operator starts Y on B. Y takes over what X did, the stopped gates among it, but [nothing that X proved](08-rc01-close-and-notes.md#t2-proof-per-attempt). It needs a close of B's **old** launch. That launch is over and cannot answer, so what is left is a stop of B's guest, or `COLD`.
3. The stop of B's guest ends B's new daemon too, which is the controller of Y, and B is [out of the pair](08-rc01-close-and-notes.md#t2-who-ends) until it lives as a recovery launch. With A lost, C alone is no pair.

**So one restart of a daemon after `D3` turns a `SEQUENCER` takeover into a wait for a partner, or into `COLD`.** That is the price, and the safe rule stays: a new attempt, and exclusion of every old launch. To let the old attempt go on would not help, as its pair is lost with the launch.
Before an operator starts a takeover, the command says so: *do not restart the daemons of B and C until it is finished.*

**What shows it:** [part 15](15-the-status-of-a-takeover.md#attempts), at every node, also at one that nobody asks any more. A line without a request for ten minutes is marked, for a person; the mark opens nothing. **All this is about a stop with a stored answer.** Where a step stopped the gates and stored none, [a restart helps](15-the-status-of-a-takeover.md#why-a-node-holds).
The command, which names these costs: [9e](18-building-the-controller.md#9d-to-9f).

## What the asker does

| Reply | It |
| --- | --- |
| an answer | checks it against its own request (`ReadResponse`), syncs it in its log, and never replaces the first one |
| no reply, a lost session | knows nothing. Repeats the identical request. **Never** a close, never a no |
| `BUSY`, `NOT_YET` | repeats [after a pause of 1 s or more](#one-request-at-a-time), shows since when, and with which last error |
| `NEVER`, `SUPERSEDED`, `CONFLICT` | ends or holds the attempt as above. From then on the attempt **closes nothing more**, not by an answer and not by exclusion, and never completes `C4` |
| `PERSON` | holds. Asks for no stop of the guest because of it |
| `OTHER_LAUNCH` | leaves the old launch to `C3` |

`fence.Closer` keeps the last rule of `NEVER` since T19: once it is told to rediscover, or of a conflict, it takes no exclusion and is never complete (finding 12, C14).

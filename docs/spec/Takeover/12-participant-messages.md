# Ownership, fencing and takeover, part 12: the messages to a participant

> **What:** part 12 of [Ownership, fencing and takeover](../Takeover.md), written on 2026-12-25 (task `ad5`, T6 step 1): how a controller asks
> a node for `D3`, `D4`, `C1` and `C2`, who may ask, how a node refuses, the session for it, and the steps in which it is built. **All of it is behind the key `all_origin_takeover`, which is off.** The table of the steps says what is built.
> **When:** before building or reviewing any step of T6, or a controller that asks nodes (T9). **Sections:** Scope; The three messages; Refusals;
> Who may ask; A request at the node; The registry revision; Sizes; One request at a time; The takeover session; A restarted node; A stored answer holds the node; The one door; What a node says of its frames; Gates that stay stopped; What the asker does; The steps of T6; The slices of step 6; Open. This summary is not normative; the text below decides.

*Decided 2026-12-25 under the owner's delegation; the owner may override.* Where this part says that something is so today, the code was read for it.

## Scope

The steps, their effects and the stored answers are in [part 7 (T5)](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5); this part
only brings a request to `participant.Node` and its answer back. Triggers are `SEQUENCER` and `COLD`. Not here: `C3`, reports (`S1`, `S2`), frames,
installation, `PARTNER`, and the read-only query of `D1`. The controller asks its **own** node too, without a session, but with the same requests, checks, limits and refusals.

Everything is behind the key `all_origin_takeover`, off by default. Without it a node offers no takeover session, accepts none, and sends the bytes of before.

## The three messages

[Control bodies](../Normal-format/02-control-async-release-transition.md) (`HFSNCTL`), on a [takeover session](#the-takeover-session) only, on its control
connection. Kinds 49 to 55 are reserved for this task; 52 to 55 have no meaning yet. A kind that a session does not know, or one in the wrong direction, ends the session.

| Kind | Body after `ControlHeader` |
| ---: | --- |
| 49 `StepAsk` | `Ask uuid`; `Attempt uuid`; `Step u16 enum=19,20,33,34`; `To Launch`; `Trigger u8 enum=1,3`; `Closes []{Predecessor Hash; Promise bytes}` (min 1, max 32, strictly rising by predecessor). Controller to node |
| 50 `StepAnswer` | `Ask uuid`; `Answer bytes`: exactly the stored `HFSNTPA` record. Node to controller, as 51 |
| 51 `StepRefusal` | `Ask uuid`; `Attempt uuid`; `Step u16`; `Verdict u8`; `Reason u16`; `Predecessor Hash` (zero if it is about none); `Epoch u64`; `Term u64`; `Kept u64`; `Own u64`; `Waiting u64`; `Detail string` (max 1,024 bytes) |

- **Header.** `Authority` is the first predecessor of the request and `Closure` its closure. It is **not** the installed authority: the receiver may have none, or one
  that its floor closes. A node that knows the predecessor ends the session if the closure is another. Sender, receiver and session are those of the takeover session. Kinds 50 and 51 carry the same authority and closure.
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
| 1 `BUSY` | The node is at another request, or still at an earlier sending of this one. **Nothing was looked at.** | `Waiting`: for how long it has been at that one. `Detail` names its attempt and step |
| 2 `NOT_YET` | It may come by itself; the identical request may be sent again | `Reason`; `Waiting`: since when this node waits for it without a break; `Detail`: the last error |
| 3 `NEVER` | No launch of this node ever accepts this request | `Reason`, `Predecessor`; floor and `Kept` where the next table says so |
| 4 `PERSON` | Neither of the two is known. A person looks | `Reason`, `Detail`; `Own` at `revision-ahead` |
| 5 `OTHER_LAUNCH` | `To` is another launch of this node, and it left no answer. That launch needs its own [exclusion](08-rc01-close-and-notes.md#t2-close-per-launch) | the living launch is the header's sender |

A verdict that the reader does not know is `PERSON`, and its reason is *unknown*, whatever its number: the numbers are counted per verdict (`StepRefusal.Read`). A reason that it does not know keeps its verdict and is shown as a number; at `NEVER` the attempt then ends and a person looks.
A new reason never gets a verdict that is milder than the old reader's. A known pair takes exactly the fields of the table, so a later version needs a **new reason** for a new field, and `BUSY` and `OTHER_LAUNCH` never get a reason.
`Kept` at `registry-revision` and `Own` at `revision-ahead` must be there: 0 is no revision, and the refusal is not taken. `OTHER_LAUNCH` from the very launch that was asked is not taken either.
`Detail` is made from an error by `record.StepDetail` only: joined errors have line ends, and a body that the codec refuses would be silence.

**`NOT_YET`:** 1 `coordination` (etcd did not answer), 2 `startup-floor` (not complete, and etcd is what is missing), 3 `work` (rights are stopped, but admitted work or a sync has not ended [in time](#one-request-at-a-time)), 4 `no-room` (no space for an answer on the disk).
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
| 8 `not-the-controller` | the **asker** stops. If another node is its controller, the attempt is left alone. If it is the asker's own from before a [restart](#gates-that-stay-stopped), it goes no further: `NEEDS_OPERATOR(controller-restarted)` | started by an operator, never by itself |
| 9 `attempt-differs`: etcd's record of the attempt has another predecessor, volume, trigger or counter | `NEEDS_OPERATOR` | may do better |
| 10 `not-reserved`: a volume is reserved by another attempt | ends `SUPERSEDED` | by the rule for [who may supersede](05-rc04-generations-rc02-entry.md#entry-into-the-transition) |

1 to 7 are the reasons of the code (`participant.Reason`), with the same numbers.

**`PERSON`:** 1 `damage`, 2 `newer-format`, 3 `store-full`, 4 `store-failed`, 5 `promise-gone`, 6 `other-request` (the key was answered for other bytes), 7 `unknown-predecessor` (P6's `UNKNOWN_PREDECESSOR`), 8 `coordination-denied`,
9 `coordination-unreadable`, 10 `revision-ahead`, 11 `attempt-unknown` (etcd answered and has no such attempt), 12 `other`: every error without a name of its own, 13 `emergency` ([the door](#the-one-door)). The controller holds with `NEEDS_OPERATOR(<node>:<reason>)`.
After the cause is gone the same request may be sent again; the node decides afresh.

*A refused certificate* is 8 only if **every** endpoint refused (review, finding 9; built with step 3). If some did, it is `NOT_YET(coordination)` and `Detail` says how many and why: one member with a wrong certificate passes by itself
when the others are back. An endpoint counts as refusing from its refusal until it takes a connection; each read that etcd did not answer brings a new client, which begins without any.

## Who may ask

`D3` stops the gates of a node for good. So an admitted address is not enough. Before the **first** effect for an attempt the node itself reads etcd, linearizably and with its own rights of a daemon (it may read `transitions/`
and `reservations/`, and writes nothing), and compares:

| Against | Must hold | Else |
| --- | --- | --- |
| `transitions/<attempt>`, which exists exactly if the reservation was committed | it is there | `PERSON(attempt-unknown)`: the controller read it before it asked (`D2`), so an etcd was lost or put back |
| its `Controller` | is the launch, node **and** incarnation, at the other end of the session | `NEVER(not-the-controller)` |
| its `Trigger`, `Predecessors` | equal trigger; every predecessor of the request is listed | `NEVER(attempt-differs)` |
| its `Members`, `Reserved` | every volume of each named predecessor, **as the node's own disk has that authority**, is a member; at `C1` and `C2` the promise has the epoch and term that are reserved for it | `NEVER(attempt-differs)` |
| `reservations/<volume>` of each of these volumes | names this attempt | `NEVER(not-reserved)` |

- **Etcd away:** `NOT_YET(coordination)`, and nothing is stopped. Denied: `PERSON(coordination-denied)`. A record that cannot be read: `PERSON(coordination-unreadable)`.
- **Once per attempt and launch.** The attempt's record never changes, so a launch that has checked it **with success** keeps it in RAM and compares each later request with it, the sender too, without etcd. So the steps after `D3` go on while etcd is away, as the
  [design](../../design/Takeover-in-the-daemon.md#crashes-and-lost-messages) says. A new launch of the node reads again, and so does the next request after a check that failed.
- **A reservation that is lost later** is not seen by this, and need not be: the later attempt has higher counters, and [part 5](05-rc04-generations-rc02-entry.md#entry-into-the-transition) says why the effects of the earlier one are safe to leave.
  At `C1` the order of the promises (P2) decides, not this check.
- **A stored answer** is given for the identical request without this check, whoever asks on a takeover session: that stops, writes and tells nothing new, and it must work while etcd is away.
- **What it is worth.** The transport knows a node by its address, and the incarnation is what that node says ([Transport](../Transport.md#address-identity-and-admission)). The check stops a wrong, old, lost or invented attempt and an asker that is not the controller. It does
  not stop an admitted node that lies; nothing in this cluster does.
- **A restarted controller** is another launch, so it gets stored answers and `NEVER(not-the-controller)` for all else. Its attempt goes no further, and **only an operator starts the next one**; [what that costs](#gates-that-stay-stopped) is not little. [Part 7](07-rc09-rc12-rc01-promise-store.md#rc09-controller-skeleton-decisions) lets it go on with its log. That stays right for steps
  that ask no node. Here the stricter rule holds. With A lost, the controller is in the pair that `D1` recorded, so its restart ends the attempt anyway. At `COLD` it can be the third node: there the rule ends an attempt that could go on, which costs one attempt and no safety. The other choice, the same node with any incarnation, needs a rule against two controllers of one node.

## A request at the node

In this order. All before 9 has no effect.

1. The session is a takeover session, and the header fits it. Else it ends.
2. The body decodes, within its [size](#sizes), and is a request that a controller sends. Else the session ends.
3. The place is free. Else `BUSY`.
4. The attempt is not blocked by an unreadable answer; if the key is answered, the request is the identical one; each promise that an answer says is kept is on disk. Else `PERSON`.
5. A stored answer is given. **End.**
6. `To` is this launch, else `OTHER_LAUNCH`. The predecessors are known, no two over one volume, the promise is that of the attempt's other step, the answer will fit, and the store can be written.
7. At `C1` and `C2`: the promise's registry revision is [not above the node's own](#the-registry-revision).
8. **At all four steps, `D3` first of all:** [who asks](#who-may-ask).
9. The rights under all named predecessors stop. The step runs. The answer is stored and synced, then sent.

Points 7 and 8 are new. The rest is what `Node.Handle` does today, except that it waits at 3.

## The registry revision

A promise with registry revision R that a node keeps refuses every later promise with a lower one, for this volume and generation, for good (P2). One wrong, high R would so close the node for every attempt with the true revision, and
"rediscover" would find the same registry again without end; each round leaves two answers, so after 2,048 rounds the store is full (finding 11). Three rules:

1. **No node keeps a promise above its own registry.** `R > own` is `PERSON(revision-ahead)` with `Own`, before any effect. It is not `NEVER`, because the node's registry may rise. A correct controller never causes it: a session exists only between nodes with
   exactly the same registry revision. The same comparison belongs before every other way into the promise store (`I8`, `I3`), when they are built.
2. **The refusal names the kept revision.** `NEVER(registry-revision)` has in `Kept` the highest registry revision of a kept promise over all volumes of **all** predecessors of the request, not only the first that refused.
3. **Rediscovery ends.** The attempt ends `SUPERSEDED`, and the controller syncs node and `Kept` in its log. No attempt over that closure is reserved while the registry of the controller's node is below the highest `Kept` that it knows: `NEEDS_OPERATOR(registry-revision:<node>:<Kept>)`. So
   there is no second round with the same registry. A controller on another node, which does not know it, makes one round and then knows.

**The way out, for an operator.** Raise the registry revision to `Kept` or above, in the policy in etcd and in the static configuration of **every** node; until all have it, there is no session between those that differ. `Kept` itself is enough.
**This restarts every daemon,** because a daemon reads its registry only when it starts (`InstallRegistry` has no caller in it). Then each launch that had rights under the old authority is over, has closed nothing for a new attempt, and needs its own
[exclusion](08-rc01-close-and-notes.md#t2-close-per-launch). So whoever only restarts the healthy daemons learns afterwards that their guests must be stopped too. In practice the order is:

1. Read `Kept` at every node, and take the highest.
2. Stop the guests in order, under the guard, so that each stop is recorded. The volume is away from here on.
3. Raise the registry in etcd's policy and in the configuration of every node. Start the guests, **under the guard too**: it records each boot, and a later proof that a guest was stopped or followed by another boot hangs on that record.
4. Start a `COLD` attempt.

The same holds after `PERSON(revision-ahead)` if the node's registry is the one that is behind. At 2^64 − 1 this works once: the registry can never change again. Otherwise only an authorized new recovery generation helps. Never edit or remove the promise file.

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
- **At the limit,** or when the session ends, the node stops waiting for etcd and for admitted work. If the session is there it says `NOT_YET(work)` or `NOT_YET(coordination)`. A **sync** that has begun is never abandoned: it ends, and if the
  answer is then complete it is stored for the repeat. Until that sync has ended the place is not free, and others get `BUSY`. Admitted work does not hold the place: one write that is stuck must not keep the node from every other attempt. The real `Ledger` keeps the same rule for its syncs. What was stopped stays stopped.
- **`BUSY`** is said at once; nothing queues. The connection is read while a request runs, so a second ask gets its `BUSY`. One asker has one ask open per node.
- **Repeats** wait from 1 s, doubling to 30 s, each with some chance in it, so that two askers do not keep step. The asker takes no reply within the full read timeout as uncertainty, closes the session and repeats on a new one.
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

A new launch before `C4` [enlarges the inventory](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5); that check is the controller's (T9). An answer that says it was made by a launch which was not asked is refused, whoever sends it.

## A stored answer holds the node

Slice 6a. Every answered step has stopped the rights under the predecessors that it names, and [nothing but a successor](#gates-that-stay-stopped) opens them. After `C1` the promise floor keeps such a node from its old authority; after `D3` and `D4` only this does.

- **Before every install,** at the start and later, the node looks at its stored answers. An answer of **any step and any outcome** holds the authorities that it names as predecessors. Another authority, so also the successor, is not held by it.
- **What cannot be read holds every authority:** a damaged file, one of a later version, a directory of another version or cluster, a strange name, an error of the disk. Nobody knows whether it was a `D3` and for whom. The same after a write of the store with an uncertain end. A temporary file holds nothing: its answer was never given.
- **The control directory is judged by names alone:** an entry `participant-v<number>` other than `participant-v1` holds the node, whatever it is, also a link or a socket. Another entry holds nobody, such as the socket of the running daemon, or a file that goes away meanwhile.
- **Without `all_origin_takeover` too,** whatever other keys are set: whoever takes the key away must not open the gates. There the node only looks: it makes no directory, takes no lock, syncs and changes nothing, and without a store it does what it did before. With the key it asks the store that it has open; a store that does not open refuses the start, as before.
- **The node runs on** as one without an authority. With the key the reason is `GATES_STOPPED` or `ANSWER_UNREADABLE`, and it completes its floor, so that it can take a promise. Without the key each try to install says why in the log, and the start touches no promise floor.
- What it could not read without the key it reads again at the next try; with the key it stays unread until the next start, as for the attempt that it blocks.

## The one door

Slice 6b. Every ask goes to the steps through one door, `participant.Door`, whoever sends it: a session, or the controller at its own node. In this order:

1. **An emergency refuses** (C31), before anything is looked at: all four steps, and stored answers too, on any session, also one from before. That is so while the boot gate found an active emergency, and while the gate's mode is not normal, so also while it denies all or has no policy yet. `PERSON(emergency)`.
   The mode is asked again before an answer goes out. A step that an emergency overtakes ends, and its answer is kept and not given. A node without the boot gate knows of no emergency; it serves in one, and answers too.
2. **An install shuts the door** (C28). Every way to an authority shuts it first, a transition too, then looks for a [stored answer](#a-stored-answer-holds-the-node), and only then installs. An ask in that time is refused before any look: `BUSY`, with the install in `Detail`.
   The other way round, an ask that runs keeps the install out. Neither waits for the other: the install is tried again, and the node says `BEING_ASKED`.
3. **A node with an authority has no steps** until 6i: `PERSON(other)`. After an install the steps are gone; after one that failed they are there again.

**An ask that stopped rights holds its launch, also without a stored answer.** What was stopped stays stopped, so this launch does not install that authority again (`GATES_STOPPED`). The next launch asks the disk only: nothing was answered.

**Nobody goes round it.** Outside of its package the steps cannot be made or asked but by a `Door`, and none is made without a function that tells of an emergency. A test lists who makes a door, who opens the answer store, who uses the door of a node and who puts an authority in place; a slice that adds one has to change that list, in its review.

## What a node says of its frames

`D4` and the last frame of `C2` come from the node's `Ledger` (step 5). It reads RAM and the node's own streams, and writes no frame.

- **Nothing waits in RAM for a sync.** Every frame that a daemon creates today (grant, selection, acceptance of M, fragment, choice, result) is synced in the call that creates it, and nobody is told that it is durable before. (The bytes of a fragment are sent while they are synced; the DURABLE for it follows the sync.) A grant is so by way (a) of
  [G-13](../Replication-protocol/01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13), as built in `sequencer.StreamAllocator`. So once the admitted work has ended, `D4` answers *nothing was pending*, and the most frames that it can name is 0.
  One thing can be in RAM only: an acceptance for which A's stream had no room. It was sent to nobody and proves nothing, so `D4` does not name it.
  **Whoever moves a sync out of that call, as way (b) would, has to change this ledger in the same change:** `MaxPending` counts what can wait, and `Preserve` syncs and names it.
- **A write with an uncertain end** (an error of the disk, or a cancelled append) is neither pending nor absent. The journal then takes no frame until the next start, and the ledger gives an **error, no answer**, at `D4` and at `C2`. Only a new start can tell what is on the disk, and that is a later launch.
- **A running append of another writer** of the stream (a checkpoint, a release) is waited for, but not longer than the request. It holds no right, so nothing drains it.
- **A later launch** has written nothing and had no RAM under the predecessor. On the node of A or B the answer is *lost* whatever the ledger says ([T5](07-rc09-rc12-rc01-promise-store.md#stored-answers-and-record-codecs-t5)); on another node *nothing was pending*.
- **The last frame.** Each launch writes a journal of its own, so a node has several streams under one authority, and no order between them is on the disk. `Last` is the last frame of the answering launch's own journal. If that launch wrote none, it is the last frame of **one** earlier journal of the node: of those that still have a frame, the last by the bytes of the stream, so that a repeat names the same.
  **It is a frame that is durably there, and no more:** not the newest of the node, no frontier and no upper bound, for no journal, not even its own (a writer without a right may go on). Another journal of the node can hold later, acknowledged frames. **What a node has comes from the report of `S1`, for every journal of it** (C32).
- *There is none* means that no journal of this node under the predecessor that is **in its place** has or had a frame. If all frames of all of them were trimmed, that would be false and no frame can be named: an error.
  **It proves no absence** and completes nothing by itself (C32): it is also said after a journal was set aside from its first frame on, or when the directory of the journals is gone, and the bytes of a fragment can be at A although its append failed here.
- **Every earlier journal must open,** also when another one could give the frame: opening verifies it and syncs file and directories, so a power cut takes back nothing that was named. One that is damaged, torn at its end, or has a strange name is an error. A torn end is set aside by the operator's command, as for every other use; `S1` is to read it (T8).
  A slow open ends with the request, and the repeat goes on with the journals that are already open.
- **The errors** are `PERSON(other)` with `Detail`, except the end of the request's time, which is `NOT_YET(work)`. Nothing of them is stored; what was stopped stays stopped.

**Only a node without an authority has this ledger so far,** like its [rights](#open). What a serving node needs besides is in slices 6e to 6g.

## Gates that stay stopped

`D3` stops gates for good, and nothing opens them again but the installation of a successor. An attempt that goes no further so leaves healthy nodes that serve nothing. The ordinary way there is a restart of the controller's **daemon**, with its guest running on:

1. The operator starts attempt X on B. `D3` is answered, and B's daemon restarts. X goes no further. **No part starts another attempt by itself** (decision 1 of the [design](../../design/Takeover-in-the-daemon.md#open-decisions)).
2. The operator starts Y on B. Y takes over what X did, the stopped gates among it, but [nothing that X proved](08-rc01-close-and-notes.md#t2-proof-per-attempt). It needs a close of B's **old** launch. That launch is over and cannot answer, so what is left is a stop of B's guest, or `COLD`.
3. The stop of B's guest ends B's new daemon too, which is the controller of Y, and B is [out of the pair](08-rc01-close-and-notes.md#t2-who-ends) until it lives as a recovery launch. With A lost, C alone is no pair.

**So one restart of a daemon after `D3` turns a `SEQUENCER` takeover into a wait for a partner, or into `COLD`.** That is the price, and the safe rule stays: a new attempt, and exclusion of every old launch. To let the old attempt go on would not help, as its pair is lost with the launch.
Before an operator starts a takeover, the command says so: *do not restart the daemons of B and C until it is finished.*

**What shows it** (slice 6h, at every node, also at one that nobody asks any more). For each attempt that stopped gates here:

| Shown | From |
| --- | --- |
| attempt, steps answered, predecessors, the launch that answered | the answer store, so also after a restart |
| the controller's launch | the record that was checked; after a restart from etcd again, and *unknown* while it is away |
| for how long nobody asked for this attempt | the monotonic clock since the last request; after a restart: *not since this start*, and since when that is |
| whether its reservation still names it | etcd, read for the status only |

A line without a request for longer than ten minutes is marked **gates stopped, nobody asks**. The mark is for a person. It opens nothing, ends no attempt and starts none. The controller's node shows its own attempt as `NEEDS_OPERATOR(controller-restarted)` from the start of its new daemon on.
How the next attempt is started, and that the command names these costs, is T9.

## What the asker does

| Reply | It |
| --- | --- |
| an answer | checks it against its own request (`ReadResponse`), syncs it in its log, and never replaces the first one |
| no reply, a lost session | knows nothing. Repeats the identical request. **Never** a close, never a no |
| `BUSY`, `NOT_YET` | repeats, shows since when, and with which last error |
| `NEVER`, `SUPERSEDED`, `CONFLICT` | ends or holds the attempt as above. From then on the attempt **closes nothing more**, not by an answer and not by exclusion, and never completes `C4` |
| `PERSON` | holds. Asks for no stop of the guest because of it |
| `OTHER_LAUNCH` | leaves the old launch to `C3` |

The last rule of `NEVER` is not kept today: `fence.Closer` forgets `ErrRediscover`, takes an exclusion afterwards and is complete, so a healthy guest could be stopped for a dead attempt (finding 12). Due before a controller uses `Closer` (T9).

## The steps of T6

Each is a change of its own, with its review, and shows that without the key nothing changes. Steps 6 and 7 can be built over a fake carrier while 4 is in review.

| # | Step | Shown by |
| ---: | --- | --- |
| 1 | This text. **Written** 2026-12-25 | review |
| 2 | Codecs of 49 to 51 and of `features` 18, the new sizes, the check of a reply against its ask; **the key** `all_origin_takeover`, which is read and refused without what it needs, and offers nothing yet. **Built** 2026-12-25: `record` (`normal_step_control.go`), `transport` (no `Endpoint` offers or takes 18), and the key, which needs retirement (and so checkpoints, client I/O, retention, promises, admin), readiness and the etcd keys | a frame written by hand; limits on both sides; an old node refuses 18 and keeps its normal session; without the key equal bytes |
| 3 | **Starts, installs nothing, offers nothing.** A node whose floor is closed or not complete, or that may not install over its data, goes on running, with answer store and closures from its own disk. `Startup` is repeated, also after a **named** error, whose name stays until a read is answered; since when and the last error in the status; the refused certificate (finding 9). **Built** 2026-12-25: `normalnode/takeover_start.go`, `daemoncli/takeoverstart.go`; only a node without an authority knows its closure, see [Open](#open) | etcd away, denied, back; kill and restart after `C1`: no right is given, nothing is offered |
| 4 | The takeover session, at both ends. **C17:** kept by peer and by who dialled, and replaced only within the same direction. **C18:** an ask goes only onto a session that lives as long as its reply may take, else onto a new one. **No use of it yet:** with the key a daemon takes the greeting, and nobody there reads an ask. **Built** 2026-12-25: `transport/takeover.go` | a restarted peer gets in, the pin and the normal session stay; replaced, lost, no authority; the connection limit from both sides; two nodes that ask each other at once, neither cut off; an ask after a pause |
| 5 | **The real `Ledger`:** the node's own stream and RAM behind `MaxPending`, `Preserve` and `Last`. Rules: [What a node says of its frames](#what-a-node-says-of-its-frames). **Built** 2026-12-25: `normalnode/takeover_ledger.go`, on a node without an authority. **Not yet:** the ledger of a serving node, with the paths behind its rights; it comes with step 6 | power cut before and after each sync; frames pending in each role; a later launch |
| 6 | The node's side, in [slices 6a to 6j](#the-slices-of-step-6) | there |
| 7 | The asker's side: a request from the stored bytes, repeats, `Kept` in the log, what it does with each reply. **C20:** before each repeat it reads its own reservation again, and ends `SUPERSEDED` if a volume names another attempt; etcd away, it repeats as before | lost, doubled, late and wrong replies; the second round with the same registry does not begin; a repeat after another attempt took the reservation is not sent |
| 8 | The proof over three loopback daemons, all four steps | lost, doubled, late; kill at each sync; **power cut between effect and answer**; etcd away and denied; an asker that is not the controller; **two attempts at once**; nodes with and without the key, and of the version before |

**The node's own stream promises.** `Startup` gets none today (`nil` in `promiseStartup`), although P3 wants them. That is right as long as no daemon writes a report with a promise into its stream. The first one is written by T8 (`S1`): **T8 hands them to `Startup` before it writes the first**, else a
control root that was put back is not noticed.

## The slices of step 6

Cut on 2026-12-25. Each is a change and a review of its own, behind the key, and off; only 6a also acts without the key, and must. **Order:** what only refuses or stops comes first. Until 6j no daemon hands an ask to anything, so none stores an answer.

| # | Slice | Due in it | Shown by |
| --- | --- | --- | --- |
| 6a | **A stored answer holds a restarted node**, with and without the key, also a damaged one: [rules](#a-stored-answer-holds-the-node). **Built** 2026-12-25: `participant/gates.go`, `normalnode/stopped_gates.go`, asked by every install | **C29** | each step stored; damage of each kind; each key off; a power cut; no store: nothing written |
| 6b | **One door to the steps**, which nobody uses yet: [rules](#the-one-door). It refuses in an emergency and shuts out an install | **C31, C28** | the real gate, active, denying all, and turning while an ask runs; a `D3` at every point of an install |
| 6c | **The refusals by name:** one function from an error of the door to the body of kind 51, always one that the codec takes; `Kept` over all predecessors; `R > own` as `revision-ahead`, before any effect. Whoever reads `registry-revision` or `revision-ahead` is told what the way out costs | **C23, C24, C16** (its text is in [the registry revision](#the-registry-revision)) | every row of the tables of [Refusals](#refusals) from its real error; joined and long errors; `Kept` and `Own` never 0 |
| 6d | **Who may ask:** the reads of etcd and the comparison, as a point of its own, at all four steps, before the first effect | **C19** | each row of [Who may ask](#who-may-ask); refused **at `D3` too**; the sender's launch, not only its node; etcd away before the first check and after it |
| 6e | **The rights of a serving node are made at its install, and the origin's choice hangs on them.** On every node: grant taken, fragment, choice and result of its own origin run between `Admit` and its end. Not a DECLINE, which [part 8](08-rc01-close-and-notes.md) allows after the close | rights joined to the paths, first half | `Stop` at every point of a write; nothing passes after it, and `Drain` waits for what had begun |
| 6f | **The sequencer's gate hangs on its right.** On A: reservation, grant, selection, publication and the acceptances of its memory role, also those that are sent again or that a sweep, a snapshot, a checkpoint or a retirement begins. Its text lists every caller of the stream first, and says for each whether it holds the right. The list has the transaction service with its phase slots too, and B: its answers to A's snapshot record asks (`openAuthority`), which today go on between `D3` and `C1`, and its kept memory roles (right `PartnerMemory`), built since cadde787 and switched on by tests only (**C36**). **Whoever switches those runs on in the daemon joins them to their rights first, if 6i is there.**<br>**After a `D3` the old A answers no reads either** (decided 2026-12-25): a successor may have newer writes. So its reads hang on this right, those of its own clients and those of B and C, which go to it. Three limits, also for the text of `D3` (**C37**): not at `PARTNER`, where A's view is carried on ([part 6](06-rc02-steps-and-partner-trigger.md)); it closes no view domain, as cached reads go on and a reply may be on its way, so `C3` stays the only proof; and the slice says what a waiting read gets, at A, B and C alike | rights joined, second half; **C36, C37** | as 6e, for each caller of that list; a writer that is not on it fails a test |
| 6g | **The ledger of a serving node and the issued frontier:** `Preserve` and `Last` after the drain of 6e and 6f; the grant gate's `Flush` gives A's issued frontier, which is 0 today | the ledger of a serving node; the frontier | the frontier against every grant that was sent; frames pending; an uncertain grant gives no answer |
| 6h | **The status:** [gates that stay stopped](#gates-that-stay-stopped), and for each reason of a held node what a person does; `error` holds more than the first of several | **C15, C30** | after a restart of the controller and of the node; etcd away |
| 6i | **The door opens at a serving node:** its steps with the rights of 6e and 6f and the ledger of 6g, the place, `BUSY`, the limit and the end with the session, over a fake carrier. A node that runs can store a `D3` from here on, if something asks it; in the daemon nothing does. **Before it is merged** two texts stand: [the way out of an unreadable answer, and no older build](#open) | **C33, C34**; C28, C29, C31 and the joined rights begin to matter | a `D3` in the middle of writes, then a restart; two askers; a stuck write; the asker's end at each point |
| 6j | **The daemon reads asks from the takeover session** and sends the reply. **The last one, after all others** | nothing new | [A request at the node](#a-request-at-the-node), point by point, over a real connection; the daemon with and without the key |

**What each needs:** 6c needs 6b's name; 6d stands alone; 6f needs 6e; 6g needs both; 6h needs 6a and 6d; **6i needs 6a to 6g, all of them;** without 6d the door asks nobody who they are, and without 6g the frontier is 0 (C35). 6j needs all. A slice that finds that it needs more than this says so instead of building it.

## Open

- **Nothing joins the rights that `D3` stops to the paths that serve.** No append, choice or acceptance of the daemon runs between `Admit` and its end today; only tests do that. A node without an authority has no such path. At a node that serves, a `D3` that is
  answered without it would be a false answer, so there the steps do not exist until 6i. **Due in 6e and 6f.**
- **What to do for each reason of a held node (C30)** stands neither in the status nor here: `STORE_FAILED` needs a restart, `CLOSED` and `GATES_STOPPED` only a successor, `NO_AUTHORITY` the file. And `error` is cut at 120 bytes, mostly inside the first of several. **Due in 6h.**
- **An answer that cannot be read holds every authority, a successor too.** That stays so (decided 2026-12-25), and only a person ends it. **Before 6i** the text says what they may do, what must be proved first (a successor, or this launch closed by exclusion), and that removing the file opens the gates (C34). Until then: put it back from a copy, or the node stays out.
- **A build before 6a does not know the rule.** On a control root with an answered `D3` it installs and has all rights again; no code cures that. **Before 6i** this part and the configuration page say that none may start there, and the upgrade order asks for 6a on every node before the first ask (C33).
- **Whoever first uses the last frame or the *none* of a `C2` (T9)** takes neither for a frontier or for absence (C32). The text says so everywhere since 2026-12-25; the code that reads it is still to come.
- What completes a `C2` that has no last frame (T9), and the format in which the controller keeps answers, `Kept` and the first `NOT_YET` (T9).
- The query of `D1`, reports, frames and `I3` on such a session: bit 0 and other `features` values, decided with T8 to T12. Kinds 52 to 55 are free for them.
- A controller that restarts and goes on with its attempt: not in the first version, see [gates that stay stopped](#gates-that-stay-stopped).

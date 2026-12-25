# Ownership, fencing and takeover, part 16: the steps at a serving node

Slice 6i of T6 (task `ad5`), behind `all_origin_takeover`, which is off. It is the first slice in which a request can stop a right of a node that serves. Read it before touching the door, what runs a step, an install, or whoever reads asks from a session. The rights themselves are in [part 14](14-the-rights-of-a-serving-node.md), messages and refusals in [part 12](12-participant-messages.md). *Decided 2026-12-25 under the owner's delegation; the owner may override.*

The [cut](#the-cut) says which slice brings which rule; a rule holds in the code once its row says *Built*. **Until [6j](13-building-the-messages.md#the-slices-of-step-6) no daemon reads an ask from a session,** so in a daemon nobody can ask any step, with the key either.

## What an asker can do here

A controller sends `D3`, `D4`, `C1` or `C2` ([kind 49](12-participant-messages.md#the-three-messages)) on a takeover session that it dialled, or asks its own node without one. What each does to a node that serves:

| Step | What it does here | What a false answer could cost |
| --- | --- | --- |
| `D3` | stops every right of this launch under the authority, at once and for good: no grant, choice, acceptance or read begins any more | an outage. It is no close, and nobody may take over because of it |
| `D4` | the same, then waits for the admitted work, and says what is only in RAM | a successor that waits for nothing, or does not wait for a frame that it needs: **that can cost an acknowledged write.** It is no close either |
| `C1` | the same, and keeps the promise: from then on the floor closes the authority, after a restart too | as `D3`. The floor holds the node out by itself then, also without a stored answer |
| `C2` | all of that, and gives `CLOSED(P)` for every right, with the last serial that A granted | **a second A beside the first, or a serial that is given twice: an acknowledged write is lost** |

**Only `C2` closes anything, and a successor counts on that.** That is why the steps come to a serving node [in three slices](#the-cut).

## An ask and its time

1. **An ask has one end:** two thirds of the transport's read timeout, 20 s by default, from the receipt of the message, or the end of its session if that is earlier. All that is done for it counts, reads of etcd too. The controller's own node has the same limit without a session. It is counted by the monotonic clock, as the life of a mark is ([below](#the-place-and-who-goes-first)); a clock that is set changes neither.
   In its last hundredth nothing begins any more and every wait is over; that is left for the step to say what it waited for. The door keeps the limit itself, from the call on; whoever reads the ask from a session hands in what is left of it.
2. **Nobody waits beyond it** (C45, C54). Whoever asked gets a reply by then, whatever the disk or etcd do.
   **Nothing has its first effect after it** (C67). The time is looked at once more right before the rights stop, also if the attempt is known and the place is free. Else a node that came late to an ask would stop for good, for a controller that was told *not yet* and may have given up (finding 66). A stored answer has no effect, but is not given then either, nor one that is complete only then: the repeat gets it.
3. **The step runs by itself, and whoever asked only waits for it.** At the end of the time every wait of the step that can be given up is given up: for etcd, for admitted work, for a lock that somebody else holds during a sync, so also the look at the open journal and the read of the last frame. What cannot be given up is a call to the disk that has begun. The step goes on until that returns. A `C1` or `C2` over two predecessors may then have kept the promise for the first one only: that is no answer, and the repeat does the rest.
   **It has a copy of the request** (C77), no larger than a message may be; a larger one is refused as `answer-too-large`, without a copy. Whoever asked may use its bytes again at once; the step read them on before (finding 75).
4. **Until the step has ended it keeps the place and the door.** Others get `BUSY` and no install gets in, also when the asker was told `NOT_YET(work)` long ago. Two steps never run at once, and no install passes one that runs. If the answer is complete when the disk returns, it is stored, and the repeat gets it.
5. **What was stopped stays stopped,** whatever the asker was told.
6. **The end of the daemon** shuts the door first and for good. A step that runs is told that its time is over, and the daemon waits for it before it closes the roles, the journals and the stores that the step uses. **It waits no longer than the time of one ask** (C68). A step that still runs then is at a disk that hangs: the daemon says so in its log, with the attempt and the step, and ends the process without closing anything. It does not wait for its other loops first, as the one that installs may be behind that step. That is a crash, and each step is built for one. Else *restart this daemon*, which is what the status says of a bad disk, could not be done.
   **The same limit holds for what the node writes itself** (C78): its startup floor and an install, at its start as well, of which the loop waited without an end before (finding 76). It counts from the same moment, so with a step before it both together have 20 s. The log then names the startup floor or the install and its authority, or the start. Nothing is closed under it. A floor is one file that is there or is not. The loop installs only at a node without an authority, and until that is through nobody was admitted or answered; a journal that it has begun is read by the next start as after any crash.
   **What has no limit is the closing itself:** of sockets, roles, journals and stores, after all that has ended. A limit there would leave something half closed under a writer. If the last sync of a journal hangs in it, the log has no word of it, and a person has to kill **this daemon**, no guest and no host. That is safe for the same reason: it is a crash. A process whose call is stuck in the kernel goes only when the disk returns, whoever ends it.

**The client of etcd** is shared by the startup floor, the status and the askers. Before slice 6i-2a a failed read waited until all others had ended before it got a new client, and held up everybody who came after it (finding 42). Now:

- **Nobody waits for a client.** A read that wants a new one puts it in place at once. The old one is closed by the last read that uses it. The end of the daemon waits for no read either: what is in use then is closed by its last read, and a later read is told that etcd is away. **Opening one reads the files of the certificates, so it is done outside of the lock that all share** (C68). One read opens at a time, and waits for that no longer than its own time and 2 s; the others go on with the client that is there. While an opening runs for longer than 2 s, each read that fails says so (C76).
- **One look at a time for each asking node** as long as [the right](12-participant-messages.md#who-may-ask) of the asker is not shown. A second one is told `NOT_YET(not-shown)` at once, without a read. So a wrong asker can hold up neither a controller on another node, nor an install, nor the startup floor.
- The end of the ask ends its reads.

## The place, and who goes first

- **One place, taken at once or not at all.** Who finds it taken is told `BUSY`, with the attempt and step, or the install, that it is at in `Detail` and since when in `Waiting`. That holds for an earlier sending of the same request too. Only an asker whose right was shown hears it; any other gets [one of the two bare refusals](12-participant-messages.md#what-an-asker-without-the-right-is-told).
- **An install that waits goes first** (C39). An install that finds a step running is refused, `ErrAsked`, and leaves a mark. While there is a mark every new ask is `BUSY`, with the install in `Detail`, also one for a stored answer. The step that runs has its limit, so the next try of the install gets in.
  - **Each authority that is to be installed has a mark of its own, and so has each way to install it** (C80): the node's own try, and a transition. Else a try that etcd's silence ends would take back the mark of an `I3` that would have got in (finding 77). A mark goes when that install had its turn, whether it succeeded or not; one that succeeds takes all marks along, as no step is left that anybody could wait for. It also goes by itself after the time of one ask from its last try on, and never sooner than after two pauses between the tries of a held node. So an install that nobody repeats keeps nobody out for longer.
  - **The install does not wait itself:** it holds the lease of the authority, and work that the step waits for may need that. So it comes to the door, and back, **without a lock that a step holds over a sync** (C69), those of the stored answers and of the promises. What it asks of the stored answers has a lock that is held over no sync, and names a stop from the moment before it takes effect, also while its answer is being stored. The startup floor needs the lock of the promises; if that is taken, the try ends as at the door: a step runs.
  - An install that is refused before it comes to the door, for a closed floor or a stored answer, leaves no mark, and takes back one that it left before (C69). Else a node that can never install its authority would answer no controller either. `I3` looks at the stored answers before the door too, and again behind it, as an ask may have come between. If the floor does not let its authority act, it still comes to the door, which decides, but leaves no mark.
- **An install that meets another install is not told that a step runs.** It gets a name of its own, `ErrOtherInstall`, and leaves no mark; the status says [`BEING_INSTALLED`](15-the-status-of-a-takeover.md#why-a-node-holds). Whoever has the place always gets on, so asks and two installs can no longer refuse each other until all have given up (`TestReviewT66bAskOrInstall`).
- **`I3` keeps the name `ErrAsked`** (finding 38), and `ErrOtherInstall`: its caller must know what passes by itself from a refusal.

## The session at the node

One function serves one session, over a carrier with *receive*, *send* and *ended*. In 6i only tests have one.

1. It goes on reading while a step runs, so that a second ask gets its `BUSY`, and it hears the end of the session.
2. A body that does not decode or that no controller sends, a kind other than 49, a header of another launch or session: the session ends, with a security event. Nothing was looked at.
3. **The closure in the header is compared only after the right is shown.** Two places of part 12 contradict each other here: *The three messages* ends the session at a wrong closure **if the node knows the predecessor**; *What an asker without the right is told* says that nobody without the right learns what the node knows. The second one holds.
4. The sender in the header is the asker, for each message, and not whoever opened the session.
5. **The reply is made from the result of the step and names the `Ask` that it belongs to.** An answer is sent only after it is stored. If it cannot be sent it stays stored, and the repeat gets it.
6. A refusal is in the log by its full name. The same one, of the same asker, is told at most once a minute, so that nobody fills the log.

## The door of a serving node

Today an install takes the steps away. With this slice it **exchanges** them.

1. **There is one set of rights for each authority and launch.** The roles that serve, the steps of a held node and those of a serving one get the same objects, as [the count of A's grants](14-the-rights-of-a-serving-node.md#the-issued-frontier) is already one. Two sets would be the worst fault of all: a step that stops the one, and a node that serves on with the other.
2. **The steps are made before the install and put in place with it.** The door is shut from before the look at the stored answers until the authority is in place with its steps, or neither is. So no ask meets a node that serves without steps, or steps of an authority that is not there. If the steps cannot be made, the install fails before it touches anything.
3. **The steps speak of the installed authority only;** at a node without one, of the authority on its own disk. If an install fails and leaves the node without an authority, the steps of before stay **until the next try of the node, which puts in those of the authority on its disk** (C73). Both are true: their rights are those of the released roles, which the one set still has. For a predecessor that is gone the answer is `PERSON(unknown-predecessor)`: its successor is here, so its attempt has ended or is wrong. **That holds for a stored answer of each step alike;** today a stored `D3` or `D4` is still given and a stored `C2` is not.
4. **A node that keeps no roles or no shared journals has no steps** once it serves, as now: it could not say what it wrote.
5. **After a step the authority stays installed.** Sessions stay, and what needs no right goes on ([part 14](14-the-rights-of-a-serving-node.md)). The status shows [the attempt, and what ends the stop](15-the-status-of-a-takeover.md#a-stopped-node-that-serves) (C72). Nothing is uninstalled, released or restarted by a step.
6. **`C1` and `C2` come last** (C70). Until 6i-6 they are refused, `PERSON(other)`, before any effect, under an authority that a role of this launch was ever built on. It does not matter whether the node still has it: one that served and lost it to an install that failed is held, but it granted and wrote (finding 68).
7. The rest of [the one door](12-participant-messages.md#the-one-door) is unchanged: an emergency refuses; the right of the asker comes first.

## Before the first ask

Two texts have to stand before 6i is merged, and they do: [no older build](12-participant-messages.md#no-older-build) (C33) and [the way out of an unreadable answer](15-the-status-of-a-takeover.md#an-answer-that-cannot-be-read) (C34).

## Conditions

| | Decided | Where | Slice |
| --- | --- | --- | --- |
| C33 | No build before 6a on a control root once a node may be asked | [part 12](12-participant-messages.md#no-older-build), [Configuration](../Configuration.md) | text, now |
| C34 | A copy with that very file, or a successor that is proved for that very attempt; else the node stays out | [part 15](15-the-status-of-a-takeover.md#an-answer-that-cannot-be-read) | text, now |
| C39 | An install that waits goes first | above | 6i-3 |
| C45 | An ask ends with its time, also at the client of etcd | above | 6i-2a, 6i-2b |
| C47 | **Code:** whatever bars a DECLINE without a stop bars it after one | [part 14](14-the-rights-of-a-serving-node.md#the-origins-choice) | 6i-1 |
| C51 | **Text:** the send of a read's answer is not under the right | [rule 8](14-the-rights-of-a-serving-node.md#the-sequencers-gate) | text, now |
| C52 | **Code:** the pointer of a checkpoint moves under the right | [rule 7](14-the-rights-of-a-serving-node.md#the-sequencers-gate) | 6i-1 |
| C54 | Both: the waits end with the ask, and what cannot end keeps the place | above | 6i-2b |
| C57 | **Text:** after a grant that a released role refused, the frontier is unknown. To take it back needs proof that nothing was written, and one wrong case would give a serial twice; the price is an exclusion, in a race that is rare | [rule 2](14-the-rights-of-a-serving-node.md#the-issued-frontier) | text, now |
| C59 | **Text:** the one whose run was refused before its first grant is told `REJECTED`, which is true | [rule 4](14-the-rights-of-a-serving-node.md#transactions-at-a) | text, now |
| C64 | What the status shows of the answer store has a lock of its own, which is held over no sync. It can still wait for an install (C68) | [part 15](15-the-status-of-a-takeover.md) | 6i-2b |
| C66 | **Text:** a retired predecessor can be hidden behind the registry of another. The code follows before `WayOut` has a caller or T7 acts on it | [part 15](15-the-status-of-a-takeover.md#what-a-refusal-needs) | text, now; code before T7 |
| C61 | With transactions the successor needs the end of the old A, or its seal | [part 14](14-the-rights-of-a-serving-node.md#the-transaction-service) | text, now; code in T8 |
| C67 | No step begins after the end of its ask | [An ask and its time](#an-ask-and-its-time) | 6i-2b |
| C68 | The daemon ends beside a disk that hangs; no file is read under the lock of the client; part 15 names what the status still waits for | [there](#an-ask-and-its-time), [part 15](15-the-status-of-a-takeover.md) | 6i-2b; the client 6i-2a |
| C69 | An install waits for no lock of a step, and leaves no mark if it is refused anyway | [The place](#the-place-and-who-goes-first) | 6i-3 |
| C70 | `C1` and `C2` are refused wherever this launch served | [rule 6 of the door](#the-door-of-a-serving-node) | 6i-5b, until 6i-6 |
| C71 | The exchange first, then `D3` and `D4`; what a false `D4` costs | [The cut](#the-cut) | 6i-5a, 6i-5b |
| C72 | A person at a stopped node that serves is told what ends it; *a restart helps* leaves out a kept promise | [part 15](15-the-status-of-a-takeover.md#a-stopped-node-that-serves) | 6i-5b; the kept promise is in the text now, and in the status before 6i-6 |
| C73 | The monotonic clock; which steps stay after a failed install; stored answers about a predecessor that is gone | [An ask and its time](#an-ask-and-its-time), [rule 3 of the door](#the-door-of-a-serving-node) | text, now; code with the slices named there, the last one in 6i-5a |
| C74 | **Code:** a session that returns lifts no bar under a stopped right | [part 14](14-the-rights-of-a-serving-node.md#the-origins-choice) | 6i-2b, a commit of its own |
| C75 | **Text:** part 14 also names the open after an uncertain rename of the pointer | [point 7](14-the-rights-of-a-serving-node.md#the-sequencers-gate) | text, now |
| C76 | An opening of the client that hangs is told by each read that fails, as long as it lasts | [An ask and its time](#an-ask-and-its-time) | 6i-2b |
| C77 | A step has its own copy of the request | [there](#an-ask-and-its-time), point 3 | 6i-3, a commit of its own |
| C78 | The end of the daemon has a limit beside a hanging write of its own too | [there](#an-ask-and-its-time), point 6; [part 15](15-the-status-of-a-takeover.md#why-a-node-holds) | 6i-3, a commit of its own |
| C80 | The node's own try takes back no mark of an `I3` | [The place](#the-place-and-who-goes-first) | 6i-4, a commit of its own |
| C81 | **Text:** a controller waits before it repeats, after `BUSY` too | [part 12](12-participant-messages.md#one-request-at-a-time) | 6i-4, a commit of its own |

## The cut

Eight slices, each a change and a review of its own. All are behind the key. In all of them no daemon asks a door: `Door.Ask` gets its one caller with 6i-4, the function that serves a session, and nobody but tests starts that one before 6j. A test keeps both lists.

| # | Slice | Off how | The harm if it is wrong | Shown by |
| --- | --- | --- | --- | --- |
| 6i-1 | **Two paths that a stop did not cover:** C47 in the origin, C52 in the store of checkpoints. **Built** 2026-12-25 | only a stopped right bars or refuses, and without the key there is none. **But the code around the pointer runs at every A with checkpoints, with the key or not** | a pointer that does not move any more: no checkpoint, and in the end a full disk. A right that is not given back: every `Drain` waits for ever. An origin that declines too little: an operation in doubt that need not be | the two tests of finding 44 and that of finding 51 turned round; without the key equal bytes, and the same calls to the disk |
| 6i-2a | **The client of etcd: nobody waits for a client. Built** 2026-12-25 | with the key only, and nobody asks. **It serves the startup floor of a held node and the reader of the status today** | a client closed under a read, or one that is never replaced: a held node that never completes its floor | a read that hangs beside one that fails and one that comes after; the end of the client beside both; an opening that hangs; each client is closed once, and not before its last read has ended. The client's part of the test of finding 42 turned round |
| 6i-2b | **An ask ends with its time. Built** 2026-12-25: the step runs by itself and keeps place and door, and none begins late (C67); the waits of the ledger; one look for each asking node; the end of the daemon (C68); the status beside an answer that is being written (C64) | the door is asked by tests only. The end of the daemon is another only while a step runs | the place given back too soon: two steps at once, or an install beside a step, so a node that serves on after its answer. A daemon that ends too soon: a crash, which each step is built for | the tests of findings 42, 53, 62 and 66 turned round; a disk that hangs at each call of each step, and one that never comes back; an install and a second ask at each of these points; the end of the daemon in it |
| 6i-3 | **An install that waits goes first;** `BUSY` at once, with what the node is at. **Built** 2026-12-25: `participant/place.go` | as 6i-2b | a mark that stays: a node that answers no controller, so its guest is stopped for nothing. One that comes too late: a successor that never gets in | eight that repeat an old request beside an install and an `I3`; an installer that gives up; two installs at once; a held node that can never install, and an `I3` that is refused each time; an install beside a disk that hangs in a step (finding 67); `TestReviewT66bAskOrInstall` under load |
| 6i-4 | **The session at the node,** over a fake carrier, to a held node only | no daemon has the carrier | an answer under the wrong `Ask` or of the wrong launch, which the asker has to refuse; something told to one without the right | each frame lost, doubled and late; the end of the session at each point; two askers; the full table of refusals; the reply to one without the right is the same in every state of the node |
| 6i-5a | **One set of rights, and the exchange at the install.** A node that serves still refuses all four steps, `PERSON(other)`, before any effect, and so does one that served in this launch. The answers about a predecessor that is gone ([rule 3](#the-door-of-a-serving-node)) | nobody asks in a daemon. **The exchange itself runs at every install with the key** | an install that fails for its steps: a node that does not start. Rights that a role does not have: every later answer is false, so this is the one to attack first | each way to an authority, and each failure in it: the roles and the steps have the same objects; an ask at each point gets no step; without the key nothing is made |
| 6i-5b | **`D3` and `D4` at a serving node.** `C1` and `C2` go on being refused under an authority that a role of this launch was ever built on, wherever the node is by then (C70). The status of a stopped node that has an authority (C72) | nobody asks in a daemon | a node that says that it stopped, and serves on. A healthy node stopped for good: an outage until a successor. **A false `D4` can cost a write:** *nothing was pending* is evidence, and if that node is lost afterwards nobody corrects it; at B it could be the only word on an acknowledged write | a `D3` at each message and sync of a write, a read, a snapshot and a checkpoint, at A, B and C; nothing leaves behind the answer; **a `D4` at A and at B at each of these points, and no frame of a right comes after *nothing was pending***; then a restart; an install at each point; a node that served and lost its authority refuses `C1` and `C2`; the lists of part 14 |
| 6i-6 | **`C1` and `C2` at a serving node.** The status says of a kept promise that no restart helps (C72) | as 6i-5b | **the worst of all: `CLOSED(P)` for a right that still acts, or a frontier that is too low: an acknowledged write is lost.** And a promise that is kept by mistake closes the node for good | a `C2` at each of these points: no frame of a stopped right and no reply to a client after the answer, the frontier against every grant on the disk; power cut between promise, close and answer; a successor that recovers from what is left, while the old node lives |

**Order: 6i-2a and 6i-1, then 6i-2b, 6i-3, 6i-4, 6i-5a, 6i-5b, 6i-6.** What only refuses, stops or waits comes first, and what lets a serving node answer comes last, the harmless answers before the one that counts. 6i-1 and 6i-2a need none of the others, nor each other. 6i-2a is the only one that improves something of today. 6i-3 needs 6i-2b: without a limit of the step that runs, the mark helps nobody. 6i-5a needs all before it, 6i-5b needs 6i-5a, and 6i-6 needs that. Then comes 6j, with C40: only there does a daemon read asks.

**Nobody asks a daemon that has only a part of this.** 6j is merged after all eight. From then on each node of the cluster has all of them before the key is set on any ([no older build](12-participant-messages.md#no-older-build)).

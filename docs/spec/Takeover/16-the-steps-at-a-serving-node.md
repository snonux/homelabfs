# Ownership, fencing and takeover, part 16: the steps at a serving node

Slice 6i of T6 (task `ad5`), behind `all_origin_takeover`, which is off. It is the first slice in which a request can stop a right of a node that serves. Read it before touching the door, what runs a step, an install, or whoever reads asks from a session. The rights themselves are in [part 14](14-the-rights-of-a-serving-node.md), messages and refusals in [part 12](12-participant-messages.md). *Decided 2026-12-25 under the owner's delegation; the owner may override.*

**Nothing of this part is built yet.** The [cut](#the-cut) says which slice brings which rule. **Until [6j](13-building-the-messages.md#the-slices-of-step-6) no daemon reads an ask from a session,** so in a daemon nobody can ask any step, with the key either.

## What an asker can do here

A controller sends `D3`, `D4`, `C1` or `C2` ([kind 49](12-participant-messages.md#the-three-messages)) on a takeover session that it dialled, or asks its own node without one. What each does to a node that serves:

| Step | What it does here | What a false answer could cost |
| --- | --- | --- |
| `D3` | stops every right of this launch under the authority, at once and for good: no grant, choice, acceptance or read begins any more | an outage. It is no close, and nobody may take over because of it |
| `D4` | the same, then waits for the admitted work, and says what is only in RAM | a successor that waits for nothing, or does not wait for a frame that it needs. It is no close either |
| `C1` | the same, and keeps the promise: from then on the floor closes the authority, after a restart too | as `D3`. The floor holds the node out by itself then, also without a stored answer |
| `C2` | all of that, and gives `CLOSED(P)` for every right, with the last serial that A granted | **a second A beside the first, or a serial that is given twice: an acknowledged write is lost** |

**Only `C2` closes anything, and a successor counts on that.** That is why the steps come to a serving node [in two slices](#the-cut).

## An ask and its time

1. **An ask has one end:** two thirds of the transport's read timeout, 13.3 s by default, from the receipt of the message, or the end of its session if that is earlier. All that is done for it counts, reads of etcd too. The controller's own node has the same limit without a session.
2. **Nobody waits beyond it** (C45, C54). Whoever asked gets a reply by then, whatever the disk or etcd do.
3. **The step runs by itself, and whoever asked only waits for it.** At the end of the time every wait of the step that can be given up is given up: for etcd, for admitted work, for a lock that somebody else holds during a sync, so also the look at the open journal and the read of the last frame. What cannot be given up is a call to the disk that has begun. The step goes on until that returns.
4. **Until the step has ended it keeps the place and the door.** Others get `BUSY` and no install gets in, also when the asker was told `NOT_YET(work)` long ago. Two steps never run at once, and no install passes one that runs. If the answer is complete when the disk returns, it is stored, and the repeat gets it.
5. **What was stopped stays stopped,** whatever the asker was told.
6. **The end of the daemon** shuts the door first and for good. A step that runs is told that its time is over, and the daemon waits for it before it closes the roles, the journals and the stores that the step uses.

**The client of etcd** is shared by the startup floor, the status and the askers. Today a failed read waits until all others have ended before it gets a new client, and holds up everybody who comes after it (finding 42). Instead:

- **Nobody waits for a client.** A read that wants a new one puts it in place at once. The old one is closed by the last read that uses it.
- **One look at a time for each asking node** as long as [the right](12-participant-messages.md#who-may-ask) of the asker is not shown. A second one is told `NOT_YET(not-shown)` at once, without a read. So a wrong asker can hold up neither a controller on another node, nor an install, nor the startup floor.
- The end of the ask ends its reads.

## The place, and who goes first

- **One place, taken at once or not at all.** Who finds it taken is told `BUSY`, with the attempt and step that it is at in `Detail` and since when in `Waiting`. That holds for an earlier sending of the same request too. Only an asker whose right was shown hears it; any other gets [one of the two bare refusals](12-participant-messages.md#what-an-asker-without-the-right-is-told).
- **An install that waits goes first** (C39). An install that finds a step running is refused, `ErrAsked`, and leaves a mark. While there is a mark every new ask is `BUSY`, with the install in `Detail`, also one for a stored answer. The step that runs has its limit, so the next try of the install gets in.
  - The mark goes when an install had its turn, whether it succeeded or not. It also goes by itself after the time of one ask, and never sooner than after two pauses between the tries of a held node. So an install that nobody repeats keeps nobody out for longer.
  - **The install does not wait itself:** it holds the lease of the authority, and work that the step waits for may need that.
  - An install that is refused before it comes to the door, for a closed floor or a stored answer, leaves no mark. Else a node that can never install its authority would answer no controller either.
- **An install that meets another install is not told that a step runs.** Today it is: both get `ErrAsked`, and whoever asks at that moment gets `BUSY`. Under load asks and two installs can so refuse each other until all have given up. `TestReviewT66bAskOrInstall` shows it now and then, on main too. Nothing false is said, but nobody gets on. An install gets a name of its own for it, and leaves no mark.
- **`I3` keeps the name `ErrAsked`** (finding 38): its caller must know what passes by itself from a refusal.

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
3. **The steps speak of the installed authority only;** at a node without one, of the authority on its own disk. If an install fails and leaves the node without an authority, the steps of before stay: their rights are those of the released roles, and an answer about them is true. For a predecessor that is gone the answer is `PERSON(unknown-predecessor)`: its successor is here, so its attempt has ended or is wrong.
4. **A node that keeps no roles or no shared journals has no steps** once it serves, as now: it could not say what it wrote.
5. **After a step the authority stays installed.** Sessions stay, and what needs no right goes on ([part 14](14-the-rights-of-a-serving-node.md)). The status shows [the attempt](15-the-status-of-a-takeover.md#attempts). Nothing is uninstalled, released or restarted by a step.
6. The rest of [the one door](12-participant-messages.md#the-one-door) is unchanged: an emergency refuses; the right of the asker comes first.

## Before the first ask

Two texts have to stand before 6i is merged, and they do: [no older build](12-participant-messages.md#no-older-build) (C33) and [the way out of an unreadable answer](15-the-status-of-a-takeover.md#an-answer-that-cannot-be-read) (C34).

## Conditions

| | Decided | Where | Slice |
| --- | --- | --- | --- |
| C33 | No build before 6a on a control root once a node may be asked | [part 12](12-participant-messages.md#no-older-build), [Configuration](../Configuration.md) | text, now |
| C34 | A copy with that very file, or a successor that is proved for that very attempt; else the node stays out | [part 15](15-the-status-of-a-takeover.md#an-answer-that-cannot-be-read) | text, now |
| C39 | An install that waits goes first | above | 6i-3 |
| C45 | An ask ends with its time, also at the client of etcd | above | 6i-2 |
| C47 | **Code:** whatever bars a DECLINE without a stop bars it after one | [part 14](14-the-rights-of-a-serving-node.md#the-origins-choice) | 6i-1 |
| C51 | **Text:** the send of a read's answer is not under the right | [rule 8](14-the-rights-of-a-serving-node.md#the-sequencers-gate) | text, now |
| C52 | **Code:** the pointer of a checkpoint moves under the right | [rule 7](14-the-rights-of-a-serving-node.md#the-sequencers-gate) | 6i-1 |
| C54 | Both: the waits end with the ask, and what cannot end keeps the place | above | 6i-2 |
| C57 | **Text:** after a grant that a released role refused, the frontier is unknown. To take it back needs proof that nothing was written, and one wrong case would give a serial twice; the price is an exclusion, in a race that is rare | [rule 2](14-the-rights-of-a-serving-node.md#the-issued-frontier) | text, now |
| C59 | **Text:** the one whose run was refused before its first grant is told `REJECTED`, which is true | [rule 4](14-the-rights-of-a-serving-node.md#transactions-at-a) | text, now |
| C64 | The status takes no lock that is held over a sync: what it shows of the answer store has a lock of its own | [part 15](15-the-status-of-a-takeover.md) | 6i-2 |
| C66 | **Text:** a retired predecessor can be hidden behind the registry of another. The code follows before `WayOut` has a caller or T7 acts on it | [part 15](15-the-status-of-a-takeover.md#what-a-refusal-needs) | text, now; code before T7 |
| C61 | With transactions the successor needs the end of the old A, or its seal | [part 14](14-the-rights-of-a-serving-node.md#the-transaction-service) | text, now; code in T8 |

## The cut

Six slices, each a change and a review of its own. All are behind the key. In all of them no daemon asks a door: `Door.Ask` gets its one caller with 6i-4, the function that serves a session, and nobody but tests starts that one before 6j. A test keeps both lists.

| # | Slice | Off how | The harm if it is wrong | Shown by |
| --- | --- | --- | --- | --- |
| 6i-1 | **Two paths that a stop did not cover:** C47 in the origin, C52 in the store of checkpoints | only a stopped right bars or refuses, and without the key there is none. **But the code around the pointer runs at every A with checkpoints, with the key or not** | a pointer that does not move any more: no checkpoint, and in the end a full disk. A right that is not given back: every `Drain` waits for ever. An origin that declines too little: an operation in doubt that need not be | the two tests of finding 44 and that of finding 51 turned round; without the key equal bytes, and the same calls to the disk |
| 6i-2 | **An ask ends with its time:** the step runs by itself and keeps place and door; the waits of the ledger; the client of etcd; one look for each asking node; the end of the daemon; the status beside a disk that hangs | the door is asked by tests only. **The client of etcd serves the startup floor of a held node, with the key** | the place given back too soon: two steps at once, or an install beside a step, so a node that serves on after its answer. A client closed under a read: a held node that never completes its floor | the tests of findings 42, 53 and 62 turned round; a disk that hangs at each call of each step; an install and a second ask at each of these points; the end of the daemon in it |
| 6i-3 | **An install that waits goes first;** `BUSY` at once, with what the node is at | as 6i-2 | a mark that stays: a node that answers no controller, so its guest is stopped for nothing. One that comes too late: a successor that never gets in | eight that repeat an old request beside an install and an `I3`; an installer that gives up; two installs at once; a held node that can never install; `TestReviewT66bAskOrInstall` under load |
| 6i-4 | **The session at the node,** over a fake carrier, to a held node only | no daemon has the carrier | an answer under the wrong `Ask` or of the wrong launch, which the asker has to refuse; something told to one without the right | each frame lost, doubled and late; the end of the session at each point; two askers; the full table of refusals; the reply to one without the right is the same in every state of the node |
| 6i-5 | **`D3` and `D4` at a serving node:** one set of rights, and the exchange at the install. `C1` and `C2` are refused there, `PERSON(other)`, before any effect | nobody asks in a daemon. **The exchange itself runs at every install with the key** | a second set of rights: the node says that it stopped, and serves on. An install that fails for its steps: a node that does not start. A healthy node stopped for good: an outage until a successor. **No split history, as neither is a close** | a `D3` at each message and sync of a write, a read, a snapshot and a checkpoint, at A, B and C; nothing leaves behind the answer; then a restart; an install at each point; the lists of part 14 |
| 6i-6 | **`C1` and `C2` at a serving node** | as 6i-5 | **the worst of all: `CLOSED(P)` for a right that still acts, or a frontier that is too low: an acknowledged write is lost.** And a promise that is kept by mistake closes the node for good | a `C2` at each of these points: no frame of a stopped right and no reply to a client after the answer, the frontier against every grant on the disk; power cut between promise, close and answer; a successor that recovers from what is left, while the old node lives |

**Order: 6i-1, 6i-2, 6i-3, 6i-4, 6i-5, 6i-6.** What only refuses, stops or waits comes first, and what lets a serving node answer comes last, the harmless answers before the one that counts. 6i-1 needs none of the others and may be reviewed beside 6i-2. 6i-3 needs 6i-2: without a limit of the step that runs, the mark helps nobody. 6i-5 needs all before it; its rule 1 is the one to attack first. Then comes 6j, with C40: only there does a daemon read asks.

**Nobody asks a daemon that has only a part of this.** 6j is merged after all six. From then on each node of the cluster has all of them before the key is set on any ([no older build](12-participant-messages.md#no-older-build)).

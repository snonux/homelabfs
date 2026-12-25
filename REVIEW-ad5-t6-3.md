# Review of ad5, T6, third file: the ledger, the issued frontier, and transactions

> **What:** independent safety review of slices 6g (c8a2f543), 6f-2 (2145cc81) and 6h (b35b9118) of T6, with verdicts, conditions C54 to C66 and findings 53 to 65.
> **When:** before slice 6i, part 2 of 4d-4g or T8 is built, before anybody uses the frontier of a `C2` (T9), or when a condition from C54 on is closed.
> **Sections:** the two tables; Part 11 (c8a2f543); Part 12 (2145cc81); Part 13 (b35b9118); Do the attacks notice anything?; What ran; Not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6-2.md`; parts, findings and conditions go on from there. Report only: no product
code or text changed. Tests of part 11: branch `ad5-review-t6-6g-tests`, `review_t6_6g_test.go` in `internal/normalnode`. Of part 12: branch `ad5-review-t6-6f2-tests`, `review_t6_6f2_test.go` there and in `internal/replication/sequencer`. Of part 13: branch `ad5-review-t6-6h-tests`, `review_t6_6h_test.go` in `internal/normalnode`, `internal/recovery/participant` and `internal/admin`. A test with "Shows" in its name passes while
its finding is open.

| Part | What | Verdict |
|---|---|---|
| 11 | `ad5-t6-6g`, c8a2f543 against 1ac0be59, slice 6g with C35 | **PASS with conditions**, C54 to C58 |
| 12 | `ad5-t6-6f2`, 2145cc81 against be31574e (first 9a0f42c8 against 04dba075), slice 6f-2 with C36, C50, C53, C56 | **PASS with conditions**, C59 to C62 |
| 13 | `ad5-t6-6h`, b35b9118 against ba69f72f, slice 6h with C15, C30, C41, C43, C46, C49, C55, C60 | **PASS with conditions**, C63 to C66 |

| Condition | Due | State |
|---|---|---|
| **C35**, `C2` gives A's issued frontier, or no answer | 6g | **met** |
| **C32**, nobody takes the last frame of `C2` for a frontier | T9 | the texts are met; the code that reads it is still to come |
| **C54**, `D4` and `C2` end with their request also beside a disk that hangs | 6i | new |
| **C55**, the operator is told what ends an uncertain write | 6h | **met**; two words are missing, C65 |
| **C56**, `D4` at B does not say *nothing was pending* over acceptances that B has in RAM only | 6f-2 | **met** |
| **C57**, a grant that a released role refused does not make the frontier unknown, or the text says that it does | 6i | new |
| **C58**, the lint of the merge check passes | before the merge | **met** |
| **C36**, the transaction service hangs on its rights | 6f-2 | **met** |
| **C50**, the list of who writes in A's stream has the receiver and the trim | 6f-2 | **met** |
| **C53**, no roles for runs beside rights that do not stop them | 6f-2 | **met**: they hang on the rights now |
| **C59**, part 14 names the one who is refused by the stop, or that one hears `INDETERMINATE` | 6i | new |
| **C60**, the status `WAITING(restart)` also for a service that failed before the stop | 6h | **met** |
| **C61**, a recovery beside an old A that lives, or the text says that A ends first | text: 6i; code: before evidence is handed in (T8) | new |
| **C62**, the text on what `Seal` gives has B's ordinary role | part 2 of 4d-4g | new |
| **C41**, a stop without an answer has its own words | 6h | **met** |
| **C46**, **C49**, the way out is shown to nobody before it can be done | 6h | **met**; reading `Kept` at a node and ending an attempt are still missing, and all texts say so |
| **C15**, **C30**, the attempts of a node, and each cause that holds it | 6h | **met** |
| **C43**, a worse refusal comes before the registry | 6h | met but for a retired predecessor, C66 |
| **C63**, the new tests of the status pass each time | **before the merge** | new |
| **C64**, the status waits for no disk | 6i | new |
| **C65**, the reason texts fit their cause, and name B's exception | 6i | new |
| **C66**, a retired predecessor is told before the registry | text: 6i; code: before `WayOut` has a caller, or T7 acts on the refusal | new |

C47, C51 and C52 are not part of these slices and stay as they are in the second file.

## Part 11: c8a2f543, slice 6g, the ledger of a serving node and the issued frontier

**PASS with five conditions**, one of them only a lint. The attack that matters, **a frontier that is too low, found nothing.** Every number that A gave covered every grant that A had
handed to its journal or sent. Three findings err to the safe side: an answer that comes too late or not at all. The fourth (B's RAM) needs
a node with rights and runs, which no daemon builds. Nobody can ask a serving node before 6i.

### A frontier that is too low

| Attack | Result |
|---|---|
| Sent, being sent, sent again | **Counted.** Six lives with four writers at a time and a stop in the middle, under the race detector. Somebody asks at each frame that A writes and at each message that it sends, and two more ask all the time. No number is below a grant that was handed on before the question, and none ever falls |
| Being written | No answer, never the number before it |
| Waits in the queue, or is reserved without a grant | Not counted, and rightly: nobody has the number, and the next grant gets it |
| Went to B, or to an origin that is away | Counted since before its write. What becomes of it later changes nothing: not a session that ends, a sweep, or a repeat |
| The write has no known end | **No answer.** Each operation of A's disk in a write breaks in turn: the file, the bytes (none or half), the sync, the directory, the close, also after it had its effect. 70 cases: 60 times A gives a number, and no grant above it is on the disk, also not after a power cut. 10 times it gives none; in some of them the grant **is** on the disk, so the number before it would have lost a write |
| The send has no known end | Counted: the count comes before the send |
| No room, or the frame could not be kept | Taken back. I read the journal: it says `ErrNoRoom` only before it writes a byte |
| A restart between grant and frontier | The next launch is not the sequencer of the authority, so it has no such right, and its answer has **no** frontier rather than 0. It finds the grant in A's journal. An answer that was stored is handed on with its number |
| The lock of the count against the drain | The count is made inside the step that has the right, so `Drain` waits for it. After the drain nothing counts any more |
| An older registry revision, another epoch | Another authority has another hash and so a count of its own. A number is never mixed into that of another authority. By reading, and the author's test |
| The installed baseline | 0 means "nothing under this authority". The text tells the user of the number to take the higher of it and the base. The reader that exists (`selection`) refuses a frontier below its base, so a mistake there blocks and loses nothing |
| Two askers at different moments | The same number. One can get an error where the other got a number (finding 49: another writer has an uncertain end in between), but never two numbers |
| A second role of A in the same launch | The count belongs to the launch. A role that gave out a slot has no second one under that authority anyway |

### The frames

| Question | Result |
|---|---|
| Pending | None at A and at the origins: every frame is synced in the call that makes it |
| One torn at the end | An error at `D4` and at `C2`, also if the frontier is known, as when the torn frame came after the last grant |
| Frames of B's memory roles | **Finding 56** |
| C32 | Kept: the frontier comes from the count and never from the last frame, and part 14 says so |

### Finding 53: a step outlives its request beside a disk that hangs

Part 14 says that `D4` and `C2` wait for a writer without a right "no longer than the request". That holds for the first look at the journal (`settled`). Two waits do not look at the time:

1. `C2` looks whether an append runs, then opens the earlier journals, then reads the last frame of its own. That read takes the lock that an append holds during its sync. Steps: a receiver begins to write its checkpoint
   while `C2` opens an earlier journal, and the disk hangs in that sync.
2. `D4` and `C2` ask for the open journal under a lock that is held while **another** journal opens. Steps: an earlier journal is being opened, and the disk hangs in it.

In both my step has 50 ms and is still there after a second; it ends when the disk does. Until then it holds the one place of the node, so every other ask gets `BUSY`, and an install waits for it. Nothing false is said. Test:
`TestReviewT66gShowsAStepThatOutlivesItsRequest`. The second way is there since step 5, but matters only at a serving node.

### Finding 54: what ends an uncertain write is written nowhere

After a grant with an uncertain end, no repeat and no other attempt ever gets an answer from this launch. That is right. But what the operator does is
missing. The asker gets `PERSON(other)`, and part 12 says that it then holds and "asks for no stop of the guest because of it". **Yet only the end of this launch helps:** a restart of the daemon, after which the
asker gets `OTHER_LAUNCH`, the old launch is closed by exclusion (`C3`), and the grant comes from the report of A's disk (`S1`). An asker cannot tell this `PERSON` from one that a person
can put right at the running node; only the text in `Detail` has it. The same is true of an uncertain write of any other frame. Someone who only waits, waits for ever. The steps work as far as they exist: my
`TestReviewT66gTheWayOutOfAnUncertainGrant` shows that the error names the slot, that the next launch has no right of A, and that the grant is in the journal.

### Finding 55: a role that was released makes the frontier unknown, though nothing was written

A request finds A's role, and before it has the stream lock, an install releases that role. The request goes on, and the released journal refuses the grant before it writes anything. The Machine takes that for an
uncertain write. So the frontier of that authority is unknown for as long as the launch lives, although every grant is known. Rule 2 of part 14 has only two refusals, no room and not kept; this one is a third. It is on the
safe side and rare. But the predecessor that a takeover asks about can be just such an authority, and then `C2` never has an answer and A's guest must be stopped for nothing. Test:
`TestReviewT66gShowsAReleasedRoleThatLosesTheFrontier`.

### Finding 56: B's acceptances for runs are in RAM only, and `D4` says that nothing was pending

This is the other half of finding 52. A B with rights and runs builds its memory roles. The acceptances that they send to A are **frames of B itself**: B is their creator and their origin. They are in no journal. In my test B sent 44 of
them in one life with one transaction, then its right was stopped and drained, and `D4` says *nothing was pending*. Part 14 says that each frame that this launch has told anybody of is in its journal, and that what B keeps in RAM is "of another node's". For these two
roles neither is so. If A's disk is gone, nobody hears from B that it had them. No daemon builds this today: runs are switched on by tests only, and part 14 already asks whoever builds such a role **for A's own writes** to say how that
RAM reaches a successor. The same must be asked for runs. Test: `TestReviewT66gShowsAcceptancesOfBThatD4DoesNotName`.

### Question 1: the key is off

**No difference that anybody could notice.**

| Question | Result |
|---|---|
| Bytes and order | The same: the author's golden trace has not changed its sum in this slice, and passes |
| Locks | Two short ones more for each grant, of a mutex that nobody else has: without the key the Machine makes a count of its own that nobody reads. No lock is taken inside it, so no cycle |
| Time | About 40 ns for each grant, measured alone, and no allocation. A whole write in the sequencer's own test world, without a disk: 12527 allocations before and after; the time differs by less than it does between two runs of the same code (1.7 to 1.9 ms) |
| Errors | The same. A refused grant leaves the Machine as before |
| The close of a right | Changed for tests only: a right of A without a count is refused. No daemon closes one today |

### Conditions

- **C54, due in 6i, with C39 and C45:** no wait of `D4` and `C2` outlives the request: the look at the open journal and the read of the last frame too. Or the door ends the ask at its time and says `BUSY` until the step is through, and part 14 says that the step itself can go on. My test turned round.
- **C55, due in 6h, before the status shows a way out, and before T7 acts on a `PERSON`:** parts 12 and 14 say what ends an uncertain write (restart this daemon, then exclusion of the old launch, then the report of its disk), and the answer has a reason of its own for it, or the status of the node does.
- **C56, due in 6f-2, with C53:** when B's roles for runs hold `PartnerMemory`, `D4` at B names what they have, or says that it was lost, or an error. Until then a node with rights builds no such roles (C53), and this is closed with it.
- **C57, due in 6i:** a grant that a released role refused is taken back, or rule 2 of part 14 names it and says that the frontier is then unknown.
- **C58, due before the merge:** `serving_ledger_test.go:207` is refused by golangci-lint 2.15.0 (QF1003: a switch on `role`), and so the quick set stops before its first test.

One thing without a condition: the bytes of an answer can have a number beside `OriginChoice` or `PartnerMemory`, and the reader takes it. The text says that it means nothing. Whoever first reads a frontier (T9) takes it from `SequencerGate` alone.

## Part 12: 2145cc81, slice 6f-2, transactions under the rights

**PASS with four conditions.** I began at 9a0f42c8 and went on with 2145cc81, which has main and B's ordinary role; everything below ran on 2145cc81. No attack made A say something that a successor
contradicts, no frame came out of a node behind `Drain`, and nothing hung. The findings are about words and a status, and about a takeover that waits longer than the text says.

### Off by default

By reading: `RoleConfig.runs` is a field that only its own package can set, and no product file sets it. So no key reaches it, `all_origin_takeover` neither. Without it a closure has no `runs`, `drive` returns at once, `joinOrder` makes no End, `partnerOf` says that the frame is
for somebody else, and `KeptPartners` is empty, so the ledger answers as in 6g. With runs and without rights the lock asks nobody, `Right` is nil and `ownStep` gets a right that means nothing. `errRunsWithoutRights` is gone, and what it kept apart now needs its rights:
a role that lacks one of them is not built. The author's test compares messages and frames with and without rights.

### A stopped A

| Attack | Result |
|---|---|
| All three rights stopped, as `D3` does it, at each of 110 syncs of A and each of 99 messages between A and B, from the opening of the session to the end of a rename, **and the old A lives on** | After `Drain` a successor recovers from the disks and from B's seal. Then clients, sweeps, `Resume` and a new session push the old A, and the successor recovers again: **the same history each time.** So nothing became durable behind `Drain` |
| What the client heard | `INDETERMINATE` in all 209. No `COMMITTED` without the file at the successor, no `ABORTED` |
| The frontier in each of these | Exactly the highest serial of all grants in A's journal, phase grants too |
| The service wakes after the stop | A domain that ignores its context answers the barrier of a decided COMMIT after `Drain`, and says that all is well. A writes nothing, sends nothing, and the view does not take the word |
| Stop twice, `Drain`, the same authority installed again at A and B, another one installed, both nodes closed, beside clients, sweeps and status, with a domain that is silent under the stream lock | 24 orders of these, also with the race detector: no deadlock, every call answered. By reading: the lock of a right is a leaf, the stream lock is always taken before it, and who wakes the service closes the gate first and without a lock |
| Who waits while the gate asks a domain | **Finding 57** |
| The status | Says `WAITING(restart)` from the stop on, with the decision; not in one case: **finding 58** |

### A stopped B

| Attack | Result |
|---|---|
| Stopped at each of 99 messages, then two installs with new sessions, then `Seal` | Stays stopped, by the same right. `D4` says *lost* 98 times and *nothing was pending* once, where B had admitted no slot yet, and the same before and after the installs. A hears of it each time, B sends no acceptance, and `Seal` gives as many frames as without the installs |
| A B that only learned certificates | *Nothing was pending*, and the seal is empty |
| Stopped at each time that it takes its right | No step of its roles without the right but the one that ends them, and no acceptance leaves behind the refusal, also not one that was made just before |
| **A send that hangs** with the right held, of the phase role and of `ownStep` | `Drain` waits as long as its request and no longer, twice. An install at B and the look of `D4` do not hang with it. When the send ends the drain ends, and nothing follows. **How long,** by reading: with the client path a send ends after `HolderWait` (5 s unless set), which closes the connection; without it, at the write timeout of the transport. An answer of the phase role can be several frames, each with that limit, but the first that fails ends it. A step whose request is shorter gets no answer and is asked again |
| **A slot that B prepared before the stop** | Stays open, as part 14 says. The choice gets no answer, not on three new sessions and three installs either. No session ends for it, B's word does not go round for ever, and a write of C behind it is neither shown nor done. `D4` says *lost*. Only a new authority ends it, which the takeover brings. If the takeover is given up after `D3`, the volume takes no write until there is one: that is true of every slot that a stop leaves open |
| What `Seal` gives of such a slot | Nothing: **finding 60** |
| `partnerData`, `asserted`, `answerOwn` | All go through `ownStep`, which has the right from before the frame is kept to the end of the send. The look for the session and the refusal of a frame that is not A's come before it, and change nothing |
| `Stop` and `Seal` together in `partner.go` | In either order: both lose the order, and only `Lose` drops copies |

### Finding 57: one who waits is told "refused"

Rule 4 of part 14 says that whoever waits at the stop gets `INDETERMINATE` and "is never told *aborted* or *refused*". Steps: a transaction has its turn, and the gate asks a cache domain that does not answer. The stop closes the gate, so the run is refused inside its step, and
the client hears `REJECTED`, `AUTHORITY_UNAVAILABLE`. **The answer is true:** nothing of it was granted, and it may come again with its number. Only the text is wrong, and the author's test takes either answer. Test: `TestReviewT66f2ShowsARefusalOfTheStop`.

### Finding 58: no status for a service that failed first

Steps: A's journal fails while a transaction has the view, so the service ends; then the rights are stopped. This node can never be A again, exactly as after a stop alone. But `RestartWait` asks whether the *stop* ended the service, and says nothing until the next install is refused.
Test: `TestReviewT66f2ShowsNoStatusOfAServiceThatFailedFirst`.

### Finding 59: the recovery waits for the old A

Part 14 says of `WAITING(restart)` that the takeover does not wait for that start: "another node can be A at once, and this one may be B or C in it". With transactions it is not so. `Recover` wants for each node's journal the copy of its memory holder, or that holder's end. For B and C the holder is the **old A**. It lives,
and nothing in the code can give its seal: `KeptPartners.Seal` knows B's roles only. So the install of the successor is refused, and an operator reads two opposite things: the refusal says "seal it, **do not stop it**", and the status of that node says "**Start the node again**".
It is the safe side, and no daemon hands in evidence yet. An A of this build takes no phase of another node, so its seal would be empty; with an empty one, at the caller's word, the recovery goes on, and all my 209 cases ran that way.
Test: `TestReviewT66f2ShowsARecoveryThatWaitsForTheOldA`.

### Finding 60: `Seal` does not give what B's ordinary role holds

Part 14 says "what B retained stays, and a recovery still gets it (`KeptPartners.Seal`)", and under `D4` that a successor needs "A's disk, or what `Seal` gives". Since 2145cc81 B has an ordinary role too, and `Seal` gives nothing of it; part 8 of the transactions says so. If A's disk is gone, a write of A's own that B
accepted is in B's RAM and no recovery asks for it. Today nobody is answered for such a write, so nothing is lost. The place where a takeover reads the rule says the opposite.

### Conditions

- **C59, due in 6i:** rule 4 of part 14 names the one whose run was refused before its first grant, or that one hears `INDETERMINATE` too. My test turned round, and the author's says which.
- **C60, due in 6h, with the other states:** the status says `WAITING(restart)` for a stopped A whose service failed first.
- **C61:** *before 6i* part 14 says that with transactions the successor needs the end of the old A, or its seal. *Before anybody hands in evidence (T8)* a stopped A that lives can give that seal, proved empty by the code and not by the caller's word, or the refusal says for such a node that it may be ended.
- **C62, due with part 2 of 4d-4g, before a client is answered for a write of A's own:** item 3 and the paragraph on `D4` say that `Seal` has the phase role only; and part 3 says how the rest reaches a successor.

## Part 13: b35b9118, slice 6h, the status of a takeover at a node

**PASS with four conditions, one of them due before the merge** (tests that fail by chance). No attack made the status say *done*, *idle* or *safe* where it is not. No text sends a person to a step that frees a gate. Two texts
name a wrong cure, and beside a disk that hangs the status itself hangs.

### Nothing with the key off

By reading. `admin.ReplicationLag` gets `takeover` and `not_installed` in one hook only, `notInstalledLag`, which the daemon puts in place behind `all_origin_takeover`. Both are left out of the JSON when nil. `startTakeover` returns at once without its option, so there is no
store, no door, no notes of asks and no reader of etcd in the background. The rights, and so `issuedFrontier` and the new half of `stoppedWait`, exist only with that option too. The look at stored answers that a node makes without the key fills the new notes in RAM and shows them to nobody; it
knows no stop of its own launch, so its error is word for word the old one. Reason 15 is read on takeover sessions only.

### What an operator can do

**There is no command.** This slice adds no request that ends an attempt, takes one back or opens a gate, and the texts say so (C49). `AdminTakeover` changes nothing. So nobody can free a right that a successor relies on, late or twice. What is left is the restart that the texts name:

| Restart at | Why it frees nothing that somebody relies on |
|---|---|
| `GATES_STOPPED_UNANSWERED` | No answer was given. If the attempt goes on, the controller hears `OTHER_LAUNCH`, and the new launch counts as one more to exclude. If `C1` had kept its promise, the floor closes the authority, and `CLOSED` is the first reason |
| `STORE_FAILED` | If the answer did reach the disk, the next start finds it and says `GATES_STOPPED` |
| `PERSON(write-uncertain)` | The frontier stays unknown, and the text names exclusion and the report of the disk |

### What the status says

| Attack | Result |
|---|---|
| An answer whose write fails behind its rename | `STORE_FAILED`, also in the line of the attempt; never "no answer is stored" as the reason |
| Six attempts at once, with three readers of the status, etcd reads, the install of the successor and the close, eight lives, with the race detector | No hang, no race, never more than four lines, and none behind the successor |
| A controller that asks at a node that runs for long | No `NOBODY_ASKS`. The author's tests do not see it if the mark counts from the start |
| Somebody without the right | Leaves nothing in the status (the author's test, and by reading: the note comes behind the check of 6d) |
| etcd away, or the reservation of another | The last answered read with its time, and the error beside it. Nothing is called gone because etcd is silent |
| Another epoch or registry revision | Another authority has another hash. Lines about others come last and have no mark |
| **C43** over 400 random floors of two predecessors | Each of the 134 times that a node blamed the registry, an attempt with the revision that it names was then taken by both. A retired predecessor is the exception: **finding 61** |
| What the operator learns of others | File names in the control root, launches and short hashes, at the level *Read* of the admin socket. No key and no address |
| The locks of the write path | None: not A's stream lock, not the view. But the lock of the answer store: **finding 62** |

### Finding 61: a retired predecessor is hidden behind the registry

Part 15 says that `retired` is told before the registry revision. `worse` asks `Floor`, and that knows no retirement; only `Closed` and `Promise` do. Steps: a node keeps a promise of revision 9 for X, and a loss record retired Y. An attempt over X and Y with revision 4 gets `NEVER(registry-revision)` with 9 if
X is asked first, by the order of the hashes. With a promise above the node's own registry it is always `PERSON(revision-ahead)`. After the registry is raised the same request gets `NEVER(retired)`. So all guests would stop for nothing, which is what C43 is there for. Today the status says to
raise nothing and stop no guest, so nobody does. Test: `TestReviewT66hShowsARetiredPredecessorBehindTheRegistry`.

### Finding 62: the status waits for the disk

Part 15 says that it "waits for no disk". `Traces` takes the lock of the answer store, and `put` holds that lock through its syncs. Steps: a controller asks for `D3`, and the disk of the control root hangs in the sync of the answer. From then on `replication-lag` gives no reply, though
`not_installed` alone still would, as before this slice. The one command that could name the cause is silent. **It also takes the admin socket with it:** the hook does not look at its context, so each request keeps one of the 16 places after its asker is gone. After 16 looks every other
command of that socket is closed unread. The reader in the background hangs as well, and with it the close of the node. Tests: `TestReviewT66hShowsAStatusThatWaitsForTheDisk`, `TestReviewT66hShowsTracesThatWaitForTheDisk`, `TestReviewT66hShowsWhatAHungStatusTakes`. No daemon stores an answer today.

### Finding 63: two reasons with the wrong cure

- `ANSWER_UNREADABLE` also stands for an answer of a **newer format.** Part 12 says of it: nothing is broken, start the newer build again. The status says "put the damaged file back from a copy and restart".
- `QUARANTINED` also stands for a floor that **etcd or the node's own stream contradicts.** Then every file is whole, and there is no "damaged one". Whoever follows the text puts back an older copy of the promise store, and a promise that it lacks is then lost. The stored answers and etcd's grant
  still close the authority in most cases, but part 7 has no such step: a person resolves it.
- Part 12 says never to replace an answer, nor to put `participant-v1` back without the `promise-v1` of the same moment. The status says neither. The *one damaged file* from a copy is right, as its bytes never change; a whole directory is not.

Tests: `TestReviewT66hShowsANewerAnswerCalledDamaged`, `TestReviewT66hShowsAQuarantineWithoutADamagedFile`.

### Finding 64: "restart" without its exception

Part 15 makes one exception to **every** restart: not the node of B while A's disk cannot be read, as B's RAM may have the only other copy of an acknowledged write. A refusal says it. The five reasons of `not_installed` that name a restart do not. A held node of today never was B, so it has nothing to lose. That ends when a
node can lose its authority in the same launch: with runs a refused install does it already, in tests. And "see to the disk" does not say to **keep** it. Whoever puts a new disk in before the restart throws away the report that the next sentence relies on; `EARLIER_DATA` says "keep", these do not.
Test: `TestReviewT66hShowsARestartWithoutTheException`.

### Finding 65: three new tests fail by chance

On b35b9118 without any change, each alone 200 times on 4 cores: `TestStatusOfManyAttempts` fails **92 times** ("4 reads", "3 reads"), `TestStatusOfOtherControllers` 8, `TestStatusOfAnAnsweredAttempt` once. The node's own reader makes its first pass when its goroutine gets a turn, which may be in the middle of
the test, and then puts its map over the one that the test had read. A daemon has one reader, so this is a fault of the tests only. But the quick set runs them.

### The row 6h and the texts

The row says what was built, and that `WayOut` has no caller; a search finds none. The configuration page has both kinds of stop. I compared the short head of part 15 with its text: it agrees, but for the disk (finding 62). The tables of parts 12 and 15 agree with the names in the code.

### Conditions

- **C63, due before the merge:** the three tests pass each time: they wait for the first pass of the reader, or run without it.
- **C64, due in 6i, with C54:** the status takes no lock that is held over a sync, or gives up with its context and says that the answer store is busy. My tests turned round.
- **C65, due in 6i, before a `D3` can be stored at a node that serves:** the needs of a newer answer and of a contradicted floor are their own; each restart names B's exception, or part 15 says why a held node has none; "see to the disk" says to keep it until its report is read.
- **C66:** *in 6i* part 15 says that a retirement can be hidden, or it is no longer so. *Before `WayOut` has a caller, or T7 acts on such a refusal,* `worse` asks for the retirement too.

## Do the attacks notice anything?

**Part 11.** Fourteen changes in a copy of c8a2f543. **The author's tests see all of them,** each in the package where the change is:
an uncertain grant that keeps the number before it; a refused one not taken back; an uncertain one of an earlier Machine forgotten; the last instead of the highest; the number instead of the error; grants of runs or ordinary ones not counted;
a count of its own for each right or for the role; a close without a count, or without a drain; a role on a right without a count; a ledger that ignores an uncertain end, or waits for nobody. The last one is seen by the tests of step 5, not by those of this slice.
**Mine see five:** the number before an uncertain grant, the number instead of the error, ordinary grants not counted, a role that counts elsewhere, a ledger that ignores an uncertain end.

**Part 12.** 31 changes in copies of 2145cc81. The author's tests see 25 of them, 23 in `normalnode`. **Three only mine see:** a phase frame that B takes without its right, an acceptance that waits when the stop comes and still leaves, and a right that B gives back before the step.
**Nobody sees three,** and I found no harm in them: certificates learned without the right (the order is lost by then, or they are true), a stopped own write that does not say `Lost` itself (whoever watches the right says it), and a watch that a reset leaves behind (it stops a role whose right is gone anyway).

**Part 13.** 16 changes in a copy of b35b9118. The author's tests see 15. **One only mine see:** `NOBODY_ASKS` that counts from the start although a controller asks. Mine see six in all.

## What ran

Part 13, on 85edece4, my tests over b35b9118:

- My tests two and three times with the race detector: pass. The author's tests of the status 200 times each: finding 65.
- golangci-lint 2.15.0 on the lines that are new since ba69f72f, in the changed packages: nothing.
- The quick set and `internal/normalnode` whole: by the author, not repeated.

Part 12, on 227f135e, my tests over 2145cc81:

- My tests twice with the race detector: pass. Without it once at every single sync and message (`HOMELABFS_ALL_CUTS=1`): pass, 110 syncs and 99 messages.
- golangci-lint 2.15.0 on the lines that are new since be31574e: nothing.
- Quick set against be31574e: **PASS**, no test skipped, 335 s and so over the five minutes, on a machine that did other work too. It notes that `TestReviewT66gShowsAcceptancesOfBThatD4DoesNotName` is gone: that is my test of finding 56, turned round and renamed as C56 asks (`TestReviewT66gAcceptancesOfBThatD4CallsLost`).
- `internal/normalnode` whole: by the author, not repeated.

Part 11:

- My tests with the race detector, two and three times: pass. Without it: pass.
- Quick set of the tests branch (2536e64c) against 1ac0be59: **FAIL at the lint** (C58), and then it runs no test. With only that line changed, in a clone that I pushed nowhere: **PASS**, 233 s.
- golangci-lint 2.15.0 with `--max-same-issues 0` on the whole of `normalnode`: nothing in my file. Beside C58 there are four dropped errors in older tests (`catchup_review_test.go:185`, `checkpoint_lease_test.go:959`, `checkpoint_test.go:783` and `:946`), which are not of this slice; a check of new lines only does not see them.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

## Not checked

- Part 13: a real disk that hangs, a real etcd, and how the status looks in a tool that prints it. While attempts are shown, the background reads share the client of the asks, and a new client waits for the reads that run; how long an ask can wait for that is C45, in 6i.
- A real `D3` that stops these rights in a daemon: nothing asks before 6i.
- A real send that hangs in a socket: my sends hang in the test network, and the limit is read, not measured.
- `Recover` over a chain with an ordinary write of A's own: part 3 of 4d-4g. It refuses.
- An old A that becomes B or C of the successor in the same process: I only recovered for it, and installed nothing there.
- Who uses the frontier (`L1`, T9): no code reads it yet.
- A disk that lies about a sync, FreeBSD, and the lab.

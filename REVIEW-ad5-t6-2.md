# Review of ad5, T6, second file: who may ask, the origin's right, and the sequencer's gate

> **What:** independent safety review of slices 6d (201bc680), 6e (1ab9f6a7) and 6f-1 (1ac0be59) of T6, with verdicts, conditions C45 to C53 and findings 42 to 52.
> **When:** before slice 6f-2, 6h or 6i is built, or when a condition from C42 on is closed.
> **Sections:** the two tables; Part 8 (201bc680); Part 9 (1ab9f6a7); Part 10 (1ac0be59); Do the attacks notice anything?; What ran; Not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6.md`, which is full; parts, findings and conditions
go on from there. Report only: no product code or text changed. Tests: branch `ad5-review-t6-6d-tests`,
`review_t6_6d_test.go` in `internal/recovery/participant` and `internal/daemoncli`, `review_t6_6d_linux_test.go` in
`internal/coord`; for part 9 branch `ad5-review-t6-6e-tests`, `review_t6_6e_test.go` in `internal/normalnode` and in
`internal/replication/origin`, there also `review_t6_6e_right_test.go`;
for part 10 branch `ad5-review-t6-6f-tests`, `review_t6_6f_test.go` in `internal/normalnode`. A test with "Shows" in its name passes while its finding is open.

| Part | What | Verdict |
|---|---|---|
| 8 | `ad5-t6-6d`, 201bc680 against 3dc41ec6, slice 6d with C42 and C44 | **PASS with conditions**, C45 and C46 |
| 9 | `ad5-t6-6e`, 1ab9f6a7 against 2d9b911f, slice 6e with C46 and C45 in row 6i | **PASS with conditions**, C47 to C49 |
| 10 | `ad5-t6-6f`, 1ac0be59 against ffffea5b, slice 6f-1 with C37, C48 and the text of C49 | **PASS with conditions**, C50 to C53 |

| Condition | Due | State |
|---|---|---|
| **C19**, the node itself asks etcd who asks, before the first effect, at `D3` too | 6d | **met** |
| **C42**, without the right, only the look at etcd decides what is said | 6d | **met** |
| **C43**, a refusal for the revision does not hide a worse one | 6h | open; it stands in part 13 |
| **C44**, the way out says all that part 12 says | 6h | **met**; what part 12 itself leaves out is C46 |
| **C45**, an ask ends when its time ends, also before etcd is read | 6i | open; it stands in part 13 |
| **C46**, the way out can be done with all guests stopped, or says that it cannot, and says what stays stopped | 6h | **met**; one false sentence is left, C49 |
| **C47**, what gates an origin after the stop bars the DECLINE too | 6i | open; it stands in part 13 |
| **C48**, the list of paths has every answer to a client | 6f | **met** |
| **C49**, the way out does not say that `Kept` can be read today | 6h | the texts are **met**; a way to do both stays on the list of what is missing |
| **C50**, the list of who writes in A's stream has the receiver and the trim | 6f-2 | new |
| **C51**, the rule says that the send of a read's answer is not under the right | 6i | new |
| **C52**, the pointer to a checkpoint moves under the right, or the text says that it may move after `Drain` | 6i | new |
| **C53**, a B with rights builds no roles for runs | 6f-2 | new |

The other open conditions (C30 to C41) are in the table of the first file. C36 is met for the origin by exclusion: a node with rights builds no transactions; the rest of it is slice 6f-2. C37 is met by 6f-1.

## Part 8: 201bc680, slice 6d, who may ask

**PASS with two conditions.** I found no way for an asker who is not the controller of the attempt to get a step, an answer or
a refusal by name. Nothing asks a door yet, so neither finding can happen today.

### Finding 42: an ask outlives its own time

The reads of who may ask share the client of the grants (`reopeningGrants`) with the startup floor and with all other askers. A read that
etcd did not answer wants a new client and takes the lock for writing. That waits for every read that runs, and from then on no
new read gets in. **The wait for this lock does not look at the context.** Steps: one read hangs, a second one fails, a third ask comes with
20 ms left. It is still there after 500 ms, and goes on until the first read ends. With 5 s for a read, one ask can wait 5 s before its read and
5 s after a failed one, both without a look at its time. The node has 20 s to reply and the asker listens for 30 s. So the reply can come
too late to a true controller that has nothing wrong but an etcd that is away: it costs a session and a repeat.
Once the right was shown, the same wait for a reservation also holds the door, and so every install.
The right is asked before the place is taken. So nothing limits how many looks run at once, and an admitted node that asks for nothing real
can bring the wait about. Test: `TestReviewT66dShowsAnAskOutlivesItsTime`.

### Finding 43: the way out stops half way

`WayOut` has the order that C44 asks for. I went through it as an operator, one step at a time:

| Step | One mistake, or doing just what it says | What comes of it |
|---|---|---|
| Read `Kept` everywhere | One node is not asked, or is off (after the loss of A that is the usual case) | One more round with all guests stopped. No data is at risk |
| Stop all guests | One is forgotten | Its launch ends with the restart of its daemon and needs its exclusion later. Safe |
| **Raise the registry, in etcd's policy and at every node** | **Done as written, it cannot be done:** the daemon and its configuration are in the guest, and in the lab a member of etcd may be too. All guests are off | The operator starts guests by hand to get at the files, before the step that says "under the guard". The guard has no record of that boot, and a later proof that a guest was stopped hangs on it. **This is the wrong step that the text itself leads to.** It costs the proof, and so an attempt; it opens nothing |
| Raise it | A number too high is typed | Never taken back. The text says so, and says which number |
| Raise it | One node is left out | No session with it. It shows |
| Start the guests, `COLD` | The attempt starts too early | It waits |
| The promise was wrong: "end the attempt, raise nothing" | The healthy nodes still serve nothing, as `D3` came before the promise. **The text does not say so.** The nearest thing to try is a restart of the daemons | A restart opens no gate that has a stored answer. It ends the launches, and each then needs its exclusion: from a fault in one attempt to a stop of all guests |

The first gap is older than this slice: part 12 has the same order. Test: `TestReviewT66dShowsTheWayOutStopsHalfWay`.

### The attacks

| Question | Result |
|---|---|
| An asker that is not the controller | **Nothing.** 4,700 asks in 150 random histories: up to four attempts that supersede each other, asked by their controllers, by each other's, by the controller's next launch and by the node itself, with etcd going away and the node starting again. 2,247 came from a wrong launch: no answer, no name, no right stopped, nothing stored |
| A dead attempt | It never does its **first** step at a launch of the node: 451 refusals. If it had begun there, it may go on, as the text says |
| The attempt ends between the look and the effect | Another attempt is reserved right after the last read, at each of the four steps. The step of the dead one goes through. **It does no harm:** the later attempt then gets all four answers done, the floor is its own, and the dead one gets no further promise |
| Is the read linearizable | **Yes.** Both reads go to etcd without `Serializable` and without a revision, seen at the client's own operation. A read through a member without a quorum fails, and that is a wait |
| And if it were not | A member that is behind does not know the living attempt, or names the one before: the living one is refused, without an effect, and the wrong word is not kept, so the next ask gets through. If it makes a dead attempt look alive, that is the row above. So a stale read costs an attempt, no safety |
| Predecessors, members, counters, trigger that do not fit | 600 records with one to three things wrong at once, at all steps: an effect only if everything that the step needs is right. Else `NEVER(attempt-differs)`, and nothing stopped, written or noted |
| The generation of a reservation is not compared | No gap: the hash of the predecessor has it, and the predecessor must be listed |
| The bare reply | Two bodies, by the look alone (C42). The author's test compares bytes and reads in ten states of the node; I did not repeat it |
| Its timing | One read of etcd, whatever the node's state is; what is in RAM serves the controller only. **One rest:** the wait of finding 42 shows that some read of this node hangs, which says that etcd is slow and nothing of an attempt |
| Many asks at once, with a door that shuts | With the race detector: only the controller gets answers |
| A node that is stopped while it reads | I suspected `PERSON` for a true controller, as a bare `Canceled` is taken for a damaged record. **Not so:** a closed client says "away", and `Canceled` comes only from the ask's own time, which is seen |

### The changed rule: a stored answer goes to the controller only

**Can a takeover stand still for ever by it? No.** While etcd is away a restarted node hands on nothing; with etcd back it gives the same bytes, after
three restarts too. The end of a takeover needs etcd anyway (`I4`). If etcd is put back from a copy without the attempt, the controller is
refused for good. But that attempt could not be activated either, and the next one gets all four answers as soon as its counters are above the floor that
the lost one left. The controller has every answer that it once got in its own log.

**Can two controllers each hold half of the answers? No, less than before.** An attempt has one controller, a launch, and its record never changes.
A restarted controller gets nothing any more, not even what was answered. Before this slice it could gather the stored half.

So the rule is good. It costs time, and it no longer shows a stranger what a node answered. Parts 7, 12 and the design say the same.

### Does anything act with the key off?

**No.** The client that can read attempts, the answer store and the door are made only with `all_origin_takeover`. Without it
the daemon opens the same client of the grants as before. With the key the door has its reader, and no product code calls `Door.Ask`; the
only callers are tests and the simulator. A node without a client for etcd answers nobody.

### Conditions

- **C45, due in 6i,** with the limit of an ask: the wait for the client of etcd ends with the ask's own time, before and after the read. And
  the looks for askers without the right have a limit of their own, so that they cannot hold up a true controller, an install or the startup floor.
- **C46, due in 6h, before `WayOut` has a caller,** in part 12 and in the function: how the configuration and etcd's policy are changed while all guests are
  stopped, with every boot under the guard (for example: the guests start under the guard with the daemon held back, then the registry is raised, then the
  daemons start). And after a wrong promise: the gates that this attempt stopped stay stopped until another attempt installs a successor; do not restart
  the daemons for it.

## Part 9: 1ab9f6a7, slice 6e, the origin's right

**PASS with three conditions.** Without a stopped right I found no difference, with the key off or on. After a stop I found no choice, no
success and no waiter that should not be there. None of the findings can do harm today: nobody can stop a right of a serving node before 6i.

### Question 1: nothing is stopped

| Question | Result |
|---|---|
| Bytes, order, calls, errors | **The same.** 450 random lives of 150 steps (remote, A's own, and remote on a shared stream, which is what a daemon has), with failed syncs, full streams, lost and unsent messages, repeats, wrong claims, denials, lost sessions, `Drain`, `Forget` and `Revoke`. The traces of the origin of 2d9b911f and of this one are equal byte by byte. 90 of them stay as a test, also with an open right |
| Locks | None new without the key. With it one: the right's own mutex, taken under the origin's lock, with nothing taken in it but an atomic read of the floor. `Stop` and `Drain` of the right are called without the origin's lock. So there is no cycle with barrier, resume or install |
| Time | One question for a message: 25 ns without a right, 130 ns with one. A sync is far above that |
| No right, or one that is not joined yet | Without the key `Right` is nil and nobody is asked. With the key an origin without its right **is not built**, and the session does not become READY. An install whose rights fail leaves no authority and no origin, and the next one works |
| Between start and join | There is no such moment: the maker of rights is in the configuration before the roles are attached, and the rights are made in the install, before any role |
| Can the author's test see a change | **On its one path, yes; beside it, partly.** `right_trace_test.go` has one life without a fault, not on the shared stream of a remote node. Of 13 changes in the origin it sees 2 alone, and all the author's tests of the package see 9. Two that count and that they miss: an origin that is away writes a DECLINE; a remote origin on a shared stream can write none. The random lives see both. No test sees a lock that costs only time; I read for that |

### Question 2: a right that is stopped in the middle

| Question | Result |
|---|---|
| A choice after the stop | **None.** 56 random lives with a stop from another goroutine, 32 of them inside a step: after `Drain` no frame but a DECLINE |
| A COMMITTED that the new side does not have | **None.** Nothing became `Replied` after `Drain`. What is told later was noted before, with A's PUBLISHED and synced results |
| B, which is origin and partner | Its right stopped at every message of a CREATE: OK only if A published it, else `IO`. Afterwards reads work at B and C, a new write is `Unavailable`, and the node stops at once |
| A caller that waits for ever | **None.** `Wait` and `WaitBarrier` end by the stop alone. A sync **or a send** that hangs holds them, and `Drain` too. Part 14 names only the sync. The send ends with the write deadline of the transport |
| An UNKNOWN told as a refusal | **No.** `Unavailable` comes only if nothing was sent, or if A says that it never granted. A grant that the stopped origin refused stays in doubt: `IO` |
| Resume and return | A new session lifts nothing, and nothing is sent again |
| A restart between stop and answer | The new launch has fresh rights, and no answer was given. So the controller has nothing to count on, and asks again. With a stored answer 6a holds the node. Read, not run |
| The transactions of r15 | Refused beside the rights, before anything of them is built. B's part of them makes no choice. The three items for 6f are complete for what I read |
| A node that is released, then drained | The fence of its journal refuses the DECLINE |

### Finding 44: a reason that comes after the stop does not bar the DECLINE

The first reason that gates an origin stays. If that is the stop, a later `Revoke` or a failed sync is not noted, and `Cancel` and `Drain`
go on writing DECLINEs. Steps, for the origin alone: stage a grant, stop the right, let the origin hear of it, `Revoke`, `Cancel`: a frame. With `Revoke` first:
none. And: two staged grants, stop, the sync of the first DECLINE fails, the second is appended at the same position. The package says that a revoked
origin writes none and that nothing goes on after an uncertain sync, and part 14 says that a stopped origin declines "only where it did before".
**No harm in the daemon today:** the journal is fenced at the release, the segment store takes nothing after an uncertain write, a DECLINE never contradicts
the operation's own choice, and A, whose stream has no such fence for its origin, takes no client calls yet.
Tests: `TestReviewT66eShowsADeclineAfterStopAndRevoke`, `TestReviewT66eShowsADeclineAfterAnUncertainOne`.

### Finding 45: a data race that is older than this slice

`Submit` reads the origin's session before it takes the lock (`canonical`), and `Return` writes it under the lock. The race detector shows it. What was read is
overwritten at once by the session of the claims, so no byte is wrong. The code is the same in 2d9b911f. No condition; it is a small repair for whoever is next in the file.

### Finding 46: a write by name can end without the origin

UNLINK, RMDIR and RENAME first read the names at A, and a refusal of that read is the result of the write. After the stop UNLINK of a name that is there gives
`Unavailable`, and of a missing one `NOT_FOUND`. Nothing was sent, so nothing is lost. But once the new side has made that name, the old one still says that it does not exist.
That is a read after `D3` (C37), and the list of part 14 does not say that a write hangs on it. Test: `TestReviewT66eShowsAResultFromAReadAfterTheStop`.

### Finding 47: what the list of paths cannot see

`TestWhoChoosesAndWhoTells` looks for `Outcome`. `Status` gives the result too, once an operation is done. A function that answers a client from
`Status` passes the test, and so does a choice made in a list literal. No product code does either: the second could not be written without the right. In the table are
missing `allorigin.Adapter` and `normalnode.LocalGate`, whose `Submit` hands out a status with the result; nothing calls them for writes.

### Finding 48 and the text of C46

**The text invents no step.** I looked for each thing that it calls missing: the guard is off, no command calls `PutPolicy`, nothing holds a daemon back. What it says after
a wrong promise agrees with 6a and with part 8. **One sentence is not true:** "only the questions below can be asked". The first question is the kept revision at every node, and
nothing shows it: no command, no status, only the binary promise file. The controller gets `Kept` only with a refusal, from the nodes that refuse. No command ends an attempt either. Both belong on the list of what is missing.
And "a restart opens nothing" holds for a gate with a stored answer; row 6h has the difference already.

### Conditions

- **C47, due in 6i, before a step can stop a right that a serving node uses:** a `Revoke`, or a sync with an uncertain end, that comes after the stop bars the DECLINE as it does
  without a stop; my two "Shows" tests turned round. Or part 14 and the package say otherwise, with the reason why it is safe, also for A's own stream.
- **C48, due in 6f, with C37:** the list in part 14 has the writes that a read answers, the adapter and the gate; and its test finds whoever reads a result from `Status`.
- **C49, due in 6h, before `WayOut` has a caller:** how `Kept` is read at a node, and how an attempt is ended, or both on the list of what is missing. In the same change part 14 says
  that a hanging send holds a caller too.

## Part 10: 1ac0be59, slice 6f-1, the sequencer's gate and the reads

**PASS with four conditions.** Without a stopped right I found no difference. After a stop and `Drain` I found no grant, acceptance, selection or
publication, no write that was told wrongly, and nobody who waits for ever. Three things still happen after `Drain` that the text says do not: other writers go
on in A's stream, an answer to a read may leave, and a checkpoint's pointer may move. None shows a client anything that was not published before the stop. Nobody can stop
a right of a serving node before 6i.

### Question 1: nothing is stopped

| Question | Result |
|---|---|
| Bytes, order, calls, errors | **The same.** The author's golden trace of a whole life of A (writes of two nodes, a denial, reads, repeats, a lost holder, a checkpoint that retires) also comes out of the code before this slice: I ran the author's test there. It has one life; for other lives I read the diff |
| Locks | On the grant path and the read path none without the key: the gate is nil. With it one mutex, taken inside the stream lock, with an atomic read of the floor in it. `SnapshotCurrent` now takes the lock of the roles, for a lookup, also without the key; nobody asks it inside the stream lock, so I see no cycle. `Submit` of the origin encodes its request under the lock now (finding 45) |
| Time of a read | **No difference that I can measure:** 29 to 31 µs before and after, without and with a right, and 34 to 40 µs for each of many at once. Without a right it is one call that returns at once |
| The start | Without the key nothing is asked. With it a closure without its gate is not built, and the install fails |
| The end of a session | It takes requests back under the stream lock as before, but no longer as a step that could write. It never wrote |

### Question 2: stopped at any point

| Question | Result |
|---|---|
| Grant, acceptance, selection, publication after `Drain` | **None.** Ten lives in which B and C write and read four at a time, beside the sweep and checkpoints, with a stop in the middle, under the race detector: A sends nothing but denials, and its closure's frames end at `Drain`. The author stops one quiet life at each of its frames |
| Sent again, sweep, snapshot, retirement | All go through `Sequence`, `hold` or `Place`, which ask inside the lock. Read, and the author's test for each caller |
| **Another writer of A's stream** | **Finding 49** |
| An answer to a read | None that is **made** after `Drain`. One that was made before can still leave: **finding 50** |
| A read that began before the stop | It ends at the cut that it had, and `Drain` waits for the look at the view |
| A checkpoint | No cut after the stop, no claim given up. The pointer: **finding 51** |
| What NFS clients have cached | Goes on, and no lease of A ends it. The text says so, and that `C3` is the only proof. I agree: this slice cannot do more |
| Somebody who waits for ever | **None.** A queued request is denied by the sweep. A read ends with its own limit. The one request that is staged and could not get its grant waits for the end of its session, as before; the text says it |
| A granted write told as denied | **None.** In the ten lives no write that was told `Unavailable` has a claim in A's view. An operation with a grant is refused by the end of its session: `IO` |
| B's answers to snapshots | Under `PartnerMemory` to the end of the store's write, then BUSY |
| B's kept memory roles, and transactions beside rights | **At A they are refused for sure:** the install fails. **At B they are not: finding 52** |

### Finding 49: the list misses two writers of A's stream

Part 14 says that other writers of the same stream, "checkpoints, releases" among them, hang on A's gate if they are A's, and that its table has everybody who moves A's stream. **Neither
is so.** The receiver of A's daemon writes its checkpoints of B's and C's streams into A's own stream, and the trim writes its releases there and deletes old
instances. Both go through `SharedJournal.Exclusive`, which takes the stream lock and asks no right. The test of the list does not look for `Exclusive`.
Steps: stop the right of A, `Drain`, let C write three frames, let the services step: A's stream is longer.
**No harm that I can find:** a receiver checkpoint says only what A has on its disk, a trim takes away only what a checkpoint and the other nodes have, and both end when the floor
closes the authority. Part 12 knows them ("it holds no right, so nothing drains it"), so the two parts contradict each other. But whoever builds on "A writes
nothing after `D3`" would be wrong. Test: `TestReviewT66fShowsAStoppedStreamThatGrows`. The trim I only read.

### Finding 50: the answer to a read leaves after `Drain`

The read server gives the right back when the answer is made; the carrier sends it after that. If the send waits, `Drain` ends, `D3` could be answered, and then the
old cut reaches the client, who takes it. "Reads after a stop" allows it. But the rule above it says that A gives the right back when the step has ended, "syncs and sends included", with
"answers a read" as number 8. Test: `TestReviewT66fShowsAReadAnswerAfterTheDrain`.

### Finding 51: a checkpoint's pointer can move after `Drain`

The store asks `SnapshotCurrent` right before it renames the pointer, and that question takes the right and gives it back at once. A stop between the two finds
nothing to wait for. Steps: stop and drain at the rename: the checkpoint is published. Rule 7 and the table ("the pointer does not move") say otherwise. The checkpoint is a true one, of a cut that was published before
the stop, and no claim is given up for it. Test: `TestReviewT66fShowsAPointerThatMovesAfterTheDrain`.

### Finding 52: B builds its roles for runs beside its rights

`errRunsWithoutRights` stands in the building of A's Machine only. A node B with both switches installs the authority, builds the kept memory roles, and they go on after `PartnerMemory`
was stopped: a transaction of A commits with B's acceptance after `Drain` at B. It needs an A without the key and a B with it, as in a change of the configuration node by node.
Transactions are switched on by tests only, so no daemon can do it today. The text says that such roles "are not built at a node that has rights". Test:
`TestReviewT66fShowsRunsAtABWithRights`.

### What the author closed

- **C48 is met.** The table has UNLINK, RMDIR and RENAME, the adapter and the gate, and its test finds who reads a result from `Status`. After a stop of A all three give `Unavailable`, for a missing name too.
  If only the origin of C is stopped, a missing name is still `NOT_FOUND`; the text says so, so my test of finding 46 stays as it is.
- **C37 is met:** not at `PARTNER`, no view domain is closed, and what a waiting read gets.
- **C49, the texts:** the way out no longer says that `Kept` can be read, and part 14 names the send that hangs. A way to read `Kept` and one to end an attempt are still missing, and part 13 has them in row 6h.
- **Finding 45 is repaired;** the author's test sees it with the race detector if the lock is moved back.

### Conditions

- **C50, due in 6f-2, with the next change of that list:** the table and its test have the writers behind `Exclusive` (receiver checkpoints, releases, the trim and its cleaning), each with its class, and the sentence on "other
  writers" is true. That they need no right is enough, with the reason.
- **C51, due in 6i, before a step can stop this right:** rule 8 says that the send of the answer is not under the right. Or the carrier holds it to the end of the send.
- **C52, due in 6i:** the rename of the pointer runs under the right, or rule 7 and the table say that a pointer whose last look came before the stop may still move, and why that is safe.
- **C53, due in 6f-2, or before anything but a test switches runs on:** a node with rights refuses runs as B too, until its roles hold `PartnerMemory`; my test turned round.

## Do the attacks notice anything?

**Part 8.** Thirteen changes in a copy of 201bc680, all noticed by my tests: what is in RAM serves any asker; only the node of the controller is compared; no
controller is compared; trigger, predecessors, members, both counters, only the term not compared; a reservation of another attempt is taken; no
reservation is read; the comparison comes after the stop; "away" needs a person; the read is serializable.

**Part 9.** Sixteen changes in a copy of 1ab9f6a7; my tests see 13. The other three: room taken before a grant is checked, which only a wrong
grant for a withdrawn write would show; `Wait` gives the gate of an origin that is not stopped, which cannot happen; and barriers that a stop does not wake, which the author's
tests see. Seen are, among others: a repeat is refused while gated, one more look at the room, the right given back too early, PUBLISHED or an acceptance that
does not ask, nobody woken, a waiter without an error, an origin without its right, errors of the rights ignored, a journal without its fence.

**Part 10.** Fifteen changes in a copy of 1ac0be59. **The author's tests see all of them:** the right asked before the stream lock; given back before the acceptance, the second PUBLISHED, the read's look or the ask to B is
done; reads or the closure without a gate; a granted write denied by the request, by the sweep or answered to a CANCEL; an end of a session that needs the right; a sweep that denies nothing; B or `SnapshotCurrent` that asks nobody;
`Submit` without the lock. **Mine see only three** (reads without the right, no gate, a sweep that denies nothing). My lives look for what a mix of calls would show, and do not hit the narrow moments that the author's stop at each frame hits.

## What ran

**Part 8**

- My tests, three times with the race detector: pass.
- Quick set of the tests branch against 3dc41ec6: **PASS**, 104 s. A first run failed at the vet for FreeBSD, by a test file of mine that needs Linux.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

**Part 9**

- My tests, three times with the race detector: pass. The 450 lives once on each origin; 90 stay in the test.
- Quick set of the tests branch (ffffea5b) against 2d9b911f: **PASS**, 110 s. A first run failed at lint, by a line of my test.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

**Part 10**

- My tests, three times with the race detector: pass. My tests of 6e in `normalnode` and `origin` on this commit: pass.
- Quick set of the tests branch (a29a9dff) against ffffea5b: **PASS**, 452 s. That is over five minutes, as the other merges in between are in the comparison too. Lint of `normalnode` with `--max-same-issues 0`: no issue.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

## Not checked

- For part 10: a trim on a stopped A (read only), the reads through a real NFS mount, and the time of a write (only that of a read was measured).

- A real etcd of three members with one that lags: the reads were looked at in the client, and the lag was played by a fake.
- An ask over a real session (6j), the header of the request against the session (6i), an emergency in a real daemon while etcd is read.
- A `D3` that stops these rights (6i), A as an origin of client writes (not built), a real node that ends between stop and answer.
- FreeBSD and the lab.

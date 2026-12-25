# Review of ad5, T6, third file: the ledger and the issued frontier

> **What:** independent safety review of slice 6g (c8a2f543) of T6, with the verdict, conditions C54 to C58 and findings 53 to 56.
> **When:** before slice 6f-2, 6h or 6i is built, before anybody uses the frontier of a `C2` (T9), or when a condition from C54 on is closed.
> **Sections:** the two tables; Part 11 (c8a2f543); Do the attacks notice anything?; What ran; Not checked.

Independent safety review of 2026-12-25. It continues `REVIEW-ad5-t6-2.md`; parts, findings and conditions go on from there. Report only: no product
code or text changed. Tests: branch `ad5-review-t6-6g-tests`, `review_t6_6g_test.go` in `internal/normalnode`. A test with "Shows" in its name passes while
its finding is open.

| Part | What | Verdict |
|---|---|---|
| 11 | `ad5-t6-6g`, c8a2f543 against 1ac0be59, slice 6g with C35 | **PASS with conditions**, C54 to C58 |

| Condition | Due | State |
|---|---|---|
| **C35**, `C2` gives A's issued frontier, or no answer | 6g | **met** |
| **C32**, nobody takes the last frame of `C2` for a frontier | T9 | the texts are met; the code that reads it is still to come |
| **C54**, `D4` and `C2` end with their request also beside a disk that hangs | 6i | new |
| **C55**, the operator is told what ends an uncertain write | 6h | new |
| **C56**, `D4` at B does not say *nothing was pending* over acceptances that B has in RAM only | 6f-2 | new; belongs to C53 |
| **C57**, a grant that a released role refused does not make the frontier unknown, or the text says that it does | 6i | new |
| **C58**, the lint of the merge check passes | before the merge | new |

C47 and C50 to C53 are not part of this slice and stay as they are in the second file.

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

## Do the attacks notice anything?

Fourteen changes in a copy of c8a2f543. **The author's tests see all of them,** each in the package where the change is:
an uncertain grant that keeps the number before it; a refused one not taken back; an uncertain one of an earlier Machine forgotten; the last instead of the highest; the number instead of the error; grants of runs or ordinary ones not counted;
a count of its own for each right or for the role; a close without a count, or without a drain; a role on a right without a count; a ledger that ignores an uncertain end, or waits for nobody. The last one is seen by the tests of step 5, not by those of this slice.
**Mine see five:** the number before an uncertain grant, the number instead of the error, ordinary grants not counted, a role that counts elsewhere, a ledger that ignores an uncertain end.

## What ran

- My tests with the race detector, two and three times: pass. Without it: pass.
- Quick set of the tests branch (2536e64c) against 1ac0be59: **FAIL at the lint** (C58), and then it runs no test. With only that line changed, in a clone that I pushed nowhere: **PASS**, 233 s.
- golangci-lint 2.15.0 with `--max-same-issues 0` on the whole of `normalnode`: nothing in my file. Beside C58 there are four dropped errors in older tests (`catchup_review_test.go:185`, `checkpoint_lease_test.go:959`, `checkpoint_test.go:783` and `:946`), which are not of this slice; a check of new lines only does not see them.
- `internal/normalnode` and `internal/daemoncli` whole: by the author, not repeated.

## Not checked

- A real `D3` that stops these rights in a daemon: nothing asks before 6i.
- Runs under rights: 6f-2. I only read how their grants are counted, and the author's test sees it if they are not.
- Who uses the frontier (`L1`, T9): no code reads it yet.
- A disk that lies about a sync, FreeBSD, and the lab.

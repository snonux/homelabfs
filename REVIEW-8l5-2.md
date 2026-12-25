# PASS with conditions: a stream that found no room is asked for again, a held release is forgotten: `8l5-asks-again` b01ac111 (against `8l5-low-nodes` 36b04de8)

> **What:** durability review of `CatchUp.roomAgain`, `CatchUp.looked` and `heldBy` (R1b and R3 of `REVIEW-8l5-1.md`), and of the rule "After a restart" that is written and not built.
> **When:** before the merge of b01ac111, and before anybody builds that rule. **Sections:** Verdict; Conditions; The empty copy, trims off; The forgotten release; The rule that is not built; Not checked; What ran.

## Verdict

**PASS with conditions** for the code. Nothing holds up the merge but S1. The empty copy and its checkpoint "nothing yet" let nobody trim,
release or acknowledge anything, with trims off and on; I found no way to make it count for more than it holds. R1b and R3 are cured.

**The rule that is not built is safe for the data, and I would not build it as written.** No trim and no acknowledgement can rest on more
through it than through a checkpoint that was owed. Its cost is elsewhere: for a node that only copies, "to its last frame" is every
checkpoint of its lifetime, sent again whole for each question, with trims off too, and on a low node these copies take the room that
L2 needs. Conditions D1 to D5 below, all due before it is built; the default until the operator decides is the one in the text: not built.

## Conditions

| | Condition | Due |
| --- | --- | --- |
| S1 | take `internal/normalnode/review_8l5_2_test.go` from `8l5-review-2-tests`: only it notices a copy that is opened without room | before the merge |
| S2 | text: the checkpoint "nothing yet" is one frame, and one more that opens the node's own stream if it never wrote (a node that only copies); and with trims on the empty copy is a target whose pass says "this lifetime has no checkpoint of it yet" until frames come | later, text only |
| D1 | the creator's part of the rule stands behind the key that turns trims on: with trims off nothing new goes over the wire | before the rule is built |
| D2 | say how often the tail is sent: the asker's checkpoint does not move for frames that are not owed, so each question (room again as well, which the creator cannot tell apart) sends the whole tail anew. Either the asker confirms what it took, or the creator answers once for a session and stream | before the rule is built |
| D3 | a low node: copies of checkpoints that nobody owes must not bring it down to where `n + 5` fails. Take them only above what is kept, or show with two low nodes that they still free each other | before the rule is built |
| D4 | the text names two open cases and the rule cures one: a copy *here* that was trimmed past the checkpoint is not sent again, since the creator starts behind this node's checkpoint. Say so under "Left open after it" | before the merge, text only |
| D5 | the tests listed under "What must be tested" | with the rule |

## The empty copy, trims off

It acts on every node with `all_origin_client_io`, so it came first. All by test unless marked (read).

1. **Without room nothing happens.** C at what it keeps, 250 rounds: no copy, no frame written, the status of the stream is empty. Without
   the question for room in `roomAgain` only this test fails (S1). A node on which no copy was ever refused never gets as far as the
   question: the list of full copies is empty (read).
2. **An empty copy counts as a copy and for nothing else.** It is in `Copies()`, takes one of 4096 streams, and is not refused.
   `CopyEvidence` refuses it for a trim ("this lifetime has no checkpoint of it yet"), `Holds` says "not yet" for frame 1, and
   `CopyExtent` says 0 without an error where it said "no copy of it is open" before. That is what its comment defines as open, whole and
   empty, and nothing in the product calls it (read).
3. **The checkpoint "nothing yet"** is a checkpoint of C's present lifetime with `Durable` 0 and no last frame. B, the creator, counts none
   of its frames as C's and owes all three as before. A hears it too: while C's copy grew, neither A nor B ever read more out of C's
   checkpoint than C had. A checkpoint of this kind is not new: `Need` wrote it before this branch for a sender that asks.
4. **Beside a real copy** it cannot be written: it is due only for a copy that ends at 0 and has no checkpoint of this lifetime, and
   `roomAgain` asks `Need` only for a stream without any state. Asking `Need` for every stream instead changes nothing (wrong variant M4).
5. **An older lifetime, a restart between the open and the checkpoint.** B opens the empty copy and is restarted before or after the
   checkpoint, with and without a crash: four runs. The next lifetime finds the copy, never confirms more than it has, takes the frames
   and confirms them; a trim may then take the copy.
6. **Room that comes and goes** each round, 300 rounds, before the first frame: C writes 5 frames in all (its own stream's first, the
   one "nothing yet", and those that confirm B's frames), has the stream, and then neither node writes any more.
7. **Many streams at once.** Forty journals of B with room again in one round, on a disk with just the room asked for: forty copies, forty
   checkpoints "nothing yet", 41 frames. Each stream asks for the room of a slot by itself and none counts the others; what they write is
   2 KiB each in C's own stream, under the rule for own checkpoints, so the disk stayed where it was. Real streams come one for each
   start of a peer, so this many needs forty restarts beside a node that stays low. Directories are not counted here.
8. **A creator of the old build.** Nothing on the creator's side changed between 36b04de8 and b01ac111 (read: the diff touches the asking
   side only), and the question is the one every copy asks. So B in each test above is that creator. Two builds beside each other did not run.
9. **Time and locks.** No new lock. `Need` runs under the receiver's lock like an ingest, from the round's own goroutine. Each new test
   here and of the author ran 200 times with the race detector, eight at once on four processors: see "What ran".

**Trims on** (read): the empty copy is a target; its pass ends with "this lifetime has no checkpoint of it yet" until frames come (S2).

## The forgotten release

- A round over all streams forgets the release of a stream that is no target and keeps those of the three that are; the begin of trims
  forgets nothing. The author's tests notice a round that forgets nothing; a round that forgets everything, or the begin of trims that
  forgets, is noticed by `TestReview2ATargetKeepsItsRelease` and by `TestReleasesAreNotedByThePasses`.
- A round that ends early, because the lease or the context ended, does not get to `looked` (read). A stream leaves the targets for good
  within a lifetime: a copy that does not reopen fails until the next open (read). I found no target that goes and comes back; if one
  did, its release would be found again by its pass and counted from then, and unheld for that one pass.
- `heldBy` takes the lock a second time after `holdBut`, so name and count can be of two moments. It is a text for the operator only.
  That it leaves out the asking stream is noticed by no test (M5); that stream cannot be in the list when it asks (read).

## The rule that is not built

*"A creator that is asked sends its stream to its last frame, also where only receiver checkpoints stand behind the last frame that it owes."*

**Is it safe?** For the data, yes.

- *Trims.* What a trim takes from a copy of Y's stream is a checkpoint of Y's present lifetime, about the stream in question, that ends
  within this node's copy (`olderInCopy`; the three filters are each held by a test since the first review). Whether Y owed that frame
  changes nothing in what it says. It is as true as the newest one, by the rule that a lifetime's durable copy only grows.
- *Acknowledgements and releases.* None rests on a copy of a checkpoint. What Y is owed and what it owes is derived from checkpoints
  about Y's stream, and those do not move: the taker writes none for such frames. That half is built: an appended frame makes a
  checkpoint due only if it is no checkpoint (`receiver/ingest.go`, and `TestReview2ShowsWhatACreatorDoesNotOwe`).
- *Nothing answers to and fro,* for that reason, and because a question is asked once in a lifetime for a stream.

**What it could break.**

1. *The obligations.* Today the sender sends only inside an obligation, and an asker that has every owed frame has none. So the rule
   needs a send outside any obligation: the lag vector, "converged" and the resume point (`sess.sent` then lies beyond the owed tail)
   were built on the opposite. The next owed frame must follow without a gap or a second send.
2. *How much.* A node that only copies owes nothing behind the frame that opens its stream: in the test C wrote 14 frames and A and B
   have its stream to 1. For such a node, which is the one the rule is for, the tail is every checkpoint of its lifetime. They must be
   sent whole, since a copy takes no gaps.
3. *How often.* The asker's checkpoint of Y's stream stays at the last owed frame, and the creator starts behind it. So every question
   sends the whole tail again, and the creator cannot tell the new question from "room again" (D2).
4. *A low node.* With trims on these frames are copies of checkpoints and go down to 10 files above the slot. A node that asked for one
   checkpoint takes hundreds, down to where the text says that two low nodes no longer free each other (n above 4). The rule that is
   meant to end a wait can make the one of L2 (D3).
5. *A state that does not last.* "A copy that ends beyond its checkpoint by frames nobody owes" is new as a lasting state. The next
   lifetime of the asker confirms the whole copy once after it read it (built so today), so the state ends with a restart, and the
   creator then sees a checkpoint beyond its owed tail. That must be shown to be harmless.
6. *With trims off* it changes what goes over the wire and what fills the disk, for a gain that only trims have (D1).

**What it does not cure:** a copy here that was trimmed past the checkpoint (D4), and a checkpoint that the replica trimmed away (named).

**What must be tested** (D5): the lag vector and "converged" are the same before and after an answer; the next owed frame follows the
tail once; a second question, and one for room, send what the decision of D2 says; a peer of before as asker and as creator; two low
nodes of which one asks still free each other (D3); the asker restarts after the tail and its new checkpoint harms nothing at the
creator; the creator sends only frames that are synced; a crash of the creator after the tail (its frames at the asker are of a
lifetime that ended, and `olderInCopy` must leave them out: held by a test today); trims off and D1: not one frame more on the wire.

**A smaller rule.** The asker needs one frame for each stream that lags, and the creator knows which: it has the asker's checkpoint of
that stream, as every replica has, and so the newest of its own that ends at or below it. Sent alone as PROGRESS it would go where the
trims read, with no copy, no room and no change to what the sender sends. But a taker of today refuses a PROGRESS that goes back, so
that is a change on the wire, which the text names as the other way ("the checkpoint sent alone"). Without a change on the wire I
found nothing smaller than the rule as written. Narrowed by D1 to D3 it does what is needed. My choice, if the wire may change with
the next version: the checkpoint alone.

## Not checked

- A copy that is about to be replaced by a re-sync, and a copy whose base is not 0, beside the checkpoint "nothing yet".
- Two builds beside each other; a real disk, real sizes, what a directory costs on ZFS.
- A stream that really stops being a target within a lifetime.
- The author's runs. The full race suite, by the rule. No lab.

## What ran

Linux, Go tests, no lab, host `vm`. No product code is changed; seven wrong variants of the new code were tried and put back.
Tests: branch `8l5-review-2-tests` (1cd39db0, from b01ac111), `internal/normalnode/review_8l5_2_test.go`, six tests.

- **200 times with the race detector**, eight processes at once on four processors (load about 30): my six tests and the author's four in
  `asks_again_test.go`. 2000 runs, no race, no failure.
- **Quick set** with golangci-lint 2.15.0 (`python3 tools/quickset.py origin/main`): the first run failed at lint on a line of my own
  test (SA4000) and ran no tests; cured, second run PASS, 168 s, of 1cd39db0 against ba69f72f.
- **Wrong variants:** a copy opened without room (only my test notices); a round that forgets every release, or none; the begin of trims
  that forgets; no copy opened: each noticed. `Need` asked for every stream, and a refusal that may name the asking stream: noticed by
  no test, and both without effect (read).

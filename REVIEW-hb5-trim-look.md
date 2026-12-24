# PASS with conditions: the write floor with trims, `hb5-floor-trim` 5645d25c (task 8l5)

> **What:** a second, independent review of the write floor of a full disk together with trims of the journal, after the cures of T1 to T3
> (first review: `REVIEW-hb5-floor.md`, branch `hb5-review-floor`, 551980e8). **When:** before the merge, and again before the first trim.
> **Sections:** Verdict; Conditions; Findings; The five attacks; Not checked; What ran.

## Verdict

**PASS with conditions.** Nothing holds up the merge. With trims off everywhere nothing of this branch acts. I found no way to a trim of
something that nobody else has: the checkpoint that stands in for the newest one bounds the trim, and the table gives only what a lifetime said.
The conditions are about trims that are on: two low nodes wait for each other for ever, and the question before a release is no reservation.

## Conditions

| | Condition | Due |
| --- | --- | --- |
| L1 | text: "a low node trims for itself first, which needs nothing that it lacks" holds for **one** low node. Say that two nodes below the room of a copied checkpoint wait for each other, their copies included, and that only more disk on one of them helps | with the merge, text only |
| L2 | L1 itself: decide whether two low nodes may end all trims for good, or cure it (below) | before the first trim |
| L3 | several releases that wait at once share the room of one intent and one anchor: count the ones that wait, or write one at a time below what is kept | before the first trim |
| L4 | take `TestLookEveryNumberOfCheckpointsBeforeARelease` and `TestLookTheLimitsInNumbers` from `hb5-review-trim-look-tests`: two of the changed tests no longer notice what they were written for | with the merge |

## Findings

**L1/L2. Two low nodes wait for each other for ever (test).** Every trim of B waits until every other node has taken B's release and
confirmed it: its own stream, an earlier one, and a copy too. The release stands behind B's own checkpoints, so C needs the room of a
copied checkpoint (6 small files above the slot) to get to it. With B and C both below that:

| free at B and at C | B's stream | C's stream | B's copy of C's stream |
| --- | --- | --- | --- |
| what is kept; slot + 6 files | trimmed | trimmed | |
| slot + 5, + 4, + 3 files | release written, waits for C | release written, waits for B | release written, waits |
| slot + 2 files | no release | no release | no release |

Room at C alone ends B's trims (stream and copy), if B could write its release; C's still wait for B. With room on both all ends, and no
stream closes. So nothing is lost, but nothing frees itself either: B's release waits for C's copy of it and C's for B's. A node gets
there by the copied checkpoints themselves, which take it down to slot + 5 files, or by anything else on the disk.
`TestLookShowsTwoLowNodesWaitForEachOther`. One low node at its lowest limit (slot + 3 files), lacking frames of A and C, trims all three
kinds: `TestLookOneLowNodeAtItsLowestLimit`. *Cure, one of:* a release is sent in front of the checkpoints that only stand before it; or a
node that waits for a release of its own takes the release of another node down to the slot, since each then frees the other. Both need a look
at what the open slot keeps.

**L3. The question before a release is no reservation (test).** `ownRelease` asks for three files and writes one; the intent and the anchor
come passes later, when the others have confirmed, and ask nobody. In between the next stream asks the same question. With 5 small files above
the slot B wrote three releases in one round (own, earlier, copy); 9 files are due. By the sizes of `write_floor.go` the open slot loses
2(k-1) files with k releases waiting, and k is the number of streams that have a trim due: from what is kept 13 releases pass, and by those sizes
their intents and anchors are more than the slot.
In the test nothing is lost, since the unlinks of one trim come before the intent of the next and tmpfs gives the room back at once; real
files are also far smaller than 130 KiB. `TestLookShowsSeveralReleasesTakeTheRoomOfOne`. *Cure:* ask for `ownRelease` plus two files for each
release of this node that still waits, or begin no second one below what is kept.

**L4. Two of the changed tests lost what they were written for (mutations).**

| Changed test | Wrong code that it must notice | Notices |
| --- | --- | --- |
| `TestReviewCopiesStayUpWithTrimsOff` (turned round) | a checkpoint counts without trims | yes |
| `TestReviewALowNodeFreesItself` (the fed step is gone) | no stand-in; the newest one given beyond the copy | yes, both |
| `TestReviewReleaseRoomLockOrder` (low until one is refused) | the release of a copy takes the receiver a second time | yes, it hangs and fails |
| `TestReviewManyCopiedCheckpointsBeforeARelease` | the receiver asks for a copied checkpoint as for a release, which is T3 again | **no**: with 10 and 60 in front it passes; 12 in front shows it |
| `TestReviewAReleaseAsksForRoom` (its limit is now the constant) | a release asks for one file | **no**; only the author's `TestTrimFramesLeaveRoomForWhatFollows` does |

My two tests of L4 close both. The change of the lock order test is sound: the disk is low until the first refusal, then it comes and goes as before.

**No condition.**

- *With trims off a copied release still goes below what is kept* (test): one small frame for each stream that another node trims; checkpoints,
  frames behind it and own checkpoints wait. With trims off everywhere nobody writes a release. In a mix it is room that this node never gets back.
- `roomFor` asks `Own.Reserve()` for each refused checkpoint, under the receiver's lock, also with trims off (read). The text calls it slow.
- A node restarted while low has no older checkpoints and waits (test); the text says so.

## The five attacks

1. **Trims off: does anything act?** No, but the copied release above. `startTrims` alone turns on the older checkpoints and `reached`; a
   checkpoint counts only with the reserve on; nothing is awaited (read). 40 streams with trims off and a disk that says yes only to what a trim
   waits for: 0 copied checkpoints, 0 own frames, 0 questions as awaited, 20 releases (the streams that begin with one).
   `TestLookNothingActsWithTrimsOff`.
2. **The order of the four limits.** One node: no. Each file leaves the room of all that follows it, so a copy never takes the room of the
   node's own release, and trim files alone never go below the slot: L3 is the exception. The numbers are 3, 4, 5 and 6 files of 130 KiB above
   a slot (`TestLookTheLimitsInNumbers`, to the byte). Two kinds of file do wait for each other across two nodes: L1.
3. **`replaced` and `reached`.** Held.
   - The stand-in decides alone how far a copy goes, whatever A's newest one covers: one that ends below the sealed instance, one below its
     end, another frame at the end or beyond it, a frame that B does not have: nothing is trimmed (blocked as behind, CONFLICT or UNKNOWN). With
     one at the instance's end and B's frame there the copy goes exactly that far. `TestLookATrimRestsOnTheCheckpointThatStandsIn`.
   - 200 random runs with two lifetimes of one node (a restart), a third node, two streams, reports that go back or stand still, a copy
     whose end goes up and down, `reached` and `keep` at any time: `within` gave only a frame that this lifetime reported for this stream,
     at or below the end, and the newest one whenever that fits; never more than three older ones; none without trims.
     `TestLookProgressTableNeverGivesWhatWasNotSaid`. It fails with either bound of `within` taken out.
   - A restart of the low node: the table is new, the copy waits, with room it ends. `TestLookALowNodeAfterItsRestart`.
   - A new authority (read): `forgetOthers` drops the older ones with the lifetime; a stream of another epoch is refused by `checkReplicas`
     before any checkpoint is looked at. `reached` only ever forgets.
   - What an older checkpoint rests on is what the newest one rests on: that a lifetime's durable copy only grows. `take` and
     `monotoneBest` refuse one that goes back. I did not attack that rule itself.
4. **Two low nodes:** L1.
5. **The changed tests:** L4.

## Not checked

- Real ZFS, a real small disk, real sizes. An unlink gives no room back while a snapshot holds the blocks, and the lab is snapshotted every
  10 minutes: then a node that ended a trim at the slot stays there. Nothing here measures that.
- A restart of the *other* replica (A) in the three-node world; only the table saw a second lifetime.
- A new authority and a changed replica set as a run; read only.
- Three low nodes; a low node A (the sequencer).
- L3 with files that really take room, and with more than three streams.
- The author's runs, except as the quick set contains them. The full race suite, by the rule. No lab.

## What ran

Linux, Go tests, no lab, host `vm`. Tests: branch `hb5-review-trim-look-tests` (2e1ec8bc, from 5645d25c):
`internal/normalnode/review_trim_look_test.go`, `internal/replication/receiver/review_trim_look_test.go`. Eight wrong variants of the
product code, each put back; no product code is changed. My tests of the trims once with the race detector: PASS.
Quick set (`python3 tools/quickset.py origin/main`): the first run, of 9f97888d, FAILED at the lint step on one line of my own test and ran
no test; with that line changed the second run, of 2e1ec8bc, is PASS, 169 s. Its notes: `TestReviewShowsAReleaseIsWrittenWithoutRoom` was
renamed (the merge has to say why); `internal/retention` changed without a test of that package.

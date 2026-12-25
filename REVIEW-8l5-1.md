# PASS with conditions: releases that hold their room, two low nodes, a restart while low: `8l5-low-nodes` c243bab3 (against 9f30847e)

> **What:** durability review of the cures of L2 and L3 of `REVIEW-hb5-trim-look.md` and of the checkpoints that are known in memory only.
> **When:** before the merge, and again before the first trim. **Sections:** Verdict; Conditions; Findings; The attacks; Text against code; Not checked; What ran.

## Verdict

**PASS with conditions.** Nothing holds up the merge. With trims off nothing changes: every answer about the disk is that of 9f30847e to the
byte, the disk is asked as often, and the one new step is a look under a leaf lock of 18 ns. With trims on I found no trim of something that
another node still needs, no disk below its slot with every file counted, and no room given back twice. L2 and L3 are cured for the lifetime
of the nodes. They are **not** cured across a restart of one of two low nodes (R1), and the cause is older than this branch and acts today.

## Conditions

| | Condition | Due |
| --- | --- | --- |
| R1a | text, "What stays open": after a restart the releases of a low node stand in a new journal, another low node refuses its first frames and is not sent them again; that trim waits without an end | before the merge, text only |
| R1b | a node asks a creator again for a stream of which it never took a frame, once it has room. A task of its own: it is of the write floor on `main` and acts with trims off | before the first trim |
| R2 | text: "until a pass has looked at each stream" is not what the code does; say what it rests on (a new journal for each lifetime), or count a round only if no pass ended as blocked | later; before a journal may go on over a restart |
| R3 | a release that is held and that no pass will end: forget it when its stream is no target any more, and say which stream holds the room | before the first trim |
| R4 | take `internal/normalnode/review_8l5_test.go` from `8l5-review-1-tests`: its disks count intents and anchors, the author's count frames only | before the merge |

## Findings

**R1. A restart between two low nodes: the trim of the restarted node waits without an end (test).** B and C are low, each with a release
that waits. B is restarted, so its journal is new, and the release for its stream of before is written anew into it. C refuses the first
frames of that journal, rightly, for they are ordinary frames. Then C frees itself (133 small files above its slot) and still has
**0 of 6** frames of B's new journal, 300 rounds later. B, below its floor and with a release that waits, writes nothing that would bring
them. The operator reads "release frame not discharged, 1 not discharged", not why. One further frame of B ends it.
`TestReviewShowsARestartBetweenTwoLowNodes`; in `TestReviewLowNodesInEveryOrder` B ends in none of 12 runs with a restart.

*The cause is of the write floor, not of 8l5, and acts with trims off (test).* A node asks a creator to start a stream again by sending its
checkpoint of that stream twice (`catchup_transport.go`, `ask`). Of a stream that it never took a frame of it has no checkpoint. So a node
that was at what it keeps when another node began a journal, as every start of a daemon does, lacks that journal with room, until the creator
owes a further frame or the session is new: 500 rounds here. `TestReviewShowsANewStreamThatFoundNoRoomIsNotAskedForAgain`. Nothing is lost
by it, and the lag shows in the delivery state.

**R2. The first round counts as a look though no pass got to its stream (test).** After a start the others have not yet told this lifetime
how far they are, so each pass of the first round ends as blocked ("UNKNOWN: no durable receiver checkpoint"), before it reads the releases
in its stream. `trimAll` then says that it looked. Where the journal goes on over the restart, B held nothing for the release that waited and
began a second one with the room of three files: two releases, six files due, L3 again. The daemon makes a new journal for each lifetime
(`serveRoles`), and releases are found in the present one only, so there no release of before waits and the rule guards nothing.
`TestReviewShowsAFailedFirstRoundCountsAsALook`.

**R3. Room that is counted and not given back (test).** A release is forgotten only by a pass on its stream that ends with unlinks. If that
stream is no target any more, or its trim has nothing left to choose, the two files stay held, as the text says. What follows is not said:
below what is kept this node begins no release of **any** stream until it is restarted, and each pass says "another release of this node
waits" without naming it. `TestReviewShowsAHeldReleaseThatNoPassEnds`. A pass that ends as blocked for a while (a replica restarts) turns
a waiting release into a held one too, so the node helps nobody meanwhile; that ends with the next pass that finds it waiting (read, and seen after an install).

**R4. The author's counting disks leave out the two files that L3 is about.** `countedDisk` counts frames. With intents and anchors counted
as well the result is the same: no disk below its slot in 36 runs.

**No condition.**

- `olderInCopy` reads the whole copy of the replica's stream in every pass as long as it finds nothing (read). Trims on only.
- `with(c.hold())` takes `trimMu` also on a node without a floor (`room == nil`), where 9f30847e took no lock.
- B's receiver took a frame for A's stream whose creator is another lifetime of A, when handed to it directly. Not of this branch; the
  session layer was not asked here.

## The attacks

1. **Trims off: nothing changes (test, read).** On three nodes under traffic: nothing held, `trimsOn` false, no older checkpoints, no trims.
   For 320 values of free space around every limit and five sizes, each question that such a node can ask (an ordinary copy, a copied
   release, its own checkpoint, a new write, sending again) has the answer of 9f30847e, written out in the test, and asks the disk once.
   *Locks:* `trimMu` is new under the receiver's lock. Nothing that holds it calls the receiver or a stream (read), and with trims off only
   the admin's look at the retention state takes it. *Time:* 18 ns for a look. A node that counts trims as on without a lease holder fails
   the test. `TestReviewTrimsOffNothingChanges`.
2. **Two and three low nodes in every order (test).** B and C, and A, B and C, where the copies of checkpoints brought them, six orders of
   the passes each, alone, with an install and its new sessions after the first round, and with a restart of B: 36 runs. Every frame, intent
   and anchor takes a file. No disk below its slot, no stream closed, no pass hung. Without a restart all end in every order; with one, R1.
3. **A release that gives room twice.** Not possible: what is held is one entry for a stream, and a new release of a stream takes the place of
   its own (read; the author's `TestReleasesAreNotedByThePasses`). **Never given back:** R3.
4. **An acknowledged write trimmed away too early.** The decision of a trim changed in one place, `olderInCopy`. I put two frames that A
   never wrote into B's copy of A's stream: a checkpoint about C's stream that ends beyond B's copy, and one of another lifetime of A that
   ends within it. B took neither; what it took was a frame of A's present lifetime in that copy, about that stream, within the copy, and the
   trim went no further. Without either filter the test fails. `TestReviewWhatARestartedNodeReadsFromACopy`. The rule that a lifetime's
   durable copy only grows carries this as it carries the newest checkpoint; I did not attack it.
5. **Below the hard floor through releases that each looked allowed.** Not found with every file counted (2). Three ways in which a release
   is not held remain, each for one release: R2; a release that was written in a pass that then ended with another error than "not
   discharged", until the next pass finds it (read); the anchor of a trim that a crash interrupted, in the next lifetime (read).
6. **A wait without an end or without a word.** R1 (no end, and the word does not say why), R3 (a word that names nothing). The waits that the
   text names end each pass at once with their reason (the author's tests; `TestLookShowsTwoLowNodesWaitForEachOther`).
7. **A restart while low that needs more disk than it has.** One low node: it trims its copy from what the copy holds (the author's test, and 4).
   Between two low nodes: R1.
8. **Ten wrong variants of the code**, each put back: nothing held; nobody helped; a release forgotten by any pass; several releases below
   what is kept; the three filters of `olderInCopy` taken out one by one; trims on without a lease holder; one file less while helping; no
   "unknown". Each is noticed, three of them (beyond the copy, another lifetime, trims on without a lease holder) only by my tests.

## Text against code

Right: 10 files for a copied checkpoint (6 and 4); 1, 2 and 3 files above the slot and what is held while a release waits for the others;
two files for each release that waits; one release at a time below what is kept; `n + 5`; the reasons that `retention` shows; `olderInCopy`
and what stays open after a restart of one low node. Missing: R1a. Not what the code does: R2. Not said: what follows from R3.

## Not checked

- Real ZFS, real sizes, a real small disk; unlinks that give nothing back while a snapshot holds the blocks.
- A new session alone, without an install; a restart of A or C; two restarts.
- More than three streams with a trim due; a stream that really stops being a target (R3 is shown with a stream that no pass looks at).
- The author's runs of `normalnode` whole. The full race suite, by the rule. No lab.

## What ran

Linux, Go tests, no lab, host `vm`. Tests: branch `8l5-review-1-tests` (5a0faece, from c243bab3), `internal/normalnode/review_8l5_test.go`.
No product code is changed. Quick set with golangci-lint 2.15.0 (`python3 tools/quickset.py origin/main`): PASS, 198 s, of 5a0faece against
9f30847e. Its notes: `TestLookShowsSeveralReleasesTakeTheRoomOfOne` was renamed (turned round by the author); helpers changed in three test files.

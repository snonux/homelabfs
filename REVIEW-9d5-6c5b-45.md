# Review of 9d5 slice 6c5b, conditions 4 and 5: a lost copy gets its frames back

Branch `9d5-6c5b-45` at `afab7bf1` (the change: `536b2c68`), against `464669f0`. Tests: branch
`9d5-review-6c5b-45-tests`, `review_6c5b45_test.go` in `internal/replication/receiver` and
`internal/normalnode`. Report only. Drop this file at the merge.

**Verdict: PASS with conditions.** I found no way to lose an acknowledged write, to count one twice, or to
rest on a lost copy. What the change adds is a state that may never end, and that state stops the writes of a volume with
several nodes. A single server is not affected.

**Conditions**

1. **Before the merge:** F1 is cured (one failed read makes a whole copy lost for the lifetime; a few lines).
2. **Before the merge:** the texts say the truth about the way out (F2, cure a): there is none today.
3. **Before the key `all_origin_checkpoints` is used on data that matters, and before anything trims:** a
   way out of a loss that the origin cannot heal, and a status that names it (F2, cures b and c).
4. **Before `AdvanceResync` is wired:** F3.

"Tried" means a test of mine shows it; "read" means by reading only.

## Findings

### F1, medium: one failed read makes a whole copy lost until the restart (tried)

`lacks` takes *every* error of `src.Read` for "the frame is not there". If the disk fails that one read of the
confirmed frame, and all the others work, the copy opens as LOST with `Through` 5 and `Confirmed` 5. Every
frame is there, so the origin sends none of them as the *next* one, and only that calls `cameBack`. The copy stays
LOST until the daemon starts again. On A that stops the checkpoints and in the end the writes, as in F2.
Before this change the next checkpoint, a second later, ended it.
The refusal is right; that it lasts is not. `TestReview45OneFailedRead`.

*Cure, tried on a copy:* `flushTurn` reads each missing frame that is not above `through` again, and calls
`cameBack` if it is there (9 lines in `own.go`). My test then passes. So do the other tests of the receiver, except
the two of F4 and F5, and those tests of `normalnode` whose names have Copy, Retire, Release or R9d56c5b.

### F2, medium: a loss that the origin cannot heal stops the volume, and nothing ends it (tried)

`TestReview45LostForGoodStopsTheVolume`: A confirmed a frame of C and lost it, and C sends it no more. No slot needs
the frame: it is a receiver checkpoint of C. Only B writes, and B's copy is whole. View of 12 claims, 36 writes:

| | copy whole | frame lost |
|---|---|---|
| `464669f0` | 36 of 36 | 36 of 36 |
| `afab7bf1` | 36 of 36 | 12 writes, then UNAVAILABLE; the test ends there |

`Copy` refuses, so `inventory` fails for *all* streams, no checkpoint is published, and A's view fills up. This holds
for a copy of any journal, also of a dead lifetime of C. Nothing in the daemon frees it later, and a restart does not help: the earlier
journal says "lost" again (read).

*How to get there.* Two faults: A's disk loses synced bytes, and C cannot send the frame. No daemon trims today, so
the second is a replaced disk of C, or a journal of C that does not open. A third node may have the frame, but the bulk
connection takes frames from their creator only. With trims one fault is enough, since C releases on A's word.
A second way needs no dead origin: a plain kill within a *seal* while the copy is filled again. That copy stays closed; the
design says so, but the effect on the volume is the same (read; I did not run that one).

*The way out does not exist.* Design and wiring spec say "LOST until a resync". `Receiver.AdvanceResync` has
no caller outside tests; the daemon has at most the staging half, for the emergency path. No operator command ends the state.

*What a person sees.* With `all_origin_retirement` the status of A says `origin X: it lost frames that it had`: no
journal, no numbers, nothing to do. Without that key, and on every other node, the status says nothing
(`TestReview45StatusOfALostCopyWithoutTheKey`). Only the log at the start has both numbers.

To refuse here is the right side to err on. To refuse for good, without a sign and without a tool, is not.
*Cures:*
(a) In both documents: "no daemon resyncs yet; until then such a copy stays lost, and on A the volume stops
taking writes once its view is full".
(b) Journal, both numbers, "a cut frame waits" and "the creator must send frame N" in the status, with and without the key.
(c) A reviewed way out: the resync, frames from a third node (`Ingest` allows a forwarder already), or an operator command
that names the frames that are given up.

### F3, medium once a resync is wired: a refused resync has already closed the copies before it (tried)

`installCopies` goes stream by stream and looks at `held` only when it gets there. In
`TestReview45ResyncBesideAHeldFrame` the first copy is whole, the second one waits. The call fails with the
right error, but the first copy has got its anchor and its files are changed. Without a published root pointer it is gated: it takes no
frame ("resync install pending"). If the origin has released the waiting frame, no retry gets through, so the resync, the one
way out that the documents name, is shut for exactly that copy. The refusal in the middle is older than this change (a closed copy did the
same), but now it is a state that is meant to last.

*Cure:* first look at all copies, then change the first one (tried: my test passes). And decide what happens if the
base lies at or above the waiting frame: then it is covered, and the bytes can go to the evidence.

### F4, low: two confirmed frames of one number are noticed only by the order of the journals (tried)

`confirms` and `scanEarlierStream` keep the first word of the highest number (`>`), so another hash for the same number is
dropped. `TestReview45TwoHashesOfOneNumber`: launch 1 confirmed frame 3, launch 2 another frame 3, which is on the disk. If the
journal of launch 1 is read first the copy is LOST, otherwise it is good and nobody hears of it. The same if the second word
is in the present stream. From now on such a pair cannot arise, since another frame in that place is a conflict. A disk
from before this change can have it, but only if an origin sent two frames of one number.
*Cure:* keep each different ref of the highest number.

### F5, low: after a kill between move and append, another frame is taken (tried)

`TestReview45AnotherFrameAfterAKill`: 5 was confirmed, 4 is cut. The kill comes after the move. The next
launch has no cut end, so a frame 4 that does not begin with the cut bytes is appended, and with frame 5 the copy is
good. In place, the same bytes made it a conflict. It needs an origin that sends two frames of one number, like the known limit W5.
*Cure:* one sentence beside W5; the text says now that in a lost copy the bytes are compared.

### F6, low: the frame that ends the wait reads the whole copy three times (tried)

`releaseHeld` inspects, reads and opens the copy anew with the receiver's lock held: 3.0 opens of each file at 300 frames.
`FlushIn` holds the own stream while it waits for that lock, so A's appends wait as well (read). A trim does the same with
one read. Rare, and once for each loss. *Cure:* a line in the design.

## The eight questions

1. **`releaseHeld`.** Good. `TestReview45ReleaseFailsAtEachStep`: an error before the effect, an error after it, and a canceled
   context, at each of 29 steps, and the process goes on. The bytes were there exactly once, nobody could rest on the copy, and
   the next open in the same process finished it. After any such error the copy is closed until the next
   open, also after a full disk that changed nothing. An ordinary append has done that before. For kills: F5.
2. **The lasting state.** F1 and F2. If the origin still has the frames it always ends: 150 random lives with 458 losses, 272 of them with a
   waiting frame, ended good (`TestReview45LossesNeverHideAndAlwaysEnd`). The present own stream is not held up: only the one earlier
   journal with the higher word stays (read). Commits stop only through A's view (F2). No other node's start depends on it (read).
   A lost copy that is also full is not trimmed, so it gets no room; since the same frames were in it before, that needs
   smaller limits than then (read).
3. **`lacks` and `words`.** In those 150 lives no usable copy was without the highest frame ever confirmed. Overlooked: F4 only.
4. **`withoutFile`.** `TestReview45HeldFrameIsOutOfReach`: append, read, reopen, the list of instances, a resync past the receiver's
   check, and a second open in the process. None saw or changed the frame. A trim is refused before it begins. No
   repair command touches a copy on this branch (read).
5. **Resync or an origin that left.** Resync: F3. An origin that leaves and comes back while the frame waits: not a byte changes, and the
   way back works (`TestReview45OriginLeavesBesideAHeldFrame`).
6. **The known gap.** No lost write and no wrong majority found. The receiver confirms only what the copy has, `Holds` reads
   each frame, and no acknowledgement rests on a receiver checkpoint or on `CopyExtent` (read). A new way in: a cut frame that only a closure checkpoint
   covers, and a kill between move and append. Then the copy opens as good and one frame shorter
   (`TestReview45ClosureWordAfterAKill`), where it was closed before. The status names it still (read). With the ranged producer (key `all_origin_retirement`)
   a checkpoint over a copy that ends below the one before is refused. Without that key it is not, and the new manifest then covers less, so the word is forgotten (read).
   *Cure:* a sentence in the design now; asking `Covered` at every open closes the gap.
7. **The single server.** Nothing is different (read): it has no copy of a foreign stream, and the whole change is about those.
   For copies after kills alone: 720 kills and power cuts, most followed by a start that is cut too, 86 ends set aside. No copy was lost
   or closed, and no frame that was taken was gone (`TestReview45KillsAloneLoseNothing`).
8. **The changed tests.** Nothing is checked less that matters. The old ones wanted the copy closed and no byte changed; the new ones
   want LOST with exact numbers, `Holds` and `Refused`, and the same bytes (`lostAsItIs`). Gone is the text "this node confirmed it"
   for a cut frame, which no longer comes out. The change of `fillOwn` only takes the stream of the present launch.

## What I ran

My 13 tests: seven pass, six **fail on purpose** until their finding is cured (F1, F2 two, F3, F4, F5). Take each over
together with its cure; that of F5 only if the frames are to be compared after a kill as well. F2's first test also ran on `464669f0`, where it passes.
The cures of F1 and F3 were tried on a copy that is not pushed.

`tools/quickset.py afab7bf1` on the tests branch: both builds, both vets, lint and the fixed tests pass. RESULT is FAIL because of the
six red tests; nothing else failed, also in the whole package of the receiver.

Not done: the full suite, the lab, FreeBSD, a daemon as a process, the author's own runs except where my cures had
to be held against them. My kill model loses or keeps unsynced writes and cuts one at a prefix. It leaves out
writes with holes: those stay refused, which is older than this change.

# Second look: 31445d08

Reviewed: only `31445d08`. Tests: `review2_6c5b45_test.go`, on branch `9d5-review-6c5b-45-look-tests` (on top of it) and, for the
journal repair, on `9d5-review-6c5b-45-look-tests-main` (a trial merge with `origin/main` 8853cefe).

**Verdict for the merge: PASS with one condition,** G1 below: a change of one number.

**Verdict for the proposal as the base for building: PASS with conditions.** The order (the loss ends first, the repair comes after) and the rule
(no whole frame is ever set aside) are right. Way 1 can be built now. Way 2 waits for P1 and P2, the repair after a loss for P3, way 4 for P4 to P6.

## The cures

| | Result | |
|---|---|---|
| F1 one failed read | met | also beside a real loss of another copy: the whole one gets good, the lost one stays lost (`FailedReadBesideARealLoss`) |
| F2 texts and status | met, but G1 | the documents promise no resync any more; the status names journal, both numbers and what ends it |
| F3 resync | met | all copies are looked at first. Rest, older and rare: `InstallResync` can still refuse the second copy because its limits are full, after the first was changed (read) |
| F4 two hashes | met | |
| F5, F6, question 6 | met as sentences | |

**G1, condition for the merge: the status can fall silent just then (tried).** A reply over 16 KiB is not cut but refused: "replication lag exceeds
admin bound". The new list was not added to `TestCatchUpAdminReplyFits`. My largest reply has 15651 bytes without it and
**17029** with it; the bound is 16384. It needs many lagging streams with long errors at once, so it is rare, but a node with a broken disk
is where that happens. `TestReview2R45LargestReplyWithRefusedCopies` is red.
*Cure, tried:* `adminLagEntries` 18 instead of 20 gives 16061 bytes, and both tests pass. The spec's "at most 20 lag entries" changes with it.

## My three changed tests

| Test | As strong as before? |
|---|---|
| `LostForGoodStopsTheVolume` | **No, and rightly so.** It asked that all 36 writes pass; now it states the limit. The half without a loss still asks for all 36. The half with a loss wants at least 12 writes, UNAVAILABLE and nothing else, and the journal and frame in the status. It turns red when a way out is built |
| `AnotherFrameAfterAKill` | **No: it asks the opposite, and that is what I allowed** (cure of F5: a sentence). Kept: the right frame 4 does not count while another one is there. New: the cut bytes are among the evidence exactly once |
| `StatusOfALostCopyWithoutTheKey` | **Stronger.** Before: any status. Now the exact entry, then the text when the frames are back, then an empty list after the next start |

`ResyncBesideAHeldFrame` was changed as well: it accepted a resync that goes over the waiting frame, and now wants the refusal. That fits the proposal's text.

## The proposal

### Findings

**P1, high for way 2: the confirmed hash proves frame n only (tried).** Frames do not name the one before them. In
`ConfirmedHashProvesOneFrame` a third node sends another frame 4 and the right frame 5. The copy is good again, also after the next start, with a wrong
frame 4 in it. The proposal's proof for ways 1 and 2 is "the confirmed hash". For way 1 that is enough, since the origin has one frame per number. For way 2 it is
not, and not for the origin that gets k to n back.
*Must say:* each frame from a third node needs its own proof: its hash in some receiver checkpoint, or the same bytes from a second node. If neither is there, wait for the origin.

**P2, medium for way 2: one wrong or late answer closes the copy for good (tried).** `WrongAnswerClosesTheCopy`: another frame 4 from a third node is a
conflict. After it the origin's own right frame is refused too, also after a restart. Today that is right, since the frame came from its creator. With way 2 one bad node
would shut way 1. *Must say:* frames of a third node are collected aside and checked, up to n, before the first one goes to `Ingest`; a wrong one is reported and dropped, and is no conflict.

**P3, high for the first row of the table: the repair forgets the loss (tried).** The row says "the repair decides about k as always. No person decides about n". Steps:

1. The origin syncs frame 6, a COMMIT; A has it too. The write is acknowledged. A had confirmed only up to 5.
2. Both disks lose synced bytes at one power cut: the origin keeps half of 6, A keeps 1 to 4.
3. The repair refuses, since A has less than it confirmed. Way 1 brings 5 back, and A's loss ends.
4. New witnesses: A "has the journal up to frame 5". The plan is made, with no word about the loss (`RepairForgetsTheLoss`), and frame 6 is set aside.

The reason to refuse was that A's disk had lost its end. Getting 5 back does not change that. *Must say:* a node that once lost frames of this journal gives no clean witness for later
frames, also after the loss has ended. Its own streams still show it: a lower checkpoint after a higher one. The journal then stays torn, which stops trims but no writes, or a person decides as in way 4.

**P4, high for way 4: "nothing durable rests on them" does not mean that no acknowledged write is in them (read).** An acknowledgement needs O's synced COMMIT and A's *memory*. If O's disk and
A's both lost the frame, there may be no other trace. And way 4 starts from the fact that A once confirmed frame n, so the frames did exist, on two nodes. *Must say:* way 4 is always the
acceptance of a loss, never a repair, and the command says that acknowledged writes can be in t+1 to n.

**P5, medium for way 4: the repair would refuse for ever (tried in part).** In the third row the origin's cut frame k is at or below n. The confirmations of A and B
name it, and the repair counts each as a finding (`ConfirmationNamesTheCutFrame`). A's new record names it too, and "a loss record" is on the repair's list of names (read). Also a start of the origin
after A's record makes every witness out of date, so "the same plan goes on" does not hold (read). *Must say:* the repair knows the record and takes it as the settlement of exactly t+1 to n; after a kill the plan is
made again from the record, not continued.

**P6, medium: two losses at once.**

- *Way 2 wants a sender whose copy is "usable", and a lost copy is not.* A has 1 to 3, B has 1 to 5 and is lost itself since it confirmed 6. B may not send 4 and 5, but it
  has them whole, so way 4 is shut as well. *Must say:* a lost copy may send the whole frames that it has, each with the proof of P1.
- *The record is only in P's own stream.* If A and B both lost frames, each needs one, and the origin's bytes move only after both are durable.
- *The table leaves out cases:* a node has k but not all up to n; n < k and a third node has k whole (the repair says only "a finding"); A lost frames on both sides of k. One sentence closes them: first fetch
  every whole frame that any node has, then look at the table again.
- *Two different confirmed frames of one number (F4)* have no way at all: no copy can hold both. The text should say so.

**P7, low: the record must outlive the word that it settles.** The higher checkpoint stays in the earlier streams. If a trim removes the record first, the copy is lost again. It needs a pin. A record that is itself
lost is no harm: the copy is lost again, and that is the safe side.

### The questions

1. **A kill between the steps.** Ways 1 and 3: right. After each kill the copy is short and lost, or whole, and what was done is not needed again. In way 3 the cut
   bytes move before the anchor; a kill in between leaves a lost copy without the cut bytes to compare, the known limit of F5. The cut seal: right, if the frames beside it may be fetched anew. Way 4: P5 and P6.
2. **A wrong or late answer.** P1 and P2. A late "I have none" does no harm: only witnesses of stopped nodes decide in way 4. A frame that arrives after the record is refused by the text; it should also be reported,
   since it shows that the decision was wrong.
3. **Two losses at once.** P3, P4 and P6. In ways 1 to 3 the worst is waiting, if P1 is met.
4. **N5 of `hb5`.** The knot is untied for the volume: way 1 ends the loss and writes go on. For the torn journal see P3. A healed book that says LOST or "unknown" is no witness for "none";
   the text should name that beside "a node that does not answer".
5. **Can an operator do harm?** Not with ways 1 to 3, which take no order from a person. With way 4 yes: nothing shows a peer that ran after its witness, a disk that was set back or replaced
   under the same ID, or an old disk or snapshot that still has the frames. *Must say:* the command asks for old disks and snapshots first. A frame from there with the confirmed hash is as good as one from a node.

### The two open points

*May A rest on its own checkpoint that covers n?* For publishing the next checkpoint, yes, if the store was read whole just then and the covered frame n has the confirmed hash; that alone lets the
volume write again. For `Holds`, `CopyExtent` and the release of a slot, no: the frames would then be on A's disk only in the form of that checkpoint. It needs its own small review.

*The record of way 4:* journal, t, n, every confirmed hash, the digest of each witness, the starts of each node, and the operator's statement about acknowledged writes.

## What I ran

My six new tests: five pass, one is red until G1 is cured. Those about the proposal state how it is today; whoever builds the ways finds them red.
On `31445d08`: my 13 earlier tests in their changed form, `TestStatusOfCutCopies` and `TestCatchUpAdminReplyFits` pass. On the trial merge with `main`:
no text conflict, everything builds, and the `hb5` repair tests pass, N5 among them; G1 is red there too.
Not run: `quickset.py`, the full suite, lint, the lab, FreeBSD. Nothing of the proposal is built, so its steps were read, not killed.

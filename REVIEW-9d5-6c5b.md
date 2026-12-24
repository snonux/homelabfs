# Review of 9d5 slice 6c5b: what a node says about its copies

`dd92a619` against main `b128c867`. Tests: branch `9d5-review-6c5b-tests` (`92b90be4`), `internal/normalnode/r9d56c5b_test.go`. Report only. Drop this file at the merge.

**Verdict: PASS with conditions.** It may be merged: nobody but the status asks, and today's daemon cannot reach F1. But `CopyExtent` can give a number, even 0, although this node confirmed more.

**Conditions**

1. F1 is cured before a daemon installs a second authority in one lifetime, or before anything but the status calls `CopyExtent`, whichever comes first. The cure is small, so I would take it into this slice.
2. F2 is written into condition 6 before that slice starts.

## F1: a loss that the first round could not see is hidden from the later rounds

`noteLost` knows only what `Receiver.Lost()` lists when a round opens. Two losses are not in that list, and the receiver writes its lower checkpoint all the same. From then on the present own stream has a checkpoint, and `scanEarlier` ignores the higher one of the earlier stream.

**(a) Behind an own stream that does not open.** `TestR9d56c5bLossBehindACutOwnStream`:

1. Lifetime 1 confirms frame 3. Its own stream gets a cut end, and the copy loses frame 3.
2. Lifetime 2 opens. The earlier stream does not open, so the answer is "unknown", rightly. The receiver knows of no confirmation, finds no loss, and writes a checkpoint for 2.
3. The own tail is released, and the next install of an authority opens the copies again, as the design says.
4. `CopyExtent` answers **2** without an error. If the whole copy was lost, it answers **0**: "whole and empty".

The status uses the same list, so by reading it names nothing either. A read error of the earlier journal that is gone at the next install does the same as the cut end.

**(b) Behind a conflict.** `TestR9d56c5bLossBehindAConflict`: a copy in conflict that also lost frames has state conflict, not lost. The lower checkpoint is written. When the conflict is resolved and the copies are opened again in the same lifetime, the answer is 2.

In both cases the next lifetime says "lost" again. Both need a second round in one lifetime. Today's daemon never replaces an installed authority (`InstallAuthority`), so it has only one. 6e or a takeover changes that, and those are the callers that this function is for.

*Cure, tried on a copy:* once a round of this lifetime had `unknown`, `CopyExtent` stays unknown until the next start; and `noteLost` also takes each copy whose `Through` is below its `CheckpointThrough`, whatever its state. With it all my tests and the author's of this slice pass. It must be a mark for the lifetime and not one per copy, because a copy can be made after the round opened. `holds` need not change. The status should show the mark too; I did not try that. The finer way is the look-up over all own checkpoints that condition 5 describes.

## F2: condition 6 as grouped cures only half of the stated limit

The limit speaks of a frame that a fault of the disk "cut or took away". Slice 6 is described as one more refusal in `receiver/cut.go`, and its test is about a cut frame. That code runs only for a cut end. If the *whole file* of the last frame is gone, the copy just ends earlier, `reconcile` compares it with receiver checkpoints only, and the number is smaller without a sign, also after 6.

The text allows use of the number once 6 is built. *Cure:* 6 must also compare the end of the copy with what the manifest covers, and call a shorter copy lost. Its test needs a second case, with the file gone. By reading; nothing is built yet.

## The author's points

1. **Losses across rounds and restarts: right except for F1.** `TestR9d56c5bModel`: 12 random lives of 60 steps over one disk. Frames arrive, checkpoints are written, the last frames or the whole copy vanish, the next frame is cut, and the copies are opened again in the same or a new lifetime. A number was never below the highest checkpoint ever written, and every frame up to it was on the disk (266 numbers, 454 times unknown). The lower checkpoint alone does no harm: the map holds for the lifetime, and the next one takes the highest of all earlier ones. A trim keeps that one, since a lower one replaces nothing (`withoutSuperseded`, by reading).
2. **0 for an empty copy: right as defined, except for F1.** It also is the answer of a node whose disk was replaced, own journals included, as soon as the origin's first contact has made the copy. The comment covers this with "that it knows of". I would say it outright, since a caller will read 0 as "never had anything".
3. **A release beside an own stream that does not open: none found.** `TestR9d56c5bNoReleaseBesideAnyCutOwnStream`: the middle one of three own streams is cut and the copy has everything. Nothing goes in that round or in the next; after the tail is released both slots go. The producer's release asks the same `holds`, and its list of copies refuses too.

Asked beside arriving frames and checkpoints, the number only grows (`TestR9d56c5bBesideArrivals`, also with `-race`).

## The other questions

- **Is the limit said where a caller reads it?** Yes, in the comment of `CopyExtent`, with the consequence: no slot may count as never written because of this number. One more sentence is needed there: "has every frame of s" is not true for a copy that was trimmed or resynced. The number then is its end, and frames below its base are gone (by reading).
- **The grouping.** The order is right: 6 alone and next, 4 and 5 only together and last. Two corrections: 6 is more than `cut.go` (F2), and the look-up in 5, the highest frame ever confirmed, is needed by 3 already (F1). As part of the answer it can come alone; only the change of `Holds` and of the receiver's state must wait for 4.
- **With `sc5-quiet-receiver` (`013e9005`).** It merges without a conflict, and `CopyExtent` holds as well as without it. The loan decides only whether a checkpoint is written, not what counts as confirmed. On the merge my tests, the author's of this slice, those of the loan and the receiver package gave the same result: only the two F1 tests fail. A run of the model with instances of 8 frames, where the loan is needed at once, passes.

## What I ran

The two F1 tests **fail on `dd92a619` on purpose** and pass with the cure, so take them over together with it. The quick set on the test branch: both builds, vet, lint and the fixed tests pass; its only failures are those two. Not done: the full suite, the lab, FreeBSD, a daemon as a process, and the author's own runs, except where this slice's tests had to be held against the cure and the merge.

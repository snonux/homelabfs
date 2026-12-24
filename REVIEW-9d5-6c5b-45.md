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

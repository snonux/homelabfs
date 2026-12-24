# Review of r15 slice 4d-1 (ce2aa6c6): B's word, and what A does without it

Verdict: **PASS with conditions.** It may be merged: only tests can turn it on, and with runs off
nothing of it acts. C1 and C2 are due with 4d-2, before the word goes over a wire; C3 to C6 before
4d-4, when the daemon builds it. My six conditions to the text are worked in.
Report only; drop this file at the merge. Tests: branch `r15-review-4d1-tests` (5acd71f8). Eight are red on purpose
(its commit message says seven, which is a miscount). "Tried" means that a test shows it; "read" means code and text only.

## C1. The word of a B that lost its copies (tried). Due: 4d-2

This is the worst one. After `Memory.Lose` or `Seal`, `Partner.Known` still gives the full word. A
takes it and starts a run whose M is B. B refuses the grant after A has installed it, so slot 1 stays
open and **every write of the closure stops until a new authority**. That is exactly what
the word is there to prevent. No production code calls `Lose` or `Seal` today.

*Cure:* a Partner whose phase role is lost or sealed gives no word. It says so instead (say, an
`OrderKnown` with a mark for "lost"), and A then counts the word as taken back, as for `errLost`. B sends
it at once when it loses its copies, not only at the next READY.
Test: `TestReview4d1TheWordOfARoleThatRefusesEverything`.

## C2. An honest word is refused as INVALID (tried). Due: 4d-2

B has accepted the result of A's own write, and the session ends before A gets that. B's order has
the slot closed already, and its word names it as `Last`. A's Machine counts an ordinary slot only
from `Protect` on, and answers "B knows a slot that A did not give out". Any lost session at this
point leads there. If the carrier ends the session for the error, the two repeat it, and the slot
never closes.
*Cure:* accept the outstanding slot of A's as `Last`, if A has selected it and its certificate is
the same. It changes nothing in the row, since `Protect` empties it.
Test: `TestReview4d1TheWordBetweenResultAndProtect`.

## C3. One passing read error is for good (tried). Due: before 4d-4

Yes, it is as you feared. `NextPart` failed once, and all later reads would have worked. Runs are off, and **A's own
writes are refused `UNAVAILABLE` for the life of the authority**. No command makes a new one yet.
B had made nothing again, though the message says so.
*Cure:* in `NextPart` an error changes nothing: the row stays, the next call tries again,
and C3 of the text (A's stream runs out of room) is the end. Only a proof ends it at once: the frame
is gone below the trim, or another frame is in its place. `restart` can keep the new order as "not
read yet" in the same way. The text says "an error of the reader counts as a lost certificate"
and has to change too. Test: `TestReview4d1OnePassingReadError`.

## C4. A word just after 5 s costs A its own writes for good (tried). Due: before 4d-4

After `errTaken` the Machine ignores each word and forgets the row. That runs stay off is right. But
A's own writes need only that B follows the order, and B does. After the first write of another
node, node A cannot write any more under this authority. A slow B at a failover is enough. The text
does not say this price; it says that a late word works.
*Cure:* `errTaken` stops runs only. The row, the word and `NextPart` go on, and `refusesB` does not
look at it. Test: `TestReview4d1ALateWordAndAsOwnWrites`.

## C5. B's order made again (tried). Due: before 4d-4

By item 5 the process keeps B's order, so this needs a mistake there first. The healing is meant for
that mistake, and has two holes:

- **Nobody learns that copies are lost.** The Partner made again seals with 0 frames and no error,
  where the first one proves 9. `Recover` takes such a copy at the caller's word that the holder kept everything. If A is
  lost then, the end of A's journal is missing without a sign: slots that were acknowledged (this
  last step is read). *Cure:* one place in the process makes Partners, by authority hash, and a second one
  for the same hash starts as lost: `Seal` says `ErrLost`, and by C1 it gives no word.
- **In the middle of a run.** With a turn held and no slot open, `restart` makes parts, but a phase
  grant takes what is in RAM only. With 306 slots, or if the reading fails, the next grant goes to a B that
  refuses it, and the slot stays open. *Cure:* no parts while a run is held; if reading
  fails and nothing was granted, take the run back.

With the first cure a B made again never gets a slot, and the second hole is gone. The healing then
serves only a first word, and is mostly code to delete. The owner decided the healing, so this
is the owner's to change; I recommend it.
Tests: `TestReview4d1ABMadeAgainProvesThatItAcceptedNothing`, `TestReview4d1BMakesItsOrderAgainInARun`.

## C6. Who still gets no answer or no help (tried). Due: before 4d-4

- **The other volume's stream.** A run finds no room there, and the trim stops for B. `Due` looks
  only at a *write* that waits, so A sends nothing to a healthy B below 128 slots. If only renames
  come, each gets `BUSY` and nothing ends that. *Cure:* a run refused for room sets `Due` until the
  next answer of B. Test: `TestReview4d1TheOtherStreamIsFull`.
- **A staged write without room.** `Admits` said yes and the install then `ErrNoRoom`. After 50 s
  `AnswerOverdue` does nothing, `Due` is false and the row is never given up. It must not be
  answered, but it has to set `full`, so that B is asked and the trim can go on. If B is lost
  meanwhile, the grant still goes to it and stays open. Needs a race for room, so it is rare. Test:
  `TestReview4d1AStagedWriteGoesToALostB`.

## What held

- **Answered, and later in effect:** no. The write that got `BUSY` for room has no slot
  afterwards, and the same operation again is refused `STALE`, as `DenyWaiting` says (tried). The denial
  is only for what is neither staged nor granted (read).
- **A short, damaged or foreign read-back:** `back` starts at A's own last certificate and compares
  the whole reference with its hash, the slot with its authority, and the end with B's `Last`. I found no way through (read;
  the author's forged frames cover it).
- **A full stream with a silent B:** A's own stream is answered as decided. Note the
  price: B owes one slot, is away for 5 s while the stream is full for another reason, and A's own writes are
  off for good.
- **Roles that do not share an order:** `NewPartner` ties them, and `Share` works once. `Phases` and
  `Writes` are exported fields, though, so other code can swap one and keep the word. Make them methods.
- **The guard test:** the two new lines are both inside `NewPartner`, whose every call it finds,
  as it does each literal `OrderKnown{`. The list compares whole lines and files, so a second use shows. An
  `OrderKnown` filled field by field is not found, but `PartnerSays(` is (read).
- **With runs off:** each new path begins with a test for `m.runs == nil`. `Learn` changed only for
  an order of two roles, and `Abandon` runs only for a refused turn (read).

## Checks

Quick set of 5acd71f8 against ce2aa6c6: build, vet, lint and the fixed tests pass. RESULT is FAIL
because of my eight red tests, and for no other reason. No full suite, no lab.

# Review of the text of r15 slice 4d (6588ba54, Transactions part 6)

Verdict: **PASS with conditions.** The shape is right. C1 to C4 change the text and are due
**before the first code of 4d-1**; C5 is due with 4d-2, C6 before 4d-4. No code runs any of this
today. Report only; drop this file at the merge. Tests: branch `r15-review-4d-tests`.

"Tried" means that a test of mine asked the code of 4c; "read" means text and code only.

**The question about the exception: yes, it can stop all writes for good**, in the three ways of
C1 and C2. "For good" means until a person asks for a new authority: A and B are both healthy, and
the text names nothing that starts a transition then.

## C1. A successor's first run (item 3). Due: text, before 4d-1

- **5 s too late is for ever (read).** The run is taken back after 5 s, and the exception does not
  say that it is not. If a session comes up late and the word arrives at 6 s, B knows the rule and
  the COMMIT still never gets finished. *Cure:* with a decided COMMIT the first run is never taken
  back. A answers writes `UNAVAILABLE` meanwhile, and the run starts when the word comes.
- **A late word after the run was taken back (tried).** Inside the first 256 slots the text lets
  runs begin. The Machine refuses a First run after a write, but takes any other. New
  transactions would then run without the old sessions and floors in their chain, which part 5
  forbids. *Cure:* a first run that was taken back turns runs off for good for this authority.
- **An open transaction without a COMMIT stops the writes too (read).** `NewSuccessor` calls
  `Adopt` for each bound transaction, also for an ABORT, and that holds the view's reservation
  until its result is protected. If the run is taken back, the reservation stays, and by item 7
  each write gets `BUSY`. *Cure:* taking the run back also discards it. That is safe: without
  a decision the next `Recover` aborts it, and an ABORT has no effect.
- **"Reads show the last visible cut" is wrong for the exception (read).** A reader may have seen
  that COMMIT already. W7 item 9 and `ResumeTransactionService` therefore admit no reader until
  it is published again. Showing the old cut takes back what somebody read. *Cure:* reads are
  refused too.
- **Name the case as the code does:** a COMMIT decision without a protected RESULT. `Recover`
  knows that and does not know what a view shows. Every crash of A between the decision and the
  result of a rename gets there, so it is not rare.

Part 5 has to change with it. It says that a successor's first run cannot be taken back, that it
waits, and that no ordinary grant goes out before it has ended.

## C2. "Asks B for its word before it installs" cannot be done as written. Due: text, before 4d-1; code before 4d-5

- The word belongs to an authority and to roles that the install builds. Before the install there
  is no authority at B, no such roles, and the Authorizer refuses kind 47 (read). *Cure:* two
  things. Before the choice, a launch says "I build both roles with one order", a plain property
  that the choice of B reads. The word itself comes after the install, as in item 1.
- If no other node says so, there is nobody to choose. Then all writes stop, and that has to be
  said by name.
- **The key switched off again** is the easy way there: a crash in the middle of a rename, then a
  start with the key off. Nobody gives a word, and A itself has runs disabled. The text does not
  say what a node without the key does with an old chain that has phase slots. *Cure:* it refuses
  such a chain by name, and the key may go off only after a clean end.
- No part in item 8 has this work in the transition.

## C3. The end of a silent B (item 4). Due: the decision, before 4d-1

- **"Writes are refused for want of room, as today" is not what happens (tried).** They wait. Two
  writes and an fsync got no answer in 50 steps, and no holder is named, so `checkHolder` does
  not help either. So a B that is silent on a live session stops every write of the closure, without a
  word to anybody. That is against the owner's own rule in item 3, "no write waits for the word".
- *My recommendation:* keep "drops nothing" until the stream really needs that room. Before
  the first write would wait for it, A gives the row up, turns runs off for good for this
  authority, and goes on. That needs no copy aside. It costs what "no word" costs: A's own
  writes, whose M is B, are refused. The owner decided "drops nothing", so it is the owner's
  to change. If not, the text must say that writes hang, and `SlotWait` must name the reason.

## C4. No word within 256 slots (item 3). Due: text, before 4d-1

- A burst of 256 writes while B's session comes up turns renames off until the next authority,
  which may be months away. Nothing is wrong with B then.
- Item 4 already reads old certificates back from A's streams. *Cure:* use the same rule for both:
  no word is no answer. A late word works as long as the certificates can be read back, and the end
  is that of C3. That is one mechanism instead of two, and 256 bounds only RAM and one message. If 256
  stays an end, start to count at B's READY.
- "Writes go on" holds for O's writes only. Before the word, A's own writes are refused after the
  first slot whose M was A. The text implies it; it should say so in the first line.

## C5. Both sent again (item 2). Due: 4d-2, the rule in 4d-1

"If the session ends between the two, A sends both again; B skips what it knows." A cannot tell
whether the grant came through. If it did, B has the slot open, and `Learn` refuses the same
certificates (tried; red on purpose: `TestReview4dBothSentAgainAfterTheGrantCameThrough`). If a
refusal ends the session, the two repeat that for ever. *Cure:* `Learn` beside an open slot
takes a row that ends at or below the predecessor of that slot as known, and changes nothing. Or
B drops 48 beside an open slot without an error, and still takes the repeated grant. Also say that an
`OrderKnown` with an empty `Last` and the same `Order` can mean "a slot is open", as `Taken` does.

## C6. The cut (item 8). Due: text before 4d-1, the parts before 4d-4

4d-1 is the right first step, but it is not "library only, and needs nothing else":

- reading certificates back needs a reader of A's streams, since `Ledger` has only `Next` and
  `Install`. Give 4d-1 an interface and a test double; the real reader belongs to 4d-4;
- so does the trim that stops at the oldest certificate, and the memory by authority hash of
  item 5: both are `normalnode`, and no part lists them;
- the 5 s need a clock, which the Machine does not have. 4d-1 gives the operation "take the
  first run back"; `checkHolder` in 4d-4 calls it;
- the transition of C2 needs a part of its own before 4d-5.

If that is too much for one part, items 1 and 5 without reading back, with C1 and C5, are the
smallest useful piece.

## The author's four points

| Point | Answer |
|---|---|
| Bit 3 is knowledge, the word is a message | Right. Bits must be equal for a session, so a bit cannot be the word (read). |
| The exception | Right to have; reachable for good: C1, C2. |
| The price of "drops nothing" | Too high as it stands: C3. |
| 256 slots without a word, off for good | Safe, but harsher than needed: C4. |

## Not covered, and checks

Not looked at: the vectors of 47 and 48, `Gate` and `Reserver`, slice 5.
Reading back goes from the newest certificate to the oldest, and B wants the oldest first. Without
an index each part of 256 walks the whole row again.

Quick set of fb17e37d (tests branch) against 6588ba54: build, vet, lint and all fixed tests pass.
RESULT is FAIL because of the one red test, and for no other reason. No full suite, no lab.

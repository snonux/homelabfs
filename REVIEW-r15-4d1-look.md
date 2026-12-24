# Second review of r15 slice 4d-1 (c35c1d5e): the cures of C1 to C6

Verdict: **PASS with conditions.** It may be merged: only tests turn runs on, and with runs off
none of it acts. The six cures do what they say. I found no way to lose a decided COMMIT or an
answered write, and none to answer one in two ways. L1 and L2 are due with 4d-2, L3 and L4 with
4d-3, L5 before 4d-4.
Report only; drop this file at the merge. Tests: branch `r15-review-4d1-look-tests` (283eed97).
Four tests are red on purpose, one of them in two subtests (the commit message counts five).
"Tried" means that a test shows it; "read" means code and text only.

## Conditions

### L1. A grant of A's own that must go again finds a B that refuses it (tried). Due: 4d-2

A's ordinary slot is granted, its M is B, and B lacks certificates. B's phase role is lost before B
has the grant, so by item 2 the carrier sends 48 and the grant again. `lose` has forgotten the row
by then: `Unseen` is empty, B's ordinary role refuses ("the certificates do not lead to the
predecessor"), and the slot never ends. B's ordinary role is well and takes the same grant if it
lacks nothing. The trim is let go at the same moment, so the certificates may be gone too.
*Cure:* while a slot is open at B, `lose` keeps the row and the trim's stop, and forgets them when
the slot ends. Or the text says that such a slot is lost.
Test: `TestLook4d1AGrantThatMustGoAgainToALostB`.

### L2. The word that B is lost may overtake an acceptance (tried, held). Due: 4d-2

`Partners.New` calls `tell` inside `Lose` and `Seal`, while B's earlier acceptances still lie in
its outbox. A carrier that sends "at once" breaks "a word never overtakes an acceptance". I
tried every such order in a rename of A's, 24 acceptances, lost and sealed: A writes no frame after
the loss, the engine never says UNKNOWN after a grant, and it gives at most one outcome.
One thing to know: if the last RESULT_ACCEPT comes after the word, the engine answers COMMITTED
while `Stuck` already says `WAITING(order-lost)`, and the run still never ends.
*Due:* the carrier sends B's outbox before the word, and the service treats `Stuck` as
INDETERMINATE and never as an outcome.
Test: `TestLook4d1TheLostWordOvertakesAnAcceptance`.

### L3. A run of two origins is granted a slot for the lost B (tried). Due: 4d-3

`needsB` reads the run's first origin and what was granted so far. A run whose first work is of
another node and whose later work is A's own goes on after the loss, and its next grant goes to a
B that A knows to be lost. It then ends by name, with one slot open that need not exist. The
engine builds no such run today (a successor's first run is all A's); `Together` allows it.
*Cure:* refuse a run of more than one origin, or let the turn refuse a grant whose M is a lost B.
Test: `TestLook4d1ARunOfTwoOriginsAfterTheLoss`.

### L4. A run taken back, and the engine called before `Advance` (tried). Due: 4d-3. Older: 4a

Not of this slice. `Withdraw` takes back a run that has its turn and no grant. If the engine is
then pumped by another call than `Advance` (a new request is enough), it grants for a turn that it
no longer has: "run without its turn", the engine fails, and `Fail` poisons the Machine. Every
write of the closure stops. `normalnode` calls `Withdraw` without the engine today. `PartnerSays`
takes such a run back too, but all runs are off then, so no call but `Advance` comes that far
(read).
*Cure:* the engine drops refused turns at the start of each pump, not only in `Advance`.
Test: `TestLook4d1ARunTakenBackBeforeAdvance`.

### L5. An empty or short read without an error is a proof (tried). Due: before 4d-4

An error passes, whatever it is, and `ErrCertificateGone` ends it; that border holds. But a
reader that returns no error and nothing, or half a frame, is counted as "another frame in its
place": runs and A's own writes are off for the life of the authority after one such read.
*Cure:* bytes that do not decode pass like an error; only a whole frame that is another one is
a proof. Or the reader's contract says that it returns checked frames only, and the real reader
of 4d-4 is tested for it.
Test: `TestLook4d1WhatAPassingReadIs` (two of six subtests).

## The six attacks

1. **The end of a run with a grant.** Held: see L2. A first run with a decided COMMIT is taken
   back by no path: `refuse` has six callers, and each excludes it (read). A later `PartnerSays`
   never heals `errLost`, and no other reason overwrites it (read).
2. **`View.Unstage`.** The store knows no grants: it drops any pending candidate that is not
   selected, for the right claim and digest. The guard is the Machine, whose two callers both run
   before the grant is installed (read). Over the real view: a granted candidate stays whatever is
   overdue; a dropped one is never granted, and its operation is STALE from any node. In the
   store: 12 dropped candidates do not fill a view of 8 claims, the view restores, the restored
   one refuses the operation, a selected or published claim is not dropped (tried). Each dropped
   candidate costs one identity for good, like a declined slot. Note: `headView`, the view of all
   `pair` tests, answers `Unstage` with nil, so only the two tests over the base fixture prove it.
3. **Read error or proof.** L5. An error that never passes ends as the text says: nothing is
   given up, the trim stops, and when the stream is full A gives the row up (tried).
4. **The word about A's own slot.** Held. It is taken only after A's selection, with A's
   certificate, while B is the M; twice, and after Protect when only PUBLISHED is missing. Refused
   as INVALID: before the selection, and for a selected slot whose M is A. From another order it
   is the loss, the slot still ends, and A's own writes are off. The first word may come in the
   window (tried).
5. **Others refused beside A's open slot.** Not necessary for safety: the closure has one slot, so
   the others would only wait. It is necessary for an answer if B's order was made again, for then
   nothing closes the slot: B refuses it, nothing is overdue, and a DECLINE needs M as well (tried,
   the last read). A cannot tell that case from a lost phase role, as the word has one bit. It
   ends in each state of the slot if B has the grant, and the refused operations come again as the
   same ones (tried). The price in the harmless case: writes and barriers of others get
   UNAVAILABLE for a slot that ends in normal time, also while only PUBLISHED is missing. A word
   that says which role is lost, or a refusal only after 5 s, would spare that. Not a condition.
6. **The two changed tests.** Both still catch it. Without `if again` in `Partners.New`,
   `...ABMadeAgainProvesThatItAcceptedNothing` is red with its old message. With `giveUp` on any
   error in `NextPart`, `...OnePassingReadError` is red with its old message. The added `catchUp`
   is right: 519 slots are owed, and item 4 refuses A's own write until B has them. (Tried in a
   copy that I threw away; no product code changed.)

## Not checked

No lab, no full suite, no wire. Not: what `Recover` reads from a chain that ends stuck (slice 5),
the real reader and trim, the daemon, the Verifier (a double here), calls from more than one
goroutine. The author's tests ran only as part of the quick set.

## Checks

`python3 tools/quickset.py origin/main` once, on 283eed97 against 515308c8: build, vet (both also for
FreeBSD), lint, the documentation checks, the fixed tests and the packages `logicalview`, `memory`
and `origintxn` pass. RESULT is FAIL because of my four red tests in `sequencer`, and for no other
reason. It took 361 s, of which `origintxn` 212 s. No full suite, no lab. Host: `vm`.

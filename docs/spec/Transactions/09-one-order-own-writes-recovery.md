# Cross-volume transactions, part 9: the recovery over a write of A's own (r15 slice 4d-4g, part 3)

Status: text of 2026-12-25, decided under the owner's delegation. Nothing of it is built. It is part 3 of
[part 8](08-one-order-own-writes.md), whose words it uses, and it lifts part 8, item 5: today a successor over
a chosen own write of A is refused `UNSUPPORTED` by name (`origintxn.Recover`, "ordinary operation"). The rules
come first; each gets its test with its code, red first. Two conditions of the review of part 2 are rules here:
Q1 (item 3, whose part at B is built with part 2) and P3 (item 4).

A write of A's *own* has A as its origin O and B as its memory holder M. What the disks and B have of it:

- in A's journal: the grant, the fragment, the choice, the certificate and the result, each once A synced it;
- in B's RAM (the ordinary role): the fragment, the choice and the result of each slot whose choice B
  accepted, until B lets the slot go; then the choice alone (the receipt);
- on B's disk: B's copy of A's stream, as of every stream, which has the same frames once B copied them.

1. **What the recovery is given.** A's journal if A's disk can be read, and B's seal (part 8, item 4), as
   for a run. Nothing new is asked of an operator. B's copy of A's stream on B's disk is given too, as a
   journal copy of A that B vouches for up to its synced prefix; it is needed only for a slot that B
   released (item 4).
2. **How an own slot is decided.** By the choice, and by nothing else: no clock, no reply and no count of
   nodes. The rule is the one of every slot (the slot rule: A selects nothing that M has not accepted).
   - *No choice anywhere*, not in A's journal and not in B's seal: the grant has no effect, as today.
   - *A choice in A's journal that B's seal does not have,* with A's journal read whole: B did not accept
     it, so A selected nothing and nobody was answered. The choice still counts as written, for only O
     chooses and its durable choice is its word: COMMIT gives the write its effect, DECLINE gives none. The
     successor's baseline has it, and it is one of the frames that must be durable before the successor
     serves (`Recovered.Volatile`).
   - *A choice in B's seal:* it counts, whether A's journal can be read or not. If A's journal has another
     choice for the same grant the recovery is refused, `INVALID`, and nothing is taken as clean.
   - *A result:* it is O's word of what the write did. A result in A's journal whose choice B's seal lacks,
     while B's seal is given as whole, stays what it is today: the copy is not all that M held, the recovery
     waits and says so. With item 3 that cannot come from a release or a seal that crossed.
   - *A COMMIT without a result:* the effect is computed again from the fragment by the successor, as the
     origin would have, under the same operation identity, so that a client that asks again gets the one
     outcome and not a second write. A fragment that is nowhere while the choice is COMMIT is refused,
     `UNAVAILABLE`: the write may have been seen, and its bytes are gone.
   - A client that waited at the old A hears a doubt, never an answer that the recovery did not prove.
3. **A seal is one cut of B (Q1).** A seal that came while a release asked B's disk gave the slot's choice
   twice, and the role let the slot go behind the seal. Nothing was missing, but what B held after the seal
   was less than what the seal named. The rule, which part 2 has built with the right of the step that
   forgets (part 8, item 4; `TestAStoppedOrSealedBLetsNothingGo`, and the review's
   `TestLook4d4g2ASealInTheMiddleOfARelease`, which says so):
   - The disk is asked outside B's lock and without B's right. The role forgets under B's right and B's
     lock, and only if B is not sealed; the receipt is noted in the same step, not before. So a slot is in
     the role or in the receipts at each moment under the lock, never in both and never in neither.
   - A seal takes each slot from exactly one of the two, each frame once, and behind it B releases nothing,
     accepts nothing and answers no repeat. A second seal gives the same frames.
   - A repeat that comes between the disk's answer and the forgetting is answered by the role, which still
     holds the slot; behind the forgetting by the receipt. The answer is the same bytes.
   - What part 3 adds: the recovery takes a frame that it is given twice as one, if the bytes are equal,
     and refuses two different frames at one position, as for every journal.
4. **Who keeps B's copy of a released slot (P3).** A released slot is its choice in B's RAM and its
   fragment, choice and result in B's copy of A's stream on B's disk. That copy is the second disk of the
   write, so it must not go before something else has taken its place.
   - B does not trim its copy of A's stream below the oldest own slot of A that it released under an
     authority, while that authority is the installed one or its successor has not begun to serve.
   - It is free again when a checkpoint of A's closure that covers the slot is durable on B's own disk
     (B's receiver holds it; the same question that A's release asks of its copies), or when a successor
     serves whose baseline has the write. Then the recovery starts above the slot and does not read it.
   - B's launch that ends takes the receipts with it; its copy on disk stays. A new launch of B is a B
     that is lost for its roles (part 8, item 4), and its disk is then a journal copy of A like that of any
     other replica: it proves what it has, and its missing end is not a proof of anything.
   - The pin is counted against the room of B's copies and has a refusal by name when that room is full:
     B then releases nothing more (part 8, item 4), and its ordinary role fills. No write is dropped for room.
   - Until this is built, a release at B is behind `RoleConfig.runs` and `holds` together, which no daemon
     sets for B, and a recovery over a released slot is refused with the rest of item 5 of part 8.
5. **What stays refused.** A chain that has a write of another origin than A beside runs, if `Recover` does
   not read it today, stays as it is: this part reads own writes only. Two choices for one grant, a hole in
   A's journal below a frame that B's seal names, and a seal of a B that says that it lost what it held
   (`ErrLost`) with a result in A's journal are refused as today.
6. **Tests that the code brings** (none exists yet): a power cut of A, of B and of both at each sync and at
   each message of an own write, with the successor's view compared with what a client was answered; the
   same with a release at each step (item 4); a frame given twice (item 3); a trim of B's copy at the pin; two recoveries
   from the same evidence read the same history; a retried operation gets the first outcome.

Open, with the default taken: whether the successor answers a retried own write from the recovered result or
makes the client ask anew (default: from the result, by operation identity, as the ledger does for other
writes); and whether B's disk may stand for the receipts so that their bound of 4096 goes (default: no, the
bound stays, part 8, item 4).

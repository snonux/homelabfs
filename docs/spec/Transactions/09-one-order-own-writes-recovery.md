# Cross-volume transactions, part 9: the recovery over a write of A's own (r15 slice 4d-4g, part 3)

> **What:** how a successor recovers over a write of A's own (O is A, M is B): what decides a slot, what a
> seal of B is, who keeps B's copy, what stays refused. **When:** before changing `origintxn.Recover`, the
> successor's images or B's release and trim. **Sections:** 1 what is given; 2 how an own slot is decided;
> 3 a seal is one cut; 4 who keeps B's copy; 5 what stays refused; 6 tests; 7 the slices and what is built.

Status: text of 2026-12-25, decided under the owner's delegation. Built: slices 3a, 3b and 3c (item 7), off.
It is part 3 of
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
   - *No choice anywhere*, not in A's journal and not in B's seal: the grant has no effect, as today, but
     only if that is a proof: A's journal was read whole (no hole, and its end is vouched for as for every
     journal), or B's seal is whole (the launch of B that was installed with the authority gave it, and did
     not say that it lost what it held). Then a choice that anybody accepted would be in one of the two.
   - *Neither is whole* (X1 of the review of part 2c): A's disk cannot be read, or its journal has a hole or
     an end that nobody vouches for, and B is a new launch or says `ErrLost`. An own write that a client was
     answered for had its choice in A's journal and in B's RAM, and both are gone. "No choice anywhere" is
     then no proof of anything, and the grant is never taken as without effect. What B's copy of A's stream
     on B's disk has counts as a journal copy of A up to its synced prefix: a choice or a result in it
     decides its slot as in A's journal, and a certificate in it proves that the slot was selected. Above
     the end of that copy nothing is known, so the recovery is refused by name, `UNAVAILABLE`, "an own write
     of A may be decided above the copy that is left", with the slot from which on it does not know. There
     is no exception (X1b of the review of part 2d): nothing that is left proves that A granted nothing
     above the copy's end, for the only word of that was A's own, and A's disk is what cannot be read. A
     grant in the copy whose slot has no choice in it is such an unknown too. It waits for A's disk; no
     operator's word makes the slot empty. A B that released nothing and holds no slot helps as little: it
     is not B's word that is missing but the one that was in its RAM.
   - *A choice in A's journal that B's seal does not have,* with A's journal read whole: B did not accept
     it, so A selected nothing and nobody was answered. The choice still counts as written, for only O
     chooses and its durable choice is its word: COMMIT gives the write its effect, DECLINE gives none. The
     successor's baseline has it, and it is one of the frames that must be durable before the successor
     serves (`Recovered.Volatile`).
   - *A choice in B's seal:* it counts, whether A's journal can be read or not. If A's journal has another
     choice for the same grant the recovery is refused as a contradiction, `STALE`, and nothing is taken
     as clean (`TestTwoChoicesForOneOwnGrantAreRefused`).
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
   - That holds for any number of releases at once (X3 and F1 of the review of part 2b). A release that
     finds that the role let the slot go meanwhile did not release it, and so touches no receipt: the
     receipt is the one of the release that did. A step notes a receipt only for a slot that the role
     holds in that same step under B's lock, and takes back only a receipt that it noted itself.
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
     authority, while that authority is the installed one or its successor has not begun to serve. A
     slot begins at its grant and ends at its result.
   - It is free again when a checkpoint of A's closure that covers the slot is durable on B's own disk
     (B's receiver holds it; the same question that A's release asks of its copies), or when a successor
     serves whose baseline has the write. Then the recovery starts above the slot and does not read it.
     Both ends are read from B's own disk, from the current checkpoint of the closure there: it covers
     a slot if it covers the slot's result, so a slot that it cuts into stays whole; and the successor
     serves if that checkpoint has frames written under the installed authority, which is then the
     successor of the stream's one and began from the recovery of everything before it. A disk that
     cannot say what its checkpoint covers frees nothing: the trim's pass fails.
   - *Who brings a checkpoint to B's disk* (P4 of the review of slice 3c). Nobody does today. Only the
     sequencer writes a checkpoint of the closure, and on its own disk. Two frames of A's own stream,
     which B copies, speak of it: A's release (`SourceRelease`) names the checkpoint's digest and the
     last frame of A's stream that A let go under it, and A's receiver checkpoint (`NormalFrontier`)
     has a field for A's durable cut, which no catch-up fills. Neither carries the checkpoint's bytes.
     B believes neither for its pin: each is A's word about A's disk, and behind A's release A's
     journal no longer has the frames, so B's copy may then be the only journal that does (C copies
     A's stream too, and has them until its own trim, which no pin holds). From such a
     frame B may take one thing, which digest to fetch; the bytes of that digest on B's own disk are
     what B can prove. The transfer that brings them is the resync of a replica (Checkpoints E5,
     `receiver.AdvanceResync`). It needs `RoleConfig.runs` and a matching capacity policy for this
     authority on A and B. Only tests set them. `TestReplicaCheckpointAcrossBulk` shows
     the transfer with explicit bulk budgets (Transport). A writes a
     `BASELINE_REQUIRED` policy, B fetches the checkpoint onto its gated root, and the pin reads
     that installed cut (`TestTheResyncDriverPutsAsCheckpointOnBsDiskAndEndsThePin`). Until a
     daemon sets `runs`, on a B that is not A the pin under an authority still ends with that
     authority only: with a takeover, behind which the successor serves.
     `TestOnlyACheckpointOnBsOwnDiskEndsBsPin` shows both sides with a checkpoint that A's producer
     wrote: on A's disk alone it frees nothing at B; the same bytes on B's disk end the pin.
   - *What a full pin ends in, and what the operator sees.* B takes no further frame of A's stream, so
     A's delivery to B does not converge and A trims nothing that waits for B; C is not held up. B
     releases nothing, so its ordinary role fills with A's own writes; when it is full B refuses the
     next one behind A's grant, A's slot stays open, and every writer behind it waits. No answered
     write is lost and none is shown that was not answered. B's status and B's release say `PIN_FULL`
     with the bytes and the bound, and B's carrier names the room of its role. A's status names the
     wait for its partner (`Replication.PartnerWait`, `WAITING(owner-partner)`): which own slot is
     open, since when A's looks at the holder see it open, and which node B is. It speaks once the
     slot has stayed open between two looks for as long as the others wait behind a slot, it is one
     look old, and it is no `RestartWait`: a B with room ends it
     (`TestAtAFullPinTheRoleFillsAndEveryWriterBehindWaits`). The look itself (`checkHolder`) notes
     the open slot's age by default, with runs or without: one small value in RAM per look, which
     only `PartnerWait` reads, and that answers only with runs. W1 of part 6, item 8, says where it is shown. The operator makes a
     takeover. To raise the bound B must be started again, and another launch of B has no roles under
     this authority (part 8, item 5), so that needs a new authority too. Still open: that A asks for B's room before the
     grant (part 8, item 4), so that the slot does not open at all.
   - B's launch that ends takes the receipts with it; its copy on disk stays. A new launch of B is a B
     that is lost for its roles (part 8, item 4), and its disk is then a journal copy of A like that of any
     other replica: it proves what it has, and its missing end is not a proof of anything.
   - *How a new launch of B knows the pin* (X2 of the review of part 2c). It does not know which slots the
     launch before released: that was in RAM, and B writes no journal of its own for it. So it does not
     ask: a launch of B that was not installed with the authority as its partner, or that lost its roles,
     trims nothing of its copy of A's stream of that authority at all, from the first frame that the copy
     has, until one of the two ends above frees it (a checkpoint of A's closure that covers the copy's end
     and is durable on B's disk, or a successor that serves). That is more than the pin of the launch
     before, never less. The copy's end is the frame at which the copy ended when that launch first
     found that it does not know: what a launch before released is below it, so a checkpoint that
     covers that frame frees the copy for good, also if the copy has grown since. A first look that
     finds the copy empty notes nothing: a disk that is filled again, or a look before catch-up
     copied a frame, then pins what the copy has (N1,
     `TestALaunchThatFoundAsStreamEmptyStillPinsWhatItCopiesLater`).
     The pin asks for B's node and not for B's launch (P5 of the review of slice 3c): another launch
     of that node that takes the old authority again has the same disk, and is such a launch that
     does not know. It has no role under that authority, since the authority names the launch
     before; so its catch-up begins no round and it runs no trim today. The pin is there for the
     day that changes (`TestAnotherLaunchOfBKeepsTheWholeCopyOfAsStream`).
   - *The bound of the pin is a number* (X2b of the review of part 2d): `Limits.PartnerPin` of the node
     that is B under the authority (X2c of the review of part 2f): the `Limits` of that node's own
     configuration, as it started with them, and not A's, not C's and nothing in the authority's record,
     in bytes of B's copy of A's stream from the pin's first frame on. Unset it is 64 MiB,
     the room of the memory role in bytes. It bounds both pins, the one of a launch that released and the
     one of a new launch. When the pinned bytes reach it, B's receiver takes no further frame of A's stream
     under that authority: the frame is `Blocked`, as at a copy that is at its cap, nothing is written,
     trimmed or dropped, and A still owes the frame. The status says `PIN_FULL` with the authority, the
     pin's first frame, the pinned bytes and the limit. A then releases and trims nothing that waits for
     B's copy, which is seen at A as for every replica that is behind. Below the limit too the status of
     the node names the pin and why it holds (which authority, from which frame, and which of the two ends
     it waits for), so that a pin that never ends is seen.
     The bytes are counted by whole instances of the copy: the instance in which the pin's first frame
     lies counts whole, so the count is never less than what is pinned. A frame that does not fit below
     the limit is refused too, and the pin is then full for as long as that frame is the next one. A
     copy with a full pin does not ask A to send again; it asks when the pin has room.
   - The pin of a launch that does know (it released the slots itself) is in RAM with the receipts, and
     counts only while that launch lives; nothing durable is written for it. That costs room after a
     restart of B and no safety.
   - At a full pin B also releases nothing more (part 8, item 4), and its ordinary role fills. No write is
     dropped for room.
   - Until this is built, a release at B is behind `RoleConfig.runs` and `holds` together, which no daemon
     sets for B, and a recovery over a released slot is refused with the rest of item 5 of part 8.
5. **What stays refused.** A chain that has a write of another origin than A beside runs, if `Recover` does
   not read it today, stays as it is: this part reads own writes only. Two choices for one grant, a hole in
   A's journal below a frame that B's seal names, and a seal of a B that says that it lost what it held
   (`ErrLost`) with a result in A's journal are refused as today.
6. **Tests that the code brings** (none exists yet): a power cut of A, of B and of both at each sync and at
   each message of an own write, with the successor's view compared with what a client was answered; the
   same with a release at each step (item 4); a frame given twice (item 3); a trim of B's copy at the pin;
   two recoveries from the same evidence read the same history; a retried operation gets the first outcome.

7. **The slices.** Each is off by default and reviewed alone.
   - *3a, built:* `origintxn.Recover` reads a chosen own write of A when `RecoverInput.OwnWrites` is set,
     which no daemon does, and names each in `Recovered.OwnWrites` in the order of their slots, with the
     choice and the result if there is one. Every other chosen ordinary grant stays refused (item 5).
     Without A's journal and without B's seal the recovery is refused by X1's name (item 2); B's disk copy
     is not read yet, so that case is always refused.
     Test: `TestTheRecoveryReadsAnOwnWriteAtEachPowerCut` holds what is read against what A's client was
     answered at each sync and message.
   - *3b, built:* the successor's images take the own writes. `Recovered.Effects` gives the terminal
     COMMITTED transactions and the COMMITs of own writes in the one order of the closure: by authority
     and then by serial, a transaction where its result stands, for a run holds the closure until it
     ends. `fsservice.RecoverTransactions` applies each over the first baseline in that order; an own
     write by its grant's redo, at the next slot of its volume's image, under its operation, as A's
     planner projected it. So a COMMIT without a result needs nothing more than its grant. A redo that
     does not fit the history before it is refused, `STALE`, and nothing is built. A DECLINE has no effect
     and leaves no entry in the ledger, as a request that A denied before a grant leaves none.
     The image's receipt of the slot has the operation, and the successor's view enters every receipt
     into its ledger as done. So a retried own write is refused as a repeat and never done a second time,
     as for every write; "the first outcome" is that, and not the first reply's bytes, which no ledger
     keeps. An own write behind the claim of a transaction that is still open at the end of the recovery
     follows V1 of part 10, item 3: under the authority of the claim, or behind a COMMIT decision
     without a result, it is refused, `UNSUPPORTED`; under a later authority behind a transaction
     without a COMMIT decision it stands, as after a first run that was taken back. A run holds the
     closure, so no test world of one authority makes the refused history;
     `TestAnOwnWriteBehindAnOpenTransactionIsRefused` and
     `TestEffectsAreInTheOneOrderOfTheClosure` in `internal/origintxn` (Z1 of the review of 3b) build
     by hand what the recovery holds once it has read the evidence, and ask the refusal and the order.
     The refusal of slice 3a, `fsservice.OwnWritesRead`, is gone with it: with the switch a successor
     over own writes begins. Without the switch it is refused as before (part 8, item 5).
     Tests: `TestASuccessorShowsTheOwnWritesThatWereAnswered` (three own writes, a power cut at each
     sync and message, up to two answered behind a cut; the view against what was answered and against
     what the recovery read), `TestARetriedOwnWriteIsNotDoneASecondTimeByTheSuccessor`,
     `TestADeclinedOwnWriteHasNoEffectAtTheSuccessor`.
   - *3c, first step, built:* B's disk copy for the slots that B released. With the switch the node
     completes what B sealed of A's own work from B's own sealed disk, before it hands the evidence to
     the recovery (`run_recovery_partner_disk.go`): for each choice in B's seal whose fragment the seal
     does not have, the fragment that the choice names by its hash, and the results of that grant.
     Nothing else of the copy is taken, so the copy decides no slot by itself, and `origintxn.Recover`
     is unchanged. A fragment that B's disk lacks leaves the recovery waiting, as before.
     Default taken: this changes what the recovery reads, and not when a successor begins. The two
     cases in which B's disk has more than A's are refused by older rules, which stay: without A's
     disk nobody has A's ledger (the node waits, `Unledgered`), and a journal of A that is shorter than
     a copy of it contradicts that copy (`STALE`, slice 4d-4d). So today B's copy makes the refusal
     the true one, and no successor begins on it.
     X1's refusal now says, for each earlier authority, how long the longest copy of A's stream on
     another disk is and from which slot on nothing is known; it lifts nothing (item 2).
     Tests: `TestAReleasedOwnWriteIsReadFromBsDiskWithoutAsDisk`,
     `TestAReleasedOwnWriteWhoseFragmentBsDiskLacksIsRefused`,
     `TestAReleasedOwnWriteAtEachPowerCutOfTheNext` (a release, then a power cut of A at each sync of
     the next write), `TestWithoutAsDiskAndBsRAMTheRefusalNamesWhereBsCopyEnds`.
   - *3c, second step, built:* the pin (item 4; `run_partner_pin.go`), with its two ends and its bound.
     With runs, the trim of a copy takes `Replication.partnerPins`: B keeps its copy of A's stream from
     the grant of the oldest own slot that it released and that the checkpoint of A's closure on B's
     disk does not cover whole; a B without roles under the installed authority keeps the whole copy up
     to the frame at which it ended when that launch first looked; a stopped or sealed B keeps its pin.
     A copy of a stream of another authority than the installed one is kept whole by every node with
     runs, which is more than the rule asks for: such a node cannot tell who was A and B then. It is
     free when the installed authority serves.
     The bound: the catch-up notes the pin at each step (`Replication.PartnerPin`), B's receiver asks
     it before each new frame of A's stream (`receiver.Config.Pinned`; the frame is `Blocked`), and
     at a full pin B's release does nothing and says `PIN_FULL`, as the catch-up's report does.
     Defaults taken:
     - `Limits.PartnerPin` is `runsConfig.partnerPin` while only tests set runs, so that no key and
       no daemon reaches it; it moves to the node's `Limits` with the key that sets runs.
     - The status is `Replication.PartnerPin`, the catch-up's report and, at the admin socket,
       `transactions.partner_pin` of `replication-lag` (W1 of part 6, item 8).
     - The bound holds the pin under the installed authority. A copy of an earlier authority takes
       no new frame, so its pin does not grow.
     - A recovery over a journal or a copy that was trimmed is refused today, `UNSUPPORTED`
       (`run_recovery.go`): no recovery starts from a checkpoint yet. So each end of the pin, as
       every trim of a journal under runs, costs the next recovery its proof, never its safety. One
       more reason why no daemon sets runs.
     - On a B that is not A nothing brings a checkpoint to B's disk, so there the pin ends with the
       authority only (item 4, P4). No daemon may set runs before the resync of a replica brings
       A's checkpoint to B's disk, or it reaches `PIN_FULL` at every B; that is a task of its own,
       and a condition of the key (part 6, item 8, 4d-6).
     Tests: `TestBPinsItsCopyOfAsStreamFromTheOldestReleasedSlot`,
     `TestTheTrimOfBsCopyOfAsStreamTakesThePin`, `TestACheckpointOfAsClosureOnBsDiskEndsThePin`,
     `TestThePinOfALaunchThatDoesNotKnowEndsAtTheCopysEnd`,
     `TestAFullPinTakesNoFurtherFrameOfAsStream`, `TestAPinIsFullForAFrameThatDoesNotFit`,
     `TestAtAFullPinBReleasesNothing`, `TestAnotherLaunchOfBKeepsTheWholeCopyOfAsStream`,
     `TestOnlyACheckpointOnBsOwnDiskEndsBsPin`, `TestAtAFullPinTheRoleFillsAndEveryWriterBehindWaits`;
     in `internal/replication/receiver`
     `TestAPinnedCopyTakesNoNewFrame`.

Open, with the default taken: whether the successor answers a retried own write with the bytes of the
first reply (default, built in 3b: no; it refuses the repeat by operation identity, as the ledger does for
every write, and does it no second time); and whether B's disk may stand for the receipts so that their
bound of 4096 goes (default: no, the bound stays, part 8, item 4).

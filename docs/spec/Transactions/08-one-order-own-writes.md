# Cross-volume transactions, part 8: B's ordinary role for A's own writes (r15 slice 4d-4g)

> **What:** how a write of A's own gets B as its memory holder (r15 slice 4d-4g). Not normative; the text
> below decides. **When:** before touching `run_partner*.go`, `run_own.go` or `carrier_own.go`; all of it is
> off, and the recovery over such a write is part 3. **Sections:** 1 the cut into parts; 2 to 4 what B's
> ordinary role takes, holds, lets go and gives to a seal; 5 power cuts; 6 A's end in one process; 7 tests.

Status: text of 2026-12-25. Parts 1 and 2 of three are built the same day and off: all of it is behind
`RoleConfig.runs`, which no daemon sets. Part 3 is text only. It fills in "*4d-4f, open:* B's ordinary
role for A's own writes" of [part 6](06-one-order-joining.md), item 8, whose words it uses, and is decided under
the owner's delegation. Item 7 names the test of each sentence.

A write of A's *own* is one whose origin O is A. Its memory holder M is B, as for a run of A's own. B has two
memory roles under one authority, the *phase* role for runs and the *ordinary* role for writes, and one order
for both (`origintxn.Partner`, `memory.OneOrder`). Until this slice no daemon let anything reach the ordinary
role: B refused A's own fragment as a frame for a closure that it does not have, and the session ended.

1. **The cut of the slice.** The whole is too large for one review, so it has three parts, each off.
   - *Part 1, B's end (built):* items 2 to 5. B takes the frames of A's own write and answers them.
   - *Part 2, A's end (built, off):* item 6. A's own origin talks to A's Machine in the same process, the
     Machine is fed with B's acceptances, and the origin gets its reply. No daemon makes a write of A's own
     yet (item 6).
   - *Part 3, the recovery (text only, [part 9](09-one-order-own-writes-recovery.md)):* a chain with an own
     write is read by `Recover` (part 5, slice 5); it has Q1 and P3 of the review of part 2.
     Until then item 5 holds.
2. **What B takes, and from whom.** Only on a READY session with A, from A's launch, under the authority that
   is installed, and only if B has runs. Everything else is refused as before.
   - *A fragment of A's own stream* (DATA). B's ordinary role prepares it: it checks the grant in it against
     the one order, keeps a copy in RAM and answers `PREPARED_ACCEPT`.
   - *A's choice and A's result* (DATA), each with A's `DURABLE` for it. B keeps the frame until the `DURABLE`
     has come, and then answers `COMMIT_ACCEPT` or `RESULT_ACCEPT`. The `DURABLE` goes on the control socket and
     may overtake its frame: then B keeps the `DURABLE` until the frame has come.
   - *What waits belongs to its session* (R1, R2). A frame that waits for its `DURABLE`, a certificate that
     waits for its result and a `DURABLE` that waits for its frame are forgotten when they were answered, and
     all of them with the session that brought them: on the next one A sends again what B did not answer. No
     frame forgets another. B keeps at most eight frames and eight such `DURABLE`s; more are refused, which
     ends the session, and the next one begins empty.
   - *A's selection certificate of that slot* (DATA). B needs it for the result. It is kept, not answered.
   - A frame whose creator or stream is not A's, or a `DURABLE` that names such a frame, ends the session
     (`PERMISSION`, `INVALID`).
   - Each answer is a frame of B's own acceptance stream, which exists in RAM only, and goes to A as DATA.
3. **One order, one lock.** Each step runs under the one lock of B's roles, as the phase role's steps do. The
   order admits an ordinary slot and a phase slot by the same rule: the slot descends from the last one that B
   knows, and no serial is taken twice. So an own write of A beside a joined run is in one order at B, and B
   refuses whichever of the two would fork it.
   - A sends the certificates that B lacks directly before the fragment, each time that it sends it
     (`orderwire.End.Data`, part 6 item 2). B's refusal for a slot that does not descend ends the session, and
     A sends certificates and fragment again on the next one.
   - *A repeat:* a frame that B has gets the answer that B gave, byte for byte. Nothing is charged twice.
4. **What B's role outlives.** It is kept by authority hash for the life of the process (`KeptPartners`), so a
   second install of the same authority, and a new session, find the same role with what it holds.
   - *B is lost* (its order was made again, or its phase role was sealed or lost its copies): the ordinary
     role refuses each new slot, B tells A at once, and A's own writes are off until a new authority (part 6,
     item 5). An ordinary slot of A's that is open at B ends as usual if the ordinary role is well, but not
     if a takeover stopped B's right: then B answers nothing more, a repeat neither
     ([part 14 of the takeover](../Takeover/14-the-rights-of-a-serving-node.md#bs-memory-of-transactions)).
   - *A seal for a recovery ends both roles* (S1, C62). It seals the phase role, loses the order, and ends
     the ordinary role: from then on B takes no fragment, no choice and no result, also of a slot that it
     holds, and answers no repeat. Else an acceptance behind the seal would be one that the seal did not give.
     A's open slot of its own stays open; the recovery decides it.
   - *What the seal gives* (C62; Takeover part 14 names only the phase role). Of each own slot of A whose
     choice B accepted: the fragment, the choice and the result, if B accepted it; and of a slot that B
     released (below) the choice alone, for the rest is in B's copy of A's stream on B's disk. These go with
     the frames of the phase role in the one answer of `Seal`.
   - *The room and the release* (M1). What the ordinary role holds counts against the same limit as before
     (`memoryLimits`). A write for which there is no room is refused by name and ends the session; A's slot
     stays open, as for every refusal of M. B lets a slot go when two things hold, and nothing else counts
     for either: B accepted its result, and B's own disk has A's fragment, choice and result in B's copy of
     A's stream, each with the hash that the role holds. Only B's own receiver is asked; no other node's
     word, no reply and no time. Then two disks have the write, A's and B's.
   - *The step that forgets has B's right and B's lock.* The question to B's disk has neither: it only
     reads, and a disk that hangs holds up no step of B and no `Drain` of a takeover. Then B takes its right
     as the memory (`PartnerMemory`), then its lock, and only there the role forgets and the receipt is
     noted, in one step, for exactly the frames that the disk was asked for. A B that is stopped forgets
     nothing, as it does nothing else without its right (Takeover part 14, item 4 of "B"); a B that was
     sealed meanwhile forgets nothing either. So what a drained or a sealed B holds does not change behind
     the drain or the seal, a slot is in the role or in the receipts and never in both, and a seal gives
     each frame once (Q1 of the review of part 2; [part 9](09-one-order-own-writes-recovery.md), item 3).
   - *What stays of a released slot.* Its choice, for the seal, and B's three answers, so that a repeat of
     the fragment, the choice or the result gets the answer that B gave, byte for byte. That is a few hundred
     bytes for each slot, kept for the life of the process, as the phase role keeps its work. B keeps at most
     4096 of them; with that many it releases nothing more, its room fills, and it refuses as above until a
     new authority, or until all nodes agree on a start ([part 15](15-memory-below-a-start.md), item 6). Part 3 may let B's disk stand for them.
   - A node without the release (`RoleConfig.holds`, which only the option for A's own release sets) lets
     nothing go, and its room fills in the same way.
5. **Power cuts: nothing of an own write counts yet.** B's ordinary role syncs nothing: all that it holds is
   RAM. A's part is in A's journal: the grant, the fragment, the choice, and with part 2 the certificate and
   the result. After a power cut of A, alone or with B, the successor is installed only over what `Recover`
   proves, and that depends on how far A's journal has the write.
   - *Before A's choice is durable:* the slot is a grant that nobody chose. `Recover` gives it no effect, as
     every such grant. The successor begins, the order goes on, and the write is not there. Nobody was
     answered for it.
   - *From A's durable choice on:* `Recover` does not read a chain with an ordinary write that was chosen.
     The install is refused `UNSUPPORTED`, as earlier data that was not recovered, and says that no step of
     an operator changes that. Nothing is written, no directory is touched, and nothing is taken as clean.
     Part 3 lifts this. `Seal` gives what B holds of the write (item 4), so the refusal is this one by name,
     and not that a copy is not whole.
   - *B alone loses its power:* its next launch has no roles under this authority, which is a B that is lost
     (item 4). A lives, and its own slot stays open until a new authority; then the two cases above hold.
   - *With A's end* (part 2) a client of A is answered for an own write once it is published. A successor
     over it is refused as above until part 3: the answer is not lost, and the volume is not served.
   - What is lost by this rule is availability, never an answer: no client is answered for an own write of A
     before part 2, and none after it before part 3 reads the chain.
6. **A's end (part 2).** The Machine stays the only giver of serials. A's own origin is an origin as that of
   every other node: it has its own frames in A's stream, it is bound to A's session with its M, which is B,
   and it is away while that session is not READY.
   - *A message of A to itself is not carried; it is handed over.* The request and a cancel of A's origin to
     A's Machine, and the Machine's reply, grant, certificate and `PUBLISHED` to A's origin, are put into a
     queue of A's carrier, and A's own worker takes them out, in their order, never inside the call that
     sends them: the sender may hold the stream lock or the origin's lock. The queue has the limit of the
     inbox; a message for which there is no room is refused `BUSY` to its sender.
   - *What admits it.* A handed-over message is taken only on a node that is A with runs, under the installed
     authority, and only while the session of A's origin with B is READY: the request counts as one of that
     session and is withdrawn with it, as the request of another origin is with its session. A message whose
     step fails ends that session, as a carried one would end its own; the origin then goes on with the next
     session as every origin does (it cancels a request without a grant and sends its own frames again).
   - *A handed-over message belongs to the session in which it was made* (H1 of the review of part 2). Each
     one, a control body, a grant or a certificate, carries the header of A to itself of the moment in which
     it was put into the queue. It is taken only if that is still the header of now. One of a session that
     ended is dropped: it is not taken under the next session, and it ends no session, for its own has ended
     and the next one did nothing. The origin sends again on the next session what it needs, as after every
     lost session. A step that fails for a message of the session of now ends that session, as before.
   - *A's own origin lives as long as A's closure* (A1 of the review of part 2). The slot of an own write is
     in A's Machine, and what can end it, the choice and the result, is in A's own origin. So the two are
     kept and let go together: a second install of the same authority on A keeps the closure, the Machine and
     the own origin with its operations, where it built a new origin before, which knew nothing of the open
     slot. The sessions of A ended with the install, so the origin is away, and on the next READY session
     with B it returns and sends again, as after every lost session. An install of another authority lets
     both go; then the recovery decides (item 5). The origin of a node that is not A is built anew at each
     install, as before.
   - *`RestartWait` names an own slot that nobody in this process can end:* the Machine's open slot is of A's
     own launch, and A has no origin that holds its grant, or that origin is gated for good (not: away). It
     says which slot, and that only a new start and a new authority end it. One path leads there (W1 of the
     review of part 2c): a stop of A's right to choose (`OriginChoice`, Takeover part 14) in the middle of an
     own write. The origin is gated for good by it, the slot has its grant and nobody may choose for it, and
     A names the slot from its next look at the holder on
     (`TestLook4d4g2cAStopOfTheOriginInTheMiddleOfAnOwnWrite`). Behind a stop without an open slot it names
     nothing. The wait is one look old: between two looks it may still say "no wait",
     or name a slot that has ended since, if the origin was gated for good right after it.
   - *A stopped A answers nothing and keeps the session* (G1 of the review of part 2b). When a takeover has
     stopped A's right as the sequencer or its right to choose, A takes nothing of B's acceptance of an own
     write, keeps no evidence, steps nothing and sends nothing for it, and that is no error: an error would
     end the session over which B copies A's stream, and the origin would send again on each new one. The
     same holds for a message that A handed to itself. A stopped B does the same (Takeover part 14). Nothing
     waits for ever by it: who waits at A's origin hears that the right to choose is stopped, a request
     without a grant is denied by the stopped A as every such request, and the open slot is named by
     `RestartWait`, which a stopped A also notes at its sweep. A slot of a run is not such a slot: its
     service ends it, and its wait has its own name. With only the sequencer's right stopped the origin has
     its right to choose until the sweep of the next point stops it, which the stop starts at once: an
     acceptance of B that is quicker than that sweep still gets the origin's choice behind
     `PREPARED_ACCEPT`, one frame, which A's Machine does not take; behind the sweep nothing goes out.
     Both are right, and neither publishes (`TestAStoppedAKeepsTheSessionWithB` asks each on purpose).
   - *A stop of the sequencer's right alone* (K1 of the review of part 2d). A right does not come back, so
     behind it the Machine steps nothing more under this authority, and an own slot that is open then is
     ended by nobody in this process, whether A's right to choose stands or not. A takeover stops both; one
     that ends between its two stops leaves this. So the sweep of a stopped A, which runs at each look at
     the holder, does one thing more with runs: it stops A's own origin for good, as a stop of its right
     does. Who waits there hears it (`origin.ErrStopped`) and does not wait on, and `RestartWait` names the
     open slot, as for every own slot whose origin is gated for good. The origin may still write a DECLINE; nothing
     takes it. The stop of the origin comes outside the stream lock, which the origin's steps take inside
     their own.
     The sweep does not wait for a look by the clock, which only a node with the client path has (K2 of
     the review of part 2f): the watcher of the service's rights runs it as soon as one of them is
     stopped, at every A with runs. An error of that sweep is kept until a sweep ends well, and
     `RestartWait` tells it behind the named waits (K3 of the review of slice 3b): at an A without the
     client path nothing else would.
   - *B's acceptances feed the Machine.* B's `PREPARED_ACCEPT`, `COMMIT_ACCEPT` and `RESULT_ACCEPT` go to
     A's origin first, as before. Then A keeps the frame as evidence, with the origin's own fragment, choice
     and result, which it reads from the origin and not from the wire. `COMMIT_ACCEPT` gives the Machine the
     choice (`Choose`), `RESULT_ACCEPT` the result (`Protect`), which publishes. The coverage of A's stream
     that the Machine is given is A's own: the origin synced the frame before it sent it, and B accepts only
     behind A's `DURABLE`. A frame that the origin does not hold as durable feeds nothing.
   - *The certificate goes before the result.* A sends B its certificate of the slot directly before the
     origin's result, each time that the result is sent (`orderwire.End.Data`), for B needs it for
     `RESULT_ACCEPT` and forgets what waited with the session (item 2).
   - *A's origin returns with A's own cut.* On a new session with B the origin of every other node asks its M
     what it holds and takes M's cut. A's own origin does not: its M is B, and B's ordinary role may have let
     a published slot go (item 4), or be a new launch that holds nothing. Its cut is the newest slot that A's
     own closure published, which A reads from its own state; frames behind it are sent again as before.
   - *Before the grant* A refuses an own write `UNAVAILABLE` by name while B lacks a slot or is lost (part 6,
     items 3 and 5; the Machine's rule for every slot whose M is B).
   - *What it does not do yet.* No daemon makes a write of A's own: the client path of a daemon asks its
     origin only with the rights of 6f, which are another task's. And item 5 holds: a successor over a
     chosen own write is refused until part 3.
   - *Conditions of the review of part 1* (PASS with conditions, 2026-12-25; `REVIEW-r15-4d4g.md` on the
     branch `r15-review-4d4g`; its tests are `review_4d4g_test.go`). S1 is done. The others are due with part 2,
     before anything else of it:
     - *M1, done* (item 4, "The room and the release"), with *C62* of the review of ad5's 6f-2 (item 4,
       "What the seal gives").
     - *R1, done* (item 2): what waits is forgotten with its session
       (`TestLook4d4gEightDurablesThatWaitForEver`, turned round).
     - *R2, done* (item 2): a fragment forgets nothing
       (`TestLook4d4gAFragmentAgainBetweenTheChoiceAndItsDurable`, turned round).
     - *T1, done* but for one case (item 7): `RESULT_ACCEPT` and the certificate at B, and the limit of eight
       frames, have their tests. A power cut of B alone beside an A that lives is shown as far as a B that is
       lost (`TestALostBRefusesAsOwnWrite`), not at each of its steps.
7. **Tests** (in `internal/normalnode`). In the tests of part 1 the request goes into A's Machine by hand; from
   the grant on all goes over the hand-over and the carrier, to the origin's reply.
   - Items 2 and 3: `TestBTakesAsOwnWrite` (fragment, choice, `DURABLE`; the answers reach A's origin, which
     writes its COMMIT, and B holds the slot), `TestAnOwnWriteOfABesideAJoinedOneInOneOrder`,
     `TestBAnswersARepeatOfAsOwnWriteAsBefore`, `TestBRefusesWhatIsNotAsOwn`, and
     `TestCertificatesGoBeforeAnOwnGrantToB`, whose rule changed: it showed B's refusal before.
   - Item 4: `TestBsOrdinaryRoleOutlivesAnInstall`, `TestALostBRefusesAsOwnWrite` (A hears that B is lost and
     gives no grant; B's own refusal behind a grant is not shown).
   - Item 5: `TestNothingOfAnOwnWriteCountsAfterAPowerCut`, of A and of both, at each sync of A and at each
     message between A and B, and behind the whole of what part 1 does.
   - Of the review: `TestLook4d4gADurableThatComesBeforeItsFrame`, `TestLook4d4gASealedBBehindAGrant` (S1,
     turned round), `TestLook4d4gAChoiceBehindTheSeal`, `TestLook4d4gAFrameOfASessionThatEnded`,
     `TestLook4d4gTheSessionEndsBeforeAsDurable`, `TestLook4d4gAPowerCutOnDisksThatKeepOrTear`.
   - Item 4, the seal and the release: `TestASealGivesWhatBsOrdinaryRoleHolds`,
     `TestASealedBTakesNothingMoreOfAnOwnWrite`, `TestBLetsAnOwnWriteGoWhenItsDiskHasIt` (not before; the room
     is free; each frame again gets B's answer byte for byte; the seal gives the choice),
     `TestBsRoomFillsWithoutTheReleaseAndNotWithIt`, `TestBKeepsABoundedNumberOfReleasedSlots`.
     Of the right: `TestAStoppedOrSealedBLetsNothingGo` (a stop and a seal, before the release and inside
     its question to the disk), `TestAReleaseOnAHangingDiskHoldsNoDrainUp`,
     `TestBForgetsOnlyWhatItsDiskWasAskedFor`; the lists `TestWhoAsksTheStreamOfA`, `TestWhoShowsACut` and
     `TestWhoRunsTheService` name each of these steps.
   - Item 6: `TestAnOwnWriteOfAIsPublished` (with `RESULT_ACCEPT` and the certificate at B),
     `TestAnOwnWriteOfAAWriteOfCAndARunInOneOrder`, `TestAnOwnWriteNeedsTheSessionWithB`,
     `TestTheSessionWithBEndsInTheMiddleOfAnOwnWrite`, `TestBKeepsAtMostEightFramesThatWait`, and
     `TestAPhaseFrameOfAnEndedSessionDoesNotReachTheNewEnd` for a late frame of an ended session.
     Of the review of part 2: `TestASecondInstallOnAInTheMiddleOfAnOwnWriteEndsIt` (A1),
     `TestAHandedOverControlOfAnEndedSessionEndsNoSession` and `TestAHandedOverFrameOfAnEndedSessionIsDropped`
     (H1), `TestRestartWaitNamesAnOwnSlotThatNobodyCanEnd`, `TestReleasesAtOnceLoseNoReceipt` (F1),
     `TestAStoppedAKeepsTheSessionWithB` (G1).
   - Rules of tests that changed with part 2, by name: a write counts as taken (`accepted`) with its reply and
     B's three acceptances, where it was B's two; so `TestBTakesAsOwnWrite`,
     `TestBAnswersARepeatOfAsOwnWriteAsBefore` and the tests of the review count three, and
     `TestAnOwnWriteOfABesideAJoinedOneInOneOrder` sees the own write shown. `TestCertificatesGoBeforeAnOwnGrantToB`
     holds B's answer until the session ended and looks at the next session too. None asserts less.
   - Not shown by a test: a power cut of B alone at each step beside an A that lives; that A asks for B's
     room before the grant (it does not: B refuses behind the grant, item 4); and the guard that a handed-over
     message needs a READY session, beyond the session's identity, which no test reaches.

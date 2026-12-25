# Cross-volume transactions, part 8: B's ordinary role for A's own writes (r15 slice 4d-4g)

Status: text of 2026-12-25. Part 1 of three is built the same day and off: all of it is behind
`RoleConfig.runs`, which no daemon sets. Parts 2 and 3 are text only. It fills in "*4d-4f, open:* B's ordinary
role for A's own writes" of [part 6](06-one-order-joining.md), item 8, whose words it uses, and is decided under
the owner's delegation. Item 7 names the test of each sentence.

A write of A's *own* is one whose origin O is A. Its memory holder M is B, as for a run of A's own. B has two
memory roles under one authority, the *phase* role for runs and the *ordinary* role for writes, and one order
for both (`origintxn.Partner`, `memory.OneOrder`). Until this slice no daemon let anything reach the ordinary
role: B refused A's own fragment as a frame for a closure that it does not have, and the session ended.

1. **The cut of the slice.** The whole is too large for one review, so it has three parts, each off.
   - *Part 1, B's end (built):* items 2 to 5. B takes the frames of A's own write and answers them.
   - *Part 2, A's end (text only):* item 6. A's own origin talks to A's Machine in the same process, the
     Machine is fed with B's acceptances, and a client call on A is served. Until then no daemon and no client
     makes a write of A's own; a test carries A's end by hand.
   - *Part 3, the recovery (text only):* a chain with an ordinary write is read by `Recover` (part 5, slice 5).
     Until then item 5 holds.
2. **What B takes, and from whom.** Only on a READY session with A, from A's launch, under the authority that
   is installed, and only if B has runs. Everything else is refused as before.
   - *A fragment of A's own stream* (DATA). B's ordinary role prepares it: it checks the grant in it against
     the one order, keeps a copy in RAM and answers `PREPARED_ACCEPT`.
   - *A's choice and A's result* (DATA), each with A's `DURABLE` for it. B keeps the frame until the `DURABLE`
     has come, and then answers `COMMIT_ACCEPT` or `RESULT_ACCEPT`. The `DURABLE` goes on the control socket and
     may overtake its frame: then B keeps the `DURABLE` until the frame has come. B keeps at most eight frames
     and eight such `DURABLE`s of A, for A has one slot open at a time; more are refused.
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
     item 5). An ordinary slot of A's that is open at B ends as usual if the ordinary role is well.
   - *The room:* what the ordinary role holds counts against the same limit as before (`memoryLimits`). A
     write for which there is no room is refused by name and ends the session; A's slot stays open, as for
     every refusal of M. *Part 2* makes A ask for the room before the grant, as the gate does for a run.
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
     Part 3 lifts this. What B holds of the write is not asked for until then, and `Seal` does not give it.
   - *B alone loses its power:* its next launch has no roles under this authority, which is a B that is lost
     (item 4). A lives, and its own slot stays open until a new authority; then the two cases above hold.
   - What is lost by this rule is availability, never an answer: no client is answered for an own write of A
     before part 2, and none after it before part 3 reads the chain.
6. **A's end (part 2, text only).** The Machine stays the only giver of serials, and all of this runs under
   A's stream lock or beside it as the origin of another node does.
   - A's own origin sends its request to A's Machine in the process. A message from A to A is not carried:
     it is handed over by A's own worker, never inside the call that sends it.
   - The grant, the certificate and `PUBLISHED` reach A's own origin the same way.
   - B's `COMMIT_ACCEPT` and `RESULT_ACCEPT` are kept as evidence and feed the Machine (`Choose`, `Protect`);
     A's coverage of its own stream is its own sync. A sends B its certificate before the result.
   - Before the grant A refuses an own write `UNAVAILABLE` by name while B lacks a slot or has no room
     (part 6, item 3).
7. **Tests** (in `internal/normalnode`, of part 1). A's end is carried by hand: the request goes into A's
   Machine, and its grant is handed to A's own origin; from there on all goes over the carrier.
   - Items 2 and 3: `TestBTakesAsOwnWrite` (fragment, choice, `DURABLE`; the answers reach A's origin, which
     writes its COMMIT, and B holds the slot), `TestAnOwnWriteOfABesideAJoinedOneInOneOrder`,
     `TestBAnswersARepeatOfAsOwnWriteAsBefore`, `TestBRefusesWhatIsNotAsOwn`, and
     `TestCertificatesGoBeforeAnOwnGrantToB`, whose rule changed: it showed B's refusal before.
   - Item 4: `TestBsOrdinaryRoleOutlivesAnInstall`, `TestALostBRefusesAsOwnWrite` (A hears that B is lost and
     gives no grant; B's own refusal behind a grant is not shown).
   - Item 5: `TestNothingOfAnOwnWriteCountsAfterAPowerCut`, of A and of both, at each sync of A and at each
     message between A and B, and behind the whole of what part 1 does.
   - Not shown by a test: `RESULT_ACCEPT` and the certificate at B, for the certificate is made by A's
     Machine, which part 2 feeds; a `DURABLE` that overtakes its frame; the limit of eight; and a power cut
     of B alone beside an A that lives.

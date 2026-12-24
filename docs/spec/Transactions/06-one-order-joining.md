# Cross-volume transactions, part 6: the joining of the one order (r15 slice 4d)

Status: text of 2026-12-24, no code. It fills in 4d of [part 5](05-one-order.md),
whose words it uses. *Owner* marks what the owner decided; the rest is decided under the
owner's delegation, and the owner may override.

1. **B's word.** A feature bit alone cannot be it. Two nodes have a session only if their
   bits are equal ([Transport](../Transport.md)), so a B of an old version would have no
   session, not one without runs. So there are two things:
   - *Feature bit 3* says that a node knows the two messages of item 2. It needs bit 2, so
     the descriptor goes from 7 to 15. No key offers it before 4d-5; until then the bytes
     are those of today. All nodes change together, as with any wire change.
   - *The word* is a message of B for one authority and one launch. *Owner:* it is tied to
     B's two roles really sharing one order. One function builds the order and both roles,
     and only what it returns can make the word; no setting and no other code can. The
     daemon builds no memory role on B today, so it gives no word until 4d-4.
2. **The messages.** Both are control kinds of the class Live, only between A and B, and an
   Authorizer refuses them from anyone else. The grant and fragment frames stay as they are.
   - *47 `OrderKnown`, B to A:* authority hash, `Order`, a random identity made with B's order,
     and `Last`, the last slot whose certificate B took (`Taken`; empty: none). The first one is the word, each later one the answer to
     48. B sends it after each READY, so a lost one comes again with the next session.
   - *48 `OrderCertificates`, A to B:* authority hash and 1 to 256 certificates, oldest first
     and without a gap. One is about 1 KiB. The encoder also ends a message at 1 MiB.
   - *With a grant:* A sends 48 on the same connection directly before the fragment or the
     phase grant whose M is B. B is then the M of no open slot, so `Learn` takes them, and
     the grant needs none. A does not wait for the answer. If the session ends between the
     two, A sends both again; B skips what it knows. `Unseen` in the engine's message goes.
   - *Ahead:* A sends 48 at the latest when 128 certificates wait, so that the answer can be
     back before 256. While B has a slot open, A sends none.
3. **No word: runs stay off, and writes go on.** *Owner:* no write waits for the word.
   - A keeps the certificates from serial 1 until the word comes. If 256 slots are
     protected before it, runs are off for this authority for good. A forgets the row and
     answers a later word with nothing. Until the word, and then for good, a request whose M
     would be B is refused before its grant if B lacks a slot, as B itself would refuse it.
   - A new transaction or session is answered `UNAVAILABLE`, by name (`WAITING(order-word)`).
   - *A successor* has setup records of the old chain for its first run. Without the word
     after `slotHolderWait` (5 s) that run is taken back, and ordinary writes go on. Nothing
     of the old chain is lost: sessions, floors and results stay in it, unanswered here, and
     the next `Recover` must read past an authority without phases (slice 5).
   - *The one exception:* the old chain holds a COMMIT whose installs the view does not show.
     An ordinary write would then build on an image that lacks an acknowledged or decided
     rename. So `Recover` says so, and a transition asks B for its word before it installs
     such a successor, and does not choose that B. If it still happens, A answers each write
     `UNAVAILABLE` and does not let it wait. Reads show the last visible cut.
4. **B does not answer.** *Owner:* after 256 slots without an answer A gives out no further
   run and drops nothing. The run that holds the closure goes to its end. Queued runs are
   refused `BUSY`; ordinary writes go on. The first answer that brings the row below 256
   lets runs begin again. Above 256 A keeps only the first and the last cut in RAM and reads
   the certificates back from its own streams, where each names the one before it. So a
   trim stops before the oldest certificate that B lacks. *For the review:* with B silent
   for very long, A's stream then fills, and writes are refused for want of room, as today.
   The other choice, to copy the row aside at a trim (1 KiB for each slot), is more code.
5. **B's order made again under the same launch** (C3). The process keeps the order and both
   roles by authority hash, as A keeps `errSpent`: a second install of the same authority gets
   the same objects. If they were made again all the same, `OrderKnown` has another `Order`. An
   older `Last` alone says nothing: that is a late answer, and A ignores it. Then:
   - *Owner:* A sends the certificates that B lacks, read back as in item 4, in parts of 256.
     B is the M of nothing before it has them all.
   - If A cannot read them back, or a slot is open whose copy B lost, B refuses that slot by
     name (`ErrOrder`, `WAITING(order-lost)`) and A counts the word as taken back: no further
     run, and no grant whose M is B. What was open stays open until a new authority.
   - Certificates heal the order only. Copies that B lost are lost, and B says so as for `Lose`.
6. **Who answers a write that cannot be proved** (C1 of 4b): `checkHolder`, as part 5 says.
7. **The joining.** The Machine is the only giver of serials.
   - `ClaimTransactionOrder` no longer shuts out ordinary candidates. The view has one
     pending thing: an ordinary candidate or a reserved transaction, else `BUSY`. Both need
     the Machine's turn, so they never meet; the check stays as a second lock.
   - `Config.Order` and `Memory.Share` are no longer optional. The engine's own serials, its
     FIFO and `PhasesAlone` go in the same merge. The tests that drive the engine alone get
     an order for tests; the red test of F1 stays green over it.
   - A successor's service submits its first run before the Machine gets its first request:
     the function that builds both returns the Machine only after that.
   - All calls of the engine, of both roles and of `Machine.Last` run under A's one stream lock.
   - `Gate` and `Reserver` get real implementations for O, M, the view, the domains and A's
     journal. The service names the session of each request and uses `Together`.
8. **The parts.** Each is switched off and can be merged alone.
   - *4d-1, the smallest one, and it needs nothing else:* in the library, no wire. The function
     of item 1 with the word as a value (authority, launch, `Order`, `Last`), which replaces the bare
     launch in `PartnerKnowsOrder`; the limits and answers of items 3 to 5 in the Machine;
     the certificates before the grant instead of in it. Tested with the real Machine and
     real roles on both nodes: no word; a late word; a word for another launch or authority;
     256 slots without an answer, then one; an order made again, with and without what A
     can read back; each answer lost, twice and late.
   - *4d-2, the wire:* bit 3, kinds 47 and 48, their vectors, the Authorizer, the carrier, and
     N5 (phase grants to O and M over a real connection). Needs 4d-1.
   - *4d-3, the joining:* the first four points of item 7, with the simulation of mixed
     histories, crashes of A, B and O in a run included. Needs 4d-1, not the wire.
   - *4d-4, the daemon's parts:* `Gate`, `Reserver`, both roles on B, `checkHolder`. Needs both.
   - *4d-5, the key:* off by default. It offers bits 2 and 3 and calls `allowRuns`. Not before
     slice 5 reads a mixed chain and a checkpoint carries phase slots, as part 5 demands.
9. **Not solved here:** the six points before a key offers bit 2 (who checks the asker of
   Cancel and Status first), and a closure of more than one volume in the daemon, without
   which no rename crosses volumes there.

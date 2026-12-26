# Cross-volume transactions, part 10: the recovery of a mixed chain (r15 slice 5)

> **What:** how a successor recovers a chain that holds phase slots and ordinary writes of every
> origin, and what a checkpoint of such a chain carries. **When:** before changing
> `origintxn.Recover`, the successor's images, `Machine.ExportTransfer` or the closure's checkpoint.
> **Sections:** 1 what is refused today; 2 how an ordinary slot of another origin is decided; 3 the
> successor's view; 4 the one baseline; 5 the checkpoint; 6 what stays refused; 7 the steps.

Status: text of 2026-12-25, corrected after its review on 2026-12-26 (H1, H3, H4, S1, V1, B1, K1, K2, S2),
decided under the owner's delegation; nothing of it is built. It fills in
"slice 5" of [part 5](05-one-order.md), item 8, and uses the words of [part 9](09-one-order-own-writes-recovery.md),
which did the same for a write of A's own. Each rule gets its test with its code, red first; all of it
stays behind `RoleConfig.runs`, which no daemon sets.

1. **What is refused today,** each by name, and what this part lifts:
   - `origintxn.Recover` refuses a chosen ordinary write whose origin is not A ("ordinary
     operation", `UNSUPPORTED`). With the reading of own writes (part 9) it reads A's own alone. So
     a successor with runs begins only over a chain in which no other node ever wrote. Items 2 and 3.
   - A base below the recovered generation is refused (part 5, item 8). Item 4.
   - `Machine.ExportTransfer` refuses after a run ("it cannot carry phase slots yet"), and a
     recovery over a trimmed journal is refused ("journal ... was trimmed"): every recovery reads
     every predecessor from the first baseline. Item 5.
   - `TxnHome` and `TxnLifetime` as chosen grants stay refused; no engine writes them.
2. **How an ordinary slot of another origin is decided.** As every slot: by O's durable choice, and
   by nothing else. O is the other node, and its memory holder M is A.
   - *What this rests on (H1; G-13, decided).* A grant and its certificate are durable in A's
     stream before A sends them: option (a) of G-13, as `sequencer.StreamAllocator` does it, and
     since 2026-12-26 the decision and no longer a deferral
     ([Replication protocol](../Replication-protocol/01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13)).
     So A's journal has every grant and certificate that led to an answer, and "no certificate in
     A's journal" proves that nobody was answered. Under option (b) a write that a client was
     answered for could be lost: its grant and certificate only in A's RAM, A loses its power,
     then O's disk is lost, and nothing is left that waits. No build may move that sync without
     taking this part back first. `TestAGrantAndItsCertificateAreDurableBeforeTheyAreSent` holds
     the Machine and the allocator to it.
   - *What is given.* O's journal, sealed, as for a phase slot; A's journal, which has the grant
     and, once A selected the slot, its certificate; and what M held, if the launch of A that was
     installed with the authority still lives and seals it. That is the `Equivalent` of O's journal
     that `RecoverInput` already asks for ("A for the other nodes"). Nothing new is asked of an
     operator.
   - *A is gone,* which is the common case: a successor exists because A restarted. Then M's RAM
     is gone with it, A's launch stands in `Gone`, and O's journal is held against the witnesses,
     by the rule that holds for phase slots today. A choice in O's journal counts. A grant without
     a choice has no effect only if O's journal is whole and its end is vouched for; else it waits,
     by name.
   - *O is gone too.* What is left of O's choice is A's certificate (`SlotSelection`) in A's
     journal: A wrote it only after M, which is A, accepted O's choice, and it carries the outcome
     (COMMIT or NO_EFFECT) and names the choice and the acceptance. A selected slot was shown to
     readers and copied by the replicas, so the successor must have it: the certificate decides
     the slot, and for a COMMIT the grant in A's journal has the redo. A grant without a
     certificate and without O's journal waits for O's disk, by name. No clock, no reply and no
     count of nodes decides.
   - *A certificate against O's journal (H4):* if O's journal has another choice than the
     certificate names, the recovery is refused as a contradiction, `STALE`. If O's journal has no
     choice for that grant, the certificate decides: it proves that O chose, so O's journal lost
     its end. That journal is then not whole, and every other grant of O without a choice and
     without a certificate waits, as with O gone. The answer must not depend on whether O's disk
     is shown.
   - *A choice in a copy of O's stream* on another node's disk counts as in O's journal, up to
     that copy's synced prefix, as B's copy of A's stream does in part 9, item 2 (H3).
   - *Two choices for one grant* are refused as a contradiction, `STALE`, as for an own write.
   - *A COMMIT without a result:* the successor computes the effect again under the same
     operation identity, from what part 9, item 2 names for an own write, and with its refusal: a
     write whose bytes are nowhere while the choice is COMMIT is refused, `UNAVAILABLE`.
   - A client that waited at O hears a doubt, never an answer that the recovery did not prove.
   - *What a recovery decided is durable before the successor serves (H3).* A slot that was
     decided from one disk alone, or from RAM (O's journal, a copy, or what M sealed), is written
     where the next recovery reads it, before the successor serves: the choice and, for a COMMIT,
     what its effect needs, in the successor's own journal, as `Recovered.Volatile` does for A's
     own writes. Else a successor that showed the write and then lost its power, with O's disk
     lost meanwhile, would leave a recovery that waits for O's disk for ever over a closure that
     had served. A recovery that is cut before it served decides the same again or waits; nothing
     differs as long as nothing was served.
3. **The successor's view.** `Recovered.Effects` already puts transactions and A's own writes into
   the one order of the closure, and the successor applies them over the first baseline. The
   writes of the other origins join that list by their place, with nothing else changed. The table
   of answers of the successor gets every such operation, so that a repeat is refused by its
   identity and done no second time, as part 9 decided for own writes.
   - *An ordinary write behind an open transaction (V1).* Within one authority a run holds the
     closure, so there is none. Across authorities there is, on purpose: a successor's first run
     that got no word from B is taken back, and the writes of the others go on under that
     successor ([part 6](06-one-order-joining.md), item 3). The next recovery has that evidence.
     It first aborts each adopted transaction without a COMMIT decision whose run was taken back,
     as part 6 says, which has no effect; such a transaction is then not open, and the writes
     behind it stand. What stays refused by name is an ordinary write behind a transaction that
     is still open after that: one with a COMMIT decision and no protected RESULT. Under it A
     answers every write `UNAVAILABLE`, so evidence that shows one is not built over. 5b brings
     the test of that history.
4. **The one baseline.** The successor's base is the first baseline with every effect of item 3
   applied, and its generation is not below the highest serial that any frame of any predecessor
   speaks of (`runStart.base`, as today). A base that is offered from elsewhere (a checkpoint of
   the closure, item 5) is taken only if the recovery proves that it is that same state at a place
   in the order: the effects before that place are then skipped and not applied twice. Until item
   5 is built there is no such base, and the refusal of today stays.
5. **The checkpoint.** A checkpoint of the closure covers the chain up to a place in the one order.
   - It is cut only between slots, and never inside a run: a run holds the closure until it ends,
     so the place of a checkpoint is before a run's first slot or behind its last. The price:
     a run that never ends (a lost O or M) ends the checkpoints too, and so the trims.
   - What it must carry beside the image of today (K1): the terminal outcome of every
     transaction below its place that a client may still ask for, with the answers table; the
     highest serial of each authority below it; the sessions, floors and affinity copies that a
     successor's first run would set up from the old chain; the digest of the history at its
     place, which a later grant names (`Baseline`) and a recovery that starts at the checkpoint
     cannot compute; and the transactions that are open at that place. Those are not none: a
     transaction of an earlier authority whose first run was taken back, until a recovery aborts
     it, and one with a decided COMMIT that waits for B's word, are open below every place. With
     all that a recovery reads the journals from the checkpoint's place on and no longer from the
     first baseline, and a journal may be trimmed below it.
   - *The result of an ordinary write below a trim (K2).* The checkpoint carries the table of
     identities, not the results. So below a trim a repeat of an ordinary write is refused as a
     repeat by its identity and is done no second time, and its first reply's bytes are not given
     again. That is part 9's default for a successor; with 5c it holds without a takeover too.
     No write is lost by a trim; a client that asks again late hears the refusal by name.
   - *A version (S2).* A checkpoint says which of these it carries. One of a build before 5c is
     no base for a recovery: it is refused by name, and the recovery reads from the first
     baseline or refuses as today. A build before 5c must refuse a checkpoint of 5c and not take
     its image alone; so the format's version changes with 5c, and the change is one that an
     older build already refuses.
   - `ExportTransfer` after a run carries the same and no more: a handoff is a checkpoint that
     another launch takes.
   - Until this is built both refusals of item 1 stay, and so does the pin of B's copy of A's
     stream under an authority (part 9, item 4): a trimmed journal still refuses the next recovery.
6. **What stays refused,** by name: a chain with `TxnHome` or `TxnLifetime` grants; a closure of
   more than one volume in the daemon; an ordinary write behind an open transaction; a recovery in
   which neither O's journal nor a certificate decides a granted slot. No daemon reaches any of it.
7. **The steps,** each off by default and mergeable alone, with its review:
   - *5a, the recovery reads them:* `RecoverInput` gets the reading of the other origins' ordinary
     writes beside `OwnWrites`; `origintxn.Recover` decides them by item 2 and lists them with
     their origin; tests over evidence built by hand in `internal/origintxn`, and over real disks
     in `internal/normalnode` with A cut, with O cut, and with both.
     Between 5a and 5b the recovery reads writes that no view applies (S1). So with 5a
     `fsservice.RecoverTransactions` refuses by name a history that holds an ordinary write of
     another origin, as slice 3a did for own writes (`fsservice.OwnWritesRead`), and 5b lifts
     that refusal with the code that applies them. No world, a test's included, begins over
     such a history and loses the write in silence.
     Built (2026-12-26, off, `origintxn/certificate.go`): a write of another origin is read
     from O's journal, from a copy of O's stream, and from A's certificate where O's disk is
     not handed in or O's journal lost the choice (H4), each with the same history's hash;
     S1's refusal; and H3 as `Recovered.Volatile`. As built: A's certificates count only with
     A's own journal and A's sealed disk in the evidence and A's launch ended (an A that lives
     is asked to seal what it holds); a grant of such a node without a certificate, a phase
     slot and a grant that another node holds wait, by a name that says the serial, the origin
     and the disk; for H3 the successor keeps a copy of what O's journal has of the authority,
     under the name of its memory holder, only if a slot was decided from O's journal with no
     certificate (the copy has every write of O under that authority; 5c's trim ends it).
     Left as it was: a journal of O that lost its end where A has no certificate is refused,
     `STALE`, because A's disk names it further than it reads. Until 5b every ordinary write
     of another origin behind any open transaction is refused, which is stricter than V1.
   - *5b, the successor's view:* item 3 in `fsservice.RecoverTransactions` and the node's
     `recoverRuns`: the effects, the answers table, the images compared bit by bit with what the
     old A showed, and the history of V1. Item 4 as far as it needs no checkpoint (B1): the
     successor's base is the first baseline with every effect applied, at a generation not below
     the highest serial of any predecessor. The refusal of a base below the recovered generation
     stays until 5c, which alone can offer another base.
   - *5c, the checkpoint carries a mixed chain:* item 5 for the closure's checkpoint and the
     recovery from it, with the rest of item 4 (a base that a checkpoint offers, B1); then the
     trim below it.
   - *5d, the handoff:* item 5 for `ExportTransfer`.
   The key (part 6, item 8, 4d-6) needs 5a to 5c.

Decided: G-13 stays at option (a) (owner, 2026-12-26, by the standing rule; item 2). Defaults
taken: A's certificate alone decides a slot whose origin's disk is gone, with its outcome, and a
grant without a certificate waits; no checkpoint inside a run; a repeat below a trim is refused by
identity (K2); an ordinary write behind a transaction that is still open after the recovery's
aborts is refused by name (V1).

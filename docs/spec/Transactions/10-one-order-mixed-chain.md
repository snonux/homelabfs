# Cross-volume transactions, part 10: the recovery of a mixed chain (r15 slice 5)

> **What:** how a successor recovers a chain that holds phase slots and ordinary writes of every
> origin, and what a checkpoint of such a chain carries. **When:** before changing
> `origintxn.Recover`, the successor's images, `Machine.ExportTransfer` or the closure's checkpoint.
> **Sections:** 1 what is refused today; 2 how an ordinary slot of another origin is decided; 3 the
> successor's view; 4 the one baseline; 5 the checkpoint; 6 what stays refused; 7 the steps.

Status: text of 2026-12-25, corrected after its review on 2026-12-26 (H1, H3, H4, S1, V1, B1, K1, K2, S2)
and after the reviews of slice 5a (O1, O2, O3) and of its cures (P1, W1, N1, M1, E1), decided under the owner's delegation; step 5a is built, off. It fills in
"slice 5" of [part 5](05-one-order.md), item 8, and uses the words of [part 9](09-one-order-own-writes-recovery.md),
which did the same for a write of A's own. Each rule gets its test with its code, red first; all of it
stays behind `RoleConfig.runs`, which no daemon sets.

1. **What is refused today,** each by name, and what this part lifts:
   - `origintxn.Recover` refuses a chosen ordinary write whose origin is not A ("ordinary
     operation", `UNSUPPORTED`). With the reading of own writes (part 9) it reads A's own alone. So
     a successor with runs begins only over a chain in which no other node ever wrote. Items 2 and 3.
   - A base below the recovered generation is refused (part 5, item 8). Item 4.
   - `Machine.ExportTransfer` refused after a run ("it cannot carry phase slots yet"); 5d lifted
     that. A recovery over a trimmed journal is refused ("journal ... was trimmed"): every
     recovery reads every predecessor from the first baseline. Item 5.
   - `TxnHome` and `TxnLifetime` as chosen grants stay refused; no engine writes them.
2. **How an ordinary slot of another origin is decided.** As every slot: by O's durable choice, and
   by nothing else. O is the other node, and its memory holder M is A.
   - *What this rests on (H1; G-13, decided).* A grant and its certificate are durable in A's
     stream before A sends them: option (a) of G-13, as `sequencer.StreamAllocator` does it, and
     since 2026-12-26 the decision and no longer a deferral
     ([Replication protocol](../Replication-protocol/01-roles-grants-commit.md#message-schema-addendum-r01-gaps-g-01-and-g-13)).
     So A's journal has every grant and certificate that led to an answer, and "no certificate in
     A's journal" proves that nobody was answered, as far as A's journal is whole (O1 below). Under option (b) a write that a client was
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
   - *O's disk is not handed in.* The recovery waits for it, by name (O1 of the review of slice
     5a, decided 2026-12-26). A's certificate (`SlotSelection`) proves its own slot: A wrote it
     only after M, which is A, accepted O's choice. But no number of certificates proves that A's
     journal is whole. A disk of A that came back in an older state lacks the last grants and
     their certificates and reads like a shorter history, and an answered write would be read as
     nothing. Something else than A's journal must say how far A's stream went, at least up to
     every grant to O. Only O's own sealed disk does: it names each frame of A that O received.
     B's copy does not, since A does not wait for B before it sends a grant to another origin.
     A copy of O's stream, or what an earlier recovery kept, stands for the disk as today.
   - *A certificate against O's journal (H4):* if O's journal has another choice than the
     certificate names, the recovery is refused as a contradiction, `STALE`. If O's journal has no
     choice for that grant, the certificate decides, with its outcome, and for a COMMIT the grant
     in A's ledger has the redo: it proves that O chose, so O's journal lost its end. That
     journal is then not whole, and every other grant of O without a choice and without a
     certificate waits. Only O's own journal is taken out of the comparison of the disks (O2):
     the check of the journal against its sealed disk, the slot that disk saw selected, what it
     says of the other journals, and its marks stay in force. This needs O's journal and sealed
     disk, A's journal and sealed disk, and A's launch ended.
   - *A choice in a copy of O's stream* on another node's disk counts as in O's journal, up to
     that copy's synced prefix, as B's copy of A's stream does in part 9, item 2 (H3).
   - *Two choices for one grant* are refused as a contradiction, `STALE`, as for an own write.
   - *A COMMIT without a result:* the successor computes the effect again under the same
     operation identity, from what part 9, item 2 names for an own write, and with its refusal: a
     write whose bytes are nowhere while the choice is COMMIT is refused, `UNAVAILABLE`.
   - A client that waited at O hears a doubt, never an answer that the recovery did not prove.
   - *What a recovery decided is durable before the successor serves (H3, O3).* Two recoveries
     over other disks never say otherwise, and two successors in turn never begin from other
     histories. So each recovery, before its successor serves, keeps for every other origin,
     under the name of its memory holder (`Recovered.Volatile`): if a write of that origin was
     decided from its journal with no certificate of A, a copy of what that journal has of the
     authority; and a record of the serial at which its cut of the authority ends
     (`Equivalent.EndsAt`). The first such place stands and is handed on. It binds every slot
     (P1 of the review of O1 to O3):
     - a cut that ends before it waits: a disk is older than then;
     - a cut that goes on behind it, with a session, a transaction, a write of A's own or any
       other chosen slot, is a contradiction, `STALE`: the first successor began without it.
       The refusal names the way on: the evidence of the first recovery, the disks as they
       were then (R1);
     - a certificate of A for any slot behind it is the same contradiction, and it answers by
       this name before any other check (N1);
     - a choice for an ordinary write of another origin behind it decides nothing: the grant
       counts as one without a choice, as it was for the first recovery.

     The record of the place is no copy and stands for no disk, in the recovery and in the
     node's reading of a sealed disk (`origintxn.Copied`, M1): without O's disk and without a
     copy of its frames the later recovery waits, as above. What is kept is written with every
     copy before every place, each durable before the next, or all as one (W1): a place
     without the copy that the recovery decided from would make a later one wait for ever,
     though nothing shows that the successor ever served.
   - *Open, a condition of the key (E1):* if every disk that knows of a write comes back in an
     older state, and nothing was kept yet, the evidence reads like the closure at an earlier
     moment. The recovery goes on, and what a client was told is done is lost, with no error:
     not one write, but every write of every origin since that older state. The clients keep
     their answers, which the chain no longer has, and a repeat of such a request is done as
     a new one. No rule over the disks alone can see this: the disks agree with each other. It
     needs a word from outside the disks, the highest slot in the control root for one, or the
     owner's word that the loss is accepted, and a rule for operators about disks that were
     restored. Nothing turns the reading on for a daemon before this is decided.
3. **The successor's view.** `Recovered.Effects` already puts transactions and A's own writes into
   the one order of the closure, and the successor applies them over the first baseline. The
   writes of the other origins join that list by their place, with nothing else changed. The table
   of answers of the successor gets every such operation, so that a repeat is refused by its
   identity and done no second time, as part 9 decided for own writes.
   - *An ordinary write behind an open transaction (V1).* Within one authority a run holds the
     closure, so there is none. Across authorities there is, on purpose: a successor's first run
     that got no word from B is taken back, and the ordinary writes of every origin, A's own
     among them, go on under that successor ([part 6](06-one-order-joining.md), item 3). The next
     recovery has that evidence, including A's own write mixed with C's behind the still-open
     transaction. It first aborts each adopted transaction without a COMMIT decision whose run
     was taken back, as part 6 says, which has no effect; such a transaction is then not open,
     and the writes behind it stand. What stays refused by name is an ordinary write behind a
     transaction that is still open after that: one with a COMMIT decision and no protected
     RESULT, or one under the authority of the claim. Under a decided COMMIT without a result A
     answers every write `UNAVAILABLE`, so evidence that shows one is not built over. 5b brings
     the test of that history for another origin; the mix with A's own write is the same rule.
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
   - Until the trim is proven its refusal of item 1 stays, and so does the pin of B's copy of A's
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
     Built (2026-12-26, off, `origintxn/certificate.go`; with O1 to O3 of its review): a write
     of another origin is read from O's journal, from a copy of O's stream, and from A's
     certificate where O's journal lost the choice (H4), each with the same history's hash;
     S1's refusal; and what item 2 says is kept. A grant of a node whose journal lost a
     certified choice that has no certificate itself, a phase slot of it and a grant that
     another node holds wait, by a name that says the serial, the origin and the disk. With A
     alive, a certified choice that no journal has makes the recovery wait for A's seal.
     Left as it was: a journal of O that lost its end where A has no certificate is refused,
     `STALE`, because A's disk names it further than it reads. Until 5b every ordinary write
     of another origin behind any open transaction is refused, which is stricter than V1.
     With the reading on, every recovery keeps something, so whoever sets it must have a way
     to keep (`TransactionRecovery.Retain`), in the order of item 2. Built for no daemon yet:
     5b has only the one of its tests, and without one such a recovery is refused by name
     before a successor begins. The slice that lets a daemon set the reading hands it over.
   - *5b, the successor's view:* item 3 in `fsservice.RecoverTransactions` and the node's
     `recoverRuns`: the effects, the answers table, the images compared bit by bit with what the
     old A showed, and the history of V1. Item 4 as far as it needs no checkpoint (B1): the
     successor's base is the first baseline with every effect applied, at a generation not below
     the highest serial of any predecessor. The refusal of a base below the recovered generation
     stays until 5c, which alone can offer another base.
     Built so far (2026-12-26, off): `Recovered.Effects` has each COMMIT of another origin at
     its place, `fsservice.RecoverTransactions` replays it as it replays an own write of A,
     and S1's refusal is gone with its reason. The image that the successor begins with is
     what the old A showed, bit by bit; only the epoch, and with it the digests of the
     receipts, is the successor's. A repeat of such a write is refused by its operation,
     which the image's receipt carries into the successor's ledger. V1 as item 3 says: a
     write of any origin under a later authority behind a transaction without a COMMIT
     decision stands, including A's own write mixed with C's after a take-back;
     behind a COMMIT decision without a result, or under the authority of the claim, it is
     refused by name. B1 holds as it did (`runStart.base`). A
     recovery with the reading and without a keeper is refused by name, and the
     keeper owed a test with a power cut between each two of its writes and a
     reader in between (V1 of the review of slice 5b1), before any daemon sets `Retain`.
     Built (2026-12-27, off, no caller): `keepstore.Store`, one directory of one disk. Each
     record is a file of its own whose name has its number and the hash of its bytes; the
     next is begun once the one before is durable. So a cut leaves a beginning. A changed
     record, or one that is missing below another, refuses the store; the loss of the last
     ones is not seen. Nothing is replaced or removed. A recovery that is refused keeps
     nothing (`TransactionRecovery.Accept` comes first): the place that it would leave
     stands against every later one, also over every disk. For the same reason a node decides
     in one step, before it keeps, that nothing was installed since the recovery looked, and
     that none of the authorities before the successor is installed on it until its process
     ends (`Replication.mayKeep`). Another node is held back by the seal of its disk alone. What is left to whoever wires it:
     - the store's place is not under the journals' root, whose look refuses unknown files,
       and is on a file system that `poolWaits` checks;
     - A's `Keep` puts the same records on B's disk too, before it returns, or A's disk is
       again the only one. B does not keep what it read itself: from other evidence that can
       be another place, and of two the lower one stands without an error;
     - the evidence has the records of every store that ever got some, joined by
       `keepstore.Join`. A store counts like the sealed disk of its node: if it cannot be
       read, the recovery waits. Left out, it can have the place of a recovery that was cut
       between the two stores, and the next one reads another history. `Join` refuses two
       different places for one authority; `Recover` alone takes the lower one;
     - `ErrFull` (4096 records, 256 MiB) ends the takeovers until a
       trim below a start (part 11) can remove records.

     V1's history runs on real disks
     (`TestBehindAFirstRunThatWasTakenBackAnothersWriteIsRead`): a successor without B's
     word has its first run taken back, a write of C that waited behind it and one more
     are answered, and the next recovery reads both behind the transaction that is still
     open; with the older rule it is refused.
   - *5c, the checkpoint carries a mixed chain:* item 5 for the closure's checkpoint and the
     recovery from it, with the rest of item 4 (a base that a checkpoint offers, B1); then the
     trim below it.
     Built so far (2026-12-26, off): `closure.CaptureMixed` maps a mixed chain, phase grants
     included, and refuses a capture inside a run. Ordinary `Capture` still refuses phase grants.
     `CaptureMixed` writes HFSNOBJ 3.5 with
     the history digest, sessions, floors, affinity, answers, identities and open
     transactions. A 3.0 reader refuses 3.5 as a version. A recovery offered a 3.0
     checkpoint refuses it by name as a base before 5c. With 3.5 it still replays
     from the first baseline. The checkpoint must cover its authority
     through its last selection with a sealed ledger and the final result (5f lifts the first).
     That authority may be any one before the successor (2026-12-27; until then only the
     first). The proof is made at its end, before a later one is read: the manifest against
     its own sealed journals, and the facts against the history from the first baseline, so
     also what earlier authorities left: sessions, answers, identities, open transactions and
     their highest serials. A serial counts there also if nobody chose its slot; an
     authority without a grant is not listed. The facts of earlier authorities
     are in no frame of the manifest, and only `CheckpointFacts` of a recovery has them. If
     the disk with a slot that nobody chose is gone, or came back, since the facts were
     made, the recovery refuses the checkpoint and goes on without one.
     The sessions, answers and identities add up over all authorities, and the format holds
     4096 of each. A longer history has no mixed checkpoint, and so no handoff, until
     something retires them.
     `fsservice` compares offered images at that authority too. Captured images may be
     of any authority too (2026-12-29; until then only of the first). What that authority
     planned has the receipts of its publications. What it began from, and a COMMIT of an
     earlier authority that it finished, has the receipts of a replay, since it published
     that from the plan it read. The authority of a transaction's first bind, or of an
     ordinary write's grant, tells the two apart (`Effect.PlannedAt`). A checkpoint with a
     start still needs its offered images (part 11, item 5).
     A chain with work of A's own is captured too (2026-12-27). Its memory is B, whose
     acceptances are only in B's RAM, so no journal has them. A writes a certificate only
     after B accepted the choice, a choice with `Prepared` only after B accepted the grant,
     and the next grant only after B accepted the result. So `record.VerifyJournalTxnGraph`
     takes such an acceptance as given where that frame of A is there. It is not taken for
     another origin's work, where A is the memory and its journal has the acceptance, nor for
     the result at the end of the chain, which stays unprotected to the graph. A result of
     A's own below a later grant must be there. The bound of 4096 graph nodes counts the
     absent acceptances, two for each slot of A's own; above it the capture is refused.
     Two ends for the same own stream are refused, even if one says empty.
     At that cut archive ranges must lie within the listed source cuts and
     pins must name listed streams. With `Archives` nil, only this metadata
     is checked. A non-nil map needs a checkpoint and exactly its listed
     archives. Each must match its artifact reference and decode as one
     sealed instance of the named stream, index and range. Every archived
     frame must match its position in the sealed journal.
     With `ArchiveThrough` nil, gaps are allowed. A non-nil map must name
     at least one exact source stream and needs the archive bytes. For each
     named stream, consecutive sealed instances starting at index zero must
     cover frames from one through the requested end, inclusive. The end
     must be the last frame of an instance within the source cut. A gap
     after it or an open tail can remain. Recovery still needs the full
     history. This proof says nothing about durable storage of the supplied
     bytes and permits no release.
     With `ReplayArchive`, one prefix per requested origin (up to 32)
     replaces those journal input bytes, at most 4096 frames and 64 MiB
     of replayed artifacts in total. Each original sealed disk must name every
     frame from one through its end. Check both the archive and the
     nonempty journal suffix against those references before replay.
     Overlap, gaps or an ambiguous witness refuse recovery.
     `RecoverArchivedTransactions` takes the mixed checkpoint from the
     caller and reads all listed archive files from one matching open
     closure store. It requires a store without healing, no separate
     archive bytes, and 1 to 4096 archives totaling at most 64 MiB,
     including those outside the replay prefixes. It neither reads nor
     changes CURRENT. The same full recovery checks follow. No daemon
     selects either option. The caller can also stage a 3.5 checkpoint
     using `Put` and reopen it with `ReadMixedCheckpoint` before recovery.
     Supply both the file reference and checkpoint digest D (the payload
     hash). The reader checks the version, size, cluster and closure in a
     store without healing. This does not publish a checkpoint or choose
     one for recovery. The mixed image remains untrusted.
     Recovery also checks the sources, slot mappings, selections,
     volume cuts, open decisions and mixed facts. The result must name the
     exact last certificate. Recovery can check one set of images and payloads
     against replay through that cut (B1). Its positions identify the checkpoint
     authority. With `Offered`, receipts bind operations projected into the
     immediate successor's epoch. With `Captured`, the settled view's receipts
     bind the original publication. The live planner copies absent symlink text
     from the previous object or starts a new file or directory with nil.
     The wire loses the distinction between nil and empty text. This check
     reconstructs it for transactions and ordinary writes at every origin.
     Both inputs together are refused. A later successor needs
     fresh receipts, so it also replays the prefix in its own epoch. It then
     applies the effects after the cut once, in order.
     A claim at the cut whose result comes later takes effect at that result.
     No checkpoint image replaces replay from the first baseline, unless the caller names a
     start that was proven before (5e). A trim below the
     checkpoint stays refused: it is not proven safe, and no opt-in is wired. Snapshot
     cuts and the client producer stay as they were.
   - *5f, a checkpoint that A made while it went on:* a producer can make no other, for it
     cannot know that a slot will be the last one of its authority.
     Built (2026-12-30, off, `origintxn/checkpoint_inside.go`), as a proof only and with no
     caller: with `RecoverInput.CheckpointInside` the checkpoint may be at any slot of its
     authority that was over, with its result. The recovery first resolves the authority over
     the whole evidence, as ever. Then it folds the history once more up to that slot and
     compares every fact with that: what came later (an answer, a floor, the end of a session,
     a serial) is not in it. `CheckpointEffects` are the effects up to that slot, so
     `fsservice` compares the images there, `Captured` ones too. A slot that A granted behind
     the last one that anybody chose is a later slot too. What it checks besides:
     - each source cut lies within the sealed journal, and takes in no grant, choice, fragment,
       certificate or result of a later slot, chosen or not. A checkpoint counts as covering
       its cuts whole, so whoever let go of the frames below such a cut would lose that slot;
     - it lies outside a run that A went on with (item 5). It is refused if A granted a slot
       behind it and a transaction is open there that A claimed, before that slot or later.
       The later one is a successor's first run, which repeats sessions and affinities before
       it takes up what the authority before left open. A transaction may be open only if A
       never took it up, or if A granted nothing more. A repeated claim that A granted and
       nobody chose before A ended does not count: no recovery takes it up. Default
       taken: a place before a later run in which the client repeats such a request is refused too;
     - it has no start (part 11), and none is below it. A start skips the whole of its
       authority, so the slots behind the checkpoint would be lost without an error. To begin
       in the middle of an authority is a step of its own.

     Default taken: without the option such a checkpoint is refused as before. A transfer needs
     that, since its successor begins at the checkpoint and reads nothing behind it.
     No recovery proves the `Checkpoint` id, `Baseline`, `Catalog`, `Payload`, `Ledgers`,
     `Evidence` and the content of `Pins` of a checkpoint, nor the `Journal` id of a stream
     without a frame, inside an authority or at its end: a later trim must not trust them.
     Not built: a producer. It gets these facts from a prefix of A's streams
     ([part 12](12-a-checkpoint-while-a-runs.md)).
   - *5d, the handoff:* item 5 for `ExportTransfer`.
     Built (2026-12-27, off, `sequencer/transfer_mixed.go`), in Go only and with no caller.
     After a run the export is cut at the last slot of the one order, ordinary or phase, and
     `Transfer.Runs` says so, with the highest visibility generation a slot can have shown.
     The image is then the 3.5 checkpoint, whose digest is the projection. `ImportTransfer`
     takes it only
     - at a Machine with runs, before its first run, whose `Baseline` is the history digest
       of the checkpoint and whose base is not below that generation;
     - with the predecessor's highest serial equal to the exported frontier;
     - after `VerifyImage` and `VerifyMixed`. The caller binds the second to
       `origintxn.Recover` with the checkpoint in its evidence, which compares every
       session, answer, identity and open transaction with the journals.

     Without `Runs` the export and the import of a Machine without runs are what they were.
     Each kind of transfer refuses the image of the other, also a manifest with phase slots
     that comes without its mixed facts. A Machine with runs takes an ordinary transfer only
     at a base not below its frontier. `ImportedCheckpoint` gives the facts to whoever serves at A'.
     Refused by name, as defaults:
     - an ordinary slot that is still open behind a run, `BUSY`. It is not carried as a claim:
       its choice may be durable, and then a later recovery counts the slot in this authority,
       with another history digest than the one at the cut that the successor's grants name;
     - an export of a Machine with runs that gave out none behind an earlier authority
       (`UNSUPPORTED`), so also after a first run that was taken back. What that authority left
       is in no image of this one.

     Handoffs may follow each other, also behind a takeover (2026-12-27): the proof of 5c
     then covers each authority before the cut.

     Limits. Only `VerifyMixed` sees that old A answered more after its export, so whoever
     wires this binds it to the sealed journals and to nothing less. The kind-20
     manifest still wants an image without `Decisions` and has no 3.5 image, so nothing here
     goes over the wire.
   - *5e, the start:* a recovery that begins at a proven checkpoint and reads nothing below it.
     Built (2026-12-27, off, no caller): [part 11](11-start-at-a-checkpoint.md).
   The key (part 6, item 8, 4d-6) needs 5a to 5c.

Decided: G-13 stays at option (a) (owner, 2026-12-26, by the standing rule; item 2); a recovery
without an origin's disk waits, and A's certificates alone never let it go on (owner, 2026-12-26,
O1). Defaults taken: A's certificate decides a slot whose choice the origin's journal lost, with
its outcome, if that origin's sealed disk is there, and a grant without a certificate waits; the
first recovery's end of an authority stands for every later one (O3); no checkpoint inside a run; a repeat below a trim is refused by
identity (K2); an ordinary write behind a transaction that is still open after the recovery's
aborts is refused by name (V1).

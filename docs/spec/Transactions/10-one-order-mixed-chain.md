# Cross-volume transactions, part 10: the recovery of a mixed chain (r15 slice 5)

> **What:** how a successor recovers a chain that holds phase slots and ordinary writes of every
> origin, and what a checkpoint of such a chain carries. **When:** before changing
> `origintxn.Recover`, the successor's images, `Machine.ExportTransfer` or the closure's checkpoint.
> **Sections:** 1 what is refused today; 2 how an ordinary slot of another origin is decided; 3 the
> successor's view; 4 the one baseline; 5 the checkpoint; 6 what stays refused; 7 the steps.

Status: text of 2026-12-25, decided under the owner's delegation; nothing of it is built. It fills in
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
   - *A certificate against O's journal:* if O's journal can be read and has another choice than
     the certificate names, or none, the recovery is refused as a contradiction, `STALE`.
   - *Two choices for one grant* are refused as a contradiction, `STALE`, as for an own write.
   - *A COMMIT without a result:* the successor computes the effect again under the same
     operation identity, from what part 9, item 2 names for an own write, and with its refusal: a
     write whose bytes are nowhere while the choice is COMMIT is refused, `UNAVAILABLE`.
   - A client that waited at O hears a doubt, never an answer that the recovery did not prove.
3. **The successor's view.** `Recovered.Effects` already puts transactions and A's own writes into
   the one order of the closure, and the successor applies them over the first baseline. The
   writes of the other origins join that list by their place, with nothing else changed. The table
   of answers of the successor gets every such operation, so that a repeat is refused by its
   identity and done no second time, as part 9 decided for own writes. An ordinary write behind
   the claim of an open transaction stays refused, whoever its origin is: a run holds the closure,
   so the evidence cannot show one, and nothing is built over evidence that does.
4. **The one baseline.** The successor's base is the first baseline with every effect of item 3
   applied, and its generation is not below the highest serial that any frame of any predecessor
   speaks of (`runStart.base`, as today). A base that is offered from elsewhere (a checkpoint of
   the closure, item 5) is taken only if the recovery proves that it is that same state at a place
   in the order: the effects before that place are then skipped and not applied twice. Until item
   5 is built there is no such base, and the refusal of today stays.
5. **The checkpoint.** A checkpoint of the closure covers the chain up to a place in the one order.
   - It is cut only between slots, and never inside a run: a run holds the closure until it ends,
     so the place of a checkpoint is before a run's first slot or behind its last.
   - What it must carry beside the image of today: the transactions that are open at that place
     (none, by the rule above), the terminal outcome of every transaction below it that a client
     may still ask for, with the answers table, and the highest serial of each authority below it.
     With that a recovery reads the journals from the checkpoint's place on and no longer from the
     first baseline, and a journal may be trimmed below it.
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
   - *5b, the successor's view:* item 3 in `fsservice.RecoverTransactions` and the node's
     `recoverRuns`: the effects, the answers table, and the images compared bit by bit with what
     the old A showed.
   - *5c, the checkpoint carries a mixed chain:* item 5 for the closure's checkpoint and the
     recovery from it; then the trim below it.
   - *5d, the handoff:* item 5 for `ExportTransfer`.
   The key (part 6, item 8, 4d-6) needs 5a to 5c.

Open, with the default taken: whether A's certificate alone may decide a slot whose origin's disk
is gone (default: yes, with its outcome, since the slot was selected and shown; a grant without a
certificate waits); and whether the checkpoint may be cut inside a run (default: no).

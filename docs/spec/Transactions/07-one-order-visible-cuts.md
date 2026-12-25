# Cross-volume transactions, part 7: which cuts count (r15 slice 4d-4e)

Status: text of 2026-12-25, built the same day and off: all of it is behind `RoleConfig.runs`, which no daemon
sets. It fills in "phase cuts" of [part 6](06-one-order-joining.md), whose words it uses, and is decided under
the owner's delegation. Item 7 names the test of each sentence.

A *cut* is a slot with the certificate that selected it. A reader learns one from a `READ_REPLY`, an origin from
`PUBLISHED`, any node from A's manifest. It names it as `AtLeast` of its next read. A's *published log*
(`PublishedLog`) says which cuts may be named. A cut that is not in it is refused `INVALID` and gates nothing.

1. **What the log is.** RAM of one launch of A under one authority. No sync writes it, and no journal, checkpoint or
   other node has it. It proves nothing about a slot: the chain in the journals does. So a power cut ends the whole
   log, at whatever step it comes. A second install of the same authority in the same process keeps it.
2. **Which cuts are in it.** Those that the view shows or showed, and at most one that it is about to show.
   - An ordinary write has one: its own certificate.
   - A transaction has one: the certificate of its `COMPLETE` with the outcome COMMITTED. This is the one step at
     which it becomes visible, for all volumes together.
   - All other phase slots have none: session, affinity, claim, bind, prepare, decision, install, a `COMPLETE` of an
     ABORT, result, retirement. The order goes over them, so serials of the log have gaps. No reader hears of such a
     cut, and one that is named is `INVALID`.
   - The entry of a transaction has the cut alone, for ever: there is no result of an origin to answer again. An
     acceptance of an ordinary write that names its serial is refused, and no `PUBLISHED` is made of it.
   - A view that showed transactions alone has published no write: once it is released, a later install of this
     process may still begin from what `Recover` proves, as before. The refusal of a second view after a published
     write stays for ordinary writes, which the recovery does not read yet.
3. **The marks of a cut,** in this order, all under A's one stream lock:
   - *noted:* the log has it, the view does not show it yet. A comes here with a transaction only when `COMPLETE` is
     protected. A manifest may name the cut from here on; with runs no checkpoint is made yet (item 6), so today
     none does. A read is refused: the gate of the view is shut for a transaction, and a reader behind an ordinary
     cut that it names is held (`ErrReadBehind`).
   - *shown:* the view shows it. Only now is there a reply that names it, and only later does a message of the
     next slot leave, so nobody can name a cut that the log does not have.
   - *taken back:* the view refused, so the log forgets it. An ordinary slot may be tried again. For a transaction
     the service fails for good and the gate stays shut: `COMPLETE` is protected, so only `Recover` goes on.
4. **What counts after a power cut of A.** The new authority starts with an empty log.

   | The power goes | What the next authority does with the transaction | May somebody have seen it? |
   |---|---|---|
   | before the COMMIT decision is durable | it aborts it, or the client asks again | no |
   | from there to *noted* | it finishes it, once, and shows it under a cut of its own | no |
   | between *noted* and *shown* | the same | its cut in a manifest, never its effect |
   | after *shown* | the same, or it has it in its base already | yes |

   - *What was seen stays true.* An effect that a reader saw is in the base of the new authority, or the decided first
     run brings it, and until that has ended nobody reads (part 6, item 3). No read goes back behind it.
   - *An old cut does not count.* It names another authority, so it is `INVALID` with every successor, also if its
     transaction is there. It gates nothing: the same reader may ask without it at once.
   - *No old cut is taken over.* What `Recover` proves makes a base, not an entry of the log. The first cut of the
     successor is that of the first write or transaction that it publishes itself. Until then a read is refused for want
     of a cut, as under each new authority.
   - A cut that was only noted, and one that was taken back, count for nothing anywhere.
   - A power cut of B or C changes nothing in the log.
5. **A view that stays reserved.** An install, or a stop of the role, can come while a transaction has the view. Its
   service then ends and nobody in this process can finish it, so the view stays reserved and does not close. No later
   install in this process can make the node A again, under no authority. The status says `WAITING(restart)`, with the
   transaction, whether its COMMIT is decided, and that a new start and a new authority recover it from the disks.
   The refused install says the same. It never ends by itself, and the node may still be B or C.
   - *Decided* is what the process was told: an INSTALL of the COMMIT is protected, or the transaction was adopted
     as a COMMIT. Else the status says that it was not told, and that the disks say it. It never says "not decided".
   - A takeover that stops A's rights ends the service too, and the status begins there, before any install
     ([Takeover, part 14](../Takeover/14-the-rights-of-a-serving-node.md#the-transaction-service)).
   - The status is `Replication.RestartWait`. No loop of a daemon reports it yet; a daemon logs the refused install.
   - A closure that is held for published claims alone has no such status: a retirement can give it back.
6. **Not here:** the checkpoint and the snapshot, which refuse a chain with phase slots (4d-6), and a log that a
   reader of an earlier authority could go on with.
7. **Tests** (`internal/normalnode/published_cuts_test.go`, and for item 5 `run_service_test.go`). The first of
   item 2 and all of items 3 and 4 were red against a product that showed a transaction without noting its cut.
   - Item 2: `TestTheLogHasTheCutOfACommittedComplete` compares the log with A's journal, slot by slot;
     `TestNoPublishedIsMadeOfATransactionsCut`.
   - Item 3: `TestACutIsNotedBeforeItIsShown`, for a view that shows and for one that refuses.
   - Item 4: `TestCutsCountAfterAPowerCutAtEachSync`, `...AtEachMessage` and `...AtEachMark`, alone and with B. A
     reader's last read is taken from the RAM of the dead A. They cut every seventh sync or message;
     `HOMELABFS_ALL_CUTS=1` takes each. `TestThePowerOfAnotherNodeLeavesTheLog`.
   - Item 5: `TestAnInstallEndsTheServiceInItsBarrier`, `TestTheStatusNamesAViewThatStaysReserved`.
   - Not shown by a test: a manifest that names a noted cut, for none is made with runs, and the row "before the
     COMMIT decision is durable" beyond this: no reader saw the effect, and each answer that was given stays.
8. **Conditions of the review of 4d-4d** (PASS with conditions, 2026-12-25; `REVIEW-r15-4d4d-look.md` on the branch
   `r15-review-4d4d-look`). The two that were open at 4d-4e, B2 and E2, are done with slice 4d-4f; what they
   are about stays out of reach of a daemon all the same.
   - *B2, done with 4d-4f: a cache domain that is silent in `Clean`.* `Clean` gets a context, and the gate does
     not trust the domain to keep it: it asks beside the stream lock and waits for the answer, for the end of the
     roles, or for `CleanLimit` (one second if none is given), whichever is first.
     - *A domain that did not answer is never taken as clean.* The run is refused `UNAVAILABLE` with
       `WAITING(run-room)` and the domain's name, before it has a slot, so nothing was written and the one who
       asked may ask again. No answer is not an answer: the gate cannot tell a domain that is slow from one that
       holds dirty data and hangs.
     - *A late answer is thrown away, a clean one too.* It speaks of a time before, about a run that never began.
       While the question is open, each further transaction is refused at once and the domain is not asked a
       second time by this gate. After the answer the next transaction asks anew.
     - *An install does not wait.* The release of the roles ends the gate before it takes A's stream lock. A run
       that waited for the domain is refused, the lock is free, and the install goes on. A domain that does not
       keep its context stays in its call, once per gate at most; the gate of the next authority may ask it
       beside that call, as the next service may ask a barrier that is still in the old one. Such a domain breaks
       its word, and the status names it at each transaction.
     - Ordinary writes do not ask `Clean`. They wait behind a transaction for at most the limit.
     - `TestAnInstallDoesNotWaitForADomainThatIsSilentInClean`, `TestADomainThatDoesNotAnswerIsNotClean`,
       `TestALateWordOfADomainIsThrownAway`; `TestLook4d4dAnInstallBesideADomainThatIsSilentInClean` reports it.
   - *E2, done with 4d-4f: the look of an install is old if anything was installed since.* The look (`beginRuns`)
     is before the lock of the Replication, since it reads. It notes the install generation of the Replication
     under the lock, behind the release of the old roles, and the install compares it under the lock again.
     - *Nothing was installed since:* the node had no roles in between, so nothing was written behind the look,
       and it is installed.
     - *The very same authority was installed since,* by a call beside this one: that call's look was not old,
       by this same rule, so this one is a second install of the same authority and its own look is dropped.
     - *Anything else was installed since,* or the authority that was installed at the look is not any more: the
       install is refused `STALE` and changes nothing. What is installed now stays and serves; this refusal is
       not one that leaves the node without an authority. The caller installs again, and then the roles go
       first and the look is new. So an authority that a control plane called ended too early, and that
       answered a write between the look and the lock, keeps that write: the second look reads it from the disk.
     - The node does not judge the evidence here. A control plane that calls a living launch ended is still
       wrong, and what it costs elsewhere is not cured by this: only the node's own look is.
     - `TestAnInstallComparesItsLookWithWhatWasInstalledSince`, `TestTwoInstallsOfOneAuthorityBesideEachOther`;
       `TestLook4d4dAnAuthorityThatWritesBetweenTheLookAndTheInstall` reports it.
   - *O1 and C1, done with 4d-4e.* A refusal of the recovery says what to do, that no directory may be emptied, and
     that the node has no authority now; it no longer stands behind the advice of new, empty directories, and the
     look at the disk knows a phase fragment (`TestARefusalOfTheRecoverySaysWhatToDo`).
   - *M1, done.* The review's tests are on the branch of 4d-4e, and catch both mutants.
9. **Conditions of the review of 4d-4e** (PASS with conditions, 2026-12-25; part 2 of the same review; its tests
   are `review_4d4e_look_test.go`). Two are open, each with the time by which it is due.
   - *O2, done with 4d-4f.* The refusal for a B that lives says: seal it, do not stop it. Ending B can lose the
     only copy of an end of A's journal that was cut off, and the volume then stays refused for good. The refusal
     behind a B that ended without a seal no longer asks for what B sealed of its RAM, and says what that means
     (`TestLook4d4eEndingBInsteadOfSealingIt`, whose rule changed with the text: it asks for the new words).
     A recovery from A's disk alone trusts each sync of A: only a copy on another disk shows a disk that lied.
   - *N1, open. Due before anything trusts `Coverage.Visible` of A as a cut to read at.* A manifest that is made
     between the note and the view names the noted cut as visible: the coverage reads the newest cut under the
     lock of the Replication, not under A's stream lock. If the view then refuses, a peer was told a visible cut
     that never was. A read that names it is `INVALID` and gates nothing.
   - *V1, open. Due before a Replication with runs can be given a second volume.* The look of an install skips
     the volumes of other closures. After transactions alone, an authority of this closure that names another
     volume passes the look as a first one; only the committed store refuses it (`STALE`).
10. **Condition of the review of 4d-4f** (PASS with a condition, 2026-12-25; part 3 of the same review; its tests
    are `review_4d4f_look_test.go`). N1 and V1 stay open.
    - *T1, open. Due before a daemon builds a cache domain for runs.* A transaction waits for a domain's word
      for up to the limit (one second if none is given) with A's stream lock, so every write of A waits with it.
      A domain that is slow, not silent, costs that again for each transaction that comes after its late answer.
      The limit is chosen there, or the domain is asked before the stream lock is taken.

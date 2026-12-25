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
   `r15-review-4d4d-look`). Two are open, each with the time by which it is due. Until then what they are about
   stays out of reach of a daemon.
   - *B2, open. Due before a daemon builds a cache domain for runs.* An install still waits, with the lock of the
     Replication, for a cache domain that is silent in `Clean`: `Clean` has no context and is asked under A's stream
     lock, which the release of the roles takes. Only the barrier is cured (B1).
     `TestLook4d4dAnInstallBesideADomainThatIsSilentInClean` shows it.
   - *E2, open. Due before anything but a test hands evidence in (slice 4d-4f).* The look of an install
     (`beginRuns`) is taken before the lock, and nothing compares it with what was installed since. With true
     evidence the look is refused. With a control plane that calls a launch ended too early, an answered write is
     missing without an error. The node can see it itself: the evidence names its own launch as ended, and the
     generation changed. `TestLook4d4dAnAuthorityThatWritesBetweenTheLookAndTheInstall` shows it.
   - *O1 and C1, done with 4d-4e.* A refusal of the recovery says what to do, that no directory may be emptied, and
     that the node has no authority now; it no longer stands behind the advice of new, empty directories, and the
     look at the disk knows a phase fragment (`TestARefusalOfTheRecoverySaysWhatToDo`).
   - *M1, done.* The review's tests are on the branch of 4d-4e, and catch both mutants.

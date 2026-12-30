# Cross-volume transactions, part 13: what goes behind an agreed start (r15 slice 6e3)

> **What:** when a node removes old starts, old evidence of takeovers, and the journals and copies
> of the authorities before the one that runs; and what a recovery reads of those.
> **When:** before changing `keepstore/drop.go`, `retention_ended.go`, what `diskLook` skips, or
> before anything new reads a start, a takeover or a journal of an authority that is over.
> **Sections:** 1 the rule; 2 starts; 3 takeovers; 4 journals and copies; 5 what a recovery
> reads; 6 what is left.

Status: 2026-12-30. Built, off by default, in Go only. No daemon sets `runsConfig.starts` or a
`startLeaser`. [Part 12](12-a-checkpoint-while-a-runs.md), items 13 to 17, has what this rests on.

1. **The rule.** Each node removes by its own store and asks nobody, as in the trim (part 12, item
   17). All of it needs a start of the installed authority of which this node noted that every node
   keeps it: the *agreed start* here. Without one nothing goes.
   - *Why the word of one node is enough.* A node notes a start as agreed when A's question for the
     next one names it, and only then does it prove that next one and answer (part 12, item 15). So once a start S is agreed, every
     node of the authority has noted the one that S was proven from, its *base*. Each recovery begins at the
     last agreed start of all stores that are handed in, so at the base of S or later. Each later authority goes
     on from the start that its takeover began at, so from there or later too.

2. **Starts** (`Starts.DropOld`). The agreed start and its base stay, and all that the store got
   behind the base. What came before goes: the notes, the starts, and the parts that no other start has.
   - *The start that a takeover began at* stays as long as that takeover can be tried again. It is the base of the
     first start of the new authority, or lies behind that, so it goes with the second one that is agreed. By then
     A and B have frames of that authority on their disks, and a node with such frames is refused a second begin.
   - *A node behind a takeover* takes the start of its record for agreed (part 12, item 15). Once an
     agreed start of the running authority is there it does not ask for that one any more.
   - *The order.* A store first notes durably at which number it begins (`begins.note`), then it unlinks. A power cut
     leaves the store of before or that of behind, and the next removal ends the work. The notes of what is agreed go before the
     starts, and the starts before their parts. A first record that is gone without that note is a loss, as before
     (`ErrCorrupt`), and so is a note without the record that it names.
   - *The trim that began under a start which is gone.* A release takes two passes under one name (part 12, item
     17). The pass keeps the name that is in the release, and rests on the agreed start of now alone, which is
     the one it reads whole. So it needs no old start. In a release and its anchor the name of a start is only a label: the frames
     that go can lie above the cut of the start that is named.

3. **Evidence of takeovers** (`Takeovers.DropOld`). With an agreed start of authority X the records of the authorities before
   X go. That of X stays, since it says what the first baseline is and which authorities there were.
   - Nobody proves a start of an authority that is over: A goes on from an agreed start alone. None of
     them is tried again, since the control root decided X behind them.
   - A store that removed records refuses evidence for such an authority (`ErrOver`). It would else take
     another set than the one that it had. It still refuses a list of authorities that does not fit: the record of X
     has all those before.
   - Only what lies in front in the store goes. A record that came late, behind that of X, goes with
     the next authority.

4. **Journals and copies of the authorities before** (`retention_ended.go`), behind the trims of each round. A trim could not take them:
   it is bound to the epoch that is installed. With an agreed start no recovery reads any of their frames.
   - *Which.* Those of the authorities that the record of X names, each with an earlier epoch of a volume that X
     has. A directory of any other history stays. So does what was set aside in `torn-evidence`, `divergent-evidence` and the
     quarantine trees: that is for an operator.
   - *What holds them:* all that holds a trim and is not of the stream itself. Every category has to be surveyed. A pin on the journal
     or on the volume, a recovery hold, a window of frames, a start that cannot be read whole, a node that has a copy
     of the volume and is not in X. An own journal also stays if it has a replica policy, or a record of the snapshot
     barrier that the node's book does not have, or if it cannot be read whole; that is reported in each round, and the others go. An earlier journal of X itself that does not open stops it, as it stops the trims.
   - *As a whole.* The directory moves into `origin-reclaim-v3/` in one step, both parents are synced, and it is emptied there. So
     whoever reads journals finds one whole or not at all. The next round or start empties what a power cut left there.
   - *A mark for each authority* (`origin-reclaim-v3/ended-<hash>`) is durable before that, and stays. A trimmed journal has an anchor
     that says so, and one that is gone has nothing. So a recovery that is to begin before the end of
     that authority, or is handed no start, says `WAITING(start)`, and nobody takes it for a loss. A mark of an authority that
     the list of the recovery lacks refuses the list, as a journal of it would. The volumes of the authority are in the mark,
     and one of other volumes alone says nothing here. It ends with a sum, and one whose sum does not fit refuses too.
   - *The repair of a cut journal* (`journal-repair-tail`) asks every disk what it had and named, and a disk with a mark cannot
     say. So the scan refuses it by the mark's name, for good, as it refuses a disk with a trim that has no archive.
     On a node with transactions that is so from its first trim on.

5. **What a recovery reads.** One that begins at a start of X does not open any journal or copy of an authority before X, nor what was
   set aside of them. So damage there, a gap behind a resync anchor, or a removal that was cut does not
   hold it up, and those bytes do not count against the 256 MiB that it reads of one disk. Before, one damaged frame in a copy
   of such an authority blocked every takeover for good. In the authority of the start all of that still
   holds it up. A journal under none of the authorities is refused as before.

6. **Left.** A start for a node with a new store or one that was away, and a handoff behind a start (6e4). Until then such a node waits by name,
   and no new start is agreed with it (part 12, item 15). Whoever builds the first has to see that rule 1 holds for that
   node too: it has to note the base before it counts as one that keeps the start. Nothing removes the copies that a
   recovery kept (`keepstore.Store`).

Checked over three nodes with real trims: `TestTheJournalsOfAnEarlierAuthorityGo` (three authorities, each
recovery against the full replay of the untrimmed disks, and one without a start), `TestPowerCutInTheRemovalOfAnEarlierAuthority`
(the power of one node or of all goes before each sync), `TestWhatKeepsTheJournalsOfAnEarlierAuthority`,
`TestAJournalWithRecordsOfItsOwnStays`, `TestDamageBeforeTheStartHoldsNoRecovery`. Attacks: `TestReview6e3…`. The stores by
`TestOldStartsAreRemoved`, `TestAPowerCutInARemovalOfStarts`, `TestALossBesideARemovalIsRefused` and
`TestOldTakeoversAreRemoved`, with a power cut at each step.

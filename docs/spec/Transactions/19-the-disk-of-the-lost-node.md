# Cross-volume transactions, part 19: the disk of the lost node (r15)

> **What:** how a takeover of an authority with transactions goes on when `B` was started again, for example behind a power cut of all nodes:
> the journals of the lost node `A` as a file, and the record `SequencerJournals` (kind 35).
> **When:** before changing what `S4` takes for the word "kept", the command `takeover-journals`, or how `B` takes its file.

Status: 2026-12-31. Built, off by default, behind the keys of [part 17](17-the-key.md) and `all_origin_takeover`. *Decided under the owner's delegation; the owner may override.*

1. **The gap.** `B` keeps what it accepted of `A`'s own work in RAM alone, and each transaction is such work. A `B` that lives writes it into its journal before its report ([part 16](16-the-takeover-of-a-daemon.md), item 3).
   Until 2026-12-31 a restart of `B`'s daemon ended the volume for good, as the plan refused every takeover from then on (`TRANSACTION`). So did a power cut of all nodes. The files were on the disks, and nobody read the one that had them all: `A`'s.

2. **`A`'s disk has all of it.** `A` sends `B` a frame of its own work only behind its own sync, and answers a client only behind that. So all that `B` ever accepted is in `A`'s own journals, once `A`'s launch is over. It can have more: the choice of a last slot that `B` never saw. That one counts too, as nobody was told that it had no effect. A copy of `A`'s journal can bring the same choice.

3. **No set, but the copies made whole.** *Decided:* `B` gets each frame of `A`'s journals that its copies lack, *into these copies*, by the rules of the receiver, as if `A` had sent it.
   *Instead of* a set of kind 34 made of them: the frames would be on `B`'s disk twice, and the room of a report (256 MiB) counts both. `S2` brings them to `C` as any other copy, and a recovery already reads a choice in a copy of `A`'s journal.
   Then `B` says in its own journal that it has them all: one record `SequencerJournals` with the authority and the last frame of each journal of `A`'s launch. It is synced, copied to `C`, named by the digest of `S5`, and read again at each step.

4. **What the record proves, and who holds it to that** (`survey.Journals`). It is the word "kept" at `S4`, as good as a whole set.
   - *Only a node of `B` writes it*, in any launch, about the launch of the sequencer that the authority names, and only from a file of that launch's own disk. Of two such records the one that goes further in every journal counts: a person can have
     brought the file of an older state of that disk first. Two of which neither does are a contradiction.
   - *Each end is there*, in the journals that both nodes have behind `S2`, and no frame of that launch is behind one or in another journal.
   - *Nothing says that `A` had more.* Behind `S5` each statement of both reports is held against the ends. If one has more, `A`'s disk was set back, and what it did last can be missing: the attempt gets no digest, by the name of the journal, and the volume stays closed.
   - A set of an earlier launch that was cut off half way stays what it was: no set. Its frames are in the journals too.

5. **`takeover-journals` at the node of `A`**, with its daemon stopped (`normalnode/sequencer_journals.go`). It takes the lock of the journals, so that launch is over, and writes them to `<authority file>.journals-<SHA-256 of the authority>`: each frame behind its length, and the SHA-256 of all at the end.
   It needs no other node. It syncs the journals first, so nobody gets a frame that this disk can still lose. A journal that is shorter than its note leaves the trace of a loss, as at a start.
   - *An end that was surely cut off in a write* is no frame: that append never returned, so nobody got it. It is the rule of a node for its [own journals](../Takeover/13-building-the-messages.md#an-end-that-was-never-written).
   - *It refuses* a disk with the trace of a loss, journals that are shorter than the note of the last clean stop, an end that somebody set aside, one that can be damage of what was synced, and a node that is not the first of that authority.
   - The file holds data of the volume, so it is private (0600). A person deletes it behind the takeover.

6. **`B` takes the file** at its start or up to a minute after it came, before any takeover needs it. So nothing is closed for a file that is not good.
   - It reads all of the file first: the sum, the authority, the launch, and that each journal goes on without a gap from where the copy here ends.
     Then it holds the ends against *all that this disk says* (`survey.JournalsFit`), as a report reads it: its copies, what its own frames name, a set of kind 34 that was cut off half way, a record of before, and the beginnings of frames in its copies, also those that an open set aside.
     If something here says that `A` had more, the file is of a disk that was set back. Of a file that does not fit nothing is kept, and the log and the next try say why.
   - *Another file in its place* is taken at once, also behind one that was good: the right one can still come. One that has less than the record says is refused.
     *Never under an attempt that can be done already:* `S5` and all behind it stand on the copies as they were. So nothing of a longer file is kept once this launch made its report, or once this node has the recovery of the attempt that has its promise (`M4`; `chose`, `mayTake`).
     *The way out:* start the daemon of `B` again, then another attempt in the place of the old one, and **do not approve it before the log of `B` says that it has all journals of the lost node**; that can take a little over a minute.
     An attempt that is approved before that goes by the older file, and nothing tells that a write is missing (`TestReview8cTwoAttemptsChose`).
     A `B` that is started again between `S5` and `M4` takes the longer file, and the attempt ends by name, as its launch of `B` is over.
   - Until it is through, a long file can take minutes, and this node makes no report and opens no session. It has no role then.
   - Only a launch of `B`'s node behind the named one takes it. One that lives has its memory. A disk that lost frames once takes nothing.
   - *Room:* with what the file brings the work on this disk has to stay below the limit of a report, else nothing is taken: no later report could be made either.
   - *A cut:* each frame is synced, and the record comes last. The next launch goes on, and what is there already is held against the file (`TestACutWhileBTakesTheJournals`).
   - A launch that made its report already writes no more work, so it takes no file. It has to be started again.
   - A file that was written within the last two seconds waits, as somebody can still be copying it.

7. **The plan** names the command as long as a takeover would wait for it (`TRANSACTION`, part 16, item 7), at `B` and in the plan of `C`. Behind the record it counts the copies as they are then, and the record only if they end exactly where it says: a launch that was cut off as it took a longer file has to take it again.
   A node of a build that does not know the record is refused (`OLDER_BUILD`), before anything is closed.

8. **What stays refused or open.**
   - *`A`'s disk is gone too*, and `B` was started again: then nobody has it. That is a real loss, and the plan refuses for good.
   - *A person has to carry the file.* A running daemon of `A`'s node sends the journals of its earlier launches anyway once it is up. That `B` hears by a message that this was all would spare the file. Not built.
   - *A stands down for it:* only a stopped daemon gives its journals.
   - Only the beginning of a frame of `A` in a copy at `C` can show that `A`'s disk was set back by exactly that frame. `B` looks for it in its own copies, and nobody at `C`.
   - Whole frames at `C` that a set back disk of `A` lacks are found behind `S5`, so with the volume closed. The right file helps then too, as such an attempt chose nothing: `B` takes it when it is started again, and another attempt goes on (`TestReview8bTheRightFileAndAnotherAttempt`).

9. **Shown by** `TestThePairBeginsWithTheJournalsOfA` (the power of all three goes at any sync of `A`, and what was not synced is lost, kept or torn: each answered write and transaction is there), `TestADiskOfAThatWasSetBack`, `TestTheRightFileComesSecond`, `TestWhatIsNoFileOfTheJournals`, `TestTheRightFileBehindAnAttemptThatWasGivenUp`, `review_8a_*_test.go` to `review_8c_*_test.go` (also behind trims, and beside a part of a set),
   and with three real daemons and etcd (`daemoncli/takeoverjournals_linux_test.go`): a power cut of all three; a restart of `B` alone, before a takeover and within one; and the same behind a takeover, where the first node is the `B` of before.

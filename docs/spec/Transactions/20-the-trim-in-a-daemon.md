# Cross-volume transactions, part 20: the trim in a daemon (r15)

> **What:** how the daemons of a volume with transactions trim their journals below the agreed starts: what they survey, how much is left, and what bounds the rest.
> **When:** before lifting one of the exclusions of [the key](17-the-key.md), or changing `BelowStarts`, `JournalRoll`, `diskAhead` or `trimPause`.

Status: 2026-12-31. Built, on with `all_origin_transactions` and without a key of its own. *Decided under the owner's delegation; the owner may override.*
[Part 12](12-a-checkpoint-while-a-runs.md), item 17, has the trim itself, and [part 13](13-what-goes-behind-a-start.md) what else goes behind a start.

1. **Why.** A takeover makes a report of all that a disk has, up to 256 MiB (`record.MaxReportWork`), and refuses more (`REPORT`). No daemon trimmed, so a volume with transactions had no takeover any more once its journals had that much:
   behind some 4,400 changes of 12 KiB. *No key of its own:* a volume without the trim ends there, and nobody would want it off.

2. **What the daemon surveys** (`nothingElse`, `noHolds`). A start stands for the categories checkpoint, home, transaction and result. All others have to be looked at, or nothing goes. In a node with transactions none of them can hold a frame, as `startTransactions` and `checkTransactions` refuse what could:

   | Category | Why nothing holds a frame |
   | --- | --- |
   | replica, membership | The nodes of an authority stay the same, and a pass is only for the installed one. The next authority has journals of its own, and those of before go by [part 13](13-what-goes-behind-a-start.md), item 4, which wants every node with a copy to be in it. `all_origin_transition` and `_placement` are excluded |
   | catch-up, transfer | What a node of the authority lacks is held by its own receiver checkpoint, as in every trim. A resync, an inspection, `disk-fill` and a planned handoff are excluded |
   | snapshot, backup | A set is restored from its own snapshots, which have the start at its cut ([part 24](24-a-set-with-transactions.md)) |
   | point in time | It needs a checkpoint, and there is none |
   | recovery | A takeover reads a node's report and frames only behind a promise of that node, and then it has no pass. It begins at the later agreed start of the pair, and each node trims below its own ([part 16](16-the-takeover-of-a-daemon.md), item 6). A plan that reads while a trim runs says what it could not read, and asks again |

   **Whoever lifts one of these exclusions gives a survey for it here first.**

3. **What is left** (`JournalRoll`, `segment.OriginLimits.Roll`). A trim takes whole instances. Of each journal and copy up to one stays below the start's cut, and the open one. With 64 MiB each, three nodes can have 384 MiB that no trim takes.
   So a node with transactions leaves an instance at 16 MiB: at most 96 MiB stay. That is well above the largest frame (8 MiB).
   - *It is a wish and no limit.* What an instance may have stays 64 MiB, for every reader and every build. So journals of before open as they are, and nothing on the disk has a new form: an instance was always left early for a frame that did not fit.
   - *A write of a seal that was cut off* is no damage. A short seal counts as cut only if one was due there. That was so behind an instance that takes no further frame of 8 MiB; now also behind one
     that a writer with these 16 MiB can have left (`sealDue`): one of more than 8 and at most 16 MiB. An open instance that has more already, as of a build before this, goes on until it is full, so the size tells the two apart. Each reader and command goes by that constant, and not by its own setting. So no daemon may leave an instance at another size.
     A seal that was whole, with frames behind it, and that a fault of the disk shortened is refused as damage, as before.
     *Left:* the install of a checkpoint (a volume without transactions) seals at any size. If a kill cuts that seal in an instance of 8 to 16 MiB, and the frames then come one by one and not by a second install, the copy says of its origin that it had one frame more than anybody wrote. A takeover that needs that disk is then refused.
   - *It takes no room that is held back.* An early end uses up one of the 1,024 instances. So it happens only while more than half of them are left and while all that is held back (open slots, releases, receiver checkpoints, a run) fits behind it (`rollsEarly`).
   - *It helps B's pin too.* That counts whole instances. With 64 MiB as its bound and 64 MiB in an instance it was full each time that one was, though all nodes agreed on a start near its end (`TestThePinOfBIsNotFullWithSmallInstances`).

4. **What lies behind the agreed start** is bounded for A's own stream (48 MiB, [part 18](18-one-node-away.md), item 5), for B's pin and by slots. With one node away B's stream has the data of B's clients, and 2,688 slots of 16 KiB with what comes with them can be more than a report takes.
   *Added:* A makes no further start either once all journals and copies on its disk have 128 MiB behind the agreed one, counted as a report does, with 1 KiB more for each frame (`diskAhead`). Then its view fills, as at the other bounds, and it ends in the same way.
   Of these 128, the 96 of item 3 and what the view still takes a report has room.

   Journals of before with instances of 64 MiB count whole, so for a while no start follows one that is not agreed yet.

5. **The last certificate stays** (`certificatePin`). The promise of a takeover names the last certificate of a selection that the node has on its disk, and without one the plan says that the volume was never written.
   On a volume that nobody writes to, the agreed start can end one frame behind it. So each node keeps the instance that has it, in the journal of `A` and in each copy of that.

6. **How often** (`trimPause`, 5 s). A frame goes three passes after its start was agreed on: the note, the release, and the word of the others about the release. What waits counts for a takeover.
   Once A is lost no release is carried out any more, as A's word about it is missing: so what a pass did not take before stays until the takeover is over. Hence the short pause.
   *Measured* with three daemons on one machine, about 20 changes of 12 KiB a second: at most 60 MiB on a disk, while 266 MiB were written there in three and a half minutes, and then a takeover.
   What waits grows with the speed: it is what is written in about 15 s. A disk that takes more than some 10 MiB of journals a second can have more than a report takes at the moment in which `A` is lost. No daemon here is that fast.
   - A pass that takes something holds A's stream while it unlinks an instance and reads back what is left: writes wait for that.
   - *A trim that fails* (a start that cannot be read, an earlier journal that does not open) stops no write. `replication-lag` names it at each stream (`retention`), and the plan refuses at 256 MiB, as before.
   - A trim holds the lock of the own journal, so nothing in it may ask for the lock of the node: an install and each hello hold that one while they wait for the journal (`TestATrimWaitsForNoInstall`).

7. **What changes for an operator.**
   - `journal-repair-tail` refuses a disk from its first trim on (part 13, item 4). A node with a torn journal is replaced by a takeover.
   - A node whose disk is lost within an authority that trimmed cannot follow in it again (part 14, item 5): a takeover goes on without that node, and it is back under the next authority with the base. Until then every agreed start is that of before, so nothing more is trimmed. If it is the third node, that takeover is [one command at A](../Takeover/25-a-third-node-given-up.md), and A and B run on.

Checked with three real daemons: `TestTheDaemonsTrimBelowTheirStarts` (trims while clients write and plans run, a takeover, the lost node comes back, and the journals of the first authority go), all tests of a takeover with transactions, with trims all the time, and
`TestATakeoverBehindMoreThanAReportTakes` (`HFS_TRIM_LONG=1`, some minutes, with the limits of a daemon). In one process: `TestTheTrimOfADaemonBelowItsStarts`, `TestAStopsWhenANodeIsAwayForLong/disk`, `TestWhatATrimLeavesFitsAReport`, `TestRoll…`. Attacks: `TestReview9a…`.

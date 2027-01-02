# Cross-volume transactions, part 18: writing goes on while one node is away (r15)

> **What:** what A and B may forget once both keep a start, what waits until every node keeps it, and what a recovery then reads.
> Item 8: a third node that leaves within a write of its own, and when that stops all writing.
> **When:** before changing `normalnode/run_starts_voices.go`, `keepstore/drop.go`, `diskCopies.proven` or a bound of the starts.

Status: 2026-12-31. Built, off by default ([the key](17-the-key.md)). *Decided under the owner's delegation; the owner may override.*
[Part 12](12-a-checkpoint-while-a-runs.md), item 15, has how a start is made and proven; [part 15](15-memory-below-a-start.md) what the memory gives up.

1. **Why.** A's view, B's roles and the disks all let go only below a start that every node keeps. So with one node away a volume took about 60 changes and
   then none, though each write has its two copies at A and B. That was also the state behind every takeover until the lost node was back.

2. **Two kinds of start.**
   - *A pair start:* A and B keep it. Both disks have every frame below it, and each proved from its own what those say. Then A makes the next start from this one,
     A's view gives up what lies below, and B's roles forget it: B does so once its own digest is A's and the start is durable.
   - *An agreed start:* every node keeps it, and A noted that (`Starts.Agree`). Only this lets anything on a disk go: a frame, an old start, the evidence of an old takeover. Only here does a recovery begin,
     and only here does the next authority go on.

   So a node that is away holds the disks and not the memory.

3. **The questions.** A asks each node for the first start behind the last one that this node has, so one that was away proves all that it missed, one behind the other. The nodes are asked beside each other, so
   one that hangs does not hold B's answer. Each question names the agreed start of now (`OrderStart.Agreed`). The node notes that first and says so in its answer (`OrderStartProven.Agreed`).
   - *When A notes the next one.* Every node keeps it, **and** every node said that it noted the agreed one of before. So of any two nodes' agreed starts the earlier one is still kept by both,
     also if a power cut comes between a note and what it lets go. `Starts.DropOld` therefore keeps all from the last but one noted start on.
   - *The word of the note needs no later start.* Until a node said it, A asks it for the last start that it already has. Else B, with a full pin, could not get the frames of the next start before
     its pin moves, and that waits for this very word: a standstill (`TestTheWordOfANoteNeedsNoLaterStart`).
   - *Another digest* of any node ends the making of starts for this authority, also if A and B went on over that start meanwhile. The first word of a node for a start stands. What was answered stays: the journals have all of it from the agreed start on.
   - *The wire* (kinds 58 and 59) got these two fields in place, with no new number of features: no daemon in use ever sent them. A build of before cannot read the new form, and the session ends. So all nodes of a volume with the key run a build with it.

4. **The recovery.** B's seal lacks what B forgot below a pair start, and the recovery begins at an agreed one that can be far below. The frames are on B's disk, in its copy of A's stream: B forgot them only behind a proof that read them there. So the recovery
   completes the seal from that copy, up to the cut of the last start that any store handed in keeps and whose last frame at that cut the copy has (`diskCopies.proven`).
   - *Never more:* such a start needs A's result of each of its slots, and so B's acceptance. A frame behind that cut is only in the copy, and counts as before.
   - *Which stores.* A's or B's says how far that is. With C's alone, and C behind, a recovery that has A's disk and only B's seal waits by name; before, C's could be enough. That takes the loss of both other stores beside whole journals.
   - *The takeover of a daemon* ([part 16](16-the-takeover-of-a-daemon.md)) goes by the reports, which have each frame of the copies, so nothing changes there.

5. **The bound.** A makes no more starts once there are, behind the agreed one, 48 MiB of its own stream (B's pin of its copy, 64 MiB, begins there), 128 MiB of all journals on its disk (part 20, item 4), or 2,688 slots (a takeover takes 3,584 behind the start at which it begins),
   or starts that take half of what the store has free beside those of before. Then A's view fills, and says `NO_SPACE`; the report `WAITING(start)` says why and what ends it. It ends when the node is back, or
   a takeover goes on without it: for a third node [one command at A](../Takeover/25-a-third-node-given-up.md), and A and B run on. *Transactions stop too:* one without an effect takes slots and no room in the view, so no run begins that could end more than 3,200 slots
   behind the agreed start (`slotsStop`, `RunGateConfig.StopAt`). The writes that a view still takes then, some 60, fit below the 3,584. The store counts so for an authority that begins with the starts of one before in it: those go only once all nodes agree again.
   - B's pin holds its copy from the frame behind the agreed start's cut, not from the first slot that it still has in memory. If B's is set lower than A's, B's is full first; A then refuses writes, and nothing is lost. It has to be larger than one step from start to start (up to 32 MiB of a stream), or B never gets the frames of the next one.

6. **A takeover counts from the agreed start.** The plan took all slots since the authority began, as it knew only checkpoints, so it refused each volume with transactions behind 3,584 slots (`TOO_MANY_SLOTS`), also with all nodes there.
   Now it counts from the later one of the two nodes' agreed starts that is whole here (`planDisk.base`).
   A volume with more than 256 MiB of journals on one node is refused a takeover (`REPORT`). The daemons trim them so that it does not come to that ([part 20](20-the-trim-in-a-daemon.md)).

7. **What it does not cure.** B away: A's own work has no second copy then, so writing stops until B's network is back. If B is lost for good, one command at A makes C the partner, and A runs on ([Takeover part 23](../Takeover/23-a-new-partner.md#with-transactions)). A node that was started again is no member of this authority any more (part 17, item 6): the volume goes on without it, up to the bound, and behind it once [A gives it up](../Takeover/25-a-third-node-given-up.md).

8. **A third node that leaves within a write of its own.** A start needs the choice and the result of each of its slots from the origin's journal, on the disks of A and B. What happens depends on where C is cut off:
   - *Behind its result:* A has C's last frames in memory, and publishes the slot. C's disk may be the only one that has them. A writes them into its own copy of C's journal once C has no session (`copy_fill.go`, also for checkpoints), and **passes them on to B**
     (`run_gone.go`): the exact bytes on the bulk connection, which B's receiver takes behind what its copy has. So both can make the next start, and the volume goes on. A start keeps its form, and C sends the same frames once it is back.
   - *What may be passed on.* Only a node with starts takes frames of another creator there, only as B and only from A. A sends only its verified copy, from the end that B's receiver checkpoint names, and again on a new connection or if B does not confirm it within 5 s. Nothing below an agreed start is ever needed.
     The same if only the link between B and C is cut: C has a session with A then, and A passes on once B's copy stands still for 3 s.
   - *Before its result, with A's grant:* **all writing waits at once**, with or without transactions, since only C knows its choice, and the next slot stands behind this one. Clients hear `UNAVAILABLE`, and A reports `WAITING(slot-holder)`. An open sync of C does the same. It ends when this launch of C is back.
     A C that was started again is no member of the authority with the key (part 17, item 6), so then only a takeover ends it. Since 2027-01-01 that is [one command at A](../Takeover/25-a-third-node-given-up.md), and A and B run on. The same if A is lost before C is back. Behind both the volume serves again, with every write that a client was told of (`TestAThirdNodeEndsWithItsGrant`).
     A write of C passes seven messages between A and C, and a cut at any before the last one leaves the volume so. That is older than this part and stays: to go on without C, somebody has to decide for C, which only a takeover may.
   Before 2026-12-31 a cut behind the result ended the writing too, about 60 changes later.

Checked with three real daemons: `TestTransactionsWithoutNodeC`, `TestTransactionsBehindTheLastWriteOfC`, `TestAThirdNodeEndsWithItsGrant`, `TestReviewKeyCAwayAndBack` (up to the 48 MiB), `TestATakeoverWithANodeThatIsFarBehind`, `TestASecondTakeoverWithTransactions`. Over simulated
disks: `TestTwoNodesGoOnWhileTheThirdIsAway`, `TestAThirdNodeComesAndGoes` (at random, with power cuts), `TestAStopsWhenANodeIsAwayForLong`, `TestAStartIsAgreedOnceAllNotedTheOneBefore`. Attacks: `TestReviewAway…`.

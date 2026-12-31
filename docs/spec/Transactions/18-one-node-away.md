# Cross-volume transactions, part 18: writing goes on while one node is away (r15)

> **What:** what A and B may forget once both keep a start, what waits until every node keeps it, and what a recovery then reads.
> The gap that is left: a third node that leaves within a write of its own (item 8).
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
   a takeover goes on without it. *Transactions stop too:* one without an effect takes slots and no room in the view, so no run begins that could end more than 3,200 slots
   behind the agreed start (`slotsStop`, `RunGateConfig.StopAt`). The writes that a view still takes then, some 60, fit below the 3,584. The store counts so for an authority that begins with the starts of one before in it: those go only once all nodes agree again.
   - B's pin holds its copy from the frame behind the agreed start's cut, not from the first slot that it still has in memory. If B's is set lower than A's, B's is full first; A then refuses writes, and nothing is lost. It has to be larger than one step from start to start (up to 32 MiB of a stream), or B never gets the frames of the next one.

6. **A takeover counts from the agreed start.** The plan took all slots since the authority began, as it knew only checkpoints, so it refused each volume with transactions behind 3,584 slots (`TOO_MANY_SLOTS`), also with all nodes there.
   Now it counts from the later one of the two nodes' agreed starts that is whole here (`planDisk.base`).
   A volume with more than 256 MiB of journals on one node is refused a takeover (`REPORT`). The daemons trim them so that it does not come to that ([part 20](20-the-trim-in-a-daemon.md)).

7. **What it does not cure.** B away: A's own work has no second copy then, so writing stops until B's network is back. A lost B ends the writing until a takeover, which then needs the disk of A ([part 19](19-the-disk-of-the-lost-node.md)). A node that was started again is no member of this authority any more (part 17, item 6): the volume goes on without it, up to the bound.

8. **Open: a third node that leaves within a write of its own.** A start needs the choice and the result of each of its slots from the origin's journal. If C is cut off before A and B have the last frames of a write that A already gave a slot, A and B
   agree on no start behind that slot: *then it is as before this part*, about 60 changes and then `NO_SPACE`, with the report `no start for want of frames`, until C is back. Nothing is lost, and all goes on by itself then (`TestANodeThatLeavesWithinItsWrite`).
   A C that writes all the time will mostly leave so. It does not concern a volume behind a takeover: the lost node wrote nothing in the new authority. *The way to cure it:* A has these frames in memory, so it could write them into its own journal,
   from where each node has the same ones; a start then has to name them, as C's journal has them too, behind the start's cut. That changes the form of a start, so it is a slice of its own.

Checked with three real daemons: `TestTransactionsWithoutNodeC`, `TestReviewKeyCAwayAndBack` (up to the 48 MiB), `TestATakeoverWithANodeThatIsFarBehind`, `TestASecondTakeoverWithTransactions`. Over simulated
disks: `TestTwoNodesGoOnWhileTheThirdIsAway`, `TestAThirdNodeComesAndGoes` (at random, with power cuts), `TestAStopsWhenANodeIsAwayForLong`, `TestAStartIsAgreedOnceAllNotedTheOneBefore`. Attacks: `TestReviewAway…`.

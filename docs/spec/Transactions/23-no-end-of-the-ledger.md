# Cross-volume transactions, part 23: a volume that the ledger does not end

> **What:** why a volume takes no change any more after 32,768 of them (about 10,900 saves), why a larger number is no cure, and the
> steps that lift the limit for a volume with transactions. **When:** before changing the ledger of A's view, the table of operations
> in a start, A's table of answers, or how a node picks the ID of an operation.

Status: 2027-01-01. **All five steps are built**, for a volume with both keys (`all_origin_transactions`, `all_origin_nameless_end`), off by default. Such a volume has no last change any more;
32,768 is now how many changes may wait for the word of a node that is away. Every other volume ends as item 1 says. Items 1 to 3 are measured on the code before this part, with numbers that are calculated where it says so.

1. **What ends it.** A remembers the ID of each change that it ever granted, so that none is done twice ([the ledger](../../design/Core-client-ledger.md)). The IDs are random, so
   each needs an entry of its own. The daemon gives the ledger room for 32,768 (`ledgerLimit`). A save is three changes: create, write, rename. When it is full every change is refused for good, deletes too,
   and no restart or takeover helps, as the next A gets the same list. Reads go on.

2. **What grows with each change today,** on a volume with transactions, where starts and trims already take the journals, claims and frames away:

   | What | Where | For each change |
   |---|---|---|
   | The ledger of the view | memory of A, and its room to be recovered | 162 bytes, and about 650 to recover it |
   | The table of operations of a start ([part 12](12-a-checkpoint-while-a-runs.md), item 12) | disk and memory of each node, **written whole with each start**, so about every 32 changes | 48 bytes; its own bound is 2^20 |
   | The answers of A (`normalnode/answers.go`) | memory of A, none is ever dropped | 512 bytes |

3. **Why not a larger number.** It is one constant, but the cost of the second row grows with its square: up to today's limit the starts write about 0.8 GB of tables
   on each node, at four times the limit about 13 GB (calculated). A would reserve about 130 MB more memory for the other two rows. And the volume still ends, after some 43,000 saves.

4. **The idea: the highest one stands for all below it.** Nothing is forgotten. A node no longer picks a random ID, but the next number behind a part that belongs to this launch
   of its daemon: 10 random bytes, drawn once (so nobody begins a row again, not even under the same names), and 6 bytes of a counter that only grows (`normalnode/operation_ids.go`). Under both keys the ledger, the table of a start and the
   history of a recovery keep of each row only the highest number (`record.Operations`), and **each lower number counts as known**. So there is an entry for each launch of a daemon, and none for each change.
   - *Why that is sound.* A client has one worker, which draws the next number only when the change before has its answer or is given up. So no number that is still to take effect is below one that did. If one comes late all the same, it is refused (`Stale`), which is the safe side: a given-up change that does not happen.
   - *Gaps* cost nothing: a number that A refused is below the next good one.
   - *Objects* need no list of their own, as a new object has the ID of its operation ([part 22](22-removed-files.md), item 3).
   - *Transactions* have answers by session and number, and a session takes no number twice. So their changes and phases keep random IDs, and under both keys they are neither in the ledger nor in the table of a start.
   - *The form is that of before:* the table of a start has the same entries, only fewer. What differs is what an entry means, so the manifest of the authority says it (`operations=3` in its text), and from this build on a node refuses a manifest that it does not know.
     An older build does not look: its node joins, denies creates and ends the writing, as [part 22](22-removed-files.md), item 6 says. So all three nodes need this build first.
     The number goes up with each change of that meaning, so a volume that was made with both keys by a build of before (PR 191 or PR 210, the same day) begins anew. A recovery also refuses to go from a volume without rows to one with them.
   - *Tried first and dropped:* ranges "from a to b". The numbers that A refused made gaps, a successor could need more ranges than the view that runs, and then nothing would open the volume again (found by the review).

5. **The steps,** each with its own review, all off without `all_origin_transactions`:

   | Step | What | What has to be shown |
   |---|---|---|
   | 1, built | The IDs: one row in each launch for both clients of a node and for the calls that C passes on for A | no ID twice over restarts, two installs in one launch, and repeats in doubt |
   | 2, built | The ledger of the view keeps the highest of each row | equal answers to the old ledger over random histories |
   | 3, built | The table of a start and the history keep the same | the same digest at each node from every way of proving it; a build that does not know it refuses |
   | 4, built | A drops an answer below a start once every origin says that it has no call open there. The word goes with the answer to the start, in the field where B already said what it dropped (`OrderStartProven.Below`) | a call in doubt is told right or not at all, over sessions, trims, an outage of C and a takeover. **The riskiest step:** a dropped answer that was still needed is a client that hears an error for a change that was done. A reader that names an older cut must be served too |
   | 5, built with 2 | A used number also uses up all lower ones of its launch | no good change is refused with two clients, passed-on calls and lost sessions |

   **How A lets an answer go** (`CatchUp.dropAnswers`). All of this must hold for the slots before a number:
   - A and B keep a start at or behind it, and A's view gave up what lies below ([part 15](15-memory-below-a-start.md)). So no claim needs the answer as its proof, and the memory role holds none of the slots.
   - Each other node of the authority said so in its answer to a start: its origin has no grant before that number without the whole answer (`Origin.AnsweredBelow`). Each slot before a start is over, so none can be added later. The word is about the
     memory of one launch. A later launch of that node knows none of these calls, and asks for none.
   - A's own origin has none either.

   What can still come for such a slot: the same result once more, which was on its way. A says nothing to it, and the session goes on. Any other frame of it is refused, as before. A reader that names an older cut is served, as the view is beyond all
   of them; A no longer compares the certificate that it names. The newest answer always stays. No message has a new form. A build from PR 191 on refuses a manifest with another number. An older one
   does not look at it (item 4: all three nodes need this build first); if it joins all the same, its starts get other digests than A's as soon as a launch has two operations, and without a common start nothing goes.

   **What the limit is now.** The view takes no change while A has 32,768 answers (512 bytes each) that it must keep (`NO_SPACE`, `replication-lag` shows it). While all nodes are there, that is a few dozen. While one is away it says nothing, so each answer stays;
   but then the bounds of [part 18](18-one-node-away.md) come first, after some 2,700 slots. That holds for a third node that was [given up](../Takeover/25-a-third-node-given-up.md) and has not come back too, as the starts behind that takeover wait for it again. Once back, it says its word although it only keeps copies. A node that is there, and one of whose calls never ends, holds the answers
   up too, and then no other bound comes first. From 2,688 slots on A reports `WAITING(answers)` with the node and the slot; if that node is not away, a new session of it with A (a short cut of its network) or a takeover ends it. Its daemon must not be started again for that: with transactions it would be no member of this authority any more ([part 18](18-one-node-away.md)). It holds nothing else up: what B's memory roles gave up
   counts as soon as B keeps the start. The view also takes no more objects at a time than the next one has room for in its baseline; objects that ended do not count. Its memory (64 or 512 KiB) is full long before that, at over 1 KiB for an object.

   *Left:* a request of C that A had taken in, whose session ended before its turn, and that comes behind a later one can hear `ESTALE` in place of "not yet". It had no effect, and the file is fine (only read, never seen). `Stale` stays, as A says it
   of each known ID, also of one that took effect, and "not yet" would have the client do that again.

   Checked: random histories against the old ledger (`logicalview/ledger_rows_test.go`); random writes of A and C, transactions, starts of all nodes, power cuts and takeovers, where each start names one change of each launch and what was done in an
   earlier life does not come again (`TestNamelessHistoriesWithIDsInRows`); three real daemons over a takeover (`TestATakeoverKeepsTheRoomOfRemovedFiles`).
   For step 4, with room for 60, 150 or 200 answers in place of 32,768: PUBLISHED of a write of each node is lost, all agree on starts above it, and the three answers stay until a new session gives them (`TestAnAwaitedAnswerStays`, red without the
   word of the origins); random sessions, transactions, lost messages, trims and a second life (`TestRandomMixWhileAnswersGo`); late results and old readers (`answers_drop_test.go`); three real daemons with more changes than there is room for, before and
   behind a takeover (`TestChangesBeyondTheRoomForAnswers`: 55 answers after 294 changes). One long run with the daemon's own limits
   made 33,768 changes in three real daemons (an object is made, written and renamed over another one, in turn from A and B), then a takeover and 60 more (`TestAVolumeGoesOnBehindItsOldEnd`, `HFS_LONG_CHANGES=1`; 83 minutes on a machine with other load). A never kept more than
   72 answers at the eight looks. The heap of the three together was 19 to 51 MiB, in no order, and the disk of B had 4 to 12 MiB (2027-01-01). In three VMs with a Linux client:
   `TestLabTakeoverMountTransactionsThreeVMs` passes on this build, 49 rounds over a takeover of 8 min 28 s (emulated, 2027-01-02). The full race suite has not run on it yet.

6. **What it cost.** No message and no file got a new form. The manifest says what the entries and that field mean.

7. **What is the end now.** Nothing that grows with the changes. What is left: an entry for each launch and each transaction session, 4,096 `retire` commands in the life of one session (`MixedSession.Floors`; more would stop the starts, which nobody tried), 64 KiB (or 512) of files, and the journals of a node that is away ([part 18](18-one-node-away.md)).
   *Volumes with checkpoints* in place of transactions stay as they are: there the journals are never trimmed, so 256 MiB of them end a volume before or soon behind the ledger
   ([the bounds](../../design/Core-client-receipts.md#the-bounds)). They would gain from the rows only with a trim.

8. **What a person sees.** `replication-lag` shows how full the ledger is, and the log of A says so from half on. With both keys the way on is the node that is away, or a takeover or a restart of the cluster; without them a new volume, and a copy of the files.

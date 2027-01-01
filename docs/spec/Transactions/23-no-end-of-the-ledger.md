# Cross-volume transactions, part 23: a volume that the ledger does not end (in work)

> **What:** why a volume takes no change any more after 32,768 of them (about 10,900 saves), why a larger number is no cure, and the
> steps that lift the limit for a volume with transactions. **When:** before changing the ledger of A's view, the table of operations
> in a start, A's table of answers, or how a node picks the ID of an operation.

Status: 2027-01-01. **Steps 1, 2, 3 and 5 are built**, for a volume with both keys (`all_origin_transactions`, `all_origin_nameless_end`), off by default. Step 4 is not. So such a volume still stops
after 32,768 changes, but **no longer for good**: a restart of A's side or a takeover gives it as many again. Every other volume ends as item 1 says. Items 1 to 3 are measured on the code before this part, with numbers that are calculated where it says so.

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
   - *The form is that of before:* the table of a start has the same entries, only fewer. What differs is what an entry means, so the manifest of the authority says it (`operations=2` in its text), and from this build on a node refuses a manifest that it does not know.
     An older build does not look: its node joins, denies creates and ends the writing, as [part 22](22-removed-files.md), item 6 says. So all three nodes need this build first.
     A volume that was made with both keys by a build of before this step (PR 191, the same day) begins anew. A recovery also refuses to go from a volume without rows to one with them.
   - *Tried first and dropped:* ranges "from a to b". The numbers that A refused made gaps, a successor could need more ranges than the view that runs, and then nothing would open the volume again (found by the review).

5. **The steps,** each with its own review, all off without `all_origin_transactions`:

   | Step | What | What has to be shown |
   |---|---|---|
   | 1, built | The IDs: one row in each launch for both clients of a node and for the calls that C passes on for A | no ID twice over restarts, two installs in one launch, and repeats in doubt |
   | 2, built | The ledger of the view keeps the highest of each row | equal answers to the old ledger over random histories |
   | 3, built | The table of a start and the history keep the same | the same digest at each node from every way of proving it; a build that does not know it refuses |
   | 4 | A drops an answer below the agreed start once its origin says that it has no call open there. The word goes with the answer to the start, where B already says what it dropped (`OrderStartProven.Below`) | a call in doubt is told right or not at all, over sessions, trims, an outage of C and a takeover. **The riskiest step:** a dropped answer that was still needed is a client that hears an error for a change that was done. A reader that names an older cut must be served too |
   | 5, built with 2 | A used number also uses up all lower ones of its launch | no good change is refused with two clients, passed-on calls and lost sessions |

   **Until step 4** A's answers still grow by 512 bytes for each change, and A has room for 32,768 of them. So a view also counts the changes and transactions that it took since it began, and stops there (`NO_SPACE`, `replication-lag` shows it).
   It also takes no more objects at a time than the next view has room for in its baseline; objects that ended do not count.
   *Left:* a request of C that A had taken in, whose session ended before its turn, and that comes behind a later one can hear `ESTALE` in place of "not yet". It had no effect, and the file is fine (only read, never seen). `Stale` stays, as A says it
   of each known ID, also of one that took effect, and "not yet" would have the client do that again.

   Checked: random histories against the old ledger (`logicalview/ledger_rows_test.go`); random writes of A and C, transactions, starts of all nodes, power cuts and takeovers, where each start names one change of each launch and what was done in an
   earlier life does not come again (`TestNamelessHistoriesWithIDsInRows`); three real daemons over a takeover (`TestATakeoverKeepsTheRoomOfRemovedFiles`). One long run over 32,768 changes is still to come.

6. **How much is left.** Step 4, about one piece of the size of part 22. It needs a change of a message, so all three nodes need the same build.

7. **What would be the end then.** Nothing that grows with the changes. What is left: an entry for each launch and each transaction session, 4,096 `retire` commands in the life of one session (`MixedSession.Floors`; more would stop the starts, which nobody tried), 64 KiB (or 512) of files, and the journals of a node that is away ([part 18](18-one-node-away.md)).
   *Volumes with checkpoints* in place of transactions stay as they are: there the journals are never trimmed, so 256 MiB of them end a volume before or soon behind the ledger
   ([the bounds](../../design/Core-client-receipts.md#the-bounds)). They would gain from the rows only with a trim.

8. **Until then.** `replication-lag` shows how full the ledger is, and the log of A says so from half on. With both keys the way on is a takeover or a restart of the cluster; without them a new volume, and a copy of the files.

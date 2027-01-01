# Cross-volume transactions, part 23: a volume that the ledger does not end (in work)

> **What:** why a volume takes no change any more after 32,768 of them (about 10,900 saves), why a larger number is no cure, and the
> steps that lift the limit for a volume with transactions. **When:** before changing the ledger of A's view, the table of operations
> in a start, A's table of answers, or how a node picks the ID of an operation.

Status: 2027-01-01. **Step 1 is built, the others are not**, so the volume still ends. Measured on the code of today, with numbers that are calculated where it says so.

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

4. **The idea: the same list, written shorter.** Nothing is forgotten. A node no longer picks a random ID, but the next number behind a part that belongs to this launch
   of its daemon: 10 random bytes, drawn once (so nobody begins a row again, not even under the same names), and 6 bytes of a counter that only grows. The IDs of one launch then follow each other, and the ledger
   keeps them as *from number a to number b*. So it has an entry for each launch of a daemon and for each gap, and none for each change. What it answers is the same as today, to each question: known, or not known.
   - *Objects* need no list of their own where a new object has the ID of its operation ([part 22](22-removed-files.md), item 3).
   - *Transactions* are in the ledger under an ID made from the request, today a hash of it. It has to become one made from session and number, as the numbers of a session follow each other too: step 2.
     The phases of a transaction have IDs in a second row of the node, as the ledger never sees them.
   - *A gap* comes from a request that A refused: its number is used up, and nobody has it in the list. A client that is refused again and again between good changes makes as many gaps, and in the worst case the ledger fills as today. Step 5 closes that.
   - *Old volumes* can go on: a random ID is a range of one.

5. **The steps,** each with its own review, all off without `all_origin_transactions`:

   | Step | What | What has to be shown |
   |---|---|---|
   | 1, built | The IDs: one row in each launch for both clients of a node and for the calls that C passes on for A, and one for its transactions (`normalnode/operation_ids.go`). Nothing else changes | no ID twice over restarts, two installs in one launch, and repeats in doubt |
   | 2 | The ledger of the view keeps ranges; the limit counts ranges. Checkpoints and recovery states keep their form, and a view with them its limit | equal answers to the old ledger over random histories |
   | 3 | The table of a start keeps ranges for each launch: a new version of the table, and in memory too (`MixedChain.Identities`). Recovery, starts and takeover read both versions | the same digest at each node from every way of proving it; old tables; a build that does not know it refuses |
   | 4 | A drops an answer below the agreed start once its origin says that it has no call open there. The word goes with the answer to the start, where B already says what it dropped (`OrderStartProven.Below`) | a call in doubt is told right or not at all, over sessions, trims, an outage of C and a takeover. **The riskiest step:** a dropped answer that was still needed is a client that hears an error for a change that was done. A reader that names an older cut must be served too |
   | 5 | A used number also uses up all lower ones of its launch, so gaps go. It needs that the changes of one launch reach A in the order of their numbers, or that A refuses one that comes late. And A must know whose row it is, so that no node uses up the numbers of another | no good change is refused with two clients, passed-on calls and lost sessions |

   Steps 1 to 4 only help together, as each row of item 2 alone would end the volume or fill the memory. A test that lowers the limit to some 200 shows each of them in three daemons, and one long run goes over 32,768 changes.

6. **How much.** About five pieces of the size of part 22, of which steps 3 and 4 touch the formats and the takeover. Step 4 needs a change of a message, so all three nodes need the same build.

7. **What would be the end then.** Nothing that grows with the changes. What is left: an entry for each launch and each transaction session, 64 KiB (or 512) of files, and the journals of a node that is away ([part 18](18-one-node-away.md)).
   *Volumes with checkpoints* in place of transactions stay as they are: there the journals are never trimmed, so 256 MiB of them end a volume before or soon behind the ledger
   ([the bounds](../../design/Core-client-receipts.md#the-bounds)). Steps 1 and 2 would serve them too, but only a trim makes them worth it.

8. **Until then.** `replication-lag` shows how full the ledger is, and the log of A says so from half on. The way on is a new volume, and a copy of the files.

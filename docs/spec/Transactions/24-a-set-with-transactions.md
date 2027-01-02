# Cross-volume transactions, part 24: a snapshot set with transactions

> **What:** how a volume with transactions gets a snapshot set, how such a set is checked, and how the volume goes back to one (or3).
> **When:** before changing the snapshot barrier, the check of a set, or what an authority of a rollback begins from.

Status: built 2027-01-01, off by default: it needs `all_origin_transactions` with `all_origin_snapshot_holder`, and `all_origin_restored` for the way back.
One volume, as everywhere with these keys. The sets themselves are in [the barrier](../Backup-policy/02-restore-plan-and-barrier.md), the rollback in
[its design](../../design/Rollback-in-the-daemon.md).

1. **What stands for the checkpoint.** No published checkpoint can hold a transaction. But the nodes of such a volume agree on *starts* all the time
   ([part 12](12-a-checkpoint-while-a-runs.md)): each node makes the files at one slot of its own journals, all compare the digest, and each keeps it on its own disk in
   `transactions/starts` of its control directory. *Decided:* a set takes the start at its last slot, and builds no second kind of checkpoint. The record of the cut
   (`CUT`) names the digest of that start where it names a checkpoint else. Its format did not change.

2. **The cut** (`normalnode/run_snapshot.go`). The barrier closes the gate. No new transaction and no write is let in: a transaction gets `AuthorityUnavailable`, not claimed, so the same one can be
   asked again behind the set. What was let in before goes through to its last slot. Then A makes a start at that slot, also if none is due, and the set waits until B has it too, and each other node
   that has a session with A. *Decided:* a node that is away holds no set up, as it holds no checkpoint up; it only ends the set as `INCOMPLETE` once it was away for so long that no
   start is made any more ([part 18](18-one-node-away.md), item 5). Who finds another digest than A ends the set. No transaction is open at such a start, so a set never holds half of one.

3. **The trim** ([part 20](20-the-trim-in-a-daemon.md)) goes on behind a set. What a set is restored from is in its own ZFS snapshots, so nothing in the running volume waits for it. While the gate is closed
   no later start can be made, so nothing at the cut can go before the snapshots are there. The records of a set in A's own journal go too, once the node's book of sets has them
   (`CatchUpOptions.Snapshots`): a journal that kept them would never get shorter again behind the first set. So `all_origin_snapshot_holder` stays once there was a set: without it
   the daemon has no such book, and the trim stops at these records.

4. **The check** (`rollback.Check`, `restore.Validate`) takes the start from any received control directory: one whole copy is enough, and the digest says whether it is the right one. It compares
   the authority and the slot with the record of the cut, and looks for the last frame of each node's journal in the received journals: so files and journals are of one moment. A set whose
   every copy of the start is damaged or missing is refused. `snapshot pack`, `seal` and `rollback-plan` use the same check.

5. **The way back** is that of any volume: a new recovery generation in new, empty directories, and the old ones are shut. With transactions this is different (`normalnode/restored_runs.go`):

   | | Why |
   | --- | --- |
   | The new authority is like a first one: it has no transaction from before, and its base is the files of the set in place of the empty volume | At the cut nothing was open, so there is nothing to end |
   | The list of used operation IDs and all answers from before are left out | An ID of a write belongs to one launch of a daemon, and no launch from before the rollback can ask any more. Who asks for an old answer hears that the volume went back, also behind a later takeover. *For whoever gives another client a session for transactions:* its name has to have the recovery generation in it, as that of the command does |
   | `homelabfs transaction` takes a number only with `--generation`, the recovery generation that the number is of, and its numbers begin again at 1 ([part 21](21-the-command.md), item 10) | Its one session is for the life of a volume, and the new authority has nothing of it. A command of before the set that is given once more would be done twice |
   | A takeover behind it begins from the same files, as the first takeover of a volume begins from the empty one | All three nodes have the same base file, and its hash goes into the evidence of the takeover. That file stays as long as the authority file of the rollback does |
   | The plan takes nodes whose last frames are of transactions, if the authority of the set says that it has them | The set and the nodes have to be of one kind. A volume cannot change the key on its way back |

6. **A takeover beside a set** goes as without transactions: the next sequencer ends the set as `INCOMPLETE` before its first write, and then takes sets of its own.
   Its record of that end names one in the journal of the sequencer before, and so do the first two frames of a rollback. No slot rests on such a record, so the graph that a
   start is checked by leaves them out (`closure.withoutBooks`). Until 2027-01-01 it did not, and no start could be made behind one.

7. **What is still refused:** more than one volume; a set of a volume that began without transactions, to go on with them, and the other way round; a new disk (`disk-fill`) for a node of a volume that was rolled back
   ([Takeover, part 24](../Takeover/24-a-new-disk.md)). A set before the first change of an authority is refused, as without transactions: there is no cut to take.

Checked with three real daemons and a real etcd: `TestASnapshotSetHasTheTransactions`, `TestATakeoverWithTransactionsEndsAHeldSet`, `TestAVolumeWithTransactionsGoesBackToASet`,
`TestATakeoverFarBehindARollbackWithTransactions`, `TestARollbackByItsCommandsWithTransactions`, `TestARollbackOfAPackedSetWithTransactions`, `TestNoStatementOverADamagedStart`,
`TestAClosedVolumeWithTransactionsGoesBack` (behind a takeover, without the partner's disk), `TestTheTransactionCommandBehindARollback`, `TestCIsGivenUpBehindARollbackWithTransactions`, and the reviewer's `TestRvTxn*` ([report](../../reviews/REVIEW-or3-rollback.md#snapshot-sets-with-transactions)). The other tests
of a rollback pass with transactions too (`HFS_TAKEOVER_TRANSACTIONS=1`), but for those of a cold start and of `disk-fill`, which such a volume refuses. Over simulated disks: `TestASnapshotSetIsCutAtAStartOfAllNodes`,
`TestACutWaitsForEachNodesStart`, `TestACutIsOfOneInstall`.
In three FreeBSD VMs with real ZFS and a Linux client: `TestLabRollbackTransactionsThreeVMs` ([seen](../../design/Rollback-in-the-daemon.md#seen-in-vms)). `TestLabRollbackSetCutThreeVMs`: the power goes *within* the cut of a set, of A alone and then of the host with all three. Not tried: a disk that gets full then.

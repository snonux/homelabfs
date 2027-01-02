# Cross-volume transactions, part 17: the key (r15 slice 8)

> **What:** what `all_origin_transactions` turns on in a daemon, what it excludes, and why the conditions of
> [part 6](06-one-order-joining.md) (item 8, 4d-6) are met or fell away.
> **When:** before changing the key, or what runs beside transactions.

Status: 2026-12-31. Built, off by default; three real daemons over real connections run it in tests
(`internal/daemoncli/transactions_test.go`). Not for a volume that matters.
*Decided under the owner's delegation; the owner may override.*

1. **What it turns on.** `ReplicationConfig.Transactions` makes the roles with `runs` on every node (`normalnode/run_key.go`):
   A orders transactions beside the writes of B and C in one order, B keeps what A does in one, and every node keeps the starts that
   all agree on and what a takeover began from, in `transactions/` of its control directory. Without the key nothing of that is built, and no
   byte on the wire or on a disk changes (`TestTransactionWireChangesNoDaemon`).

2. **On every node, or on none.** A node with it offers and requires the message kinds of features 15, so it has no session with a node without it, and A
   then grants no write at all (`TestTransactionsNeedTheKeyOnEveryNode`). An authority made by `authority-first` says the setting, and a node
   with the other one refuses it. The first start marks the control directory (part 6, D1): **it stays on for that volume, and no node goes
   back to an older build.**

3. **What it brings with it.** The retirement of `all_origin_retirement` over agreed starts in place of checkpoints
   ([part 15](15-memory-below-a-start.md)), and its ledger. So a volume takes more changes than A's view has claims
   (`TestTransactionsGoOnOverAgreedStarts`: 192). Each node trims its journals below the agreed starts ([part 20](20-the-trim-in-a-daemon.md)).
   A full view answers a transaction with `AuthorityUnavailable`, not claimed, while the next start may still make room: ask again.

4. **What it excludes.** Checkpoints, retirement, and a resync or an inspection of a replica: no checkpoint holds a
   transaction (`errCutRuns`). Snapshot sets go with it since 2027-01-01, and a rollback to one ([part 24](24-a-set-with-transactions.md)). Of the mounts all but the plain one of item 9. Transition, accepted loss, emergency, placement and `trim` (of the older store): nobody tried them together.
   `all_origin_nameless_end` goes with it since 2027-01-01 ([part 22](22-removed-files.md)).
   `all_origin_takeover` goes with it, and then takes the place of `all_origin_retirement` ([part 16](16-the-takeover-of-a-daemon.md), item 10).
   The flags `--restart`, `--ordered-restart-port` and `--ordered-formation-dir` are refused too. `all_origin_readiness` alone is taken and leaves the volume
   closed, as it does without the key (`TestReviewKeyWithReadiness`).

5. **Who asks.** A caller in A's process (`Node.Transactions`), and a person at A with the command `homelabfs transaction` ([part 21](21-the-command.md)). No other node and no guest can ask yet. A takes no ordinary
   client calls, with the key or without.

6. **The end of B's pin needs no resync.** Part 6 and [part 9](09-one-order-own-writes-recovery.md) (item 4, P4) made the key wait until a checkpoint of A comes to B's
   disk. *Decided:* that condition fell away. A start that all nodes agree on ends the pin too (`pinEnds.withStart`,
   `TestAnAgreedStartEndsBsPin`), and a trim goes no further than such a start. The third reason, a disk that has to be replaced, stays open: in the first authority a
   new disk has no base to begin from ([part 14](14-a-start-for-another-node.md), item 5), so it means no later start and the end of the
   writing. *That is why the key is only for a volume whose data may go.*
   *What it costs:* while C is away the journals and B's pin (64 MiB) grow, and at a bound the writing stops ([part 18](18-one-node-away.md), item 5). A network outage heals. **A node that was
   started again does not come back in this authority: only a takeover makes another, and once B's daemon was the one that needs the journals of A, whose daemon has to stop for it ([part 19](19-the-disk-of-the-lost-node.md)). Without `all_origin_takeover` one restart of A or B ends the writing for good**
   (they are named by their launch), **and one of C does so at that bound** (`TestReviewKeyCStartedAgain`). What was answered stays on the disks.
   Until 2026-12-31 the writing always ended after about 60 changes with C away; it stops at once if C is cut off while A waits for its choice or result (part 18, item 8).

7. **Two faults that only daemons showed**, cured with the key: the look of a node with `runs` took the birth record of a journal for data of an earlier authority;
   and no second start came about once a receiver had noted that its copy ends with an acceptance of a slot of the first
   (`closure/behind.go`, `TestTheWordOfAReceiverBehindAStart`).

8. **New journals beside an old control directory** are refused at the install (`ErrEarlierData`), if `transactions/` keeps a start of another
   authority: it proves that the node held data. Otherwise no start of the new authority could be agreed on, and the writing would end after it had taken
   data (`TestReviewKeyOldStartsBesideNewJournals`).

9. **A mount beside transactions** (2026-12-31). `all_origin_nfs_lab` with `all_origin_nfs_lab_mount` goes with the key, on all nodes: NFS clients at A and at C, as in the [lab mount](../../design/Lab-mount.md).
   - *What it does.* The changes of a client are ordinary writes of C. A transaction (part 21) goes between them, and both mounts see it with their next call; the handle of a file that a transaction moved stays good. A client cannot ask for a transaction.
   - *Why no cache domain.* No node keeps data for a mount: each READ, LOOKUP and GETATTR asks A for its newest cut. So nothing has to be cleaned before a transaction, and T1 of [part 7](07-one-order-visible-cuts.md) is not needed for it.
     What the kernel of a client keeps is as old as behind a change of another client ([what a client sees](../../design/Lab-mount.md#what-a-client-sees-of-the-other-one)).
   - *Sync.* A sync of C goes into the one order as a barrier (part 5): it waits for an open transaction, and a transaction waits for it. Its frame lies in C's journal, and starts, trims and what A passes on to B (part 18, item 8) take it like the others. It counts as held at A until A's copy of C's journal has it.
   - *On the wire* such a node offers features 79, the 15 of transactions and bit 6 of the mount. It has no session with a node that lacks either.
   - *C is off the network for a while.* The volume can go on without C (item 6), so C has to find back to it: with the key the mount behaves as in [Over a takeover](../../design/Lab-mount.md#over-a-takeover). C's clients wait,
     C takes a new session with the same A, and goes on. A change whose answer was lost is told from A's table, also behind starts and trims that went on meanwhile, and is done once (`TestAnAnswerInDoubtBehindAStart`). A sync is asked for again. **The mount at A ends for good,** as its calls ran through C; its clients mount at C.
     What A passed on begins no change any more once its session has ended, so a write that A's client was told had failed never comes over a later one (`TestReview9nACallOfALandsBehindALaterOne`). One that had its slot by then still ends, before any later one.
   - *A cut in the middle of a change or a sync of C* stops all writing until C is back (part 18, item 8), and a client that writes without a pause has one open nearly always: 4 or 5 of 6 cuts met one. `status` and A's log say `WAITING(slot-holder)`, for a sync too, and it ends by itself with the outage (`TestReview9mCutInASync`).
     If C's daemon was started again instead, only a takeover ends it, for which A is stopped (part 18, item 8).
   - *Excluded still:* the M1 export (numbered requests), a C that was started again, and the large volume. Removed files keep their room unless `all_origin_nameless_end` is set too ([part 22](22-removed-files.md)): without it some 25 rounds of a client that makes, renames over and removes files fill the 64 KiB of such a volume for good (`NO_SPACE`).
   - *A takeover under the mount* goes with `all_origin_nfs_lab_takeover` beside the two keys of a takeover ([part 16](16-the-takeover-of-a-daemon.md), item 11). Without that key a lost A ends the volume's mounts for good, as C's waits for the same A.
   - Checked with three real daemons and NFS clients over TCP: `TestAMountGoesWithTransactions` (three times what a view has room for, a transaction behind each eighth change), `TestASyncMeetsTransactions` (both at once), `TestTransactionsBehindTheLastSyncOfC`, and with B away for moments `TestReview9mBGoesAwayForAMoment`.

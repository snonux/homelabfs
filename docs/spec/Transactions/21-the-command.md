# Cross-volume transactions, part 21: the command (r15)

> **What:** `homelabfs transaction`, the first way to ask for a transaction from outside A's process: who may, what makes asking again safe,
> what each answer means. **When:** before using it, or before giving a mount or another node a way to ask.

Status: 2026-12-31. Built, off by default with [the key](17-the-key.md). *Decided under the owner's delegation; the owner may override.*

```text
homelabfs transaction --config FILE --volume UUID --number N rename [--replace] FROM TO
homelabfs transaction --config FILE --volume UUID --number N link FROM TO
homelabfs transaction --config FILE --volume UUID --number N status|cancel|retire
```

Once the volume went back to a snapshot set, each of them needs `--generation UUID` too (item 10).

1. **Where and who.** At A, over the private admin socket (`all_origin_admin`), for the daemon's own user only, as every control there. Any other node says that it is not A.
   The transaction has the rights of that user in the volume. The audit log has each request with its paths before anything is done, and its outcome.
   A server has the operation only with `all_origin_transactions` (`admin.Config.Transact`).

2. **The number is the caller's**, from 1 on, one for each transaction of the volume. The same command with the same number is done once at most and has the same answer, also after a crash
   of the caller, and at B once B is A behind a takeover (`TestTheTransactionCommandBehindATakeover`). So an unknown outcome is cured by running the same command again, and never by a new number.
   Another command with a used number is refused (`number_taken`). A number more than 1,024 above the ones that were given up is refused too (`number_too_far`), as no `retire` could ever reach it:
   256 dates or random numbers would end the transactions of the volume for good. The numbers that were given up only grow, so a number that was once taken never becomes too far.

3. **One session for all** (`transactSession`). A volume has room for 16 sessions in its whole life, as closed ones count for good. A command that made one for each run would use them up on the first day.
   So all runs share one, whose name comes from the cluster and the volume (and behind a rollback from the generation, item 10), and the numbers alone tell the transactions apart.
   *What it costs:* two people or scripts have to agree on their numbers. If they do not, the second one is refused, and nothing is done twice or in place of another.

4. **Old answers.** The service keeps at most 256 of them, over all sessions; then it refuses new transactions with `no_room`. `retire` gives up all numbers up to N, at most 1,024 in one call, and is `pending` while one of them is not decided.
   A number that was given up is `retired` for good: nobody does it again, and nobody says any more what became of it. *Not done by itself:* only the caller knows which answers it has read.

5. **The answers.**

   | State | Meaning |
   | --- | --- |
   | `committed` | Done and durable. `object` is what was moved or linked |
   | `refused`, claimed | Nothing was done, and this number keeps that answer. With `number_taken` the number belongs to another request |
   | `refused`, not claimed | Nothing was done. With the reason `unavailable` the same command can still go later; the command itself tries for up to 29 s, as a full view gets room with the next start. With `no_room` it can go behind a `retire` |
   | `aborted` | It had begun and was taken back, for instance by `cancel` |
   | `pending`, `unknown` | Not decided, or not known here. Run the same command again |
   | `retired` | The number was given up |

   A rename or link that is not `committed` ends with an error, for a script; so does a `retire` that did not come about. `status` starts nothing but the session, if the volume has none yet.

   Nobody hears "nothing was done" only because nothing can be asked now, for instance at an A that has started without its partner: an earlier run of the same command may have done it, so that is `unknown`.
   If it stays `unknown` with `no_authority`, the status of A may say why: `transactions.off` in `replication-lag` is there once no transaction begins any more before a new authority ([part 6](06-one-order-joining.md), item 3).

6. **One at a time.** A second rename, link or retire on the node is refused at once as busy, and has not reached the service then. A `status` or `cancel` goes beside it, one at a time too.
   A rename that waits for room asks again and again, and in between the service does not know it. `status` says `pending` then. `cancel` ends the waiting: the rename says `refused`, `cancelled`, without a claim, and the cancel `never_asked`.
   `cancel` does not block a number that was never asked for: that says `never_asked`, and the number can still be used.

7. **The audit log** has 4 MiB, and a full one ends every audited control of the daemon until it is moved away and the daemon is started again. So the command fills three quarters of it at most, about 3,700 requests with short paths,
   and is refused then, before anything is asked. The rest is for the other controls, as a takeover.
   A `status` is refused then too, so an unknown outcome waits for the new start.

8. **What it does not do.** Paths are UTF-8 and at most 1,024 bytes each, as JSON carries them; a file with another name needs a mount. No expectations about revisions or parents can be given yet.
   No other node can ask: that needs the kinds 40 to 46 between nodes ([part 4](04-request-wire-decisions.md)). Nor can a guest: NFS has no call for it. Its mount goes beside transactions ([part 17](17-the-key.md), item 9).

9. **How long it takes.** About 50 ms beside other writes or without them: whoever asks wakes A's Machine (`TestATransactionWaitsForNoTick`; until 2026-12-31 it waited for the next look at the clock, up to 0.5 s).
   A view that is full waits for the next start, up to 5 s in a test with three daemons on one machine.

10. **Behind a rollback** the volume has the files of a snapshot set, and nothing of the sessions from before ([part 24](24-a-set-with-transactions.md)). A command of before the set, given once more, would be done a second time,
    on files that may have other names by now. So from then on each command needs `--generation UUID`, the recovery generation of the present history, and the numbers begin again at 1. Without it, or with another one, nothing is
    asked: the answer is `unknown` with the reason `rolled_back`, it names the generation in `generation`, and the command ends with an error, also `status`. What a number of before did is in the files if it was before the set, and is gone if it came later.
    Takeovers keep the generation. A volume that never went back needs no flag and takes its own generation with it. *Decided 2027-01-01*, in place of a list of old numbers: one could not tell a number of after the set from a new one.

Checked: `TestTheTransactionCommand` (three real daemons), `TestTheTransactionCommandBehindATakeover`, `TestTheTransactionCommandBehindARollback`, `TestTransaction…` in `internal/admin`. Beside two real mounts, at A and at C: the cases of `internal/txconformance`
in `TestTransactionSuiteOverTwoMounts` (one process) and `TestTransactionSuiteThreeVMs` (a Linux kernel), and behind a takeover `TestLabTakeoverMountTransactionsThreeVMs`.

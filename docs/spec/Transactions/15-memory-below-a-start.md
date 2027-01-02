# Cross-volume transactions, part 15: the memory below an agreed start (r15 slice 6f)

> **What:** what A's view, its frames, its engine and the memory roles of A and B forget below a start.
> **When:** before changing `normalnode/run_retire.go`, `origintxn/forget.go`, `CatchUp.holds` or what makes a start due.

Status: 2026-12-30. Items 1 to 6 and 8 are built, off by default ([the key](17-the-key.md)).
[Part 12](12-a-checkpoint-while-a-runs.md), items 15 to 17, has what this rests on.
*Since 2026-12-31* "agreed" is more than this part needs: all of it goes by the last start that **A and B** keep, while a third node may be away
([part 18](18-one-node-away.md)). Only what is on a disk waits for all nodes. Where the text below says that all agree, read: A and B. *Item 4 is the exception:* a frame that a trim took counts as held only below a start that **all** agree on (`beyondStart`), as only that lets a frame go.

1. **Why.** A's view keeps a claim for each write and a version for each write and transaction. It has room for few, and then
   takes no write any more (`NO_SPACE`). Without transactions a published checkpoint lets them go
   ([Core-client-retirement](../../design/Core-client-retirement.md)). With them A publishes none, so an agreed start takes its place.

2. **What the view gives up** (`CatchUp.retireBelow`, at A, once for each agreed start of the authority that runs in each round of the catch-up). All claims up to the start's cut K and the versions
   before the one that the view had at K, or nothing. K may be a slot without an effect; then the version is the newest one before it.
   All of this holds, or it is tried again after a second:
   - A noted that all agree, and reads the start whole from its own disk right before.
   - The files at K are those of the start, apart from the receipts, whose epochs may differ (part 12, item 9). The start names the operation of
     each claim that took effect.
   - A's answers table has the whole answer of each slot, and A's memory role has let each slot of another origin go. A's own writes go too:
     every node has them in the start, which is more than B's memory.
   - Nobody took the closure from A. The turn runs under A's stream lock and with A's right.

   The operations stay in the view's ledger, so a repeated request is refused as before. A's frames below that version go too, but for the certificate of a slot directly before a phase slot: the check of each later transaction reads the one before its session's. A reader or an origin that
   asks for an older slot gets what the answers table has.

3. **A difference ends it.** If the start has other files than the view, or lacks an operation that took effect, clients read something else than a recovery
   would find. Then A gives nothing up and makes no more starts under this authority, and reports it at each step. So no trim goes beyond this start. A new round of the catch-up looks again, and finds the same.
   A view that is only behind is no difference: all disks can have a slot, and so a start too, before A has B's last word about it. While a claim up to K is still
   open, A tries it again. A transaction needs no such rule: a start has it only from its RESULT on, which A grants after the view shows it.

4. **The memory roles and the trim.** A role lets a slot go once this node's own copy has its frames. A trim may take
   those first, and then the copy could never prove them: for that reason a trim and the retirement exclude each other without starts. Below an agreed start a frame
   that a trim took counts as held (`beyondStart`), at A and at B, also if the trim took only a part of the slot. What it was cannot be compared any more, and the agreed start decides there.
   A frame that is still there is read as before, so another one at its place is an error, and the frame at the cut always stays.

5. **When a start is due.** Also when half of the view's claims or versions are taken, or of the bytes that the files leave (the receipts of the changes
   take them, `Store.HalfFull`), and something was published behind the last start, however little A's stream grew. A full view says "not yet" (`UNAVAILABLE`) and not `NO_SPACE`, to a write and to a transaction, while a start may still come. It says `NO_SPACE`
   once that stood still for five minutes: B has not answered, no try got to a later slot than the one that it lacks frames of, each fails, or something keeps the claims. It says it at once if no start can come: the bound of part 18 is reached, a start contradicts the view or another node's, or A cannot read its store of starts.
   *Five minutes* (`roomPauses`), because a B that works on a start says nothing, and on a busy machine it took more than one minute for 60 slots; the copies of a node that is back, or a busy disk, also take longer than the second between two tries. `NO_SPACE` goes to the program, so it is not for a delay.
   After one minute A reports what it waits for (`TestAFullViewWaitsForAPartnerThatIsSlow`, `TestAFullViewWaitsForACopyThatIsBehind`). Damage to the frames of a later slot is only reported.
   Without an end, and without a report of its own, is only the wait for a B that proved the last start and never says that it noted the agreed one.
   The same holds if only the receipts are in the way (`logicalview.ErrReceipts`): a write that would fit without them hears "not yet", and a start is due from then on. A transaction keeps its
   answer for good under its number, so it is not begun while less than 4 KiB are free (an eighth of a smaller limit) and a start would give some back. It waits for one start only: beside a client that writes on, some receipts are always there.
   A large write has no such right, so near the limit it can hear "not yet" for as long as others write. What does not fit without any receipt is `NO_SPACE` at once.
   A volume without transactions makes no start, and says `NO_SPACE` as before (`TestReviewTxBrim`, `TestReviewTxBrimRename`, `TestRoomThatOnlyReceiptsTake`).
   Each start writes the images anew where they changed, so a view with room for few claims makes many. A daemon's 64 give one for each 32 writes.

6. **The phases of transactions, and B's receipts** (`origintxn/forget.go`, `CatchUp.forgetPhases`, `Replication.partnerForget`). Below the agreed start's slot K, and never K itself:
   - *A's engine and origin* forget each phase slot. These stay: the whole exchange of each open session's OPEN and of the affinity, which every later
     transaction shows again; the grants that a later record names, which are the last floor of each session and the result of each request that no floor covers; and what a
     slot that stays names. The view may show an older slot than K, if nothing after it had an effect. Then the verifier proves first that the view misses nothing up to K,
     for nobody can walk there afterwards. If it proved more for a write that is still on its way, that proof is enough, and it stays: the write needs it. K never lies inside a transaction; if it did, nothing would go.
   - *B's phase role* forgets each slot whose result it accepted, and B its receipts of A's own writes. B does it once it keeps the start durably and its own digest is A's, before it answers, and only with its right as
     the memory and without a seal. So the seal of B is whole only together with A's or B's own store of starts: a recovery that gets B's seal and neither of them waits, and says that a choice is missing. C's store alone may be behind.
   - *Late messages.* A grants slot K only after it has all of the slots before it, so nobody needs an answer about one of those. B ignores a repeat, and A's origin
     refuses one: a grant that it took again would get a second choice.
   - *The room at B.* A counts the bytes of the phases that B may hold, up to 64 MiB. B says in its answer below which slot it holds none any more (`OrderStartProven.Below`; with both keys its digest says it, [part 23](23-no-end-of-the-ledger.md)), and A
     takes those off, but never above the last start that both keep. As the next start may wait for just this room, A asks B again, each second, until B has said so. A start is due too when the room is half taken or a transaction found none. Such a transaction gets `UNAVAILABLE`, and `NO_SPACE` as in item 5.

7. **What still grows.** Small entries, as without transactions: the view's ledger of operations and the answers table, one for each slot, and the names of closed sessions. In A's engine
   also each request that no floor covers, with its result; the client retires those.

8. **No receipts** (`TransactionRecovery.WithoutReceipts`; at every node whose view has a permanent ledger, as in a daemon). An image has a receipt for each change
   since the volume began, and in a view they count as bytes. A's view drops them below an agreed start. A recovery that kept them made an image that no view had room for: with 42 files and
   60 writes a takeover stopped at `V1` for good, and with 47 files no start came any more. So the images of a start and of a successor have none, but the floor of catalog 1.1
   at their position. The start's table names the operations of below, the recovery adds those behind it (`TransactionHistory.Used`), and the successor's view begins with all of
   them in its ledger: a repeated change is refused as before, also by the recovery itself. A view over a floor without as many operations is refused. A start of before this rule is read, and its receipts go.
   - *It always fits.* A view took each change with its receipt, and a receipt is larger than the floor. A's ledger has every operation that took effect, and the start's table no
     other: not a transaction that was refused, of which there can be any number (`TestReviewTxLedger`). `L1` holds the files and the operations against the very check of the view all the same.
   - The images, and so the digest of a start, no longer depend on where the replay began. Two builds, one with this rule and one without, find other digests: no start is agreed on between them.
   - A successor's ledger has a transaction of below the start by its operation, and not by the name that a view gives it. Nobody asks for that: the answers and the floors of its session come first.

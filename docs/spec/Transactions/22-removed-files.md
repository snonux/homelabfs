# Cross-volume transactions, part 22: the room of removed files (r15)

> **What:** `all_origin_nameless_end` beside `all_origin_transactions`: a file ends with its last name, so a file that was removed or
> replaced gives its room back. What makes that safe in each replay. **When:** before setting both keys, or before changing what a replay
> does with a file that lost its last name, the ID of a new object, or the images of a start.

Status: 2027-01-01. Built, off by default. *Decided under the owner's delegation; the owner may override.*

1. **Why.** Without the rule a file that lost its last name stays in the volume, and a removed name leaves a trace. So a volume of 64 KiB was full for good
   (`NO_SPACE`) after about 45 files that were removed or replaced. [The rule itself](../../design/Core-client-receipts.md#the-space-of-an-object-without-a-name-tg5)
   is older: the file ends in the slot that takes its last name, and the name leaves nothing. It excluded transactions (C2 there), as their recovery replays outside of A's view and did not know it.

2. **The authority says both.** `ManifestSHA256` has one more fixed value (`record.RunsNamelessManifest`). Each replay takes the rule from the authorities
   and not from a key: a recovery, a start that a node proves, the history of a successor. So it ends a file at the same slot as A's view did, and every later write fits.
   Authorities of one history that say different things are refused, and so are images of a start that say something else than they (`endsNameless`).
   A node whose keys are others than what the authority says refuses it at the install. A view with the rule takes transactions only under an authority that says both.

3. **A new object has the ID of the operation that makes it.** An object that ended must never come again under its ID, as somebody may still hold its handle. Without transactions the ledger of a checkpoint keeps
   these IDs. A start has no place for them, but it has all operations of the volume for good. So in such a volume the two are one: an operation that took effect is refused for ever, and with it its object.
   The client of a node chooses the ID so (`Client.claim`). A denies any other one before it takes a slot (`Store.reservable`), and looks once more at Stage and in a replay (`logicalview.CheckObjectNames`).
   *Instead of* a list of ended objects in each start, which would be a new form of it and grow with every file.

4. **The images of a start say it,** with catalog version 1.2 (`storage.EncodeMarked`), so the digest of the start binds it and older software refuses it. Images without the rule have the bytes that they had.

5. **What a transaction may expect.** A name that comes again begins at revision 1, so its revision alone does not say that it is still the same file. In such a volume an expectation about the revision of
   a name needs the one about its directory too, whose revision only grows; else the transaction is refused (`UnsupportedOperation`). The command of [part 21](21-the-command.md) gives no expectations, so nobody meets this today.

6. **How to turn it on.** Both keys on all three nodes, before the volume's first write. It is fixed for that volume: one that runs without it goes on without it, and only a new volume gets it.
   **All three nodes need this build (or a later one) before the keys are set.** An older one does not know what the authority says and joins all the same; its creates are denied, no start is agreed on with it, and the writing ends at the bound of [part 18](18-one-node-away.md).
   `all_origin_retirement` is not needed here, as the starts take its place.

7. **What stays.**
   - A program that has a file open gets `STALE` once a transaction, or a client at the other mount, removed or replaced it. That is the price of the rule, as [without transactions](../../design/Core-client-receipts.md#what-stays).
   - The ledger of operations ends a volume, after about 10,900 saves by rename ([part 23](23-no-end-of-the-ledger.md) says what it takes to lift that).
   - A save needs room for the old and the new file at once.

8. **Checked.** Three real daemons: 120 files end on a volume that took 45, and the same test without the key ends in `NO_SPACE`
   (`TestTransactionsGiveBackTheRoomOfRemovedFiles`); the same over a takeover, with old answers as before (`TestATakeoverKeepsTheRoomOfRemovedFiles`); a mount at C that goes on over a takeover
   (`TestAMountWithTransactionsGoesOnOverATakeover`, the way "deaf"); an authority made by `authority-first` with both keys (`TestThreeTakeoverDaemonsWithTransactionsForm`). With simulated disks: power cuts at random places
   against a history without any (`TestNamelessTransactionRandomCrashSchedules`), and by the reviewer random clients, transactions, starts and takeovers, where each replay has the files of the live view (`review_nameless_txn_*_test.go`).
   In three VMs on 2027-01-01: `TestLabTakeoverMountTransactionsThreeVMs` with both keys passes, over a takeover of 10.6 min (emulated). The client did 13 rounds, so this shows that the
   keys go together under a real client, and not yet that it goes on where the volume was full before. Not run yet: with `-race`.

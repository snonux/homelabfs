# Receipts leave the volume's bytes (task 9d5, slice 6c6)

> **What:** how the limit of about 460 mutations falls: what leaves the image, where it is then and who
> verifies that, the format and what other software does with it, the bounds after it with their answers, the cost.
> **When:** before changing `storage.Image`, `logicalview.Store.Retire` or the baseline format, and before 6e.
> **Sections:** What leaves; The floor; Who verifies it; The format; Replay; The bounds; The cost; Tests;
> Defaults taken; For 6e; The space of an object without a name (`tg5`, a key of its own). This summary is not normative; the text below, and above it the specs, decide.

2026-12-24. **Built**, with the key. It details the entry 6c6 of [Core-client-retirement.md](Core-client-retirement.md#sub-slices). Key:
`all_origin_retirement`, off by default. Roles as there: **A** the sequencer, **O** the node with the call, **K** the cut of a checkpoint.

## What leaves

An image has one receipt for each mutation since the volume began: its position, its operation ID and the SHA-256 of its redo. Measured:
137 bytes each. With one small file, write 451 gets `NoSpace`, and 61.5 of the image's 65.5 KB are receipts.

A receipt has two uses: the same operation at the same position is no second effect, and an ID is never used twice. In A's view neither
rests on it alone, and what a receipt says is not lost:

| Part of a receipt | Where it is after 6c6 | On whose disk |
|---|---|---|
| Position, ID and hash of a **retired** claim | the claim has the whole redo, from which all three follow | A's store (claim artifact). Also in the frames: O's journal, and A's copy of it |
| The ID | A's permanent ledger, for ever; each checkpoint has the whole ledger | A's RAM and A's store |
| All of a claim that is **not** retired | the image, as before, and the view's claim | as before |

Nothing leaves a disk, and B's disk gets nothing it did not have: B and C hold what delivery gives them, as before.

## The floor

An image gets a **receipt floor** F: it has the receipts of the positions F+1 to its own, and none below. Zero is the image of today.

- Only a retirement raises it. When `Store.Retire` has taken the claims up to K, the view notes the position of its version at K.
- Only the **next candidate** that changes the volume gets it, before its bytes are counted and before its redo is applied. A version that exists is never changed, nor is
  a candidate that was staged before the retirement. So the files at K compare with the checkpoint's as before, and a damaged baseline can be made again with the same bytes.
- It never goes back, is never above the position of the version before, and needs the permanent ledger (`Limits.Ledger`). Without it `Retire` moves no floor.
- A plan does not look at receipts. Plan and `Stage` see the same files and differ in no answer.
- **An operation at or below the floor** gets `Stale`, also with the same bytes; without a floor the same bytes were a silent repeat. A known ID at a
  *new* position is no longer seen by the image. The view refuses it: `Stage` asks the ledger first, for every operation. `storage.Project` alone does not, so nobody may replay on a floored image without a ledger.

## Who verifies it

- **Before a receipt goes:** the retirement's own conditions ([6c5d](Core-client-release.md#after-it-the-view-gives-the-claims-up-6c5d)): the checkpoint was read back whole in this
  pass, each claim is compared whole with the view's, the frames were read from A's disk, and the memory role has let go.
- **New, in every pass and in Restore:** the operations in the claims must follow each other without a gap and end at the position of the image
  (`CheckClaims`, `EachClaim`). A slot without an effect has none. So each checkpoint that counts as proven can say what every missing receipt said.
- **Restore** also wants a permanent ledger with at least as many IDs as the floor, and takes no floor in the baseline that a *new* view starts from: nobody would know the IDs.

What the view had before its first slot has no claim. The daemon starts empty; for any other start the IDs are in the ledger, and the positions below the first claim's are not checked.

## The format

| | Without a floor | With one |
|---|---|---|
| Catalog image | version 1.0, byte for byte as today | version **1.1** with one more field, `receipt_floor`, never zero |
| Baseline | version 1, or 2 with the key, as today | version **3**: version 2 with an image 1.1; the floor in its ledgers section is the image's |

- **A volume without the key never meets it.** No local store writes or reads 1.1: `Export` refuses under a floor, `EncodeImage` and `DecodeImage` know 1.0 only, and
  `storage.Restore` and `Open` refuse a floor. Only the baseline and the view's recovery form use the other pair of functions.
- **Why version 3.** 6c4 kept a place for the floor in version 2, "refused by name". That does not work: `Decode` reads the
  catalog first, and older software would call it damaged. It compares the header's version before anything else: "unknown version 3".
- **Older software, or this one without the key:** the first refuses version 3 as unknown, the second as today by the name of the missing key. Neither publishes over it, and nothing is healed over it, since only the lifetime that published
  heals. What keeps it from publishing is that a new process has a new authority, not the version: with the same authority
  forced in a test, older software without the key published over version 3 (review of 6c6, P2). The first retirement is where a volume leaves the older software behind; with the key that was so from the first checkpoint on (version 2).
- A store may hold versions 1, 2 and 3 in one chain. The claim artifacts do not change.

## Replay

D3 of the review: a client may fill the volume between a retirement at K and the next checkpoint, and then A is gone. The image at K still
has the floor of the retirement before. `Baseline.Restore` therefore raises the view's floor to K's position before anything can be staged
(`Baseline.ReplayFloor`, `Store.ForgetReceipts`): everything up to K is in the checkpoint. A's own floor was never higher than K's while K was the newest checkpoint, so each replayed image is
at most as large as A's was, and no acknowledged write is refused.

## The bounds

For one authority in one lifetime of A, with the daemon's limits. The two bounds of a capture count what all lifetimes left:

| Bound | Value | Answer there |
|---|---|---|
| Mutations not yet retired | 63 | `Unavailable` while a pass may make room, else `NoSpace` (6c5e) |
| The volume: files, names and contents | 64 KiB, of which receipts take at most about 9 KB. About 43 empty files | `NoSpace`, before a grant; also if only the newest receipts are in the way |
| Operation IDs; objects ever made | 32,768 each | `NoSpace` for every mutation, for ever |
| A's own streams in one capture, **those of earlier lifetimes included** | 256 MiB: about 7,000 writes of 16 KiB; tiny ones reach the ledger's end first (calculated) | the pass fails; the view fills up; then `NoSpace`, and `last_pass` says why |
| The copies of the other nodes in one capture, together, **those of earlier lifetimes included** | 256 MiB, receiver checkpoints included, see below | the same |

**Receiver checkpoints count in both** (658 bytes each, measured). Since `sc5` a node that writes little may write about 150,000 in a lifetime
(99 MB) and not only one per seven other frames ([loan](../spec/Checkpoints-W3-daemon-wiring.md#limits)). A checkpoint needs a new frame of
another node, so tiny writes stay the measure (calculated from 6.7 KB a mutation in A's stream and 4.4 KB in the copies, measured over 40 mutations):

- *A's stream:* a full ledger fits with up to two checkpoints a mutation. With the most there can be, three, it ends at about 31,000.
- *The copies:* a full ledger fits with up to five a mutation, both nodes together. With the most there can be, 13, it ends at about 20,000.

One checkpoint a second per stream is the most, so many come only from writes seconds apart. Nothing is lost at the bound. A pass
also reads each of these files again: about 90 µs each here, so 27 s for two loans that are used up.

**These figures are for a first lifetime.** A capture reads the journals of earlier lifetimes as well, and nothing removes them, since a trim is
refused beside `all_origin_retirement`. By the figures above about 24,000 mutations over all lifetimes reach the bound without any loan. Two
used-up loans leave less than a quarter of it to the next lifetime, and a third may leave nothing: the first pass fails, and once the view is full every write
gets `NoSpace`. There is no way out today but a trim, which has to be built first; a restart does not help. Shown with a lowered bound in the review of `sc5`.

A's journal is no bound here: with the key it rolls over (1,024 instances of 4,096 frames, at five frames a mutation). The test world's own kind
does not, and is full after about 820 mutations.

**So 460 is replaced by 32,768 for small writes to few files, and by about 7,000 for the largest.** No bound loses anything that was acknowledged.

## The cost

Measured in this repository's test world in memory, one container; the lab will differ. What grows with the history is marked.

| | Today | With 6c6 |
|---|---|---|
| A write as its client sees it | 9 ms at slot 50, 35 at 450: the image is encoded and checked several times | as at a history of at most 64 receipts, for ever |
| `Stage` in the view | 0.2 ms with 1 receipt, 0.7 with 60; the same with 32,000 entries in the ledger | the same |
| The cut, under A's stream lock | 1.3 ms with 32,000 entries | the same |
| The baseline of a checkpoint | 2.2 MB with a full ledger | the same |
| **A pass** | 0.08 s at slot 160, 0.13 at 320 | grows on, by about 0.3 ms a slot: **about 10 s at 32,768** (calculated). It reads 430 MB of claims, and the streams only at their ends since 2026-12-31 (`8r3`), which these numbers do not have yet |

One pass retires at most 63 mutations, so near the end the passes allow about six small writes a second. All passes up to a full ledger
together read about 440 GB. That is the square of 6c4b, which 6c6 does not cure but makes reachable: it must be measured on the lab before the key is offered.

## Tests

- `TestReceiptFloorRefusesOldOperation`, `TestReceiptFloorZeroKeepsTheBytes` (against bytes written down), `TestReceiptFloorStaysOutOfTheLocalStore`.
- `TestReceiptFloorSameForPlanAndStage`: the floor moves between plan and `Stage`, and only the next candidate has it.
  `TestReceiptFloorNeedsAWholeRetirement`, `TestReceiptFloorOnlyWithAChange`, `TestReceiptFloorMakesRoom`, `TestReceiptFloorOfARestoredView`, `TestForgetReceipts`.
- `TestReceiptFloorInBaselineAndRestore`: versions 2 and 3, a floor that differs, no ledger. `TestReceiptFloorKeepsVersions1And2`, against
  hashes from the software before. `TestClaimsHaveEveryPosition`: a gap within an artifact, between two and at the end.
- `TestReceiptFloorReplayFits` (D3): checkpoint, retirement, the volume filled up, A gone; the replay takes every acknowledged write.
- `TestClientBeyond460`: 600 mutations over journals that roll over, every file correct, also in the last checkpoint and restored from it, and an image
  no larger at the end than after the first retirements. Once with 1,000: at most 19.6 KB; 200 mutations took 1.3 s early and 1.6 s late.
- Each of 41 conditions was taken out once, and a test failed.

## Defaults taken

- A full volume stays `NoSpace` where waiting for a pass would free up to 9 KB of receipts. A client cannot tell the two apart; "later" could be wrong for ever.
- No floor per session and no way out of the full ledger: as before.
- The floor follows the retirement and has no key, setting or status of its own.

## For 6e

**A replay from an older checkpoint needs more than `ReplayFloor`.** If the newest checkpoint is damaged and the one before it, at K0, is used with the
frames after it, then A's floor was already higher than K0's, and a replay with the floor of K0 could refuse an acknowledged write. The rule for that way: the floor
moves up with each replayed slot, as soon as its ID is in the ledger. [T7](../spec/Takeover/19-the-successor.md#t7-the-view-of-a-successor) does so; no daemon calls it yet.

## The space of an object without a name (tg5)

2026-12-24. Answers finding 1 of the second review of `tg5`: 29 saves by rename of a 1 KiB file fill 64 KiB for good.
**Built** as the key `all_origin_nameless_end`, off by default (`internal/storage/nameless.go`, `internal/logicalview/nameless.go`); not run in the lab.
"Seen" is from a throwaway prototype on `b3efd95a`; the rest was read, not run. **B**, **C** are the nodes whose guests write.

**The proposal in three sentences.** On this path an object ends with its last name, in the same slot: the UNLINK, RMDIR or RENAME
that takes the name takes the object, its bytes and the trace of the name out of A's view. Nobody is asked whether it is open, since nobody
can know. That is the rule the NFS front end has today ("an object without names is deleted for every NFS client", `nfsfront/lifetime.go`), so no NFS client gets less.

### Who may know that nobody has it open

| Who | What it knows | Enough? |
|---|---|---|
| O, the client path | nothing: it has no handles; a WRITE opens and closes one inside A's own plan (`client_plan.go`) | no |
| B's and C's NFS front ends | calls in flight, and references of their own (`refs.go`). NFSv3 has no open, so not what a program in the guest has open | no |
| A client that vanished | nothing says so: its server hears silence, as from an idle one | no |
| A new A after a takeover | nothing: handles never go over to a new owner | no |
| A node after a restart | that its own old handles are dead (`STALE`); nothing of the others | no |

So it can be neither known nor asked for: a vote of the front ends finds only calls in flight, which A orders anyway; a time limit is a guess; a node that is away would hold all space.

### What holds from the single-server path, and what does not

| Rule there | Here |
|---|---|
| The front end answers `STALE` for an object with no names, whatever the service still keeps | holds; it carries this design |
| A guest keeps a file that it has open by renaming it to `.nfs…` when *it* removes or replaces the name | holds: such a file has a name and stays. To be shown with a kernel client in slice 5 |
| A pin on disk is only for references that outlive the daemon; NFS has none ([who needs the pin](../spec/Durability/04-reads-of-a-full-history.md#who-needs-the-pin)) | holds: no pins |
| Reclaim follows the last reference in memory (`lifetimes.go`, `reap`) | not usable: the references are on several nodes. The last name decides instead |
| RECLAIM is an operation of its own, which cites releases and a retention proof ([rules](../spec/Handles-and-locks.md#stable-object-lifetime)) | not usable: a `NormalGrant` has no such intent, and the proof names frames of a local journal |
| The allocation of a reclaimed object stays in the image as retired, for ever | A's permanent ledger has every object ID already, so the image needs none |
| "Data stays readable through existing descriptors until final close" | needs a handle; there is none here. **It comes back with FUSE** (slice 7), see "What stays" |

### Who asks, and as which operation

Nobody asks. It is a part of the operation that takes the last name: its ID, its slot, its one entry in the ledger. A second operation would cost a
slot and an ID for good with every save, could be lost between the two, and would need someone to send it.

*The rule, for each candidate of A's view, after the redo is applied and before the bytes are counted:*
1. An object of this volume with link count 0 goes, with its bytes. The root never has 0.
2. A name without a target goes. A new entry of that name starts at revision 1, as one that never was.
3. Nothing else, no clock and no message: the outcome follows from the redo and the setting of the view. The setting is fixed when the authority begins, and whoever replays has to know it ([takeover](Takeover-in-the-daemon.md#one-takeover)).

- **The ID never comes back:** the ledger refuses it for a new object. So the rule needs `all_origin_retirement`, and a switch of its own (below); without either all stays as it is.
- **Why both, and at once:** see the table under "The slice". A name must not go later by a decision of A's own: the next redo of that name says which
  revision it found, and a replay that had not dropped it at the same slot would refuse an acknowledged write.
- **Older versions of the view are not changed**, so a read that began before the slot ends with the bytes of its cut. A grant without effect leaves no version: nothing goes.

### What a late call gets

A orders it before or after the slot that takes the name; there is no third case.

| Call | Before | After |
|---|---|---|
| WRITE, TRUNCATE, SETATTR | done and acknowledged, then gone with the object | `NotFound` from A before any grant, `STALE` at the NFS client: not done |
| the same, in doubt (`IO`) | at most done to the old object, never to the new one | the front end's repeat gets `STALE` |
| READ, GETATTR | the bytes of its cut | `NotFound`, then `STALE` |
| LINK of the object | it has a name again; the UNLINK takes one of two, nothing goes | `NotFound`, as today |
| RENAME whose target O saw | as today: O's look differs, A denies, O looks again | as today |

### What a wrong "nobody" loses

Somebody does have it open: a program in C's guest reads or writes a file while B's guest replaces or removes it.

| | Lost? |
|---|---|
| The new file, any other file, any name | no |
| Bytes acknowledged to C before the slot | nobody could reach them by a name any more. Only that program could have read them back; now it gets `STALE` |
| Bytes in C's guest, not yet sent | yes, and the program hears it at `fsync` or `close` (`STALE`). Never acknowledged |
| The same with both programs in one guest | no: the guest renames to `.nfs…` first |

That is what two NFS clients of one server have always had. It is less than a local disk gives, and the operator document has to say so.
*Not* acceptable would be a late write that lands in another file. It cannot: a request names the object, and IDs never return.

### Crashes

| Crash | State | After it |
|---|---|---|
| A, before the grant | nothing happened | the client hears "not done" or `IO` |
| O, with the grant undecided | name and object are both there; the slot is held | the known rule of a held slot. COMMIT: both go. DECLINE: both stay |
| O, after its COMMIT, before the reply | both go when A publishes | the client's call is in doubt; repeated, it finds the new state (`NotFound` for the source) |
| A, after the COMMIT, before or after PUBLISHED | the redo is on O's disk, the object is in older images only | a replay takes both out at the same slot, by the same rule. There is no state "name gone, space still to be freed" |
| A, while it writes a checkpoint at K | the image of version K, already without them | the checkpoint before and the frames after it give the same bytes |
| C, with a WRITE to the object on its way | ordered before: done and gone. After, or never arrived: not done | as in the table above |
| C's guest, with a `.nfs…` file | the file has a name | it stays until somebody removes it, as with every NFS server |
| B's or C's daemon | its references die | nothing to give back: A never knew of them |
| Takeover, new pair with this rule | both build the view and compare digests | equal |
| Takeover, or replay, by software without it | the object stays and the name keeps its old revision | the next redo of that name is refused: closed, but only then. So the mark (C3) is necessary |

### The slice, and what it changes

Seen, times until `NoSpace` on 64 KiB (four programs of `TestRtg5bSavesUntilFull`):

| | Today | Objects go, a retired entry stays | Objects go whole | Names go too (proposed) |
|---|---|---|---|---|
| save by rename, one temporary name | 29 | not measured | above 149, volume at 7 KB | above 149, 7 KB |
| save by rename, a new temporary name each time | 27 | 131 | above 149, but at 35 KB: about 300 (calculated) | above 149, 7 KB |
| empty lock file, made and removed | 65 | 244 | above 149, 9 KB | above 149, 9 KB |
| one file renamed to a new long name | 116 | 116 | 116 | above 299, 9 KB |

So objects alone end the case "an editor saves by rename" only for one fixed temporary name; many editors take a new one each time. **The slice is rules 1 and 2 together**, in
the projection of A's view, before the sum of the payload sizes, so that a RENAME on a full volume makes its own room. No local store and no `nfs-serve` of today gets it.

Rules of the slice (C1 to C5 of its review, `REVIEW-tg5-orphans.md`):

- **C1, a switch of its own, off by default** (`all_origin_nameless_end`)**.** Not "on with a ledger": a baseline of version 2 or 3 also has one, and a replay over it with the rule would refuse
  acknowledged writes to a nameless file. It is a flag of the view, fixed when the authority begins on an empty volume, and carried in the
  baseline **and** in the view's recovery form. What was written with one setting is refused under the other, never read as if it did not matter.
- **C2, not with transactions.** Their recovery replays outside the view, without the rule: after three cross-volume renames the service did not come back.
  A view with the flag refuses transactions by name. *Solved 2027-01-01:* under an authority that says both, each replay goes by the rule
  ([Transactions, part 22](../spec/Transactions/22-removed-files.md)).
- **C3, the mark is the rule's, not the receipt floor's.** Every baseline of a view with the flag is version **4**, floor 0 included; older software refuses it as unknown.
  No frame changes and the image has no new field, so nothing else shows it: until a removed name comes back, software without the rule would go on
  with another digest and say nothing. `logicalview.New` takes no such files as a fresh start.
- **C4, eight tests change, each named in the commit** with what must stay: `TestClientRename`, `TestClientNameRaces`, `TestClientNameSessionLost`, `TestRtg5bOldRequestFitsAgain`
  ("0 links" becomes "not found"); `TestClientUnlinkOfAFileInUse` (a write is acknowledged before the UNLINK's slot, or `NotFound` and in no claim);
  `TestClientNamesOnAFullVolume` (the UNLINK makes the room); `TestRtg5bRenameOverAWrittenFile` (**no acknowledged byte is lost** stays: by the claims where the
  RENAME was done, and the new file has none of them); `TestRtg5bSavesUntilFull` (ends at the ledger). Without the switch they stay as they are.
- **C5, the proof by saving uses rolling journals**, as the daemon does. The default test journal is full after about 817 operations, with or without the rule.

- **To prove:** plan and `Stage` agree at the byte; replay from every checkpoint gives the same digest, a crash at each step of the table; a RENAME on a full volume that makes room;
  a read open across the slot; two nodes on one file; the four programs until the ledger ends them. (A handle that `Restore` finds without its object refuses the view; only A's own plan opens handles here, and closes them.)
- **Texts with it:** the limit in Configuration.md, the lifetime sentence in Handles and locks and the row on open files in Durability part 1: they do not hold on this path.

### What stays

- **The ledger ends the volume.** A save is at least three operations and one object, so after about 10,900 saves (6,500 with a backup or a lock file, five operations) every write is `NoSpace` for good ("The bounds").
- **64 KiB for all files:** a save needs room for the old and the new copy at once.
- **FUSE (slice 7) must not use this rule as it is:** a mount has real handles, and POSIX keeps the file until the last close. It needs a holder that A knows of, and a proof when it is gone.
  Until then the key and a mounted domain exclude each other, as today (G-08).
- `.nfs…` files of a guest that died. Links from another volume: one volume only, as today.

> **Decided (2026-12-24):** a program in another guest may get `STALE` when the file it has open is replaced or removed, as the NFS front end
> does today. This includes bytes that the program had already saved with `fsync`: it cannot read them back through the open file.
> Programs in one guest are not affected, as their guest renames the file to `.nfs…` first.

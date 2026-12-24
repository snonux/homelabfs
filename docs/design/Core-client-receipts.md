# Receipts leave the volume's bytes (task 9d5, slice 6c6)

> **What:** how the limit of about 460 mutations falls: what leaves the image, where it is then and who
> verifies that, the format and what other software does with it, the bounds after it with their answers, the cost.
> **When:** before changing `storage.Image`, `logicalview.Store.Retire` or the baseline format, and before 6e.
> **Sections:** What leaves; The floor; Who verifies it; The format; Replay; The bounds; The cost; Tests;
> Defaults taken; For 6e. This summary is not normative; the text below, and above it the specs, decide.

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
| **A pass** | 0.08 s at slot 160, 0.13 at 320 | grows on, by about 0.3 ms a slot: **about 10 s at 32,768** (calculated). It reads 430 MB of claims and all streams |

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
moves up with each replayed slot, as soon as its ID is in the ledger. Nobody replays from there today.

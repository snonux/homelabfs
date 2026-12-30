# Cross-volume transactions, part 11: a recovery that starts at a checkpoint (r15 slice 5e)

> **What:** how a recovery begins behind an authority that an earlier recovery proved, and reads
> nothing of what lies below. **When:** before changing `origintxn.Start`, `Recovered.StartFacts`,
> version 2 of `record.MixedChain`, or anything that trims below a checkpoint.
> **Sections:** 1 what may be trusted; 2 what the checkpoint carries; 3 what the start does;
> 4 the images; 5 what is refused; 6 what is not built.

Status: 2026-12-27, built, off by default, in Go only and with no caller. It carries out item 5 of
[part 10](10-one-order-mixed-chain.md), "a recovery reads the journals from the checkpoint's place on".

1. **What may be trusted.** Nothing below the start is left to check it against. So the start is
   one that a recovery proved before, over the sealed journals (part 10, item 7, 5c), and the
   caller wrote down its digest durably after that proof. `Start.Digest` is that digest. It comes
   from no store that the checkpoint itself comes from: a checkpoint with a digest taken from its
   own bytes vouches for itself. The images are held by their digests in the checkpoint.
   One thing behind the start speaks for it too: every grant of the first later authority names
   the history that it began from (`Baseline`). An authority that granted nothing names nothing,
   and then the digest is alone.
2. **What the checkpoint carries.** `MixedChain` version 2 adds `Start`:
   - the highest generation of a view barrier below, so that a successor's base is not below it;
   - for each answered transaction the exact frames of its first claim, its result, its COMPLETE
     and its decision. A successor answers with them and gives them out as evidence, and a repeat
     is compared with the claim;
   - for each authority the nodes that left a trace under it, admitted or not. An old fence stays in the lineage
     for good, and a trace of the node refutes it (`Equivalent.Fence`); below the start this list
     is that trace;
   - for each volume the digest of the encoded image.

   Requests that a floor or the end of their session has retired are not carried. Their claims
   are known by the sessions' floors, and their operations by the table of identities, which is
   in the order of the operations and leaves out those of declined writes: a client may ask for
   one again under a successor (part 9, slice 3b). So the checkpoint that a recovery makes behind
   a start is, but
   for its images (item 4), byte for byte the one of a full replay. Version 1 is as it was.
3. **What the start does.** `Recover` still gets every predecessor, because each must succeed the
   one before. The authorities up to the start must be exactly those that the checkpoint lists.
   Their frames and disks may be there; only the reference of each frame is read, to tell where it
   belongs, and a frame without one is refused. Copies that were kept of them are handed on
   (`Volatile`, `Retain`): **a start releases nothing.** They come as they were given and are not
   completed from the origin's journal, as a full replay does, so they must never replace a copy
   that is kept already. What the start says
   takes the place of the old chain, with its history digest as the baseline. The rest runs as
   before, and refuses a claim of a request that was retired below.
   `Effects`, `Visible`, `OwnWrites` and `OthersWrites` name only what lies behind the start. The
   effects before it are in the images.
4. **The images.** With a start, `fsservice.RecoverTransactions` takes for `Images` those that were
   `Offered` when the checkpoint was proven, at the epoch of its authority, and compares their
   digests. A checkpoint with a start is proven only together with its offered images: that
   comparison with the replay is the only proof they get. `origintxn.Recover` alone does not see
   them, and so `VerifyMixed` of a transfer does not either: after it alone nobody may write down
   a digest for a start.
   *Receipts.* A receipt binds its operation with an epoch, and `Offered` images have that of the
   checkpoint's immediate successor. A full replay for a later successor writes all receipts in
   its own epoch; one from a start leaves those of below as they are. The state, the identities
   and the answers are the same, the digests of these receipts are not. So a checkpoint made
   behind a start is proven by a recovery that begins at that start, and a full replay refuses
   its images, `STALE`.
5. **What is refused,** each by name:
   - making one with an open transaction. Its plan and its prepared redo are in no checkpoint;
     the next recovery aborts or finishes it, and the end after that one can be a start;
   - making one over an authority of which nobody had the ledger (`Recovered.Unledgered`);
   - proving one inside an authority that went on (part 10, item 7, 5f): a start of version 2 skips
     the whole authority. A start inside one is version 3, [part 12](12-a-checkpoint-while-a-runs.md),
     item 8;
   - making one that is too large for a frame, 8 MiB, or for the tables, 4096 entries, or that
     has more than 2^20 operations, which are outside the frame ([part 12](12-a-checkpoint-while-a-runs.md),
     item 12);
   - starting at a checkpoint of version 1, with another digest, or at an authority that is not
     among the predecessors;
   - proving a checkpoint at or below the start, or one of version 1 behind a start;
   - `Captured` images as the proof of a start.
6. **What is not built.** Nobody chooses a checkpoint, writes down its digest or keeps the images;
   no daemon sets `Start`. No journal is trimmed: a trimmed journal is refused as before where it is
   read, and the pins of part 9, item 4, stay. A trim below a start needs, besides this, that every
   node which may lead a recovery has the digest, the checkpoint, its table of operations and the
   images durably, before the first frame goes, and a power cut test between each two of these steps.

Checked by `TestAStartReadsTheHistoryOfTheFullReplay` (random chains of authorities that die, each
start against the full replay, with nothing left below), `TestRefusedStarts`,
`TestServiceStartsAtACheckpoint` and `TestAStartRefutesAnOldFence`.

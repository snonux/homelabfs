# PASS with conditions: durability review of hb5-archive

> **What:** independent review of `hb5-archive` at `d3a83a05`: the text "The archive and its limit" and the free-space
> limit of the gated checkpoint producer. **When:** before the merge, and before the write floor, a rule that drops
> anything, or a lease holder. **Sections:** Verdict, The text, The code, Findings, Mutants, Not checked, Tests.

## Verdict

**PASS with conditions. The branch can be merged now.** The conditions bind later steps:

1. **Before anything in a closure store is dropped:** F1, the table does not protect everything that is needed.
2. **Before the first trim:** F2 and F3. A full disk can stop all trims of a node, and the write floor as
   written does not keep a disk from filling.
3. **Before `all_origin_retention` runs outside of a short test:** F4, the free-space question in the catch-up loop.

I found no way for this slice to lose an acknowledged write: it writes less than before and deletes nothing.
"Shown" means that a test ran, "by reading" that none did. A is the sequencer.

## The text

### Is something missing in the table?

Yes, two things, by reading (F1). Checked and in order:

- The open instance is not archived, also that of an earlier lifetime, which is never sealed. No trim takes it either.
- A stream of the current checkpoint that A no longer lists refuses the capture, so its frames cannot be forgotten.
- An older checkpoint that an unfinished release names is needed with its baseline. The row "what a release names" covers it.

### Is a full archive never a loss?

**No loss, but not harmless.** An append that fails is not acknowledged, and the frames before it stay whole (shown).
A checkpoint cut off by a full disk leaves the one before it current, at every step (shown). But two sentences are too
kind:

- "Blocks its origin until a restart": the restart takes writes again, and **stops every trim of that node** (F2).
- "One of two bounds ends it": without the floor it is neither. At the default limits one stream may hold 1024
  instances of up to 64 MiB, far more than the smallest disks that the limit has in mind.

### What does a crash leave?

The table is right for each row that I could test (failure at every disk step, and a restart after the archives).
Three additions:

- What an attempt left is found by its hash, but its room is asked for again (F5).
- `tmp-` files go at the next open *of that store*. Only A opens it, so on a former A they stay.
- What an attempt left under an earlier closure is never found again: it lies in another directory.

### Does S1 stand at the right place?

**Yes**, before the lease and not later. Two gaps in the text:

- The table makes dropping depend on S1, but the order has no step for the dropping rule. It belongs after (4).
  It matters soon: **each checkpoint has a whole copy of the volume in its baseline**, up to nearly 1 GiB.
  On a small disk superseded baselines fill the archive long before the frames do, and a full archive ends the trims.
- S1 ends "when every replica's book was read". A replica that is gone for good then leaves the doubt for ever. The
  [finding](https://github.com/snonux/homelabfs/blob/hb5-review-h1h4/REVIEW-hb5-h1-h4.md) also had "or an operator
  ends it".

Step (2) needs a word more: a replica whose own archive is *full* stops the trims of all nodes, like one that is away.

### Is half the limit enough for the floor?

**For what the node itself still has to write, yes; for the copies, no** (F3). At the smallest limit, 4 GiB, one
baseline may take it to just under 3 GiB, still above the floor of 2 GiB. Release frames, anchors, promises, record
book and granted slots are small against 2 GiB (estimated from their size limits, not measured).

## The code

### Baseline and manifest not counted

**Acceptable.** A baseline is at most 1 GiB (`MaxArtifact`), a manifest one frame. The daemon's present view
allows 64 KiB of files. "Once" holds: every capture asks again, the barrier's too. In a random run with faults,
restarts and both kinds of capture, use never went past the limit by more than one baseline and 16 KiB, and below
the limit no byte was written (`TestReviewRoomAtRandom`).

### A hung disk and the catch-up loop

**It is a new way to stop, but a narrow one. No cure is needed before the merge** (F4).

- *Shown:* while the question hangs, B still takes frames into its copy, but confirms none. `Close` does not return,
  and the socket goes on saying `OK`. When the disk answers, all is made up for.
- *Not new:* the same loop already waits for the disk when it writes a checkpoint, with the same result (shown for
  comparison). A disk that hangs for writes stops confirmations today.
- *New:* a node with nothing to write, and a file system that answers writes but not this question.
- No frame is wrongly confirmed or released by it: a confirmation comes late, never early.

### Space that others take between check and write

The space is asked once for a whole capture (shown). A first archive can be many GiB and take minutes, while
journals and copies grow. What is lost is the margin, not data. Asking again before each artifact would cure it: then
at most one artifact, 64 MiB of frames, is written on an old answer.

### Quota and reservation in ZFS

By my knowledge of ZFS, not tested here:

- **Free is right.** It is what this dataset may still get: quota, its own reservation and those of others are in it.
- **Total is not the size of the disk.** It is what the dataset refers to plus what is free. When snapshots or other
  datasets fill the pool, Total shrinks, and "10 %" with it. A dataset with 36 GiB of its own gets the 4 GiB limit on
  a pool of any size. The 4 GiB is what really protects; the text should say so.
- Free space is no reservation. Another dataset of the pool can take it at any moment.
- **A trim gives nothing back while a snapshot holds the files.** A snapshot set holds every dataset, that of the
  journals too. "The way out is more disk" should name this.

On Linux the block count is in units of `Frsize`, not `Bsize`. They are the same on ext4 and ZFS. On a file
system where `Bsize` is larger, the free space would be overstated. FreeBSD is right.

### A wrong or old answer shown as OK

Shown: `OK` at exactly the limit, while a capture is refused, since the status does not count what is to be archived.
The table says "whether an archive would be written now". `Asked` is taken before the question, and an old `OK` stays
while the next one hangs. A reader has only `Asked` to notice it.

### The counter of full admission

By reading it is right: it counts exactly the `BUSY` answers for want of room and starts anew with each authority.
The two texts from my last review are correctly taken over.

## Findings

**F1 (medium, text): the table lets something go that is needed.** By reading.

- *Claim artifacts.* "Artifacts that no manifest names" may go later. Those of a baseline of version 2 and 3 are named
  only by the baseline, never by a manifest (`claimArtifacts`). A rule built from this line would take the claims of the
  current checkpoint, and it could not be restored. **Wanted:** "that neither a manifest nor a kept baseline names".
- *Earlier closures.* Each closure has a directory of its own. After a change of the closure the old chain is not
  "the chain" any more, but it may hold the only copy of trimmed frames. **Wanted:** a row for it: never, until a rule of its own.

**F2 (medium, older): a full disk stops all trims of a node.** The failed append leaves half a frame
in the own journal. The next lifetime writes on in a new journal, but cannot open the torn one, so it does not know all its
streams, and nothing is trimmed. Then more disk is not enough: `journal-repair-tail` is needed, with replication
stopped on every node ([rule](docs/spec/Checkpoints-W3-daemon-retention.md#a-torn-earlier-journal)).
Shown by `TestReviewFullDiskTearsTheJournal`. **Wanted:** say so in the text now, and have the floor before any trim.
The order has that right.

**F3 (medium, text): the floor does not hold back the others' frames.** A node below its floor refuses its own
guests, but the frames of all other nodes still go into its copies, without a bound. Then its disk fills
after all, and F2 follows. By reading. **Wanted:** A stops granting when *any* replica is below its floor, or a
copy stops cleanly there, as at its own bound today (`StateCapped`), not by a failed write.

**F4 (low to medium): the free-space question in the loop.** See above. **Wanted:** ask in a goroutine of its own, with at
most one question under way; show `UNKNOWN` when the last answer is older than a few intervals; let `Close` not wait
for it.

**F5 (low): what an attempt left needs its room twice.** After a restart one byte less than that refuses every
pass, though nothing is left to archive (`TestReviewLeftoversNeedTheRoomTwice`). The limit errs on the safe side, but nothing
drops the leftovers, so it does not end by itself. **Wanted:** before refusing, look for the artifacts by hash.

**F6 (low, older): the producer that a daemon does start has no limit.** `all_origin_checkpoints` runs the one beside
clients. It archives no frames, but writes a baseline for every 16 slots, at most once a minute, and nothing is ever
deleted. It passes neither the limit nor the status, so `FULL` does not stop it. With 64 KiB of files it grows slowly.
**Wanted:** the same question there, or a sentence that it has none.

**F7 (low):** `OK` should count what is to be archived, or the table should say "at least the limit is free". Use
`Frsize` on Linux. Ask again before each artifact.

## Mutants

19 mutants of the limit, the sum, the status and the free-space call. The author's tests kill 16.

- **Two are killed only by my new tests,** and both would have been real faults: the loop asks once and shows that answer
  for ever (`TestReviewSpaceIsAskedAgain`), and the sum leaves out the instances that an interrupted trim left below the
  anchor (`TestReviewToArchiveCountsLowerInstances`).
- **One survives:** free blocks with root's reserve instead of without. No test compares `Free` with the system's
  answer. On ext4 5 % would count as free that are kept for root; on ZFS I expect no difference.

## Not checked

- The author's own runs and the full suite (test rule). Some of the author's tests ran with the mutants and in the quick set.
- A real full disk, a real ZFS dataset with quota or reservation, FreeBSD at run time, the lab.
- Which real faults make a file system hang on this question but not on writes.
- The write floor, the archive on replicas, the dropping rule and the reader: only their text exists.

## Tests

On `hb5-review-archive-tests` (on `d3a83a05`): `internal/normalnode/archive_review_test.go`. and
`internal/checkpoint/closurestore/archive_review_test.go`. They pass, also with `-race`. The quick set with lint passes.

Four tests describe today's behaviour of F2, F4, F5 and the single question, and one that of `OK` in F7. They say so
("Today"), and the cures should turn them around.

The branch merges with main `fd984a34` without a conflict. This file has no line in `docs/Index.md` on purpose: it is
alone on its branch.

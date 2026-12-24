# PASS with conditions: durability review of hb5-archive

> **What:** independent review of `hb5-archive` at `d3a83a05`: the text "The archive and its limit" and the free-space
> limit of the gated checkpoint producer. **When:** before the merge, and before the write floor, a rule that drops
> anything, or a lease holder. **Sections:** Verdict, The text, The code, Findings, Mutants, Not checked, Tests;
> then the **second look** at `hb5-archive-2` 4e0e74a5, with a verdict of its own.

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

# Second look: `hb5-archive-2` 4e0e74a5 — PASS with conditions

## Verdict of the second look

**PASS with conditions.** F1, F5 and F7 are cured, F2 is told honestly, and no way to lose an acknowledged write was found.

Before the merge, text only:

1. **G1:** `Configuration.md` must say that `all_origin_checkpoints` needs more than 4 GiB of free space, and that with
   `all_origin_retirement` the volume otherwise ends in `NO_SPACE`. It still says that "clients do not notice" a failure.
2. **G2:** the proposal for F2 must say that a frame that failed in the spool still ends the stream. As written it allows
   two different frames at one number.

Before a small volume runs with these keys: the limit of G1. Before the operator's command is built: G3.

## Findings of the second look

**G1 (medium): on a small disk the limit is never met (shown).** The limit is at least 4 GiB, whatever the size.

| File system | Empty | Result |
|---|---|---|
| volume of 64 MiB | refused | no checkpoint, ever |
| journal tree of the canary plan, 1152 MiB | refused | the same |
| quota of 4 GiB | refused as soon as one block is in use | the same |
| data disk of a lab guest, 16 GiB | has room | until about 12 GiB are in use |

With retirement the view then fills after 63 slots, and every later write gets `NO_SPACE`, for good. Nothing acknowledged is lost, reads go on, and
one answer above the limit cures it. But the proportion is wrong: the checkpoint that would have made room for those 63 slots
took **0.9 MB**. A node with 3.9 GiB free stops all writes for it. The lab as it is today is not affected.

*Must the limit follow the size?* Yes for this producer, but not by a share alone: on ZFS the total shrinks when others fill the
pool, so a share of it protects nothing there. I propose:

- **The gated producer with an archive** keeps 10 %, at least 4 GiB.
- **The producer beside clients** archives nothing. Its limit is the smaller of that and a quarter of the total, but never less than a fixed multiple of the
  largest checkpoint that this configuration can write, say 16 times. From 16 GiB up nothing changes. The largest size has to be
  worked out from the configured bounds; I measured one case only.
- **At the start** the daemon compares limit and total. If an empty disk would be refused, it says so in the log and refuses the key, instead of
  running until the view is full.

**G2 (medium, text): the spool proposal lets a number be used twice (shown for the journal, the rest by reading).** The direction is right: with the spool a
full disk leaves the journal whole. But "it is no new state" is not true:

1. An origin may send a frame while it is still being synced (`origin.place`). So another node can hold frame *n* on its disk although O's write failed.
2. After a power cut O goes on in a *new* journal. After a failed direct append the source is poisoned. Either way *n* is never used again.
3. After `ErrNotPublished` the source stays open, on purpose, for the trim. The origin role stops, but the receiver's checkpoints and the
   trims write to the same own stream. The next one takes *n* with other bytes. Then two nodes hold different frames for one number: `ErrCorrupt`.

**Wanted:** "A frame of the origin that fails there still ends the stream until a restart, as today. Only the journal stays whole."
Two more reasons why `AppendSpooled` cannot be used as it is:

- It is the class of the trim's own frames in the [reserve](docs/spec/Checkpoints-W3-cleanup.md). Client frames in that class would take the room that is kept for
  release frames, and a stream without it cannot be trimmed. It needs a writer of its own with the normal class.
- The price is more than one directory sync: the spool's parent, the stream and the spool are synced each time.

The open question on seals: yes, the sentence holds for a seal. A seal is not sent to anybody, and one without a frame after it opens today.

**G3 (medium, text): the operator's end of the S1 doubt names too little.** The command, the named replicas, the digest and the kept decision are right. Missing:

- *What is lost.* The text says: sets "which only that one knew". But the doubt began because **this** node's book was healed or is new.
  A set that this node had recorded and only the lost replica knew besides is lost as well, and so is one that this node alone knew. **Wanted:** "sets that no readable book knows".
- *A replica that is only away.* Nothing keeps a person from naming a node that is just rebooting. **Wanted:** refuse while a named replica is
  connected, and refuse once its book could be read after all.
- *What the digest covers.* It must include the state of every book that was read. Otherwise a set recorded after the plan was printed loses its pin.
- *When the node comes back.* "Reported" is not enough: its records must pin again what is still there, before the next trim. Only a set that already lost frames
  is not whole.

**G4 (low): the look for leftovers can be in vain (shown).** It runs after each `FULL`, also when less than the limit is free. Then no capture can be done
whatever it finds, but it reads every sealed instance. **Wanted:** look only if at least the limit is free.

**G5 (low, older): a damaged leftover stops every capture (shown).** With any amount of room, `Put` finds other bytes under the name and fails with `ErrCorrupt`, after every restart.
The look rightly counts it as absent, but the write then fails. Nothing names that file, so nothing would be lost by keeping it as `damaged-` and
writing again, as the healing store does. Only the gated producer without the retirement key is affected, and no daemon runs it.

**G6 (low, text): the price of the operator's way out.** In the table "What may be dropped", stores of earlier closures are "never" dropped. On a small disk they alone can keep it below
the limit for ever. The text should say that only more disk helps there too.

## The attacks that were asked for

- **The look on a large backlog.** It holds the authority lease all the time, but a change of the authority ends it within one instance (shown), so an install does not wait for the
  backlog. What was found is kept, and the next look does not begin again (shown). It is done once in a daemon's life. Other retention passes wait meanwhile, which costs only
  time. The time for many GiB was not measured. Each leftover is read twice, as journal and as artifact, up to 64 MiB of frames each.
- **A disk that hangs at the question.** The pass hangs and keeps the lease. A change of the authority waits as long as its caller allows and then fails (shown); clients go on (shown).
  A promise does not wait for the lease. A hung write has the same effect today, so the only new part is a disk that hangs for this question alone. It is F4 at one more
  place, and F4 stays open. After 30 s the log says that the pass is late, and a full view answers `NO_SPACE`.
- **The status.** `FULL` and `refused` are right after each pass. They stay until the next question, also if the disk has room again and a pass fails earlier for another reason. That is on the safe side.

## The tests that were turned round

| Old | New | As strong |
|---|---|---|
| `…LeftoversNeedTheRoomTwice` | `…LeftoversNeedNoRoomTwice` | yes, stronger: one byte below and exactly at the bound, and a journal is read once only |
| `…RoomIsAskedOnce` | `…RoomIsAskedForEachArtifact` | yes, with one gap: it did not hold the *size* that is asked for |
| `…OKThoughRefused` | `…NotOKWhileRefused` | yes: other install, unknown space and the way back to `OK` are in it |

11 mutants of the new code. The branch's own tests kill 9. Two survived, and new tests kill them now: an artifact that asks for 0 bytes instead of
its size, and a look that helps only the pass after it.

## Not checked in the second look

- The full suite, `-race`, FreeBSD, the lab, a real full or hung disk, ZFS with a quota.
- The largest checkpoint that a daemon can write, and the time of a look over many GiB.
- That a second node really stores the other frame of G2: the spool is not used for origin frames today, so there is no code to run.

## Tests of the second look

`internal/normalnode/archive_review2_test.go` on `hb5-review-archive-2-tests` (on 4e0e74a5): nine tests, all pass. The quick set passes at 5dbf4403.
Those that say "Today" describe G1, G4, G5 and the hung question; the test of G2 shows what the proposal must rule out.

# PASS with conditions: durability review of sc5 (a quiet receiver goes on confirming)

> **What:** the independent review of the loan for receiver checkpoints: verdict,
> findings F1 to F4, the merge. **When:** before merging sc5, or before the key
> `all_origin_retention` runs for long. **Sections:** Verdict, The four questions, The
> author's points, Findings, The merge, Mutants, Not checked, Notes.

Reviewed: `sc5-quiet-receiver`, 013e9005, against main fe395f39. My tests are on
`sc5-review-1-tests`. "Shown" means that a test or probe ran, "by reading" that it
did not.

## Verdict

**It may be merged.** I found no way to lose an acknowledged write, to confirm a frame
that is not durable, or to trim something that is still needed. Without the key nothing
changes.

**Conditions, before `all_origin_retention` runs for longer than about a day:**

1. F1: a used-up loan makes every delivery pass expensive, also at rest, for good.
2. F2 and F3: the documents must say what they leave out.

## The four questions

**Lost write, or a frame confirmed too early: no.** sc5 changes only whether a
checkpoint may be written. What it claims and the order are as before: the copy is
synced, then the checkpoint is appended with a sync, then it becomes the reply. A
refused one writes nothing. The crashes in my random runs found no difference.

**A trim that takes too much: no.** Pins, discharge and release are untouched. A
checkpoint above the budget is evidence like any other.

**No room for what must still be written:**

- *With the reserve of a trimmed stream: no.* A borrowed checkpoint is new work there.
  It leaves the room of open slots, sets, releases and awaited checkpoints (by reading
  of `admit`). Shown: three nodes with loans, restarts that begin new journals, cuts and
  long absences; when all were back, every stream took new work again.
- *Without it, as in the daemon today: at the very end of the stream, yes.* See F4.

**Without the key: unchanged.** Only `CatchUp.openReceiver` sets the loan, and only the
key builds that service. The rewritten counting is shown to decide as the old rule did
(next section).

## The author's points

**(1) `budgetAllowsIn`: right.** I wrote the rule a second time, from the frames on disk
alone, and compared after every step: 40 random runs with 145 rollovers (by frames and
by bytes), 34 trims and many crashes, half of them without the loan. No difference. The
bound of 5/32 holds after a rollover, a trim and a reopen. A last instance that a crash
left sealed also gets a fresh budget; that had no test, and now has one.

**(2) The client path: the refusal is clean and announced.** Shown with the bound of
256 MiB lowered to 600 KiB, once for A's own stream and once for the copies:

- the passes fail, the view fills up, and the next write gets `NoSpace`;
- it leaves no grant, slot, claim or ledger entry behind;
- `last_pass` names the origin and the bound ("the copies exceed ... bytes");
- the last acknowledged content is read back, and the frames of every acknowledged slot
  are on two disks after a power cut.

The figure of 20,000 is for a first lifetime only: see F2.

**(3) Checkpoints that a trim waits for: right.** They skip the budget and count against
the loan. That can hold back ordinary checkpoints for a while, but in the runs above
trims always gave the loan back. Without the exemption `TestQuietCheckpointsSettle` fails.

**(4) Start time, measured:** see F1.

## Findings

### F1 (medium): a used-up loan costs most of a CPU for good, not only at the start

`Sender.Pass` copies the references of all held frames into maps, twice, once a second.
A quiet node had at most 512 checkpoints there. Now it has 150,000, and the loan lasts
until a trim, which no daemon does. Measured on files in memory, four CPUs, one own
stream of checkpoints:

| | 512 frames | 10,000 | 150,000 (one loan) |
|---|---|---|---|
| Open of the stream | below 0.2 s | 1.3 s | **17 s** |
| `receiver.Open` | 0.07 s | 1.4 s | **21 s** |
| First delivery pass | 0.06 s | 1.2 s | **16 s** |
| **Every pass at rest** | 1 ms, 1 MB | 30 ms, 38 MB | **0.65 s, 636 MB allocated** |
| Memory taken after a pass | 4 MB | 20 MB | **about 210 MB** |

- The passes come every second, so this is about two thirds of a CPU with nobody
  writing. The lab guests have 2 GiB.
- It adds up: a node also holds its earlier journals. With a second used-up loan a pass
  takes longer than its interval (calculated).
- A start reads each file about three times: 54 s here, not once. The times are for
  cached files; a real, cold disk will be slower. `receiver.Open` runs again at every
  install of an authority, and the node takes no frames meanwhile.
- The first pass is cut after 10 s. That is harmless: shown, the next one goes on where
  it stopped.

The cost per frame is older than sc5, and a node that writes much has it too. New is that
a node reaches it by only listening. Wanted, one of these: `Derive` works on ranges, or a
pass at rest returns early; or a smaller loan until trims run.

Steps: `HOMELABFS_LOAN_FRAMES=150000 go test -v -run TestReviewCostOfAUsedUpLoan
./internal/normalnode` (90 s; set `TMPDIR` to a directory in memory).

### F2 (medium): the bound of the copies counts all lifetimes, and the table says one

`Core-client-receipts.md` gives the bounds "for one authority in one lifetime of A". But a
capture reads every stream of the inventory in full: A's own earlier journals and the
copies of the peers' earlier journals, all against the same 256 MiB. Nothing trims them,
since a trim is refused beside `all_origin_retirement`.

So what earlier lifetimes wrote is missing in the next one. Two used-up loans are about
198 MB. The next lifetime then has less than a quarter of the room, and a later one
none: its first pass fails, and once the view is full (63 mutations) every write gets
`NoSpace`, until something can be trimmed. Shown with the lowered bound: 1,500 frames
in an earlier journal of B were enough to end A's writes early, with the right message.

This is older than sc5: by the document's own figures (6.7 and 4.4 KB a mutation) about
24,000 mutations over all lifetimes reach it without any loan. The loan brings it closer.
Nothing acknowledged is lost. Wanted: the row and its figures for all lifetimes of an
epoch, and a way out in the runbook.

### F3 (low): "about 10 minutes" and "27 s" are not the whole price

The text names the files that a start reads and what a peer gets first. It should also
name the cost of each pass (F1), that a start reads the files several times, and that
every lifetime can use up a loan of its own.

### F4 (low): at the end of a stream without a reserve the loan takes the last places

Before, checkpoints left 7/8 of every instance to others, so also of the last one. Now
they may fill it. Shown with 32 instances of 16 frames: 14 places left before, none now.
Then the own stream takes nothing any more, no denial and no resolve, and `Flush` returns
`ErrNoRoom`, which is reported. Nothing is confirmed wrongly, also not after a crash.

At the default limits this needs about four million frames in one lifetime, and the
node's own writes would end there too. The specification says that the property is now one
of the stream. No change needed; the reserve must be on before anyone lowers the limits.

## The merge

I replayed the merge and read each of the four conflicts.

- **No line got lost.** `EarlierUnknown` (9d5) stands beside `CheckpointLoan` in both
  places. The test model kept the authority and the earlier streams of qb5. Limit 1 is
  sc5's text, limits 2 to 4 are those of hc5 and qb5, and items 9 to 11 are main's.
- Against main only 15 files differ, all of them sc5's, so nothing of rc5 is touched.
- `own.go`, `checkpoint.go` and `budget_test.go` are the same as before the merge, and
  `budget.go` differs only in a comment.
- **No test checks less.** No test is gone. `fullModel` behaves as before unless a test
  sets its new fields. The operation IDs of the receiver tests are the same up to frame
  169 and then repeat.

## Mutants

12 changes to the loan, 11 found by a test. "sealed counts as open" survived until I
added `TestReviewSealedLastInstance`. The one that survives, counts that are never
forgotten after a trim, is harmless, as the comment in the code says: it costs memory only.

## Not checked

- The daemon as a process with the key, the lab, FreeBSD and ZFS. No run of the author
  was repeated, and no full or race suite was run.
- The bound of the client path at its real 256 MiB. That probe needs a changed constant,
  so it is not on the test branch.
- The 20 hours, the 13 checkpoints a mutation and the 20,000 mutations: calculated by the
  author. I tested what happens at the bound, not when it comes.
- The cost for a peer that holds copies with used-up loans, and a cold disk.
- Takeover by another node after the bound was reached; only that the frames are there.

## Notes

- `tools/quickset.py` passes on my tests, lint included.
- This file has no line in `docs/Index.md`, because the branch was to hold it alone.
  Whoever merges it must add that, or the documentation check fails.

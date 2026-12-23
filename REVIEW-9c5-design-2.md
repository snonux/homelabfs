# Review of the 9c5 design, round 2 (short)

Report only. `docs/design/Torn-tail-repair.md` at `origin/9c5-design`
cc809cc7, against my round 1 (`REVIEW-9c5-design.md` on
`9c5-design-review-1`). Code read at `candidate-vb5`.

**Verdict: PASS.** B1 is closed by a stated precondition, and N1 to N6 are
taken. One nit (R2-1) needs no new round.

## B1: J0 at every Reuse start

Lemma 5 now carries the precondition "gc5 runs J0 at every start with Reuse
on, before it reads the first frame". The Reuse paragraph and the fault table
follow it. Step 0 of the implementation order and Decision 6 make it a
condition for building anything. `TestTornTailStartCut` pins it ("with J0
taken out the test fails").

**The wider claim is true.** My probe covered only the kept workspace. The
same window exists in two more cases:

- **Empty workspace.** `startAnchor` returns before J0 when `holdsStore` is
  false. `replayOrReuse` then calls `apply.Replay`.
- **Fallback to genesis.** `replayOrReuse` calls `apply.Replay` into
  `FreshWorkspace` after a refused reuse.

`Replay` has no final commit of its own, but each `ApplyAt` feeds the store's
interval trigger. The background committer can therefore commit a record
naming a replayed, unsynced frame before `NewWriter` syncs the segment. The
author forced such a commit in his P16 runs, so the record names the frame in
all 21 cases. In a real start this needs an interval commit inside the
replay, so it is rarer than in the kept case, but it is possible. The fallback
case matters because the fresh workspace is the one the next start reuses.
"Cover the starts for which `startAnchor` returns early: no store, no
readable record, no floor" is the right requirement.

**R2-1 (nit).** "Every start with Reuse on" leaves out a start with Reuse off
whose workspace a later start with Reuse on might reuse. C7 itself mentions
"the volume's `REUSE` pointer". J0 at **every** start costs one sync of the
suffix segments and the directory, and removes that question. Prefer it in
gc5, or state why a workspace built with Reuse off is never reused.

## N1 to N6

| Finding | State |
| --- | --- |
| N1, C6 refuses a harmless copy | **taken.** Only inner frames with sequence n or more refuse, tried at every later magic, also inside a found frame; the unit tests use n-1, n and n+1. P3's inner frames are n+1 and up, so it still refuses. |
| N2, evidence on a full pool | **taken.** The runbook names a higher quota or reservation, a vdev, and a released snapshot (with `Lab-replication.md` first). No other filesystem for the evidence, with a reason. Acceptable now that gc5 takes the full pool. |
| N3, C3 against C7 | **taken.** The anchor choice is split from J0 and uses the strict reader; the dry run syncs nothing. |
| N4, the operator text with Reuse off | **taken.** The consequence is said in one sentence; bhyve flushes are named as not verified; for a failed journal sync the command says it cannot know, because the service keeps only an in-memory code. |
| N5, other filesystems | **taken.** The design is for ZFS only, and zeros at full length stay refused (Not verified, P16). |
| N6, summary | **taken** (see below). |

## C7's message

It now claims only what was read: the frame "may have been acknowledged, or
an earlier start redid it before it was synced; the files do not show which".
It also says nothing was changed and to keep the volume. That is honest. With
gc5's J0 in place, the second cause is limited to records written by a start
before gc5, as the Reuse paragraph says.

## The gc5 / 9c5 split

The split is right. gc5 takes a write that fails while the process lives
(ENOSPC, quota, a short write, EIO): the writer truncates back to its own
verified end and syncs, with no fsync contract and no operator. gc5 also
carries J0 at every Reuse start. 9c5 keeps a kill or power cut inside a
write, an undo that failed or was cut off, and volumes torn before gc5.
`TestBlockedCloseTornFrame` moves to gc5, which turns it around.
`TestTornTailUndoFailed` replaces the short-write test. Building waits for
gc5 and o55 (Decision 6, step 0), and 9c5 may stay a design if ZFS shows no
torn tails. I agree.

I will check in the gc5 review that the undo works as the design states:

- it cuts only from `state.offset` on, then syncs;
- it stays failed;
- it covers record, SEAL and OPEN writes.

## Summary against the text

The summary now says what the design covers (a kill or power cut inside a
write) and where the full pool went (gc5). It says that building waits for
gc5 and o55, which matches Decision 6. Its section list still matches the
headings in order. No contradiction found.

**PASS**

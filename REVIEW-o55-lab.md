# Review of the lab run of 2026-12-24 (o55, r1, r3, r4)

> **What:** an independent look at the evidence in `docs/lab/results/20261224-power-cut-r1`, `-r3`, `-r4`.
> **When:** before the result is quoted. **Sections:** verdict, findings, 1 evidence, 2 plan, 3 wording,
> 4 numbers, 5 r5, what was run.

## Verdict

**r4 passes, and the evidence bears it out.** In 12 real power cuts no acknowledged command or synced frame is
missing, no wrong content was served, and each of the 7 rebuilds is explained. r1 and r3 cut nothing and prove
nothing.

**Two limits belong beside the PASS:** the store that was kept over the cut was reused in 35 of 42 volumes and
only its one named block was looked at in the other 7 (section 4); and no start was cut after its redo had
written file data (L1).

Reviewed on 2026-12-24, evidence at `098e9422`. Read from `acks.log`, `acks.json`, `round.json`, `cut.json`,
`verify.json`, `left.json` and `full/*.json`, not from `verdict.txt`. No lab host, nothing fixed.

## Findings

| | Weight | What |
|---|---|---|
| L1 | medium | The point `redo-write` did not test what its name says: in none of the 3 rounds had the redo written file data |
| L2 | medium | There is no folder and no word about a run r2 of this day |
| L3 | low | The evidence does not prove by itself that the binary was built from `7e4e20a7` |
| L4 | low | The verdict on `start` leaves out the block of round 4, although `acks.json` has it |

**L1.** `recover.redo-write` stops after the first *frame* behind the checkpoint, not after the first command.
I ran the scripts of the three volumes again with their seeds. Behind the last checkpoint that the writer had
reported, the first frame is a `Reclaim` in round 2 and the opening of a file (`HandlePin`) in rounds 6 and 10.
None of them writes file data. So "a start was cut after its redo had written a block" was not shown in the lab.
`block.go` and `Power-cut-verdict.md` say "the first command after the checkpoint", which is not right either.
For the judge this errs on the safe side: it can turn a FAIL into INCONCLUSIVE, never into a PASS. For later:
stop at the first frame that writes file data.

**L2.** `judge` cannot know of a folder that it was not given. If r2 began, its folder belongs here, also if
it did nothing; if the number was only skipped, one sentence in the result is enough.

**L3.** r1, r3 and r4 name the same two sums (`8c7cee46…`, FreeBSD `2e96abfa…`) and the commit `7e4e20a7`, and
the 12 scripts and host key files are byte for byte those of that commit. The evidence also has fields that
exist only since `0f0ad872`. But `commit` names the checkout, not the build. My own builds of `7e4e20a7` have
other sums, which path and Go version alone can cause. `go version -m` of the kept FreeBSD file settles it:
it should say `vcs.revision=7e4e20a7…` and `vcs.modified=false`.

## 1. The evidence

**Acknowledged writes: none missing.** I counted the acknowledgements in `acks.log` again: no gap in any
numbering, and the same numbers as `acks.json` in every round.

| | Opened or read | Result |
|---|---|---|
| Volumes | 60, all | each in the state after all acknowledged commands or at most 8 more |
| Synced streams | 144, all | each has every acknowledged frame whole; 6 of the 1 MiB ones end in half a frame behind them |
| Control without fsync | 12 | lost acknowledged frames in all 12, so each cut did take unsynced data |
| `full` | 5 | opened with all 454, 453, 453, 737 and 739 acknowledged commands |

**Wrong content: none.** The verifier compares every name and byte with the script, runs 20 more commands and
starts once more. No outcome is other than `ok`, and no start after a clean stop rebuilt.

**Rebuilds: 7, all explained.** The frame that rewrote the block must lie behind the last frame known as synced:

| Round, volume | Block stood at | Rewritten at frame | Synced up to |
|---|---|---|---|
| 1 `reuse` | the checkpoint | 616 | 614 |
| 2 `reuse` | the checkpoint | 835 | 827 |
| 4 `start` (under the recorder) | the checkpoint | 623 | 620 |
| 5 `reuse` | the checkpoint | 681 | 677 |
| 6 `start` | the checkpoint | 683 | 680 |
| 10 `commit` | command 171, newer than the checkpoint | never again | 637 |
| 12 `reuse` | the checkpoint | 699 | 696 |

A sync that ended just before the cut and was not reported stays unknown, as in round 4 of the tool's review.

**Round 6 needed a closer look.** Its first start stood at `redo-write`, so it had got past the block that the
second start refused. Built again with the same seed: with the checkpoint at frame 680, the last one reported,
the first start stops at the opening of the file, before the block, and the next one refuses the same frame 683
and the same block (3 of 3). With the checkpoint at 681 it refuses at once (6 of 6), which the lab did not see.
So this loss is an allowed one too.

**`full`:** in the 5 attempts 44 writes failed for want of quota, all between two frames, and every undo went
through. One more try, the second earlier one of attempt 4, recorded no failed write. **The undo of half a
frame was not shown here** (0 of 5), as before.

## 2. Is it the run that the plan describes?

Yes, but for L3.

- **Disk:** `virtio-blk`; the guest says `vtbd0 takes flushes`; `sync=standard` on both sides,
  `vfs.zfs.nocacheflush` 0, no `disk1_opts`. `flush` counted 204 syncs of the image for 200 appends with fsync
  and 4 without, so a flush of the guest does reach f3.
- **Power-off:** `vm poweroff -f`, 12 times, each on the process that was checked by number and start time.
  The guest was gone 1.2 to 2.5 s after the request, and no acknowledgement is later than that.
- **Boots:** 13 different bhyve processes in one unbroken chain: the one after each cut is the one before the
  next. This is the host's process, not a boot id of the guest; with a forced power-off that is enough.
- **Order:** in each round intent, cut, guest gone, new start, then verify. Rocky was down from the first start
  of the guest to the end. The cases ran in the planned order, `left` after round 12.
- **Points:** every held job stood at its point, except the start of round 4, which rebuilt.
- **What the cut is not:** a power loss of f3. What bhyve had written stays there.

## 3. How to word r1, r3 and r4 together

`judge` is right to say INCONCLUSIVE: `flush` began in r3 and has no result. The driver makes that folder
before it cleans, so in truth no flush was measured. Do not leave r3 out of the call to get a PASS. Name both:

> Three windows began on 2026-12-24 with the same build. r1 ended when the workstation rebooted, before Rocky
> stopped. r3 stopped while it removed older data, before any measurement and any cut. r4 ran all its cases,
> and `judge` over r4 alone says PASS. Over all three it says INCONCLUSIVE, only because r3 has an empty `flush`
> case. No round, volume or failed measurement was left out.

Add the sentence about r2 (L2). I ran both calls with a build of `7e4e20a7`: exit 0 for r4 and 4 for all three,
with that one reason. Over r4 the text differs from `verdict.txt` only in the expected line `no end`.

## 4. The numbers for the narrow wording

**N = 12 cuts, R = 35 reused, B = 7 rebuilt**, of 42 volumes with a kept store.

| First start that finished after the cut | Reused | Rebuilt |
|---|---|---|
| `reuse` | 8 | 4 |
| `commit` | 11 | 1 |
| `rotate` (even rounds) | 6 | 0 |
| `left`, by the next `start` or at the end | 10 | 2 |
| **All** | **35** | **7** |

18 more volumes (`plain`, and `rotate` in odd rounds) keep no store and are always built from the journal; they
prove the journal, not the payload files. `verify.json` and `left.json` alone give 36 and 6: in round 4 they
show the store that the start under the recorder had just built anew. 11 of the 12 `left` volumes were cut
twice, the second time in or after their start.

> No acknowledged command was lost in 12 cuts. In the 35 volumes whose store was reused, everything a client can
> read was right. 7 volumes were rebuilt from the journal; in each, the one block that the start named was one
> that the cut was allowed to take. Other blocks of those 7 stores were not examined. No start was cut after its
> redo had written file data, and no write failed inside a frame.

## 5. For r5 (`--trim --short --last 10`)

- **The volumes of r4 may be destroyed.** Nothing above needs them.
- **10 rounds are enough:** 10 samples each for `trim`, `pace` and `pointer`, 8 needed; each point of `trim`
  comes twice, of `pace` 2 or 3 times. Only 2 rounds may fail to count. `start` has 2 or 3 samples for a point, so
  one can be missing (roughly 1 in 10): judge r5 together with r4, which has the same binary.
- `--clean` of r4 may STOP before the first cut, as in r3; that is known and accepted. The window after it goes on.

## What was run

`judge` of `7e4e20a7` over r4 and over all three; a script that counts `acks.log` again and compares it with
every result; the scripts of the `left` volumes of rounds 1, 5 and 9 for L1 and round 6. The tests were
temporary and are not pushed. No full suite.

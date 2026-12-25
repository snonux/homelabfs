Second look, 4fe8fc69: PASS with conditions, none before the merge (at the end). First look: PASS with conditions: J3 before the merge, the rest before the next lab window (independent review of gl5-index-bound 2b9b6f87)

# Independent review of gl5: 2b9b6f87

**What:** the smaller bounds of a full disk (G1, G2, G3), attacked for an acknowledged write without room and for a volume that cannot be stopped,
started or emptied. **Tests:** branch `gl5-review-tests`, a5dde679: `gl5_review_test.go` in `internal/fsservice` and in `internal/daemoncli`.
`TestReviewGl5J<N>_*` are findings and red; the others are guards. All on Linux with tmpfs, nothing on ZFS. The change is measured against its
merge-base fb51f06f. It merges into c4718ed4 without a conflict; there it vets, and 5 groups of daemon tests on full disks and old workspaces pass.

**No acknowledged write was lost in any attack.** G1 is right. G2's total is enough in every history that I tried, though its reason is wrong in two cases. G3 has one
combination that takes away a volume that would have opened.

## Conditions

| | What | Due |
|---|---|---|
| J3 | `--start-with-less-space` does not lower the line of removes when a workspace is kept (`trim`) | before the merge |
| J3 | The text says that after such removes the next start can fail too, a forced one as well, and that then only more space helps | before the merge |
| J1, J2 | The frames count what they leave, or the text and the comment say what they leave and which part of the reserve pays | before the next lab window |
| J4 | The text says that the build before can refuse a volume that this one filled | before the next lab window |
| Z | Histories in place on ZFS, sectors of 512 bytes and 4 KiB: the start and the stop each on just their bound, one with J1 and one with J2 | before the next lab window |

## Findings

**J3. With `trim` the flag can end a volume that would open.** 1,500 empty directories, `trim`, 1.5 MiB free.

| | Without the flag | With it |
|---|---|---|
| Removes | none, `NO_SPACE` | 572, then `NO_SPACE` at 284 KiB free |
| The stop | works | fails in the commit of the index, and leaves 0 KiB |
| The next starts | work | both fail, ordinary and forced: "recover genesis into retained workspace" |

So it can be neither stopped cleanly, started nor emptied until it gets more space. All acknowledged data was there with more room. With `trim` a start asks for no room, so nobody needs the flag for it; but it is
accepted, and lowers the line. The cure is small: `TightSpace` only without a kept workspace. Without `trim` the same removes also end in a failed stop, a refused start and a
failed forced one; that is nearer to what the text says ("the stop may have no room"), but it does not say that the next start can fail as well. Removes that
give nothing back are the cause. A further cure would be to let only removes that give back more than they take below the line.

**J1. The first byte in a hole takes 4 KiB of the index, and counts 1 KiB.** The sums are kept in records of 64 blocks, 2 KiB each, mostly in a page of their own. The bound has 32 bytes for each
block that is written. One byte in each 256 KiB of a file of 127 MiB: the index takes 1.8 to 2.3 MB, and its part is 0.54 MB. *Why it does no harm:* a start has the size of the file as payload,
138 MB here. A stop has the fixed 4 MiB, and a volume of at most 128 MiB has about 512 such records in large files.

**J2. A setattr of a symlink writes up to 4 KiB of text anew, and counts 512 bytes.** A start commits on the way, so the old pages stay in the file. 2,200 symlinks with the longest names and texts, each
changed once: the index takes 28 MB, and its part is 16 MB. With 2 KiB for each frame it would be 22.7 MB, so that was too little as well. *Why it does no harm:* the 16 KiB for each object, and the text that counts as a payload besides,
pay for it. The start took 37 of 70 MB.

In both the sum holds because of air elsewhere. Whoever narrows `objectDisk` or the payload of holes later breaks it without noticing. "Leaves only its receipt" is not so.

**J4. Back to the build before.** 5,383 small writes in place filled a disk of 24 MiB. d490007b refuses the start: 16.7 MB are free and it wants 23.6 MB. It changes nothing. With a larger disk it opens
the volume, and this build after it had every byte, in both cases. So a rollback of a full volume needs more space, or the flag. The text does not say so.

## The attacks that found nothing

**Many frames, splits, long names, many files in one commit (G2).** Eight histories. After each the disk got exactly what the reserve keeps for the stop, and the volume had to stop; then exactly what a start asks for, and it had to
start, twice. All did. At its most a start took 53 % of its bound. Besides J1 and J2 the index alone took 25 to 85 % of its part; the 85 % are symlinks with 4 KiB of text, changed 20 times.

**Sums that are wrong or late (G1).** Random writes, zeros, holes, growth and cuts, with kills between, on a kept workspace and on new ones, beside a model of the content. The promise of each cut was exactly
the blocks with data behind its end, 8 volumes, 4 runs. On tmpfs the disk gave back at least that much each time. The same cut a second time promises nothing. On ext4 single cuts gave a few blocks less at that
moment, at worst 1 of 9 and 11 of 22. The number changed from run to run while the promise was exact, so I take it for ext4's late allocation. There are no clones and no shared blocks in this file system. Snapshots are in the text.

**A mix with holes on a full volume.** Six sizes of files; writes into holes, cuts, growth, setattrs, removes. At each look the next start had room, and two real starts in each volume worked.

**Removes down to the last block (G3).** Others took the disk down step by step to 0, 100, 290, 600 and 1,200 KiB while files were removed, then a stop or a kill, with and without `trim`: 20 cases. No acknowledged remove
came back, and no other file was missing. From 290 KiB on all 60 files could be removed. What came next on the same disk:

- *With `trim`:* from 100 KiB on the volume started again. At 0 KiB the stop failed, and neither start worked.
- *Without `trim`:* it never started again, not even with 1,200 KiB and all files removed: the ordinary start was refused, the forced one failed and used up the rest. So whoever removes files
  after a forced start should copy the data out in that same run, or have `remove_old_workspaces` on. The text says that the bound of the next start stays, but not this. It belongs to the second condition of J3.

## Runs

Quick set on a5dde679 against fb51f06f, 301 s: all passes but the changed tests, where exactly J1, J2 and J3 fail. The sizes in this report are partly from earlier, longer runs of the same tests (2,200
symlinks before the start on its bound; 1,000 in the committed one). The test with the build before needs `HFS_GL5_OLD` and is left out without it. No full suite.

---

# Second look: 4fe8fc69

**Verdict: PASS with conditions, none of them before the merge.** J1 to J4 are met. **Tests:** branch `gl5-review-2-tests`, 0886a2fa: `gl5_review_2_test.go` in
`internal/fsservice` and in `internal/daemoncli`, `gl5_review_pattern_test.go`. `TestReviewGl5bK<N>_*` are findings and red. Linux with tmpfs; the runs on ZFS are the user's and still going on.
The builds compared: before gl5 (c4718ed4), the first look (2b9b6f87), this one.

## Conditions

| | What | Due |
|---|---|---|
| K1 | The text says that this build can refuse a volume that an older one filled, and what then helps | before a volume with data of an older build gets this one |
| K2 | A rename over a symlink counts the two texts that it writes, or the text names the gap | before the next lab window |
| Z | The user's 24 cases on ZFS pass on 4fe8fc69, with both sectors | before the next lab window |

## Findings

**K1. Up to this build is as hard as back.** A build before gl5 filled a disk of 96 MiB with 464 files of 100 KiB, each cut to 2 KiB. It opens that volume itself, before and after. This build refuses: 45.7 MB are free, and it wants
70.9 MB. It changes nothing, and `--start-with-less-space` opened it. On ZFS without compression the new number is the right one and the old start was the danger. With compression, and on tmpfs, it is refused without need. The text has
"Back to an older build" and not this way. `TestReviewGl5bK1_*`; it needs a test binary of the older build and is left out without one.

**K2. A rename over a symlink takes more than twice its part, and it is not new.** The frame has the texts of both. With names of 255 bytes and texts of 4,095, 32 to 33 KB for each, of 14 KiB. On a volume of 80 MiB that was
full of 1,005 such symlinks each was renamed over the next: from about the 940th on the next start had no room, at the end by 5 MB. With a snapshot or without, and the same in both builds before. Nothing is lost, the volume serves and stops,
and the start is refused with its reason. It takes about a thousand texts of 4 KiB; I did not measure short ones. `TestReviewGl5bK2_*`.

## What was asked

**The largest size ever.** It is kept nowhere on the disk: each start counts it from the journal, and the running volume goes on from there. So without `trim` nothing can forget it. A model of my own beside random writes, cuts, renames, renames over and
removes, with 7 to 11 stops, kills and indexes built anew in each of four volumes (more in longer runs): the volume, the journal and the model had the same number each time. A volume of an older build has the sizes in its journal too, so it is
**not** taken as small; that is K1.

With `trim` the journal does forget it, and then the file is taken as small. That does no harm: with `trim` the reserve has no part for the payload of a start, and each command asks the disk anew and has 256 KiB to spare, more than one record. On a disk that takes a
whole record for each first byte, as ZFS does, with 124 of 250 sizes forgotten: `NO_SPACE` came in time, and the volume served, stopped, started and was emptied.

**J3.** With `trim` the flag no longer lowers the line: my case has no remove, a good stop and two good starts. New: removes down to the line with others taking space, then a stop or a kill, with a kept workspace and at the first start with `trim`: two
starts each on what was left, all right. Without `trim` it is as before, and the text now says so and names the ways out.

**J1 and J2.** My histories on just their bounds, stop and start: all pass, and the index is within its part in each. A byte in each 256 KiB: 38 % (333 % before). Symlinks changed once: 82 % (176 %). The least air is 84 %, symlinks changed eight times.

**The remove of a symlink.** Measured, with the longest names and texts: 10,380 bytes on the disk and 4,137 in the bound of the next start, 14,517 of 14,336. The 181 bytes too many are 3 MB for the 16,384 names that a volume can have, and the fixed 4 MiB have that. With
a commit after each tenth remove it is 23 KB for 600 names, as the index is once written anew; that is the stop's part and does not grow with the names. A full volume of 1,005 such symlinks was emptied, also under a snapshot, and the next start had room. So the unlink may stay
uncounted. The rename over may not (K2).

**Is `NO_SPACE` earlier now?** Number of rounds until the first refusal, on 96 MiB:

| Pattern | Before gl5 | First look | Now |
|---|---:|---:|---:|
| New files of 8 KiB | 972 | 1,026 | 1,026 |
| New files of 16 KiB, cut to 2 KiB and written to 16 KiB again | 604 | 678 | 678 |
| 40 files of 8 KiB, saved again and again (opened with truncate) | 2,513 | 3,585 (1) | 3,585 (1) |
| 40 files of 60 KiB, cut to nothing, then 2 KiB again and again | 2,898 | 3,585 (1) | 3,585 (1) |
| Saved by a new file and a rename over the old | 1,277 | 1,388 | 1,387 |
| 4 KiB at random in a file of 16 MiB | 2,943 | 3,706 | 3,654 |
| New files of 4 MiB | 8 | 8 | 8 |
| **New files of 100 KiB, each cut to 2 KiB** | **459** | **491** | **322** |

(1) The disk still had room above the reserve; another limit ended it, I take it the one of the history.

So the common pattern, small files written, cut and written again, gets further than before gl5. Only files that stay much smaller than they once were get less: 30 % fewer here. On ZFS without compression that is right. With compression it is the price of not asking which it is, and
the text says so.

## Runs

Quick set on 0886a2fa against 4fe8fc69, so for these tests and not for the author's: 225 s, all passes but `TestReviewGl5bK2_*`. The first look's J1, J2, J3, histories, mix and cuts by hand on this build: all pass. The
numbers here are partly from longer runs than the committed tests (patterns on 96 MiB and not 48, 600 symlinks and not 300). No full suite.

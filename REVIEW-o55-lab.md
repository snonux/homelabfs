# Review of the lab runs of 2026-12-24 (o55, r1, r3, r4, r5)

> **What:** an independent look at the evidence in `docs/lab/results/20261224-power-cut-r1`, `-r3`, `-r4`, `-r5`.
> **When:** before the result is quoted. **Sections:** verdict, findings, 1 evidence, 2 plan, 3 wording,
> 4 numbers, 5 before r5, what was run, 6 r5 (the run with trim, and what it means for rc5), 7 merged rc5 (`624f452c`; its two changed tests in 7.7).

## Verdict

**r5, the run with `--trim`, passes too: [section 6](#6-r5). The text from here to there is of r1, r3 and r4.**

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
| L2 | answered | There is no folder and no word about a run r2 of this day |
| L3 | answered | The evidence does not prove by itself that the binary was built from `7e4e20a7` |
| L4 | low | The verdict on `start` leaves out the block of round 4, although `acks.json` has it |

**L1.** `recover.redo-write` stops after the first *frame* behind the checkpoint, not after the first command.
I ran the scripts of the three volumes again with their seeds. Behind the last checkpoint that the writer had
reported, the first frame is a `Reclaim` in round 2 and the opening of a file (`HandlePin`) in rounds 6 and 10.
None of them writes file data. So "a start was cut after its redo had written a block" was not shown in the lab.
`block.go` and `Power-cut-verdict.md` say "the first command after the checkpoint", which is not right either.
For the judge this errs on the safe side: it can turn a FAIL into INCONCLUSIVE, never into a PASS. For later:
stop at the first frame that writes file data.

**L2.** `judge` cannot know of a folder that it was not given. If r2 began, its folder belongs here, also if
it did nothing; if the number was only skipped, one sentence in the result is enough. **Answer of the author:** r2
was planned and its facts were asked twice, the second time the room on f3 was too small; its window never opened.

**L3.** r1, r3 and r4 name the same two sums (`8c7cee46…`, FreeBSD `2e96abfa…`) and the commit `7e4e20a7`, and
the 12 scripts and host key files are byte for byte those of that commit. The evidence also has fields that
exist only since `0f0ad872`. But `commit` names the checkout, not the build. My own builds of `7e4e20a7` have
other sums, which path and Go version alone can cause. `go version -m` of the kept FreeBSD file settles it:
it should say `vcs.revision=7e4e20a7…` and `vcs.modified=false`. **Answer of the author:** both kept files say so.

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

## 6. r5

**r5 passes, and the evidence bears it out.** In 10 more cuts nothing acknowledged is missing, no wrong content
was served, and the 4 rebuilds are explained. Every `trim`, `pace` and `pointer` volume stood at its point. **It
supports merging rc5 with its key off. It does not yet support setting the key anywhere** (6.5).

Evidence at `b976ffe0`, same scripts and binaries as r4. Read from the same files as r4, and from `driver.log`.

### 6.1 Acknowledged writes and rebuilds

- `acks.log` counted again: no gap, equal to `acks.json`. **80 volumes** opened, each in the state after all
  acknowledged commands or one more. **120 synced streams** have every acknowledged frame. The control without
  fsync lost frames in all 10 cuts.
- 10 power-offs, guest gone 1.1 to 2.0 s after the request, unbroken chain of processes. `flush`: 204 syncs of the
  image for 200 appends with fsync, 4 without. Rocky's refused start came after the last case: no effect.

| Round, volume | Block stood at | Rewritten at frame | Synced up to |
|---|---|---|---|
| 2 `commit` | command 176, not acknowledged, newer than checkpoint 173 | never again | command 175 |
| 4 `start` (under the recorder) | the checkpoint | 1364 | 1351 |
| 9 `start` | the checkpoint | 1051 | 1048 |
| 10 `commit` | command 197, not acknowledged, newer than checkpoint 194 | never again | command 196 |

A cut may leave all four. In both `commit` volumes the command in progress had written its block, and its
checksum was not yet in the index.

### 6.2 Did each round stand at its point, and was something trimmed before?

**Points: yes, 30 of 30**, each reported before the power went.

| Volume | Points, with the number of cuts |
|---|---|
| `trim` | before-unlink 2, unlinked 2, dir-synced 2, floor-chosen 2, payload-written 2 |
| `pace` | before-rename 3, after-create 3, cut 2, trim-unlinked 2 |
| `pointer` | reuse-pointer 10: 5 with an older kept store, 5 without one |

**Trimmed before the cut: yes for `trim` and `pace`, no for `pointer`.** The evidence has no list of journal files,
and a short journal after the cut is no proof alone, because a start also removes what is below its floor. Two
things carry it:

- **By the point itself, 6 cuts:** `trim-unlinked` and `trim-dir-synced` come only after an unlink.
- **By replay, all 20.** I ran the scripts with their seeds up to the point and looked at the files. The `trim`
  journals began at frame 1686 or later when held, so many trims had run. The `pace` journals began at 373 to 467
  after one trim, and at 781 and 824 in rounds 8 and 4 after two. The lab's first start logged exactly my number
  of frames and bytes in 8 of 10 `pace` rounds (1 to 3, 5 to 7, 9, 10). Rounds 4 and 8 stood a few commands later.
- **`pointer` had its whole journal at the cut**, 1,698 to 1,744 frames. Only the start after the cut trims it.

**So a cut while the unlink was under way or fresh: 6. A cut between two unlinks of one trim, or in the first trim
of a volume: 0 shown.**

**Round 10 `trim`, "1 blocks accepted by the redo merge rule": right.** The power went when command 456 had written
its data and not yet its checksum. It writes `f000113` from byte 1988 on; the file had 2,727 bytes before. So the
start needs bytes 0 to 1987 of a block whose sum does not fit. They lie below the old length (clause T), command
456 did not touch them, and the redo writes the rest again. The replay accepts the same one block by the same clause.
The volume was compared byte for byte, and the next start accepted nothing. In round 5, at the same point, neither
the lab nor the replay needed the rule. **The rule judges by length; it does not look whether the kept bytes are right.**

**L1 holds for r5 too.** With the last checkpoint reported, the first frame behind it is a `HandleRelease` (round
2), a `HandlePin` (6) and a `Mutation` without its commit (10). No start was cut after its redo had written file data.

### 6.3 No half frame in `tear1m`

**Most likely chance, and r4 is the odd one, not r5.** The four runs with a working flush:

| Run | Half frames | Streams |
|---|---|---|
| 12-23 r3 and r4 | 2 | 104 |
| 12-24 r4 | 6 | 48 |
| 12-24 r5 | 0 | 40 |

- r5 against r4 alone looks unusual (p = 0.03, Fisher). Against the two of 12-23 it does not differ (p = 1), and
  at the rate of the other three together 0 of 40 comes about once in 9 times.
- I found no difference in the cut: same disk and command, last acknowledgement to power-off 0.82 s in the median (r4
  0.85 s), every stream writing to the end, 19 frames per stream in the last 0.5 s (r4 15). In r5 27 of 40 streams had
  a whole frame that nobody had acknowledged (r4 20 of 48): the frame in flight had more often arrived.
- The evidence cannot exclude a small effect of the additional load of `--trim`. For the result: 6 of 88 in both runs.
  **r5 adds no evidence about half frames**; in both runs no volume had one.

### 6.4 The numbers and the sentences

**r4 and r5 together: N = 22 cuts, R = 86 reused, B = 11 rebuilt**, of 97 volumes that were in use with a kept store.

| First start that finished after the cut | r4 reused / rebuilt | r5 reused / rebuilt |
|---|---|---|
| `reuse` | 8 / 4 | 10 / 0 |
| `commit` | 11 / 1 | 8 / 2 |
| `rotate` (even rounds) | 6 / 0 | 5 / 0 |
| `left` | 10 / 2 | 8 / 2 |
| `trim` | | 10 / 0 |
| `pace` | | 10 / 0 |
| **All** | **35 / 7** | **51 / 4** |

`pointer` is counted apart, because its store was closed cleanly before: 5 reused, 5 built from the journal. `plain`
and odd `rotate` rounds keep no store (18 and 15 volumes).

> No acknowledged command was lost in 22 cuts. In the 86 volumes whose store was reused, everything a client can read
> was right. 11 volumes were rebuilt from the journal; in each, the one block that the start named was one that the cut
> was allowed to take, and their other blocks were not examined. 20 of the 86 had dropped the beginning of their
> journal before the cut, so they had no rebuild to fall back on; all 20 started. In one of them the start accepted one
> block by the merge rule, rightly. In 10 more cuts the power went before the file `REUSE` was written; all 10 started.

> `judge` says PASS for r4 with r5, INCONCLUSIVE for r5 alone, because `--short` leaves out `full`, and INCONCLUSIVE
> over all four, because r3 has an empty `flush` case. r2 was planned and its window never opened.

I ran the first two calls again, with the same answers.

**What the trim part does not show:**

- a cut in the start of a volume that was trimmed, so no cut in the redo over a floor either;
- a cut in the first trim of a volume, or between two unlinks of one trim;
- a lost commit of a floor. A disk that honours the flush does not lose one, so B1, N1, N7 and N9 of the rc5
  review rest on their local tests;
- a disk that leaves out a sync. In my local mirror a `pace` volume then twice served wrong content without an
  error (tool review, round 4). A trimmed volume has no rebuild that would cure it;
- a full dataset with trim, a half frame at the end of a trimmed journal, days of use, a power loss of f3.

### 6.5 Does this support merging rc5?

**Yes, for the merge with the key off.** The review of rc5 passed `76388519` for that and left ZFS and power cuts to
o55. r5 cut the mechanism that rc5 switches on 20 times on real ZFS and found nothing against it.

**r5 did not run rc5.** Its binary is the merge base of `rc5-trim-key`. The kept store, the trim and the pace with trim
on are the same idea there, but rc5 changes the choice of the floor and of the journal's beginning, adds a pace for
"key off again", and opens the volume through the daemon. No power cut has tested those parts.

**Before the merge:** `rc5-trim-key` (`cbdf4ace`) no longer merges cleanly: `internal/daemoncli/replserve.go` and
`nfskeys_test.go` conflict with `main`. The first holds the lock between trim and replication (N3, N8), and `main` has
changed `internal/storage` since. The merged result needs a short review and the tests of rc5. Done: [section 7](#7-merged-rc5).

**Before the key is set anywhere, canaries included,** point 1 of rc5's own check list is only partly met:

| Asked of o55 | State |
|---|---|
| `--trim`, cuts during a pace step and at the pointer write | done; the pointer only before its write |
| the undo of gc5 | not shown: no write failed inside a frame, in r4 or r5 |
| measurements 1 and 2 of plan 6 on ZFS | not in this evidence |

I would add two: one window with a build of the merged rc5 through the daemon key, and a cut in the start of a
trimmed volume. The runbook should also say that trim needs a disk that honours flushes, such as `virtio-blk` here and
not bhyve's NVMe. The rc5 review says that a block lost by such storage "fails its checksum and is not served"; my
mirror shows that this does not always hold.

### What was run for r5

`judge` of `7e4e20a7` over r5 and over r4 with r5; the counting script; the scripts of all 30 trim volumes up to their
point, `pace` once more from command 150; the `left` volumes of rounds 1, 5 and 9. The replay ran on Linux without a
power cut. The tests were temporary and are not pushed. rc5 was read, not run. No full suite, nothing fixed.

## 7. Merged rc5

**The merge may go to `main`, with the key off. Nothing in it needs a change first.** Reviewed: `624f452c` on
`rc5-merge`, that is `main` `3084484e` with `cbdf4ace`; the code is that of `5dfebd00`. The key itself stays
forbidden, as the runbook now says. Two low findings are about documents; a third, M3, is about a test that `25ba0b01`
changed later ([7.7](#77-the-two-changed-tests-25ba0b01)):

| | Weight | What |
|---|---|---|
| M1 | low | The check list in the spec ("before the key is set anywhere") knows neither the window with this key nor the disk that must honour flushes. The runbook names both, but it sends the reader to that list for the gates |
| M2 | low | A cut in the start of a trimmed volume, the other half of my condition in 6.5, is in neither text |

### 7.1 The conflicts

Right. I let git merge the two parents again and compared: in the code only the two conflict files differ from the
automatic result. `replserve.go` has `store` of `main` and `inUse` of rc5; `nfskeys_test.go` has the longer key list of
`main` plus `metrics` and `trim`. The rest of rc5's change to `internal` is line for line that of its branch.

The order that results in `startReplicationServe` is the right one: lock, look for `REUSE`, second root, roles. The
lock is given back after both roots are closed.

### 7.2 Can a trimming and a replicating daemon meet?

**I found no order in which they do.** The second root is opened while the lock is held and after the look for `REUSE`.
Closing it does not free the lock, which belongs to a descriptor of its own. The checkpoint store of `main` locks a
directory too, but a deeper one, not the journal's root. It ran beside rc5's lock without a clash.

Two temporary tests on this commit, with `all_origin_checkpoints` and `all_origin_retirement` on:

| Order | Result |
|---|---|
| three replicating daemons run and have published a checkpoint, then trim starts | refused on each; the lock is held |
| they have stopped, then trim starts | refused on each, also after a start with neither key; no `REUSE` written; the lock is free |
| their `normal-journal` was moved away, `incarnations` is left | refused |
| trim is held just before it writes `REUSE`, the replication starts | the replication runs, trim gives up |
| after that | each is refused: `incarnations` stops trim, `REUSE` stops the replication. One start without a key frees the volume for the replication (rc5's own test) |
| trim runs, or has stopped, then the replication starts | refused; it leaves only an empty directory, which the next start with trim removes |

Both ran in one process; `flock` counts by open file, so two processes behave alike. Somebody who moves both marks away
by hand still gets past the check, as before the merge.

### 7.3 What `main` changed under rc5

Nothing that the floor, the choice of the journal's beginning or the pace relies on. Since `7e4e20a7`, `main` did not
touch `committer.go`, `reopen.go`, `floor.go` and the redo in `internal/storage`, nor `internal/apply`,
`internal/index` or the journal's writer, trim and recovery.

There is one contact. 6c6 gave the exported image a receipt floor, and `catalogImage` fills it from
`Store.receiptFloor`, the field that a trim raises. It does no harm: `Export` refuses a trimmed store before it gets
there, as it did before, and the only other caller works on stores that were loaded from an image and never trim. So
no image with a floor comes out of a trimmed volume.

### 7.4 Without the key

**The files are the same, except for the page layout of `index.db`, which also differs between two runs of `main`.**
I ran one script on both commits, three times each, with fixed random numbers and a fixed clock: 450 steps (create,
write, remove) over three starts. Journal, payloads, identities, names, modes and sizes were identical in all six
runs. The three indexes held the same keys and values (1,548, 753 and 2,344). So "byte for byte" holds for
everything but the index file, and for that the content holds.

The script used the local service, not NFS, and no kill.

### 7.5 Tests on this commit

All passed on Linux, without the race detector; nothing failed.

| Package | Passed |
|---|---|
| `internal/storage`, `storagecrash` | 119, 78 |
| `internal/fsservice` | 271 |
| `internal/daemoncli` | 415 |
| `internal/nfsfront/nfsdev`, `internal/apply` | 15, 49 |
| `internal/journal/segment`, `internal/logicalview` | 222, 44 |

These count top-level tests. rc5 brings 58 new ones: 56 passed, and the other two are helpers that other tests start as
a child process, so they skip when run alone. The tests that need a ZFS dataset or a lab guest skipped too.

### 7.6 The runbook

The new sentences are true and strict enough. The three open gates agree with 6.5, "cut the mechanism 20 times, not
this key" is exact, and section 5.1 of `Power-cut.md` does say what is quoted. Beyond M1 and M2 one nuance: the test
that twice served wrong content simulated the cut; "after a power cut" reads as if it had been a real one.

### What was run for the merge

What stands above. The temporary tests are not pushed. Not run: the race detector, FreeBSD or ZFS (only `go vet` for
FreeBSD), the rest of the suite. The race run on `5dfebd00` still has to pass; I have not seen its result.

### 7.7 The two changed tests (`25ba0b01`)

**Both changes are right, and the verdict above stands.** The tests that use them check what they checked before. One
low finding:

| | Weight | What |
|---|---|---|
| M3 | low | `lostCommit` now takes every trim beyond `next_floor` for a later trim that ran first, and makes the volume again, up to five times. Before, that failed at once. So a trim that goes too far only now and then can hide |

**`lostCommit`.** The volume it hands out must still meet the same condition: the trim reached exactly `next_floor` of
record P, whose index is put back. All assertions behind it are unchanged. Under the same kind of load (12 processes on 4
cores, a third of them with `-race`) the old fixture failed 5 of 396 times, each time with a trim that had not come;
the new one failed 0 of 504 times and never had to make a volume again.

**`TestReviewTrimmedFurther`** is stricter than before. It needed one volume of five with a wrong beginning; now the
second volume must have one. Its kill comes while the service works, so it could in theory hit a half-written frame,
which the helper `halfFrame` does not expect. That did not happen in 258 runs under load, 44 of them with `-race`.

**Can a real fault hide?** I planted four faults, one at a time:

| Fault | `lostCommit` and its tests | `TestReviewTrimmedFurther` |
|---|---|---|
| no trim ever runs | fails, after 20 s | fails: "nothing was trimmed" |
| a start accepts any beginning | `TestLostCommitInterruptedTrim` fails: "it started" | fails |
| every trim goes to the record's `next_floor`, one step too far | fails, but says "a later trim ran first, five times" | passes; not its subject |
| every third commit's trim does so | fails here, on the first trim of a volume; only because the same commit is hit each time | passes |

M3 matters because `lostCommit` is a good detector of the last two: the `TestTrim*` tests of `storagecrash` and the
tests of `fsservice` with `Trim` in their name all pass with every trim one step too far. I did not try the rest of
the suite. A cure would be to make the volume again only if the committed floor has reached the anchor, read while the trim is
held; a later trim has such a floor, one that went too far has not. A test that compares each trim with the floor of its
record would be better still.

**The claim about the lock is right.** The commit that `waitLayer` waits for never needs the source lock:

- `runCommit` syncs payload files, chooses the floor, updates and rereads the index, takes the store's own mutex, and
  then closes `done`. Only after that does it start the trim, and in the product only the trim takes the source lock.
- The one floor holder of the product (`preparedHolder`) takes a small mutex of its own. The index reads and the
  holders of the store's mutex do not wait for the source lock either.
- A clean stop shows it in practice: `Close` holds the source lock while the last commit runs, also with trim on.

What would hang is to wait for the *trim* under that lock, as the fixture did in effect. The product waits for a trim in
two places, `WaitTrimmed` and `StopTrim`, and both run before the lock is taken. Two things could break this later: a
floor holder that takes the source lock, and a failpoint that holds a commit, which only tests and the power-cut tool
set.

Run for this part: all 13 tests that use `lostCommit`, or stand beside it in the files `rc5_review2_test.go` and
`rc5_review3_test.go`, and `TestReviewTrimmedFurther` with `-race`; all passed. The planted faults are not pushed. The
lock was judged by reading. No full suite, nothing fixed.

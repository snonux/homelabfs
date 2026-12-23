PASS with conditions

# Review of the power-cut tool before a lab run (o55)

Reviewed on 2026-12-23: `o55-clean` at `82008a07`, which contains `o55-inside` (`41e8ac55`) and `main`
(`0b106aaf`). I began with `o55-clean` at `a07908cb`; its author pushed the final commit during the
review, and the difference was read and tested. Merge partners: `vc5-zc5-lock` at `d63bcdb4`,
`gc5-zfs-full` at `4f75ba66`. No lab host was contacted, no full suite was run, nothing was fixed.

What it is: the independent review of the judge, the Go tool and the lab scripts. Read it before the
build for the next power-cut run, or when a rule of the judge changes. Sections: the findings, then the
answers to the questions in the order they were asked (1 judge, 2 block classes, 3 padding, 4 `--clean`,
5 merges, 6 what a PASS needs), then what was run.

**In short.** The branch may be merged. It must not go to the lab as it is: a correct plain run would
end INCONCLUSIVE (T1), and rules may not change once a run has begun. The decision about blocks at the
checkpoint is right by the code. The hole is beside it: a block at a version *since* the checkpoint
passes even where a sync had promised a later one (T2). `--clean` destroys only what it names and
brings Rocky back, but it says nothing if the named run failed or was never read out (T7).

**Conditions for the lab run**

1. T1 and T2 are changed, before the build and before the first run.
2. One build holds this branch, `vc5-zc5-lock` (at least `d63bcdb4`) and `gc5-zfs-full` (section 6).
3. `--clean` does not name r3 or r4 until the blocks of their 20 rebuilds are read out, or the owner
   gives them up (condition 4 of `REVIEW-o55-evidence.md`).
4. The power-off rounds of the segment test are recorded with the acknowledged count (T9).

## Findings

Tests are on `o55-tool-review-tests`: `internal/powercut/review_tool_test.go` (Go) and
`tools/lab/test_power_cut_review.py`. "Fails" means: it fails today and holds what is asked for.

| # | Finding | Blocks merge | Blocks lab run |
|---|---|---|---|
| T1 | A correct run on ZFS cannot pass: `full inside a frame` counts in `all` | no | **yes** |
| T2 | A synced version that is lost passes as harmless if the block holds an earlier one since the checkpoint | no | **yes** |
| T3 | Copied evidence counts: one attempt as four, one cut as twelve rounds | no | no |
| T4 | A window whose `state` says `window failed` passes, and no word of it | no | no |
| T5 | One empty file, and nothing is judged, not even a loss beside it | no | no |
| T6 | Different scripts or recorders under the same FreeBSD binary are not named | no | no |
| T7 | `--clean` is silent about a failed or unread run | no | only for r3 and r4 (condition 3) |
| T8 | Merge with vc5: 2 text conflicts, and a third break that git does not show | no (the vc5 merge) | yes, until merged |
| T9 | `TestZFSFull` passes without a power-off and without the acknowledged count | no | no, but its result is no proof without it |
| T10 | `full` no longer fills with the frames a client sends | no | no |

### T1. A correct run cannot pass

`JudgeAll` puts both verdicts of `full` into `all`. In the VM 5 of 5 attempts were full, opened with
everything, and none failed inside a frame. That evidence gives `full` PASS, `full inside a frame`
INCONCLUSIVE, so `all` INCONCLUSIVE.
**Reproduce:** `TestReviewACorrectRunOnZFS` fails.
**Asked for:** `full inside a frame` becomes COUNTED, like the torn tails: it is printed, half a frame
left behind is still a FAIL, and "none inside" lowers nothing. The document (the case table, section 4
and section 9) then says where the undo inside a frame is shown instead.

### T2. The harmful case that passes as harmless

`BlockReport.harmless` looks at `synced` only for a block at the checkpoint. `BlockSince` and
`BlockMix` pass whatever was synced. C1 had synced version B of a block; the disk brings back version A,
written after the checkpoint but before B. That is a lost fsync, the very thing this test looks for.
**Reproduce:** `TestReviewSyncedVersionLost` fails: 12 volumes, 11 such blocks put back, 11 pass, each with
the right state after the rebuild. Example: checkpoint after 136, command 143 stands in the block,
146 had rewritten it, C1 had cut in 148.
**How likely:** rare with the lab's 16 KiB interval, where a commit covers 1 to 4 commands (none in 61
volumes), so the test uses eight times that. The `pace` job of `--trim` has exactly that interval
(128 KiB). A disk that loses syncs in general would still show elsewhere, as `older than the checkpoint`
or as a lost acknowledgement.
**The excuse in the comment** (the redo of an earlier start may have written the block again) holds for
`start` jobs only. All other volumes are opened for the first time after the cut.
**Asked for:** the report also names the next command that rewrote the block after the version found; for a
job without `Resume` a next command below `synced` is a fault, and equal to `synced` is undecided, as
for the checkpointed block. This adds a field to the evidence, so it has to be in the build.

### T3. Evidence that is copied or mixed

`attempt-K.json`, `cut.json`, `flush.json` and `verify.json` name neither run nor round.
**Reproduce:** `TestReviewOneAttemptIsNotFour`, `TestReviewCutOfAnotherRound` (one process, cut twelve
times, one pair of boots) and `TestReviewFolderOfAnotherRound` fail: all three are a PASS.
It takes a hand that copies files; a crash of the driver does not do it. A copied `verify.json` is
usually caught by its count of acknowledgements.
**Asked for:** at least that boots and start times differ between rounds, and attempts by name or filler.

### T4. A window that was cut short

The judge does not read `state`. Missing rounds are found only through the volume that the round before
left. **Reproduce:** `TestReviewWindowThatFailed` fails. A failure in `flush` or `full` is INCONCLUSIVE by
itself; one in `j0` or `bench` is not, if another run brings `full`. **Asked for:** name it.

### T5. A driver that dies while it writes

The driver writes `attempt-K.json` and `flush.json` by redirection, so a lost ssh leaves an empty file.
`judge` then ends with an error (exit 2). That is never a PASS, but good rounds, and a FAIL beside them,
cannot be read until somebody removes the file by hand.
**Reproduce:** `TestReviewACutOffFile` (5 files) and `TestReviewALossBesideACutOffFile` fail.
**Asked for:** an unreadable file is a hole with its name: INCONCLUSIVE, or FAIL if there is a loss.

### T6. Two builds

Two FreeBSD binaries are INCONCLUSIVE, as they should be. The sum of the workstation's binary, which plans,
records and judges, and those of the scripts, which set quota and record size, are in
`plan.sha256sums` but are not compared. **Reproduce:** `TestReviewOtherScripts` fails. **Asked for:** name it.

### T7. `--clean` and evidence that is not complete

It wants `finish passed`. That only means that Rocky is back; it stands there after a failed window and
after a FAIL as well. **Reproduce:** in `test_power_cut_review.py`
`test_review_a_lost_write_is_not_destroyed_in_silence` and
`test_review_a_run_without_its_results_is_not_destroyed_in_silence` fail: plan and dry run name the run and
not that its window failed, its verdict is FAIL or a round has no `verify.json`. With `--apply` the
failed run was destroyed. A failed run must stay removable (r2 is one), so this is no call for a
refusal. **Asked for:** the plan, the dry run and the driver's log say, for each run, its window state, the
verdict and the rounds without a result; better still, a second word is needed for such a run.

### T8. The four branches together

- `82008a07` with `gc5-zfs-full`: clean. `o55-inside` with `o55-clean`: already merged.
- `82008a07` with `vc5-zc5-lock`: conflicts in `docs/lab/Power-cut.md` (the safety rules; keep vc5's new
  sentence about the lock) and `internal/powercut/rehearsal_test.go` (`neverStood`, `killResult`).
- **Not shown by git:** vc5's `vc5_zc5_review_test.go` calls `harmless` and `killResult` with the old
  arguments, so the package's tests do not compile. `harmless` needs `m.Block` and `synced` as well.
- With these resolved in a scratch tree, `go vet`, the judge tests, the undo tests of the segment
  layer, a whole window and an interrupted one pass. One test of vc5 fails there,
  `TestReviewStartOfATornVolume`. It fails on `d63bcdb4` alone as well: it holds
  a copy of the condition that `neverStood` has replaced. That is vc5's to settle, before its merge.
- **Fixed in vc5 during this review:** at `099173de` the recorder inherited the lock, and `finish` was
  refused after a SIGKILL of the driver for as long as the recorder waited (its limits add up to 20
  minutes), with Rocky down. At `d63bcdb4` it does not
  (`test_review_the_recorder_does_not_hold_the_lock` passes on the merged tree). An older vc5 must
  not be merged with this branch.

### T9. The segment test proves less than it seems

After `POWER OFF NOW` I killed the process, with no power-off and on tmpfs, and ran it again without
`HFS_ZFS_FULL_ACKED`: PASS. Without that number a journal with any number of records passes, and
nothing looks at the boot. (Run at `4727e20b`; the restart path is the same at `4f75ba66`.)
**Asked for:** a restart without the number is refused, and the record of each round names both boots.

### T10. What `full` still tests

See section 3.

## 1. Can the judge be wrong?

**PASS for something not measured:** the old way (a missing number read as 0) is closed; missing fields,
missing attempts and a round of another run are found. What is left is T2, T3, T4 and T6.
**A crash of the driver** gives no PASS (T5). **FAIL for a correct run:** I found none. Cuts and
finished syncs pair one to one with Reuse on, and the `S` line names the earlier command when in
doubt. T1 and T5 are the ways in which a correct run does not pass.

## 2. The block classes

**The decision is right by the code.** A block is written in place without a sync, and its sum goes straight
into the index, which can be durable before the block. Only two things promise a block: C1
(`beforeCommit`: an fdatasync of every file of the interval, after the cut and before the index
commit), and the commit that rests on it. Between two checkpoints there is no promise until the next
C1 has finished. So a block at its checkpointed version is what a lost, unpromised write leaves,
exactly if the first later command that rewrites it is above the last finished C1. The code asks for
that (`Rewritten > synced`), and leaves equality undecided, which is right: the cut may fall before or
after that command. The rebuilt state comes from the journal and is compared apart.

**Own attacks:** swapped neighbours in one file: 2 swaps, 1 named by the start, a fault, as wanted; the
other was written over by the redo. Aged blocks: T2. Flipped bits are the authors' test and were not
repeated.

**Two smaller gaps:** the `S` line comes with the next command unless the job is held, so a C1 that
finished just before the cut may be unreported, and a checkpointed block then passes (the document says
so). A trimmed journal cannot be compared; that is INCONCLUSIVE, which is the safe side.

## 3. The padding and the filler

`full` still runs the default path: Reuse off, the default segment size, the real service and writer. The
watch only measures. Two things changed:

- **T10:** every long frame is now exactly 64 KiB and begins at a 16K border. The product's frame of a
  64 KiB write is about 66 KB and lies anywhere. That was the normal case at a full disk, and `full` does
  not test it any more. The price bought nothing: no write failed inside a frame in 5 of 5 attempts, and
  with 128K records (attempts 1 to 3) none can. Asked for: attempts 1 to 3 without pads, 4 and 5 with.
- The filler takes 66 MiB of 96, so about 13 MiB of journal are written before the first failure, not 48.
  In exchange the same volume starts again on a nearly full disk up to 8 times, which is new and useful.

**Other cases are not weakened:** pads and fillers belong to `Fill` jobs only, which are `full` and `undo`.

## 4. `--clean`

**Something other than the named run:** I found no way. The name is exact, older than this run and named once.
The guest checks the whole pool for names below it and for clones elsewhere; there is no `-R` and no
`-f`; every run is looked at before the first is destroyed. The new `undestroyed` changes only the
message. A hostile operator can build a false evidence folder with `--evidence`, but has root in the
guest anyway.
**A run without complete evidence:** yes, T7. A tired operator who types r3 for r2 gets no hint.
**Rocky down:** no. Every doubt is a STOP and then `finish`; after a SIGKILL `finish` works by hand. A
cleaning counts in Rocky's downtime (up to 15 minutes for each run), and a guest without room is
only a NOTE before Rocky stops, so read that NOTE.
**The room:** 0.43 GiB for a trim round was measured as growth of the image in a VM. It does not see
blocks that are written over and kept by f3's snapshots. The factor of 2 and the 5 GiB before each case
cover that.

## 5. Do the branches fit together?

This branch and `gc5-zfs-full` do. With vc5 the merge needs hand work, listed in T8.

## 6. What a PASS of o55 needs

**I agree with the proposal**: plain and `--trim` in the lab, no `--undo` window. ZFS leaves part of a
frame only for aligned multiples of the record size. The product's largest frame, about 66 KB, is
smaller than one record of 128K, so in the lab the points inside a frame cannot be reached, and a
window for them would measure the padding. What is missing:

1. **Rules first:** T1 and T2, and the text that says where the undo is shown.
2. **One build** with this branch, vc5 and `gc5-zfs-full`. The last one changes the journal writer on
   every start, so a plain run without it would have to be repeated.
   The full suite passes on exactly that commit, as AGENTS.md asks before a lab window.
3. **Lab runs with that build:**
   - plain with every case: 12 rounds are enough by the rules (22 GiB). I would take 24 (28 GiB), as r4
     did, because rebuilds cost samples of `start`;
   - `--trim --short`: 12 rounds (17 GiB) meet the counts; 15 visit each of the 5 trim points 3 times;
   - judged together, with `--trim`, both named before the first begins. r3 and r4 are another build and
     do not count.
4. **The segment test on ZFS in the VM**, built from the same commit: `undone` with a hard power-off, at
   least 3 times, each with the acknowledged count and both boots written down: every one must open.
   `failed` at least 3 times: half a frame there is the known gap, a missing record is a FAIL. The
   results go into the repository.
5. **What stays open and has to be said in the result:** between the truncate and its transaction group
   (about 5 s) a power loss can bring half a frame back, and the start then refuses. The segment test
   does not close that, and it does not run the service. The kill rehearsal `TestKillInUndo` covers the
   service at these points, without a power loss.

## What was run

Only small tests: my own on `82008a07`; the authors' `Clean` class on a merge of `41e8ac55`, `a07908cb` and
`4727e20b` (20 passed); and on scratch merges of all four branches the tests named in T8.

## Round 2

**Not yet ready for the lab run: two rules of the judge have to change first (R1, R2).** Everything
else that round 1 asked for in T1 to T7, T9 and T10 is done. The merge itself is fine.

Reviewed on 2026-12-23: `82008a07..35b0bd4b` in `internal/powercut` and `tools/lab`. `main` at
`a361c055` has the same files there. No full suite, no lab host, nothing fixed. My tests of this round
were temporary and are not pushed; each finding says how to repeat it.

| # | Finding | Before the lab run |
|---|---|---|
| R1 | A lost sync in a `start` volume passes as harmless, without a word (the T2 exception) | **yes** |
| R2 | A start that is refused on the full dataset passes `full` and `all`, without a word | **yes** |
| R3 | A start's truncate that fails is recorded nowhere, whatever the error | no, but name it |
| R4 | `power-cut-vm.sh zfsfull` accepts a loss at `failed` | no; before its result is used as proof (5.2) |
| R5 | A `state` that is missing, empty or without an end is not named | no; judge after `finish` |

### 1. The exception of T2: too wide, and a real loss hides in it (R1)

The reason given is that an earlier redo may have written the block again. How much the first start had
redone when the power went depends on its point, and the plan and `acks.json` say which it was:

| First start was cut at | What its redo had written | A version since the checkpoint under a later sync |
|---|---|---|
| `recover.index-opened` | nothing | a loss: **FAIL** |
| `recover.redo-write` (`Nth: 1`) | exactly the first frame after the checkpoint | a loss, unless the version found is that frame's: then **not decided** |
| `recover.redo-committed`, `recover.serving` | everything, and committed | cannot occur: the first start meets the block itself and is judged without the exception |

**Measured.** I put 8 versions back that C1 had synced over, as the cut of round n would lose them, then
held the start of round n+1 at each point, copied the volume as a kill leaves it, and verified it:

| Point | Held | Block as the loss left it | `harmless` | `all` |
|---|---|---|---|---|
| `index-opened` | 8 of 8 | 8 | 8 | **8 PASS** |
| `redo-write` | 7 of 8 | 7 | 7 | **7 PASS** |
| `redo-committed`, `serving` | 0 of 16 | | | the first start names the block |

`all` is `JudgeCuts` on made-up good rounds with the measured block and sync in one `start` job. Of
the 7 at `redo-write`, 6 hold a version that the first frame did not write, so they are losses too.
One (version 141, checkpoint after 140) is truly undecidable. I used eight times the lab's interval, as
in round 1. With the lab's own interval two versions between two commits are rare, so this is a hole in
the rule, not a sign that r3 or r4 lost something.

`pointer` volumes: nothing hides there. They stop cleanly before the start, and the checkpoint is then
at the end of the journal (450 of 450 commands, with and without a kept index), so no version since the
checkpoint exists. The exception is not needed for them. A first start that rebuilds is safe too: its
new store has its checkpoint at the end (3 of 3), so the old store's syncs are never held against it.

**Asked for:** set `Redone` only for a `start` job that stood at `recover.redo-write`, and only if the
version found, or a part of a mix, is that of the first command after the checkpoint. In that case, with
a later version synced, the verdict is a named "not decided" and INCONCLUSIVE, never harmless. In all
others the rule for a first start holds: FAIL. If that is too much now, the smallest safe change is that
`Redone` with `0 < Rewritten <= synced` is never harmless but a FINDING that says "not decided".
`TestAVersionSinceTheCheckpoint` ("written again by a redo", PASS) and `startedBefore` hold today's rule
and change with it, as does the paragraph "One exception" in `Power-cut-verdict.md`.

### 2. T1, T3, T4: what passes and what does not

- **A correct run on ZFS can pass.** With no write inside a frame `full` is PASS, `full inside a frame`
  COUNTED, `all` PASS. While the window runs, `state` has no end yet and `sofar` does not stumble over it.
- **A loss cannot pass**, also beside a broken file, in a copied round, or in a result file that is cut
  off, except for R1. A refused start cannot pass either, except for R2.
- **A hole cannot pass.** Empty, `null`, `{}` and `[]` in place of `verify`, `acks`, `cut`, `left`, `flush`
  and an attempt: all INCONCLUSIVE and the rest is judged. Copied attempts and cuts are INCONCLUSIVE.
- **A failed window can still pass, by design**, and `runs` and `all` both say `window failed`. I accept
  the reason in the document: what was cut has to be judged and what is missing is a hole. But the exit
  status is 0, so whoever reads the result reads the lines, not only `PASS`.
- **R5:** no `state`, an empty one, or only `window started` gives PASS and no word. The last is right
  during the window and wrong afterwards (a driver that was killed). So the verdict that counts is made
  after `finish`; better, a missing or empty `state` is named.

### 3. The start's own truncate

**The new recording hides no refusal.** `watch.failed` only leaves the error out of `write_error` and
`undo_error`; the file still returns it to the start, and a refused start in a cut round is still `N`,
so FAIL. Leaving it out there is right: it is neither the failed write nor its undo.

But the question leads to two real gaps in `full`:

- **R2.** `fillUntilInside` starts the volume again on the full dataset after a write that failed between
  two frames, the normal case on ZFS. If that start is refused, the error goes into `stop`, and nothing
  in the judge reads `stop`. `VerifyFull` then opens the volume with more room, and that decides alone.
  **Measured:** a second start whose journal cannot be opened (EIO), four such attempts: `full` PASS,
  `all` PASS, the refusal in no line. That a full pool does not refuse a start is just what gc5 now
  promises, and "a volume does not open" is a FAIL in the rules. **Asked for:** a field of its own for a
  refused start (the `stop` of a `Close` after a failed write is another thing), and FAIL. It was there
  before this change; I missed it in round 1.
- **R3.** The comment says that a full disk refuses this truncate, but every error is left out, also EIO.
  The start goes through, all writes are refused, and the attempt ends with `NO_SPACE`, no `write_error`,
  and "nobody measured where the write failed". Measured with EIO and EDQUOT: `all` PASS both times.
  Nothing acknowledged is lost, so PASS can stay. **Asked for:** the error in a field of its own and in
  the line of the attempt.

### 4. What must change before the lab run begins

1. **R1** and **R2**: both are rules, so they cannot change after the first run.
2. **One build.** `vc5-zc5-lock` (`d63bcdb4`) is on neither `35b0bd4b` nor `main`. If it belongs to the
   lab build (condition 2 of round 1), it is merged first: `docs/lab/Power-cut.md` conflicts, and
   `judge.go` and `rehearsal_test.go` merge as text only, so the judge's tests run again on the result.
   Merged after the plain run, it would make that run void.
3. Unchanged from round 1: `--clean` does not name r3 or r4 before their 20 rebuilds are read out or given
   up. `--clean` now shows this, but refuses nothing.

R3 and R5 change no verdict and may go along. **R4** concerns the VM, not the window: at `failed` every
exit 1 is accepted. With a fake second run that says `3 records, want the 41 acknowledged ones` the script
ends with 0 and `window passed`, though 5.2 calls that a loss at either point. Until it tells the two
apart, somebody has to read each `failed-K.after`.

**Run in this round:** the judge, load, full and review tests of `internal/powercut` that this change
touches (28 passed), and my own attacks above.

## Round 3

**R1 and R2 are right as changed. One older rule still has to change before the lab run (R6): a correct
run would end INCONCLUSIVE more often than not.** That does not come from the new "not decided", which a
correct run practically never meets, but from "the cut fell in that command".

Reviewed on 2026-12-23: `4b4363e0..78edaecf`, rules only. No full suite, no lab host, nothing fixed; my
tests were temporary and are not pushed.

### 1. R1 and R2: my own attacks again

| Attack | Round 2 | Now |
|---|---|---|
| Lost sync, next start cut at `index-opened` | 8 of 8 PASS | **11 of 11 FAIL** |
| The same at `redo-write` | 7 of 7 PASS | **11 of 11 FAIL** (none held the first command's version) |
| The same at `redo-committed`, `serving` | the first start names the block | the same, 22 of 22 |
| `pointer`: a version since the checkpoint | cannot exist | the same (450 of 450) |
| Four attempts, start refused on the full dataset (EIO) | PASS, not named | **FAIL**, named |
| A start's truncate fails (EIO, EDQUOT) | PASS, not named | PASS, named |
| `state` missing, empty or without an end | PASS, not named | PASS, named |

The authors' tests cover the first command after the checkpoint and a start that never reached its point:
both INCONCLUSIVE and named "not decided"; they pass. The excuse in R2 is narrow enough: it wants an error
for want of space **and** less than 4 MiB free where payload and index lie, and even then gives only
INCONCLUSIVE. In a window that is a dataset of its own with room, so there every refusal is a FAIL. I did
not try a start on a real full ZFS dataset.

### 2. How often a correct run meets "not decided": practically never

- **By the code.** The second start repeats the same first frame. If that frame writes the whole block, the
  block is right again and nothing is named. If it has to merge, the first start had merged it too, so the
  block still stood at the checkpoint and no later version had been on the disk. The same holds for a start
  that was cut anywhere in its redo.
- **Measured.** On a disk that loses only unsynced writes, 12 blocks were named after a start held at
  `redo-write`; none was "not decided".
- **In r3 and r4** none of the 6 volumes whose start stood at `redo-write` was rebuilt afterwards, and no
  start was still on its way at its cut.

### 3. R6: the undecided case that a correct run does meet

`harmless` wants `Rewritten > synced`, `fault` wants `Rewritten < synced`. If they are **equal** the result
is a FINDING, so INCONCLUSIVE for `all`. The rule assumes that this is rare and cannot be known. Both are
wrong:

- A `write` or `truncate` of the script first opens the file, and that puts a `HandlePin` frame of its own
  into the journal. That frame can fill the interval. The cut then falls in command n, but **before** its
  write. The checkpoint holds n-1, `S` says n, and the write of n is not synced. If the power cut takes it,
  which is allowed, the block stands at the checkpoint with `Rewritten` = `S` = n.
- Measured with every commit finished: 85 of 275 cuts in a `write` or `truncate` (31 %) were of this kind,
  none in the other commands. At such cuts the write of n was never on the disk (6 of 6); at the others it
  always was (7 of 7).

**The rate.** I ran the plans of 48 rounds with the lab's sizes and pauses, took copies at random moments
and put back everything after the checkpoint. 13 copies in which a
commit was pending are left out, for there the model takes too much away. No FAIL. 88 of 275 `reuse` and `left` volumes were rebuilt
(32 %); in r3 and r4 it was 17 of 52 (33 %), so the model fits. **17 of the 88 were INCONCLUSIVE (19 %), all
by this case.**

In the lab most rebuilds are harmless for another reason: the command that rewrites the block was still
running and no `S` can name it. In the table of r3 and r4 the rewriting command was acknowledged, and the
next one after the checkpoint, in 7 rows. That gives about 7 x 19 % = 1.4 such findings in 26 rounds:

| Run | Expected findings | A correct run ends INCONCLUSIVE |
|---|---|---|
| 24 plain rounds | 1.2 | about 70 % |
| and 12 to 15 `--trim` rounds | 1.9 to 2.0 | **about 85 %** (plausible: 55 to 98 %) |

The number is rough: it rests on 7 rows and on a model. I also ran those 7 rows again with their own seeds,
8 times each: the cut fell in n-1, or after the write of n, every time. So **r3 and r4 themselves would
probably have passed**, which at this rate happens about once in four times. They did not record `S`, so
nobody can say for sure. The `trim` and `pace` volumes add nothing (0 of 90 rebuilt); the `reuse` and `left`
volumes of those rounds do.

**Does that make the run pointless?** As a test, no: a loss, a refusal or a wrong block is still a FAIL, and
every other case is judged. As a gate, nearly: `all` would most likely not be PASS, the evidence could not
settle it afterwards, the rules may not change then, and **more rounds make it worse**, for one finding
stays in every joint verdict.

**Asked for, before the first run:** the writer says for each finished sync not only the command but how far
the journal was at that cut: the sequence that the commit names as its checkpoint. A version whose COMMIT is
at or below it is synced, any other is not. Then "equal" is always decided, a real loss there becomes a FAIL,
and no correct run is held up. **Not** a way out: to call "equal" harmless. If the cut came after the write
of n, it is a lost sync.

This rule is older than this change. I had it before me in rounds 1 and 2 and wrote in round 2 that a correct
run can pass; for this case I had not checked that.

### 4. Before the lab run

R6. The rest of round 2, section 4 (one build, `vc5-zc5-lock`), stands; its point 3 is done: the 20 rebuilds
of r3 and r4 are read out.

## Round 4

**May the lab run start with this tool: yes**, with `7e4e20a7`. R6 is fixed, and I found nothing that makes
a correct run fail or a readable loss in a reused store pass. The result has to be worded more narrowly than
"no synced write was lost" (section 3); that needs no new build.

Reviewed on 2026-12-23: `0f0ad872` as merged in `7e4e20a7`. No full suite, no lab host, the author's long run
not repeated, nothing fixed. My test is on `o55-tool-review-tests`
(`internal/powercut/review_lying_disk_test.go`).

### 1. The frame

**Taken at the right moment.** `apply` writes the payload, enters the file in the layer, sets the mark and
only then may cut, all under one lock. So the cut's frame has every write at or below it in this interval or
in an earlier one, and C1 syncs those files before the store names the frame. `gate.go` changes nothing in
this: it only puts wrappers over the roots.

- **Too much (a false FAIL): no way found.** The writer reads the frame after the count of syncs, so it can
  be newer than the command beside it, but it is still a finished sync. If command and frame disagree, the
  frame decides.
- **Too little: one gap, a small one.** The author is right: a sync that is done but not reported is unknown,
  and a loss under it counts as harmless. The gap is open from the end of C1 until the index has its new
  checkpoint or the next command ends, whichever is first. After that the checkpoint itself convicts.
- **What the run loses by it: a few percent of the volumes that write on.** In round 3, 13 of 288 copies at
  a random moment (4.5 %) had caught a commit under way, and that time is longer than the gap. In 203
  untrimmed volumes with a real loss (section 2) no lost block was unknown to the judge for this reason. And
  12 of the 24 rounds hold the `commit` volume at `flushed` or `pages`, exactly in this gap, and report it
  first.
- **`Power-cut-verdict.md` says half of it:** "a cut in between leaves that sync unknown". It does not say
  that a loss then **passes as harmless**; its next sentence, "any other was not [synced]", even says the
  opposite. One line under "Not tested" is enough, also after the run, for it changes no rule.

### 2. The disk model

**Fair for ZFS in what matters here, but its mirror is partly as blind as the judge.**

Fair: it keeps by itself what each file held at each sync, and does not ask the judge. `losePrefix` is what a
transaction group leaves, `loseBlocks` is harsher. Names are kept as after a kill, which is right, for the
store syncs the directory after each of them. The index is as after a kill; the old index beside newer
payload is there through `flushed` and `pages`.

Not in it: a file system or virtual disk that ignores a flush (that is the case `flush`, for the journal
only), a power loss of f3 itself, and a cut inside bbolt's own two syncs.

Blind: the mirror puts back only versions at or below **the judge's own frame**, tries up to six per volume
and counts the first hit. So "FAIL in all 1,288 volumes whose start met it" is true, but it is not the chance
to find one loss.

**My mirror:** a disk that says it synced a payload file and did not, for all syncs, one in 5 or one in 20.
The disk itself knows what it lost, compared with what it had claimed. All rounds with `--trim`.

| What the start did with a volume that had a real loss | FAIL | not seen |
|---|---|---|
| Untrimmed: refused | 96 | 0 |
| Untrimmed: reused | 8 | 13 |
| Untrimmed: rebuilt | 77 | **9** |
| `trim` and `pace` (refused, reused or wrong) | 118 | 8 |
| **All 329** | **299** | **30** |

- **Every run with such a disk was a FAIL**, also with one sync in 20 left out over only 6 rounds. An honest
  disk, 6 rounds: no loss, no FAIL. (Some seeds ran more than once, with other timing, so the 329 are not
  all independent.)
- **Not seen, but reused (21): no reader can meet it.** The verifier reads every byte, and it was right. In
  the last series I looked at each of the 5 untrimmed ones: the old bytes lay behind the file's end.
- **Not seen, and rebuilt (9): the real blind spot**, section 3.

### 3. The blind spot of a rebuild

A start that rebuilds names one block. In 9 of 86 such volumes with a real loss (10 %) that was a block which
the cut was allowed to take, and the lost one stayed unnamed. If only one block was lost it was 3 of 18. No
data is missing for a client, because the new store comes from the journal; but the broken sync is not
noticed. About a third of the `reuse` and `left` volumes rebuild.

**So yes, word the result more carefully.** Not "no synced write was lost", but:

> No acknowledged command was lost in N cuts. In the R volumes whose store was reused, everything a client
> can read was right. B volumes were rebuilt from the journal; in each, the one block that the start named
> was one that the cut was allowed to take. Other blocks of those B stores were not examined.

`Power-cut-verdict.md` has the reason ("those that rebuilt prove only their one block"), but the verdict
does not print it, and "PASS" alone will be read as more. Take R and B from `verify.json` and `left.json` of each cut: the notes in the
verdict name each rebuilt volume.

A fault that comes back is found all the same: the other volumes and rounds catch it. **A single, rare one in
a rebuilt store can be missed.** For later, not before this run: let the verifier compare **every** block of
the store that was given up with the script and the frame. The data is still there after the start.

### 4. With `--trim`

- The frame changes little here: a trimmed journal no longer begins at frame 1, so the tool cannot name the
  versions of a block. A rebuild of such a volume would be INCONCLUSIVE, never PASS. A correct disk did not
  bring one about: 0 of 90 in round 3, and none in the author's 9 runs, which all passed.
- The author's mirror leaves the `trim` volumes out. Mine has them: 118 of 126 with a loss FAIL. A trimmed
  volume cannot be rebuilt, so a loss there is a refused start or a wrong content.
- Twice a `pace` volume **opened and served wrong content** after a lost sync, without an error. The judge
  said FAIL. Such a disk breaks what the store relies on, so I count it as no fault of the tool; but it is
  worth a look at the store by itself: which check let that block through.

### 5. For the run in the morning

Nothing has to change in the tool. AGENTS.md asks for the full suite on exactly `7e4e20a7` before the window;
I did not run it and cannot say whether it ran.

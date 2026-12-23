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

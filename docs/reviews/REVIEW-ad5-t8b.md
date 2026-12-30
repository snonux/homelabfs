# Review of ad5, T8b: the survey of a takeover

Independent safety review of slice T8b (`4f7777a49` to `0df446691`: kinds 54 and 55, `S1` to `S5` of the controller, `survey.Pair`), made on 2026-12-30 in `ad5-t8br`. No product code was changed. Rules: [part 13](../spec/Takeover/13-building-the-messages.md#the-messages-of-s1-and-s2) and [part 19](../spec/Takeover/19-the-successor.md#the-survey).
Tests: `internal/normalnode/review_ad5_t8b_test.go`. Those with `F` and a number in their name failed until that finding was [cured](#cures-author-2026-12-30).

**Verdict: PASS with conditions.** The slice may stay on `main`: no daemon has the controller, and what a daemon with the key answers is only for the controller of an attempt that it promised. F1 to F4 are due before `T11`, F4 at the latest before any controller of a daemon goes behind `C1`.

| | Finding | Severity | Due |
|---|---|---|---|
| F1 | B has more of C's journal than C reports, so C lost a write. `S1` and `S2` pass, and C has a survey without it | high | T11 |
| F2 | Nothing at a node says where A's journal ends: a shorter, a longer or another copy of it is a survey too | medium | T11 |
| F3 | What `S2` brings can make a disk larger than a report reads; then no attempt gets a survey any more | medium | T11 |
| F4 | The plan and `D1` let 4,096 starts pass, `S1` and `S2` take 2,945: the volume is closed for good first | medium (availability) | before a daemon goes behind `C1` |
| F5 | A report near 256 MiB does not fit the memory of a node with 2 GiB | low | T11 |
| F6 | A node that served and whose catch-up has no round waits in `S2` for good | low | T11 |
| F7 | Small things: the guard of the door, no log line, the size of a batch, the room of a held node | low | T11 |

## Findings

### F1: a node that has more of the other one's journal

`lacking` (`takeover/survey_frames.go`) looks for a copy that is shorter, or that has another frame at the same place. A copy that is **longer** than the report of the journal's own node passes without a word. `Bring` leaves out the copies of the journals of the node that it brings to, so the other direction does not find it either.

This is what a disk looks like that was set back before it was sealed: C confirmed a write, B has its frame, C has it no more and has no mark. The test makes the same state by one more frame in B's copy. `S1` and `S2` pass there. `pair` at B then says *"work behind the seal"*. `pair` at C gives a survey without that write. Whoever decides from C's disk loses an acknowledged write; whoever asks both is stuck behind `S5`, with the authority closed and no name for the reason.

**Cure:** see F2. In the controller too: a copy whose last frame is behind the reported end and is no recovery kind (`NormalRef.Kind` says it) is `QUARANTINED(conflict:<journal>)`.

### F2: the end of A's journal is written nowhere

A report names the ends of its own node's journals. Of A's journal `survey.Pair` takes whatever this disk has. So part 19 says too much with *"a copy that is not what the other node reported is an error and never a shorter history"*: that is so for the journals of B and C only. Three tests:

- **Shorter.** `keptAt` has the report kept first and the frames brought after it, those of A last. A cut in between leaves a disk on which `pair` succeeds with 3 of 5 frames of A.
- **Longer.** A frame of A that comes in behind `S2` at B alone, from a connection that still had it, is taken: `CatchUp.ingest` asks for a round and not for the promise (by reading; the test stores the frame itself). No client was told of it, but the two nodes have two surveys, and T7 wants the same view at both.
- **Another one in the middle.** Known to the author. With nodes that are only cut or damaged it cannot happen, as each frame has its checksum. A wrong node can do it. Changing a grant is likely to be seen, since fragments and choices name it by its digest; I did not show it for each kind.

**Cure for F1, F2, F3 and the middle frames, and cheap:** at `S5` each node makes the pair from its disk and answers with one digest over it: each journal with the digests of all its frames in order, both reports, and what `Said` has. The controller goes on only if both digests are there and equal, and keeps the digest as evidence of `S5`. T11 hands it to each node, which compares before it uses its pair. A node reads its whole disk for a report anyhow. It fits kind 54 as another `What`. Until then correct the sentence in part 19.

### F3: too much behind S2

A report reads 256 MiB of work, copies included. The plan counts each disk as it is before `S2`. If B lacks a journal of C, or a long part of A's, the frames are stored without a look at that limit. Then `pair` says *too large*, and so does `S1` of every later attempt, on a disk that could report before. No trim runs under a closed authority. In the test the limit is set to the larger of the two disks.

**Cure:** the controller, or the node before it stores, counts what will be there and ends with `report-too-large` before a frame is written; and `D1` counts the union of the two. The question of part 13, whether 256 MiB is enough at all, stays open.

### F4: 2,945 against 4,096 starts

`maxKeptFrames` is new. `planDisk.reports`, which exists so that no authority is closed for a node that cannot report, still knows only the 4,096 of `cluster.Launches`. Every start counts, also one that failed, and nothing removes one. A daemon that systemd starts again every 5 seconds comes to 2,946 in about four hours. Then the plan is clean, `C1` to `C4` close the authority, and `S1` or `S2` ends with `NEEDS_OPERATOR(report-too-large)` for this attempt and all later ones.

Part 13 now has both numbers: "4,096 starts" under *What a report takes* and "2,945" under *Limits*. For starts that wrote something neither is right: such a report grows with starts times journals, 458 bytes each, and the plan stops at about 724.

**Cure:** count the starts in `reports()` against `maxKeptFrames`; one number in part 13. Or let the answer to `ReportKeep` go in parts, which ends the limit.

### F5: memory

Measured once with 700 starts that each wrote a journal, a report of 214 MiB (a throwaway test, not committed): one decoded `Set` with its bytes keeps 480 MiB alive. The node that keeps such a report came to a peak of about 1.5 GiB, without the bytes on the sender's side and on the simulated disk. The controller keeps the sets of both nodes for the whole attempt and joins one more copy to send it, in the process of one of the two nodes. That is over 2 GiB. The daemon is killed, starts again, and that ends the attempt; the next one does the same. An ordinary report has a few KiB, so this is only the limit.

Several at once do not add up at a node: there is one place at the door and one whole each way.

**Cure:** a limit that fits: 64 MiB for `MaxReportWhole`, `maxSealed` and so the plan, about 350 starts that wrote. The controller need not keep the frames of a set once both nodes have it.

### F6: a node without a round

`newReport` takes `CatchUp.ingest` for each launch that had an installed authority. If its first round had not begun when the promise came, or could not begin, `step` returns early from then on, since nothing is permitted any more. `S1` works, as `still()` allows the look at journals that nobody opened. `ReportStore` gets *"no receiver runs"* each time: `WAITING(frames:<node>)`, and part 19 says that this goes on by itself. By reading; no test.
**Cure:** use `openCopies` when `still()` says so.

### F7: small things

- **The guard of the door.** The two new entries are right: `AskReport` goes through the door, and `door_report.go` is the way of a session. Watching the name `Report` is right too. But `Node.SealReport`, `Node.ForwardReport` and `Node.SurveyedPair` are exported, write or end work, and go **round** the door: no place, no look at who asks, and `End` does not wait for them. No product code calls them. `TestNobodyGoesRoundTheDoor` does not see them, and would not see one who calls them. Take the first two away or make them private, and put the third behind the door with T11.
- **No line in the log.** A refused step is logged with its asker. A refused ask of kind 54 is not, and neither the status nor `Door.asked` shows a report that runs. An admitted node that tries is not noticed.
- **The size of a batch.** `readFrames` counts frames without their 4 bytes of length, and both limits allow those of one frame only. A batch of many small frames and a last one of nearly 8 MiB would be refused each time. No frame of ordinary work is above about 1 MiB, so I found no way there. Count the lengths.
- **The room of a held node.** `openCopies` has no `Room`, so a node that did not serve takes frames until its disk is full, where a serving one stops at its reserve.

## What I attacked and found right

- **Parts.** Altered, cut, early, late, doubled and foreign ones: each part is held against its ask, the whole against its digest before a byte is used, and the offsets cannot overflow. A report of another attempt, authority or launch is refused by `ReadSet`.
- **Who asks.** One that is not the controller gets REFUSED or BUSY and nothing of the node. An attempt that was superseded: the door does not read the reservation again for kind 54, which a step does once. That is enough, since the node takes only the promise that it holds now, and a later attempt's promise shuts the earlier one out. A step of a later attempt and a report never run side by side.
- **Middle of a trim.** A copy that would begin in the middle is refused at both ends; `S2` waits.
- **The end of the daemon** cancels a report and waits for it for one ask. Then it says `ErrHangs`, as for a step.
- **A serving node** without the promise does nothing for kind 54 but one read of etcd, one at a time for each asker, and a look at its floor.
- **Without the key** nothing listens, and the kinds pass on no other session.
- **Restarts.** A node that starts again answers under another launch, and the attempt ends by name. What it wrote is taken again and not written twice.

## Cures (author, 2026-12-30)

| | Cured how | Commit | Test |
|---|---|---|---|
| F1 | as proposed: at the controller `QUARANTINED(conflict:<journal>)`, also for a checkpoint that knows more; and by the digest of F2 | `59696f749` | `TestReviewT8bF1*`, `TestWhatTheTwoDisksShow` |
| F2 | as proposed, with the frames in the middle: [one digest at `S5`](../spec/Takeover/19-the-successor.md#one-digest-at-s5), `NEEDS_OPERATOR(surveys-differ)`; a node gives its pair only for that digest. It keeps what the other checkpoint says | `59696f749` | `TestReviewT8bF2*`, `TestTheDigestOfASurvey`, `TestTheCheckpointOfTheOtherNodeIsKept` |
| F3 | the controller counts the union before a frame is stored, and `D1` does it too. My merge base had made the test green without a cure; it reaches `S2` again | `59696f749` | `TestReviewT8bF3*`, `TestTheTwoNodesTogetherHaveTooMuch` |
| F4 | one number, `MaxReportStarts` (2,945), in the plan, `D1`, `S1` and `S2` | `59696f749` | `TestReviewT8bF4*`, `TestTooManyStartsForAReport` |
| F5 | 64 MiB for a report; about 209 starts that wrote, not 350, as one report may take a third. A frame of work counts 1 KiB more than its bytes. The controller lets the frames go | `8ec9cec26` | `TestTheControllerLetsTheFramesGo`, `takeover_report_seals_test.go` |
| F6 | as proposed | `2bbc4326c` | `TestAStoppedNodeWithoutARoundTakesFrames` |
| F7 | all four. `SurveyedPair` stays exported until T11 puts it behind the door; it needs the digest, and the list of the door watches it | `59696f749`, `2bbc4326c` | `TestAReportIsNoticed`, `TestABatchCountsTheLengths`, `TestNobodyGoesRoundTheDoor` |

## The open points of part 19

- **A lost A.** The text is right that nothing proves it today and that it contradicts the rule on A's disk. **One condition is missing** in the candidate: neither node has more of the other one's journal than that one reports (F1). Without it "whole and without a mark" does not show that no write is lost, since a disk that was set back has no mark. "The highest grant on the two disks is the last one" also needs F2: both nodes have to mean the same disks.
- **A grant without a choice.** Right to leave it blocked. The rule that is hinted at, the whole report of its origin proves the absence, needs F1 for the same reason. I did not check the "one of six runs".
- **The checkpoint** of the other node is handed in and held against nothing. It belongs into the digest of F2.
- **Missing in the list:** F2 and F3, and that `S5` proves nothing about what a node can build from its disk.

## Not checked

FreeBSD and ZFS; the runs over real daemons and the author's tests, which I did not repeat; a node that lies about its own journal; `nextview` behind the pair; whether the findings of the two cures that run beside this review change `takeover_report*.go` in a way that matters here.

# The cures

Independent review of `59696f749`, `8ec9cec26`, `2bbc4326c` and `e355971ec`, made on 2026-12-30 in `ad5-rg` on the base `b2398e7dd`. No product code was changed. Tests: `review_ad5_t8bcures_test.go` in `recovery/survey`, `recovery/takeover` and `normalnode`. Those with `G` and a number in their name fail until that finding is cured.

**Verdict: PASS with conditions.** F1 to F7 are cured. I found no way in which two different surveys have one digest, or an old answer counts as an agreement. What is left holds a volume that is healthy, or gives a loss the wrong name.

| | Finding | Severity | Due |
|---|---|---|---|
| G1 | An empty copy of a journal of A at one node only: `surveys-differ` for good | medium (availability; the chance is small) | T11 |
| G5 | An end that `journal-repair-tail` set aside makes the report UNKNOWN for good. The plan and `D1` do not say it before `C1` | medium (availability) | before a daemon goes behind `C1` |
| G3 | More work of C at B, below an earlier report of C: `S2` does not see it, and `S5` ends as `refused-by` | low (the name) | T11 |
| G4 | The number of starts has no margin: one start behind `C1` can close the volume for good | low | before a daemon goes behind `C1` |
| G2 | Two launches that report in one stream for one attempt: the whole report is not found behind a part of the first | low (no way there today) | before such a stream can be taken over |

## Findings of the second part

### G1: missing against empty

`survey.shared` takes every copy of A's journals, also one without a frame. `Digest` then has its stream with a count of 0. `Receiver.load` makes the directory before the first frame is written, and `Receiver.Need` makes an empty copy on purpose. So one node can have it and the other not. `holdings` names only copies with a last frame, so `S2` brings nothing and each new attempt ends the same way. The test does it with `Need`, three times.

The text is then wrong too: *"If it ends so again: keep both disks, one journal has two histories."* Neither disk lacks anything.

**How likely:** the journal of A that has the slots has frames at one node at least, and `S2` brings those. It takes another journal of A of which nobody got a frame. I found no daemon that makes one often. The model of a node in `takeover/survey_test.go` (`paper.surveys`) leaves empty journals out, so no test of the controller can find this.

**Cure:** `shared` leaves out a journal without frames, unless a report names it.

### G5: a mark that is known before `C1`

Part 18 tells the operator of a cut own journal to use `journal-repair-tail`. That sets the end aside, and `nodeReport.aside` then marks the disk: `report-unknown:<node>`, in this attempt and all later ones. `diskBlocks` has a line for the trace of a loss (`replica-lost`) for exactly this reason, and none for this mark. In the test the plan has the same lines before the cut and after the repair, and `S1` is UNKNOWN. `D1` and `D5` use the same lines. A C that lost its power within a write is enough. This is older than the four commits; I found it when I asked what is checked before anything closes.

I did not run the whole way over a daemon: whether its start behind the repair writes `replica-lost-v3` as well, I did not check.

**Cure:** the plan looks for the marks of `mark` (`aside`, `behindASeal`) and gives a block, as for the trace.

### G3: the last frame is not enough

`more` looks at the last frame of a copy. If B has C's work up to 10 and behind it a frame of an earlier report of C, and C was set back to 9, the last frame is of a recovery kind and passes. `S2` brings everything. At `S5` `Pair` at B finds *"frame 10 is work behind the seal"*, so nothing is chosen. But the end is `NEEDS_OPERATOR(refused-by:B)`, cut to 128 bytes, and not `QUARANTINED(conflict:<journal>)`. Part 19 promises the second.

**Cure:** `ReportHoldings` has the last frame of **work** of each copy too, and `more` uses that. Or `S5` gives `ErrBroken` of the other node's journal the name of the conflict.

### G4: no margin for starts

Slots and bytes have a margin for what comes between the plan and the report. Starts have none, and part 13 says so. At 2,945 starts the plan is clean; if C is started once more behind `C1`, no attempt can report. **Cure:** the plan and `D1` stop at 2,945 less a margin (64 is plenty).

### G2: see [below](#one-stream-with-several-launches).

### Cures of the second part (2026-12-30)

- **G1:** `shared` leaves out a copy without frames. **G2:** `Find` begins anew where the reporter changes. **G3:** `ReportHoldings.WorkEnds`, the last frame of work of each copy, is held against the report, so `S2` ends as `conflict`. **G4:** the plan and `D1` leave 64 starts. **G5:** the block `NEEDS_OPERATOR(end-set-aside)`, at a node that no step stopped yet. The reviewer's five red tests are green.
- **The order of the writers** is judged now (`REVIEW-ad5-lost-a.md`, the author's item 3), so that test was turned round and has another name.
- **Open, as the review says, before `T11`:** a cut end that A settled by its seal; `Survey.Sets` without frames at `S4`; both nodes agree before either acts.

## The questions

- **Does the digest cover all?** Yes, for what `Pair` gives. Every list has its length before it, every other field has a fixed size, and a frame counts by its hash, whole or as a name. A missing frame of a statement has a flag. The reports are in it by their frames, so a mark, `LostRAM`, the lifetimes and the promise are too. 150 random histories, each with four changes of A's copy at one node: that node refused, or the digest was another one, or the surveys were equal.
- **What it does not cover, for T11:** `Decide` also takes `Base`, `Excluded`, `Equivalents` and `NoOwnWrites`. They come from the controller and are in no digest. T11 has to hand both nodes the same ones, or compare the cut and `View.Digest` before anything is activated.
- **An error, an old answer, another attempt, a restart:** none counts as equal. An error is no digest. `Agree` begins again at both nodes with a new `Look`; tested with a lost second answer and a frame that came between. A report is under its promise, so another attempt has another digest. A later launch comes to the same digest from its disk, also behind a power cut.
- **A frame behind `S5`:** of A's journals it changes the digest, and `SurveyedPair` refuses at that node. Of a journal of B or C it is behind the report: work is an error, and a recovery frame changes nothing. The other node does not hear of it. So T11 has to have both nodes agree before either of them acts.
- **Who is held for good?** `surveys-differ`: G1. `conflict`: I found no healthy volume that ends so, as a copy gets only frames that its own node has on its disk. Copies that were trimmed at different places would differ too, and the text would be wrong again. A daemon with the takeover key trims nothing (`w1keys.go`, `errTrimAndRetirement`), so this counts only if that changes.
- **Is a loss called a passing difference?** No. A frame that differs in the middle says first *"give the command again"*, and then what is true. A loss of a node's own frames is a conflict, or G3.
- **The limits:** 2,945 starts in the plan, `D1`, `D5`, `S1` and `S2`, all from `record.MaxReportStarts`. 256 MiB in the plan, `D1` and `D5`; 288 MiB in `S1` and `S2`, which is the margin. `D1` and `D5` are one function and add up both nodes. All are checked before `C1`, and again before a frame is brought.
- **Memory:** behind `S2` the controller has no frames of a report. Nothing in it uses them; a repeat asks again and compares the names. `-race` finds nothing. `Survey.Sets`, which `S4` hands to whoever proves an equivalent, are without frames then, and `Set.Confirm` on one would panic. Say so at the field.
- **Known already:** `Pair` takes `LostRAM` of the disk from the first record ([F6 of the review without A's disk](REVIEW-ad5-lost-a.md)). The digest has it at both nodes alike.

## One stream with several launches

New on `main` (`05b1cec4c`, `internal/recovery/serial_returns.go`): C comes back, writes a `LifetimeReport` in the journal of the launch before it, A seals that launch, and C goes on in the same journal. My view:

- **No daemon has both today.** The takeover key needs retention (`w1keys.go`). The return of C excludes it (`labrestart.go`), and its port excludes the takeover key (`restart_session.go`). So this is a condition for whoever joins the two, and none for this merge.
- **The survey takes such a stream rightly.** It asks of each frame only that a start of the node names its writer; one that no start names makes the disk *not read whole*. The report has a record for each launch. The digest has each frame in its place, whoever wrote it. The selection goes by the launch in the grant and by A's seal, and not by who owns the journal. Tested with the disk of A lost: nothing left open, and one grant that the second launch declined. Both nodes come to one digest and one cut, and no answered write is missing.
- **A report in the journal of the launch before** stands behind that one's work. A later launch and a later attempt in the same journal find it (tested at the node, over a power cut).
- **G2.** `Find` begins a set at its first frame and ends it at the record of the reporter. If the first launch wrote a part, and the second one the whole report for the **same** attempt right behind it, `Find` takes both for one and says `ErrSet`: no report can be read then. With a journal for each launch that cannot happen. The controller ends an attempt if a node starts again, so nobody does it today. **Cure:** begin anew where the reporter changes.
- **The order of the writers is not judged.** A COMMIT of the first launch behind the report of the second counts if A's seal is on no disk (tested). The replay of a replica refuses that stream. It loses nothing that was answered. But it is a stream that nobody can write, so I would refuse it: a writer that comes again after another one makes the disk one that was not read whole.
- **A cut end that A settled** (by reading). A return can report a torn end (`LifetimeReport.Torn`), and A's seal takes it. If that end was set aside, `aside` still finds it and marks the disk for good, as in G5. Such a place should count as settled if a seal of A names it.

## Not checked in this part

FreeBSD and ZFS (only `go vet`); the memory figures of part 13; a whole daemon at the limits; the tests and the proof over daemons of the author, which I did not repeat; whether B or C can get a newer checkpoint between `S2` and `S5` (it would end the attempt, and the next one would be right); `nextview` over a stream with two launches; a stream in which the second launch writes the fragment too, which the codec refuses today.

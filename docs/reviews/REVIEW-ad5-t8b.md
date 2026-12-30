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

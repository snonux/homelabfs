# Review: the word of a seal, and the room before C1 (ad5)

2026-12-31, by an independent reviewer (an agent that did not write the changes). Objects: `dc5a5a51e..065f1b71e` (finding 14 of
[the review of T15](REVIEW-ad5-t15.md): [a seal at the end of a copy](../spec/Takeover/13-building-the-messages.md#an-end-that-was-never-written)) and
`dc5a5a51e..5780fe537` ([the free space](../spec/Takeover/21-a-node-that-comes-back.md#the-free-space), `CANNOT_SERVE` in the plan), both in the joined tree `6426b9c5e`.

- **The seal: PASS.** No lost frame passed that a seal names, and no sound origin was held.
- **The room: PASS with conditions.** Nothing is due before the merge. 1 is due before the key is set on a volume of real size; the others are low.
- Nothing here loses an acknowledged write. What the room gets wrong keeps a volume closed until a person makes room, as before the change.

Tests: `TestReviewSR*`, `review_ad5_sealroom_test.go` in `normalnode` and `recovery/takeover`. Those with `Shows` in the name show a gap; a cure turns them round.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | Medium, "fine" though the node set knows better | **The room for what `S2` brings does not depend on what this node lacks.** It is 32 MiB, and 8 MiB at a stopped node. A C that was away and is 200 MiB behind passes `D1` and `D5` with some 65 MiB free, `C1` closes the volume, and `S2` fills the disk. The slots that C does not know are missing in the bound of the base too. Part 21 says "not certain", as this node does not know the other one's journals; but the controller has the work of both, for each journal (`Facts.Work`), and adds it up for the memory (`lines.together`). Tests: `TestReviewSRShowsWhatS2BringsWithoutRoom`, `TestReviewSRShowsALookThatKnowsWhatS2Brings` | before the key is set on a volume that may be more than 32 MiB apart at two nodes | the facts of a node carry what is free and what it wants, for the control directory. The controller adds, for each journal, what the other node has more, and refuses with the same name. That changes what a node says, so raise `AsksLast` |
| 2 | Low, a number too low | **The margins count work, and the disk gives whole blocks.** Work is the bytes of a frame and 1 KiB; a frame is a file of its own, so 4 KiB or more. Frames of some 270 bytes took 819,200 bytes for 259,153 of work, 3.2 times. A small write by the numbers of part 13 (5 frames, 11,160 bytes of work) takes at least 20 KiB, so 8 MiB of such work are 15 MiB and 32 MiB are 59. The own report as frames has the same gap: 2 KiB are counted for a start, and its file takes 4. The 21 MiB for the other node's report hide it unless that is large. A second effect: a volume that writes between `D1` and `D3` uses more than the 24 MiB by which `D5` asks less, so `D5` can refuse with both nodes stopped. Test: `TestReviewSRShowsFramesTakeMoreThanTheirWork` | with 1 | count the margins four times, or 4 KiB for each KiB of `ReportFrameRoom`; for the own report add 4 KiB for each frame |
| 3 | Low, the wrong disk | **The journals are asked nowhere.** Nearly all of the bound goes to `normal-journal` below the control directory. If that is a file system or a dataset of its own, a full one passes, and a small control directory beside it refuses a healthy node at every try. Part 21 says so, but the daemon already hands the right source to the client path (`Client.Space` is `journal.Space`) | before a real use, or a check at the start that both are one file system | a third place: the frames, the own report once, that of the other node and the floor against the disk of the journals; the seal and the small things against the control directory. Where the two are one file system, the sum, as now |
| 4 | Low, by reading | **A report that is cut and made again is not counted.** A launch that ends within `S1` leaves its seal and a part of its frames, and the next one writes both again; a repeat in the same launch has the seal twice for a moment (`PublishFile`). The bound has two copies of the own report. It matters only for reports near 21 MiB | with 1 | count the own report three times, or say in part 21 that it is for one start |
| 5 | Low, a wrong word | **At `D5` the advice says "before anything is stopped".** Both nodes are stopped there, and the operator reads it at the controller's own node. Part 21 also says that no promise is given when the space ends an attempt. The look runs again before each later step (`recheck`), so if only one node gave its promise and the other one's disk fills, the attempt ends behind that promise. No harm: a new attempt goes on once there is room | any time | in the advice: "make room, then give the command again", without the clause for a stopped node; in part 21 "no promise of this node is given" |
| 6 | Low, text | **An origin does send one frame before its own sync.** `Origin.stage` sends the fragment to A while the append runs (`replication/origin/operation.go`). Part 13 says that the sender read a frame behind the return of its append. That is true of the frames that a copy gets, and the cures of 11 and 14 rest on it, but nothing there says that the other way exists. If somebody fed a copy from it, a power cut at the origin would leave an honest seal or beginning that ends a takeover as a conflict | any time | one sentence in part 13, and one at `stage`: this frame goes to the memory of A alone, never into a copy |

**Cured 2026-12-31** ([the text](../spec/Takeover/21-a-node-that-comes-back.md#the-free-space)); the tests with `Shows` are turned round. Not reviewed yet.

- **1:** cured. The facts say what each journal takes and what is free and wanted (`FactsSpace`, `AsksLast` one higher). The look and the plan add what a node lacks, slots too.
- **2:** cured. A frame counts its bytes and 4 KiB, and a margin of work four times.
- **3:** cured. The directory of the journals is asked too, and each file system once.
- **4:** cured. The own report counts for each start that is left to a stopped node, as far as a look keeps them.
- **5:** cured. The advice has no word of a stop, and part 21 says "no promise of this node".
- **6:** cured. One sentence in part 13, and one at `Origin.stage`.

Still open from before, and not made worse: [finding 16 of T15](REVIEW-ad5-t15.md#the-cure-of-11). `AsksLast` stops an older node beside a newer controller. An older controller beside a
newer node goes on. If it knows `Began` at all, it reads kind 0 by the same rule and so refuses a seal too; the message is only less exact.

## The seal: what I attacked

- **An honest history held for good: none found.** Two attempts ran, so each node had copies of the other one's work and of its earlier report. Then a copy ended at each of its seals, whole and cut to 0, 39 and 40 bytes,
  at B and at C, in its place and behind a start: 64 ends, 48 of them in journals of reports. Two more attempts passed each time (`TestReviewSRSealsOfSoundOrigins`; fewer sizes are kept).
- **Power cuts within `S2`:** C's disk stopped at one changing call of five while it took B's journals, with half a write. Both later attempts passed for all 53 (`TestReviewSRCutsWithinS2`; one of ten is kept).
- **Who writes a seal in a copy.** `append` checks the place, the last work and the room before `rollIfFull`, so a frame that is refused leaves no seal. `Ingest` decodes the frame first. The install of a checkpoint is the only
  other writer; it goes through a rename, so it is never cut, and the checkpoint covers the next frame.
- **What a copy gets** came over the bulk connection, and its sender reads below `next`, which moves only behind the syncs. The fragment that overlaps its sync (6) comes over the live one into the memory role. `Receiver.Ingest` has two callers, the bulk reader and `S2`. What an earlier launch left unsynced a report syncs before it is made (`durable`), and only then `S2` reads it.
- **A living C whose write of a seal failed** (a full disk) has the copy in `StateFailed`. It is unusable then, so there are no holdings and the attempt waits. It is not passed over.
- **The file set aside:** `moveAside` syncs the bytes before the rename, so a power cut cannot leave another content under the name with the sum. The new `ErrCorrupt` is for damage alone.
- **A copy begun anew:** the number of a short seal is not trusted, a longer one names its last frame, which stays true. A copy that has the frame since says nothing.
- **Kind 0:** only `more` reads it. It skips the journal of the report and one that the report does not name. There a lost frame of work is still seen by its whole frames, `WorkEnds`, or a beginning with a kind. `lastBegun` drops
  a seal only beside the same frame with a kind, so a seal before a recovery's frame does not count twice.
- **What still passes unseen,** all outside of the promise: a seal under 40 bytes whose copy was begun anew; a copy whose sealed instances a trim took away, which cannot be beside `all_origin_retirement`; `run_recovery_cut_copy.go`, as its author says.

## The room: what I attacked

- **Odd answers.** FreeBSD's negative `Bavail` is nothing free (`spaceOf` takes it signed); a product that overflows is the largest number; no blocks at all, as an endless tmpfs says, is unmeasured and named in the plan. A ZFS quota is in `Bavail`.
  The sum of the bound cannot overflow at the limits (1 GiB of a view, 2,945 starts), and more slots than the limits are a block of their own.
- **One node only: no.** The look for facts and the plan share `planDiskWithRoom`, the controller asks both nodes of the pair, and the block travels by a name that each build knows. The reason fits in 128 bytes.
- **Two directories on one file system or pool:** the control directory counts both. On two it asks some MiB too much; with the limits of the daemon today (512 KiB for a view) that is 9 MiB.
- **A disk that hangs, and a node that opened nothing** (a cold start): the first is `DISK_HANGS` in time; the second has its roles and the limits all the same, so its bound is no smaller.
- **Behind C1** the silence is right. The lines that `recheck` drops behind `I3` by the name `NO_ROOM_FOR_SUCCESSOR` now include those of the space, but both nodes are closed by then and say none.
- **The base:** the files twice, the base before, and 1 KiB for a slot hold also for a second takeover, whose base has the files of the view before: those are in the old base, which is counted.
- **`CANNOT_SERVE`:** the plan says it only behind the keys, by the same function as the facts, and what `not_known` says of `CANNOT_FENCE` is what the look does.

## What ran, what did not

My tests, plain; those for `S2`, the gaps and the odd answers also with `-race`. `go vet` for Linux and FreeBSD, the linter, the checks of the docs. Not repeated: the runs of the author.
**Not checked:** a disk that really fills behind `C1`, ZFS or UFS and what they take for a small file, two builds together, real daemons, the size of the logs of asks in an attempt that waits for long,
the directory of the fence (`all_origin_takeover_fence_dir`), which nobody asks for its space, and whole packages.

**Verdict: the seal PASS, the room PASS with conditions (1, with 2 and 4; 3 before a real use).**

## Second look: the cures of the room

2026-12-31, by an independent reviewer who wrote neither the change nor its cures. Object: `ad5-all...ad5-next-b`, in the joined tree `319fa8c82`. Tests: `TestReviewSecondLook*`, `review_ad5_secondlook_test.go` in `normalnode`,
`recovery/takeover` and `journal/record`. One with `Shows` in its name held a gap, and its cure turned it round. No product code changed.

**Verdict: PASS with conditions.** Nothing is due before the merge. The cures of 1 to 6 hold. I found no healthy node that is refused for good, and no sum that comes round.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 7 | Low, a wrong word | **The advice sends the person to the wrong node.** The controller now adds `NeedsRoom` to a line about the other node too: "make room at this node". It is read at the node of the controller. The reason names the right one (`TestReviewSecondLookShowsTheWrongNodeInTheAdvice`). At `D5` both nodes are stopped while the person looks for room on the wrong disk | before T16 | "make room at the node that the reason names"; in a plan it is this node |
| 8 | Low | **Two plans at the same moment block each other.** A person is told to make the plan at both nodes. Each now has the other one look at its disk, and a node makes one look at a time. So a plan can say `BLOCKED` with `DISK_HANGS` of a disk that is well (`TestReviewSecondLookShowsTwoPlansMeet`). With long journals a look takes up to 12 s. It passes, and the text says to make the plan again | before T16 | the plan waits for the look that runs, within its own time. Or it says `WAITING(other-look)`, as `takeover-start` does |
| 9 | Low | **A plan can disturb a takeover that runs.** At the node of the controller it dials the other node and so ends the session of the controller there (`TestReviewSecondLookShowsAPlanEndsTheSessionOfAController`). The ask is sent again; seldom the work of minutes is lost ([finding 9 of the long look](REVIEW-ad5-long-look.md#second-look)). Its look also makes the next `recheck` wait (`other-look`). Neither ends an attempt. "It reads and does nothing else" (part 15) is a little too much | with 7 | a plan asks nobody while an attempt of this node runs, and says so under `FREE_SPACE`; and the cure there |
| 10 | Low, text | **`planOther` has two wrong words.** If the other node has another authority, as between the two halves of `V1`, the error is wrapped although it is nil, and the person reads `%!w(<nil>)`. A node of an older build says no space, and the plan says that it "does not know all of its journals now" | with 7 | two texts; look at `Asks` for the second |

**What I attacked.**

- **Refused for good: no.** All that is counted can be given: room or a quota, and the same command goes on, also at `D5`. A small control directory is asked for its own part only. What grows with failed attempts (reports, seals) has the limit of a look, 64 MiB.
- **`D1` passes, `D5` refuses:** not by what the nodes write themselves. Tried with 1 to 2,881 starts, 1 to 200 launches that wrote, one more journal since `D1`, and all 24 MiB of work in frames of 270 bytes, 4 KiB and 1 MiB, at the node that wrote it and at the
  one that lacks it (`TestReviewSecondLookD5BehindD1`). Somebody else's file on that disk can still do it, and the text says so.
- **Numbers of the other node:** each has a limit of 2^50 and there are 1,024 journals at the most, so no sum overflows (`TestReviewSecondLookNoSumComesRound`). Too high a number refuses, too low a one passes: an admitted node is trusted with that, as with its journals.
- **The bytes:** 200,000 changed answers; whatever was taken has one form (`TestReviewSecondLookFactsHaveOneForm`).
- **Builds:** a node without `FactsSpace` is refused by `AsksLast`. An older controller cannot decode the answer of this build, by reading. So unlike the text above it now stops at `D1`, but as if the partner did not answer.
- **The plan at the other node** reads only: no right, no log, no audit line. It takes the one look there for as long as that lasts. It cannot hang the plan here: 12 s, and then `FREE_SPACE` is not known.
- **One or several file systems:** two datasets of one pool have two device numbers, and then the first place is asked for all. Two directories with a quota of their own on *one* device (project quotas of XFS or ext4) are asked once, for the journals: a full control directory passes there. ZFS and UFS have no such thing.

**Not checked:** real daemons and VMs, a disk that really fills, ZFS and UFS, two builds together, whole packages.

**Cured 2026-12-31,** not reviewed yet; the tests with `Shows` are turned round.

- **7:** cured. The controller says "at the node that the reason names", a plan "at this node".
- **8:** cured. A plan waits for the look that runs, within its own time.
- **9:** cured. A plan asks nobody while an attempt of its node runs, and says so under `FREE_SPACE`; part 15 says what its look can hold up.
- **10:** cured. Another authority, one that cannot be read, an older build and unread journals each have words of their own (`TestWhyTheOtherNodeSaidNoSpace`).

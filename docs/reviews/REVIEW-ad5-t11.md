# Independent review: T11, the choice at both nodes (task ad5)

2026-12-30, of `0a29f4b9b` to `4736fac39`, against [part 19](../spec/Takeover/19-the-successor.md#the-choice-at-both-nodes), the rows `L1` to `M4` of part 06 and asks 7 to 9 of part 13. My tests are `review_ad5_t11_test.go` in `internal/normalnode`, `internal/recovery/{takeover,resolved,selection}`.

**Verdict: PASS with conditions.** I found no way to lose an answered write, to give two nodes two cuts, or to take the recovery of a dead attempt for that of a living one. One finding is serious: a large volume with a checkpoint passes the plan, is closed, and never gets past `L1`. No daemon sets the option, so it does not block the merge. It blocks T12.

**Cured 2026-12-30:** all five, each marked below with its commits.

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| H1 | A choice that takes longer than about 3.5 minutes never ends, and a volume that the plan lets through can need more | high | before T12, and before any daemon sets `CloseConfig.Survey` |
| H2 | Nothing before `C1` stops a second takeover, whose base is not the empty volume | medium | before T12 |
| H3 | Nothing before `C1` asks whether the other node knows asks 7 to 9 | medium | before a daemon sets the option |
| H4 | The reason given for `VerifyNormalGraph` is wrong | low, text | before T12 relies on it |
| H5 | The journals of A's node are not counted | low | with H1 |

## H1: a volume that is closed and never chosen

Three things together:

1. **The base is now always slot 1.** The plan and `D1` count only the slots *behind the checkpoint* (`planDisk.after`), and allow 3,584. T7 was reviewed with "a square, but the bound of 4,096 slots is small". That bound is gone: only the 256 MiB of work and the ledger of 32,768 IDs are left. In the small writes of the test world 16,763 slots fit into 256 MiB.
2. **`selection.Select` is a square** (`gather`, `gatherSelection` and `mayChoose` walk through all choices, results and selections for each slot, and the pair has each of them twice). Measured here, one call: 2,000 slots 5.6 s, 4,096 slots 23 s, 8,192 slots 102 s. Each ask calls it twice, in `decides` and again in `nextview.Build`. So about 8,000 slots need 3.4 minutes, and 16,000 about 14 (calculated), without the reading, the other squares (`certificate` in both packages) and the view.
3. **A try of the controller lasts about 3.5 minutes** (`busyFor`, 40 answers) and then begins again. `Courier.Choice` makes a new `Look` each time, so the ask has a new digest, and `nodeReport.takes` throws away what it made for the last one. The node does the same work again and again: `TestReviewT11AChoiceLongerThanOneTryEnds`, **red**. In it a choice needs 5 minutes, and after 12 tries nothing has come. The test has the door and `takes` on paper.

The end is `WAITING(choice:<node>)`, "goes on by itself". It does not, in this attempt or any later one, and both nodes are closed. `Select` has no context either, so the end of the daemon waits for it. An ask of S5 has the same new `Look`, but its work is linear, so I do not expect it there.

**Cure:** index choices, results, selections and adoptions by their grant in `Select`, and the certificates by grant in `nextview` and `resolved`; decide once for each ask and hand the decision to `Build` within the package's rule. Keep the `Look` over a try that ended with BUSY. Then measure an ask at 288 MiB of small writes on 2 GiB, time and heap. If it is still too long, the plan has to count all slots from slot 1. The plan's text "one takeover takes 4,096 behind a checkpoint" is untrue for the view now in any case.

**Cured** in `d10a17cf9` (evidence by its grant, one decision for each ask; the same result as the old algorithm in 6,000 random histories and the seeded models), `09010121a` (what a node made is kept for the next try, and counts only behind a new look at its disk) and `e55d85b34` (the measurement). 16,384 slots: 0.17 s for one `Select`. A whole ask at 257 MiB of small writes, 15,000 slots: 102 s and 0.8 GiB in use. So the plan needs no count from slot 1 ([numbers](../spec/Takeover/13-building-the-messages.md#what-a-report-takes)). Open there: a daemon has no memory limit for Go.

`TestReviewT11AChoiceLongerThanOneTryEnds` is green. Its door on paper now keeps what it made by the question without the `Look`, as the node does; that the real node does so show `TestAChoiceThatCameTooLateIsKept` and `TestAKeptChoiceIsForOneQuestion`.

## H2: a second takeover

`emptyTrust` and `EmptyBaseline` give the empty volume of whatever authority is there. The first grant of a successor names the files that it inherited, so `nextview.follows` refuses, and the attempt ends with `no-view` behind `C1`. That is closed and not wrong. But the plan does not see it: `AUTHORITY_NOT_FIRST` is given only if etcd has no grant or activation, and the setting of a successor is known, as it is kept. Today no successor can be installed. By reading, no test. **Cure:** until T14, a block in the plan and in `D1` for an authority that is not `first`.

The first authority itself is safe: `authority-first` begins with an empty volume, a trim excludes `all_origin_retirement`, and the authority of an emergency exit has another setting digest (*not known*), which the plan names.

**Cured** in `c6489e53a`: `SECOND_TAKEOVER`, in the plan and at each look of `D1`, also if etcd does not answer.

## H3: the build of the other node

`ReportAsk.What` was `1:6`. A node with the takeover key and the build before T11 cannot decode ask 7, so the controller hears no answer. That is found behind `C1`. C can get the new build and the next attempt goes on. B cannot: started again it is another launch than the authority names, and `D1` refuses that (`OTHER_LAUNCH_OVER`). `TakeoverFacts` says nothing of what a node can answer. By reading. **Cure:** the facts name the highest ask that the node knows, and `D1` wants 9.

**Cured** in `c6489e53a`: `TakeoverFacts.Asks`, and `D1` refuses less than its own build has (11 today) as `OLDER_BUILD`.

## H4: why the graph is not closed

Part 19 and the comment at `resolved.Recovery` say that B's acceptances were only in its RAM, so that no disk has a closed graph. For a write of B or C it is **A** that accepts, in its own journal, and the copies have it. In the test world every acceptance that a certificate names is on the disk (`TestReviewT11TheAcceptancesAreOnTheDisk`). B accepts only writes of A's own clients, and today no cut has one. `VerifyNormalGraph` does refuse the recovery, but because `Recovery` names only ends ("omitted typed dependency"). A good reason is the size: a chain from slot 1 has several frames for each slot and the list takes 4,096. **Cure:** the text. T12 needs its own statement of what it checks instead: the digest of the survey, the cut made again, and the payload.

**Cured** in `625f591da` and with the text of part 19.

## H5: the size of the recovery

It does **not** grow with the slots: each cut has one result, one certificate, and the few grants without a choice. It has one source and one name for each journal with a frame. 2,062 journals fit into 1 MiB (`TestReviewT11HowManyJournalsFit`). By the limit of a report B and C have about 410 together. The journals of A's node are in it too, and neither the plan nor `D1` counts them. A node that was started some 1,600 times under one authority and wrote each time would end as `recovery-too-large` behind `C1`. **Cure:** count all streams here in `planDisk.reports`.

**Cured** in `625f591da`: a node takes 1,024 journals with a frame, those of A too, and the plan leaves 24 of them. Two nodes fit even with none in common.

## What I attacked and what held

- **B and C with two cuts:** each has to give the same five digests before either writes, and the node compares all five again before it writes and before it shows its view. The controller keeps what was agreed in one process; a new one begins at `L1`.
- **A dead attempt's recovery:** `kept` goes by the epoch of the successor, each reservation of a volume is above those before it, and a recovery of this epoch by another launch or with other bytes is an end. In a later report, survey and plan it is a recovery kind: no work, no slot, no transaction, no writer. What it says of journals and slots was on both disks. Behind a report it is cut off in the pair, in the digest and in the ends of the copies.
- **The name without the bytes:** the recovery cut to 0, 1, 100 bytes and to a half, at B and at C. The next attempt came to `M4` without a mark, with the same history (`TestReviewT11TheNameOfARecoveryWithoutItsBytes`, 8 cases).
- **Write, sync, read back:** the append is synced before it counts; a failed one poisons the journal, so no later look shows the frame to this launch. The place behind the last frame is held under the lock of the report.
- **A frame between compare and write:** the recovery still names only what was read. The node that got the frame says `survey-changed` at `M3` or `M4`.
- **A higher promise meanwhile:** steps and asks have one place at the door, and each ask holds the promise against the floor. A long ask keeps the other attempt waiting (H1).
- **Wrong asker, attempt, launch, authority:** by reading: the door, `promiseOf`, `CheckSuccessor`, and the reporter against this launch.
- **`frontier` as an end and not a wait:** right. The attempt can only use the digest of `S5`, so no later frame could end the wait. With honest disks there is no such gap: each grant names the certificate of the slot before it.
- **A node without `all_origin_client_io`:** cannot be. The takeover key needs retirement, that needs checkpoints, and these need client I/O (`checkW1Keys`). The block for retirement covers it. Part 19 should say so, or the block should look at `viewSettings.empty` itself.
- **Older builds, restarts, `repair-journal`:** the record kind is old, and every reader takes it by `RecoveryKind`. The comment at `finishesUncounted` ("no node writes the others to an own stream yet") is out of date.

## Not checked

FreeBSD and ZFS but for `go vet`; a daemon at the limits, its heap and its time; the whole of asks 7 to 9 over many slots (only `Select` was measured, over made-up input with the shape of a pair); a checkpoint of a resync, which is open since T8; the author's tests and the proof over three daemons, which I did not repeat.

# The cures, and the merge with main

Second independent review, 2026-12-30, of `ad5-rc2` at `38f5c672d`: H1 to H5 above, K1 to K4 of the [look that goes on](REVIEW-ad5-lost-a.md#the-look-that-goes-on), the last two merges, a [return above a floor](../spec/Takeover/20-return-above-a-floor.md) under a takeover, and PR 83 beside [part 19](../spec/Takeover/19-the-successor.md). No product code was changed. Tests: `review_ad5_rc2*_test.go` in `internal/normalnode`, `internal/recovery/selection` and `internal/origintxn/keepstore`; all pass.

**Verdict: PASS with conditions. Before the merge only R0, 20 bytes of text.** I found no way to lose an answered write, to get two cuts, or to stop a takeover for good by a report above a floor. H1 to H5 and K1 to K4 are cured. The rest is one condition for later and three smaller points.

| | Finding | Severity | Due |
|---|---|---|---|
| R0 | [Checkpoints-W3-noted-disks](../spec/Checkpoints-W3-noted-disks.md) has 49,172 bytes since the merge, and the limit is 49,152: `check_doc_size.py` fails. Each side alone was below. **Cure:** shorten a line | low | **before the merge** |
| R1 | The store of PR 83 refuses every later takeover for good if an attempt keeps its evidence and then ends before `I4` | medium | before a daemon sets `runEvidence.Takeovers`: with `I5` and `V1` |
| R2 | "With each view built again" at `I4` is not so any more | low, text | T12, second part |
| R3 | `Asks` says which asks a node knows, not what its build means by them or can read | low | before a daemon sets `CloseConfig.Survey` |
| R4 | Two rules for the ID of a declined write | low, text | before a takeover takes transactions |

## A report above a floor

**No reader in a takeover takes its lists for complete, because none reads them.** The only place that looks into a `LifetimeReport` is `survey/writers.go`, and it takes the old launch, the new one and the authority. That a slot has no choice comes from the frames of the whole journal, from frame 1 on, and from the end of the node's own report (`selection.absent`). The floor itself is taken as one more name of a frame that has to be there (`sayings.walk`). The `LifetimeSeal` behind such a report lists only the grants above the floor. That is enough: a seal is needed only for a write that the next launch ended, such a write was open when A sealed, so it was above the floor of *that* return, and that seal stays in A's journal. A takeover needs every journal from its first frame anyway, and says so.

Shown with real frames of the roles, a real checkpoint pass between the returns, and three returns of C for each stop of a write or a sync at messages 1 to 14 (28 worlds, more than 60 reports above a floor):

- all three disks; A lost with its journal copied to B; A lost and copied to nobody. There is always a cut, with the last write that a client was told of. With the copy the view is the same as with A's disk (`TestReviewRC2ATakeoverOverReturnsAboveAFloor`);
- A lost inside of a return, with C's journal ending at any place behind its first report above a floor (`TestReviewRC2AIsLostInsideAReturnAboveAFloor`);
- `S1` to `S5` at two nodes, with a power cut at C before its view (`TestReviewRC2TheStepsOverReturnsAboveAFloor`).
- C writes, comes back, writes, comes back above a floor that hides a write of the launch in between, and writes again; then `S1` to `S5` without A, with and without a copy of its journal. All five writes are there, each of its own launch, and B and C have one view (`TestReviewRC2WritesBehindAReturnAboveAFloor`). Here the frames are made by the test, as in `cameBack`.

## R1: evidence that is kept too early

By [Transactions part 12, item 11](../spec/Transactions/12-a-checkpoint-while-a-runs.md), the leading node keeps its evidence "once its recovery was right and before it serves". In part 19 the recovery is right at `M4`, and an attempt can still end at `I1` to `I4`. The next one makes *another* successor of the same predecessor. `Takeovers.fits` wants two records to be of one line, so it gives `ErrDiffer`, for that attempt and for every later one, and nothing removes a record (`TestReviewRC2TheEvidenceOfAnAttemptThatWasNeverActivated`). Today `begin` runs at the install of an authority, which is right. **Cure:** both texts say *only behind the activation*, and whoever builds `I5` holds the call against etcd.

Beside it, the list of predecessors has "every authority that the control root ever decided". For a takeover that has to mean *activated*: a reservation, a recovery or a stored successor of an attempt that ended is none, and in the list it would refuse the right one for good.

## R2 to R4

- **R2.** `M4` and `I4` ask the same question, so the node answers the second one with the view that it kept (`TestReviewRC2TheViewOfI4IsThatOfM4`). It is no danger: the disk is read again and held against `S5`, and the view has nothing else in it. **Cure:** the text, "with each view as it was made from the same survey".
- **R3.** Two builds can both say 11 and differ in a digest, a limit or a record that they read. An example is this branch before the merge: it says 11 and does not read a report of minor 6. That ends behind `C1`, closed and by name. **Cure:** a rule at `ReportLast`: who changes what an ask means, or adds a record that a survey has to read, raises the number.
- **R4.** A recovery with transactions lets a client ask for a declined operation again. T7 retires every ID and answers *no effect*. Both are safe alone. **Cure:** one sentence in T7, and one rule before one closure can meet both.

## The questions

- **Is the fast selection the old one?** Yes. `squaretest` has the code from before `d10a17cf9` line for line, but for the order of blocks that differ in their launch only. The author's generator breaks sixteen things by name. Mine puts any value of the input in the place of any other of its type, with reports that have sources, up to five times: 60,000 inputs, 8,465 of them with a cut, all eight reasons, and no difference (`TestReviewRC2TheIndexOverAnyInput`). By reading: each map is filled after the last change of what it is made of, and "the first one counts" stayed for ends, sources and certificates.
- **Can a kept choice answer for something else?** No. The question has the survey, the successor, the base, what was agreed and the ask; promise and asker are compared beside it; the promise is looked up at each ask before; and the disk is read again before anything kept is said. The recovery on the disk is searched in the new read. What the digest of `S5` does not name (limits, key, the empty volume) cannot change within a launch.
- **`Asks` as a last byte.** Each message has one form: a zero that is written out and a second byte are refused. A new controller reads an older node, and refuses it by name. An older controller does not read a newer node: it ends without its facts, before `C1`.
- **H2 and H3.** `first` is version 1 and epoch 1, asked also if etcd does not answer, and `D1` asks both nodes for `Asks`. **H5:** 1,024 journals at each of two nodes are 2,048, and 2,062 fit.
- **K1 as it was built is right, and better than the review's cure.** The last frame of a journal that goes on behind its lost end is there. If the highest kept frame is there, a hole can only be above it, and those frames are read in that look. A frame below it that is gone alone is not found; the spec says so.
- **The check of a baseline.** What is kept counts for the same reference and the same file, for an hour; a short read adds nothing to the hash; a wrong end drops all. The public `CopyExtent` begins anew each time, so nobody else shares it.
- **The merges.** `wire.go` keeps both tags, and they do not meet. `InspectOriginAgain` and `inspectFrom` go through one `inspect`: the first has no progress, the second always begins at 0, so neither can take what the other one left out. `takeover_plan_disk.go` and part 19 have both sides.
- **PR 83 beside part 19.** Nothing else contradicts it. No daemon calls it, and a takeover stops at a transaction in the plan. That the leading node's reading is trusted there, and each node reads for itself here, are two ways for two kinds of volume; with `S5` both nodes could make the same record.

## Not checked

FreeBSD (only `go vet`) and ZFS; real daemons; the time of an ask at the limit, which I did not measure again; the codec of PR 83 and its other commits, which have their own review; the author's tests. The tests with real returns and the one of the selection ran plain and with `-race`; the three others plain.

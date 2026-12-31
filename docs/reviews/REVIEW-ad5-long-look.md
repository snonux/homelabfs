# Review of ad5: a look at the journals that lasts longer than an ask

> **Summary (not normative; the text below decides).** What: the independent review of the repair "S2 ends also when a look at a
> long journal lasts longer than an ask". When: before work on the asks of `S1` to `V1`, on their BUSY, or on what a node keeps of a
> look. Sections: Findings, Cured, The questions, What ran, Not checked, Second look (the cures), Third look.

Independent safety review of 2026-12-31: commits after ed2adf469 up to 515ca4329, on the merge 6426b9c5e. Tests and report only, no
product code changed. The tests are `review_ad5_long_look_test.go` in `internal/normalnode`, `internal/recovery/participant` and
`internal/recovery/takeover`, and `review_ad5_long_look_linux_test.go` in `internal/daemoncli`. One that names a finding holds what the
code does today, and the cure turns it round.

**Verdict: PASS with conditions.** The merge needs none of them. The fault is there without the change and gone with it: with looks of
five asks `S2` never ends on the old code (81 looks at one node), and ends with 3 and 4 looks now. I found no lost write, no second
authority and no node that serves stale. The same fault is still there in two other forms, findings 2 and 3. Both are older than this
change, fail closed, and can hold a takeover, and so the volume, for good.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | Low | **The kept look can miss a frame that is written past `storeFrames`.** `wholeFor` says that nobody else writes behind `C4`. Almost so: the authorizer lets no frame pass once the promise closed the authority (`TestReviewLongLookCatchUp`), but `CatchUp.ingest` runs outside the lock of the reports, and a frame that passed before can still wait there for a slow disk. If it lands at B behind the look at B, C never gets it, and the attempt ends with `surveys-differ`. Before the change C got it (`TestReviewLongLookLateFrame`: agreed on the old code). No harm to data, as `S5` reads both disks again, and the command given again helps | with the next change here | A kept look stands only while each copy has the end that it had: compare `Next` of `memory().sources` with it, which reads no disk. Or say it in the comment and in part 13 |
| 2 | **Medium**, older | **A long look that fails is told to nobody.** Only a success is kept. Work that ends with an error behind its ask goes to a channel that nobody reads, the next ask begins again, and so on: BUSY for good. Neither the log nor the status of the node has the reason, also if it is one for a person (a damaged journal, two reports, too large). The new line makes it look healthy: "is at work", needs "nothing while it runs". `TestReviewLongLookFails` (asks 1 and 3), `TestReviewLongLookFailureIsLost` (the real door) | before T16, and before more rows with long journals | The node keeps the failure of work whose asker had gone, by the same key, and gives it to the next ask once. Then it looks again, as a failure can pass. It also goes into the log of the node |
| 3 | **Medium**, older | **Work that lasts longer than a whole try of the controller never ends, from `S5` on.** A try is 40 times BUSY, about 181 s. The next one asks under a new `Look`, so its digest is another one, `takes` drops what was left, and the node begins again. So it is for `Survey`, `Select`, `Recover`, `View`, `Manifest`, `Stored`, `Activated` and `Serve`: each reads the whole disk again. The kept choice (H1 of T11) saves the view, not that reading. 181 s are 0.7 ms for each of 262,144 frames, the most that a report takes; `takeover_plan_kept.go` itself reckons with 2 to 4 ms at a slow disk. `TestReviewLongLookEachAsk/tries` (`S5`: 12 tries), `TestReviewLongLookChoice/tries` | as finding 2 | The controller keeps the `Look` of a question as long as the last answer to it was BUSY, and takes a new one behind any other answer. Then the node gives what it left |
| 4 | Low | **The busy line stays until the step is done.** The node has answered, the other one is asked and frames move, and the status still says that the first one is at work (`TestReviewLongLookLineStays`: seven more asks of B). At `L1` to `V1` it has another reason (`report:`) than the wait behind it (`choice:` and others), so `since` begins anew | with finding 2 | `once` tells the bare step again when a node answers behind a busy line. Each step gives its own name |
| 5 | Low | **The kept look outlives its attempt.** `forgetsOther` drops the choice of another attempt and not this. It is never given to another one (the key has attempt and promise), but it stays in memory until the daemon ends or another attempt asks (`TestReviewLongLookOtherAttempt`). `out` does the same with up to 64 MiB, and did before | with the next change here | `forgetsOther` drops `parts` too, and `V1` all |
| 6 | Low, text | **BUSY is more than work.** A node says it too while etcd is away and it does not know the asker yet, during an install, and at its end (`TestReviewLongLookBusyIsMore`). "Is at work" and the comment of `ErrDoorBusy` ("nothing is wrong") are not so there | with finding 2 | `reportRefusal` gives a short `Detail` for each |
| 7 | Low | **`SurveyedPair` has the first fault itself.** If its own work lasts longer than an ask the result is dropped and the caller hears `ErrDoorBusy`, "ask again", each time. By reading; no caller in the daemon today | before anybody calls it | keep it, or wait for it |

## Cured

On 2026-12-31, not reviewed yet. The tests of 2 to 6 are turned round.

- **1:** stays, and is said in the comment of `wholeFor` and in part 13. To compare the ends would wait for the lock of a slow disk in each ask, and a frame can still land behind it.
- **2:** the door keeps such a failure for the next same ask, once, and it is in the log (`participant/unheard.go`).
- **3:** the name stays while the last answer was BUSY (`takeover/kept_look.go`), and a node keeps what the last eight questions left. `S5` asked both nodes twice in one step, which would still never end, so it uses what it just had (`TestATakeoverAtSlowDisksEnds`, all questions from `S5` to `V1`).
- **4:** the line goes when the node answers, and has the name of the wait behind it.
- **5:** all parts go with the attempt, and at `V1` the report, the look and the choice.
- **6:** `Detail` says why, also in the error of `SurveyedPair`.
- **7:** stays, and is said at `SurveyedPair`: its result is all frames of both disks, too large to keep.

## The questions

- **Can the look be stale?** All asks and `SurveyedPair` run under one lock (`takeoverStart.reporting`), the looks too. So no own write
  runs beside a look, and to clear before the store is right: a store that fails half-way has cleared already. The writers that I
  found: the report, the kept report, the recovery and the manifest (`write`), brought frames (`storeFrames`), the catch-up (finding 1).
  The journal that `I3` prepares is of the next authority and not in the look. Checkpoints, trims, resyncs and own receiver
  checkpoints ask the promise floor and do nothing. If the open of the copies fails before the clear, no whole frame has changed. A new
  start of the daemon has nothing kept. **What rests on it:** only what is brought. `S5` and each step behind it read the disk.
- **The wrong asker?** The door hears only the controller that etcd names, and the key has the attempt and the promise. What is kept
  is a fact of the disk, and no word to one asker.
- **The other asks of `S1` and `S2`:** they end with looks of 5 and of 45 asks. The key is the same at each try, or the work is on the disk.
- **Locks of the busy line:** it runs within `Run`, which has `Controller.mu`, and takes only the short lock of the `Runner`, which
  nobody holds while he waits. It asks no lock of the steps, therefore `Attempt.now`.
- **Commands meanwhile:** no command decides by the state that is shown. One without the name of the attempt is refused, one
  with it (or `takeover-end`) ends the `Run` first and waits for that. The line is gone behind it (`TestReviewLongLookCommands`).
- **The repaired tests:** none is weakened. `TestProofSurveyWithAKill` still fails at every error but BUSY, and has an end.
  `TestASecondColdStartBehindACutWrite/I3+` cuts the one journal of the new epoch, and fails if there is not exactly one. In
  `TestAColdStartBehindACutCopy` the new branch is seldom taken, so I took it each time (`TestReviewLongLookCutCopy`): it comes to
  `FINISHED` and serves. The pause of the refused client changes only the load. The changed helper `stops` in `survey_test.go` is right as
  long as every true wait has a detail; one without would now hang the test, and not pass it.

## What ran

My tests of `normalnode`, `participant` and `takeover`, plain and with `-race`: all pass. `TestReviewLongLookLateFrame` and
`TestReviewLongLookEachAsk` also with the three changed files of `normalnode` put back: both red, as said above. Once and without
`-race`: `TestReviewLongLookCutCopy`, `TestAColdStartBehindACutCopy`, `TestProofSurveyWithAKill` and
`TestASecondColdStartBehindACutWrite/I3` with `I3+`: pass. `go vet` also for FreeBSD, but for `daemoncli`.

## Not checked

- No VM, and no journal that is really long. The slow node is a model: a door that says BUSY for a number of asks. How long a second
  look at a damaged long journal takes, and so how often finding 2 meets `S2`, I did not measure. `S1` and `S5` read all each time.
- Finding 3 for `Manifest`, `Stored`, `Activated` and `Serve` is by reading: the same new `Look`, the same reading of the disk.
- That a frame can wait in `ingest` from before the promise until `S2` is by reading too; the test puts it there by hand.
- The rest of the merge 6426b9c5e, the quick set and the suite.

## Second look

2026-12-31, by an independent reviewer who wrote neither the change nor its cures. Object: `ad5-all...ad5-next-a`, in the joined tree `319fa8c82`. Tests: `TestReviewSecondLook*`, `review_ad5_secondlook_test.go`
in `normalnode`, `participant`, `takeover` and `journal/record`. One with `Shows` in its name held a gap, and its cure turned it round. No product code changed.

**Verdict: PASS with conditions.** Nothing is due before the merge. The cures of 2 to 6 hold. No kept answer can lose a write, make a second authority or have a node serve stale.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 8 | Low, "fine" of an old moment | **`V1` can end as FINISHED by a word that is no longer so.** At each ask to serve, `successorServer.tells` looks whether the node still serves ("what served once can have been stopped since"), and `partnerServesStill` asks C again behind the answer of B. If C was BUSY for a whole try, the next try takes what C left under the kept name, without asking its server (`TestReviewSecondLookShowsServesFromMemory`), and that word can be older than the answer of B (`TestReviewSecondLookShowsV1TakesAnOldWord`: C's is of ask 3, B's of ask 43). Within one try this was so before. Now there is no limit in time, for example while etcd is away between two tries. A C that was *started* again is still found, as the ask names the launch. No harm to data: the node itself does not serve | before T16 | a node never answers `ReportServe` from what is left. It needs no such memory: behind the first ask `reportAgain` answers without reading the disk, and the server keeps its run |
| 9 | Low | **No answer ends the name, and a plan can cause that.** There is one takeover session for each direction, and a new dial ends the older one. Since `ad5-next-b` a `takeover-plan` at the node of the controller dials the other node (`TestReviewSecondLookShowsAPlanEndsTheSessionOfAController`). The ask that was out is sent once more, but only if its session was one that was kept. The first ask of a try has a new session, as the look before the step dialled too. If that one is hit, or both dials meet ("is being opened"), the name goes and work of minutes begins again. Plans made again and again can hold a step up; one plan costs one round | with 8 | the name stays also behind an ask without any answer: nobody heard one, so it is as safe as behind BUSY. Any answer but BUSY still ends it |
| 10 | Low, text | Part 13 says that a frame that lands late ends `S5` as `surveys-differ`. Since `S5` asks once, it can also pass `S5` and end `L1` as `survey-changed:<node>`. Part 19 has that name, with the right advice. Part 19 also says of the names of `S5` "so none is answered from before": from the first BUSY on it is | any time | one sentence in each |

**What the second asking of `S5` was for.** It found a disk that changed between the first answer and the COMPLETE. Now `L1` does: each ask from `L1` to `I5` reads the disk again and holds it against the digest (`nodeReport.pair`).
A frame that lands at B behind B's answer passes `S5`, and B then refuses to go on (`TestReviewSecondLookALateFrameBehindS5`). Both ends need a new attempt, so the reduction costs nothing. `closed` is used only by the
`Verify` right behind its `Perform`: a log that is read again clears it, and `verifyRecorded` runs only behind that. The spec asks for no second look: part 06 wants a report or equivalent for each member, and part 19 one equal digest.

**A kept answer, ask by ask.** `Survey` to `Stored` and `Activated` are words about synced files, and the step behind each reads the disk again. Before `I4` the four answers can be some tries apart. Only a frame that waits
since before `C4` could land there, and `I5` would name it. `Serve` is finding 8. An emergency, another controller, another promise and another launch are asked before anything that was left (`Door.report`, `promiseOf`, `reportAgain`),
and another attempt drops all. An install has the door for itself.

**Memory.** Only questions are kept, and what they leave is a digest or a few references. No whole of `S2` is among the eight, also not after 200 rounds with 1 MiB each (`TestReviewSecondLookKeepsLittle`). So the bound is as before, one whole each way, and
it goes earlier.

**A failure behind its time.** 150 failures at the very end of the ask, with another asker in between, also with `-race`: each was heard once, before the same work began again (`TestReviewSecondLookNoFailureIsLost`). The one place is overwritten only by a
later failure, and the first is in the log. A failure of a whole in many parts waits for the repeat of the last part, and is heard there.

**Not checked:** VMs, a disk that is really slow, how often `Serve` at C is BUSY for a whole try, whole packages. That 9 costs the name is by reading; the test shows the end of the session. `kept_look_test.go` is not as `gofmt` wants it.

**Cured 2026-12-31,** not reviewed yet; the tests with `Shows` are turned round.

- **8:** cured. A node never gives the word that it serves from what is left; an end stays there, or nobody would hear one that comes late each time.
- **9:** cured. The name stays also behind an ask without an answer (`TestATakeoverWithSessionsThatEndEnds`), and a plan asks nobody while an attempt of its node runs.
- **10:** cured. One sentence each in parts 13 and 19.

## Third look

2026-12-31, commits `54a3a2b9a` and `25667b506` (`internal/normalnode` only), by a reviewer who did not write them. Tests: `review_ad5_thirdlook_test.go` in `internal/normalnode`. No product code changed.

**Verdict: PASS with conditions.** Nothing is due before the merge. The cures of 8 to 10 hold. No kept name can lose a write, make a second authority or have a node serve stale.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 11 | Low | **The last look of `I4` can be of any age.** A node looks, the session ends, and nobody reaches it for an hour. The next try takes that look by the kept name, and commits. Before, any ask without an answer ended the name, so only a node that said BUSY for whole tries had this. If a frame of the old A landed there since (one with a right from before `C4`, at a very slow disk), `I5` finds another survey, behind the commit, at each command: that node never serves this successor. No write is lost and nothing serves, but the volume stays closed until another takeover. Part 13 names only `S5` and `L1` as the ends of such a frame. `TestReviewThirdLookI4TakesNoOldLook` | before a real use | at `I4` keep a name only behind BUSY, as before, or end it some minutes after its first ask; name `I5` in part 13 |
| 12 | Info | **A plan that waits comes before a takeover.** It takes the place the moment that a look ends. A step does not wait there: it hears `other-look` and asks again after a pause. Plans in a loop can so hold up each look of an attempt, with the volume closed. One plan costs one look, and part 15 says that. By reading | with the next change | the runbook: no plan in a loop while an attempt runs |

**Cured, 2026-12-31:** 11. A name ends five minutes after the last answer (`staleLook`); the test is turned round. 12: a line in part 15.

**By question:**

- **Can an old answer count?** Each question is of one launch and one step, and the first answer that is heard ends its name. So a look from before a write of the same step never stands for the one behind it. `I5` keeps something durable, and a node that was started again is another launch.
- **`Serve`:** 150 asks with sessions that end, false BUSY and servers that stop and come back: each "I serve" was true when it was heard (`TestReviewThirdLookServesIsAlwaysOfNow`). An end that is kept is for good at that launch, and is heard once. A failure costs one try. The repeat asks the server and reads no disk, so long work at `V1` still ends.
- **Does a plan that waits hold a lock?** No. It waits with none, 12 s at most, and the end of the daemon ends it. A look of a takeover and what serves never queue behind it. 40 callers with the end of the daemon among them: one look at a time, none behind the end (`TestReviewThirdLookPlansThatWaitEnd`).
- **A plan beside an attempt:** `Runs` is read once, at the begin of the plan. An attempt that begins right behind that can lose one session, which costs an ask and no name.
- **`25667b506`:** the same facts for each kind of frame. The grant is what `DecodeNamed` decoded from the same bytes, and a fragment without one goes the old way, with its error. By reading.

**Ran:** the new tests, once and once with `-race`; two of the author's about names; `go vet`, also for FreeBSD; the linter. **Not checked:** VMs, a disk that is really slow, whole daemons, whole packages.

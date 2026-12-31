# Review of ad5, slice T15: the cold start

Independent safety review of 2026-12-30: commits accce6e11 to e74a172ea on 76a1fbfc9. The T14 code below them is not judged. Report and tests only.
My tests are `internal/daemoncli/review_ad5_t15_linux_test.go`: three daemons, a real etcd, the broker's state machine over a host that only pretends.
One with `Shows` in its name passes while its finding is there; the cure turns it round. Three others failed until findings 1 and 2 were cured.

**Verdict: PASS with conditions.** Findings 1 to 3 are due before the merge. I found no acknowledged write that is lost, no two authorities that
act, no launch that serves before `V1`, and no missing stop that counts as one. What I found holds a volume closed, two times for good.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **High** (availability) | **A cold start beside a C that lives says `FINISHED`, and the pair never serves.** An endpoint takes only the first launch of a peer that it saw (`Endpoint.incarnations`). C, which ran on, still wants the B of before and refuses the handshake of the new one, for good. A restart of C does not help: the successor names its launch, and that is the case that part 21 calls not covered. Rule 2 of the cold start says that this case is covered. Tests: `TestReviewT15BesideACThatLives`, with the command at C and at B. **The same without `--cold`,** older than T15: B lives, C's guest goes down behind the close, and C begins the next attempt (`TestReviewT15BesideABThatLives`) | before the merge | At the install of an activated successor (`successor_serve.go`, beside `AnyLaunch`) call `ExpectIncarnation` for the launch of the other node of the pair: the authority names it, and `C4` proved the end of each one before. As an experiment, not committed, this cured the two that I ran with it: the command at C, and the one without `--cold` |
| 2 | Medium, text | **The author's note is right: a wait of moments is told as the end.** Behind an earlier attempt a new launch has the reasons `CLOSED`, `GATES_STOPPED` and `JOIN_RECORD`. The first two pass, as that attempt made them. `heldOnly` fails for the third, and then `nodeBlocks` shows the first: `NOT_INSTALLED`, *only a successor of this authority; no restart helps*. Test: `TestReviewT15TheAdviceBeforeTheJoinRecord` | before the merge | `factsOfNode`: if some reasons pass and one does not, show the first that does **not** pass, with its own error and `needs`. For `JOIN_RECORD` that is *then it passes by itself*. The command stays refused |
| 3 | Medium, text | **The warnings promise a way on that ends at `I4`.** `coldWarning`: a guest that ends needs its recorded stop *and then a new command with `--supersede`*. `takeoverWarning`: without B *only a cold start can finish*. Both are true up to the commit only. From `I4` on the end of **one** of B and C closes the volume for good, before `V1` too (`TestReviewT15DownBehindEachStep/I4-3`). Part 21 says *all nodes down behind a takeover*, which is less than the truth. `NeedsCold` also says *else have the broker stop the guest first*: that records the present launch, and never the one that ended unseen | before the merge | Say it in both warnings and in part 21: up to `I4`; from there on not one of the two may end. In `NeedsCold`: this helps only if the launch of the old daemon is still the present one of the guest |
| 4 | **High** (availability), older than T15 (T10 with T12) | **A guest of A that starts again behind `C1` holds the volume for good.** `C3` gets the recorded stop of A's old launch, but the inventory names the new one, which has no join record, and it never gets one (`JOINS_CLOSED`). So `C3` is `WAITING(discovery)`: *start its daemon, or stop the guest by the broker*. Neither helps: the daemon is refused, and behind a recorded stop of that guest the inventory names the same launch. Each later attempt meets the same. In a cold start this is the usual course, as all guests come up. Test: `TestReviewT15ShowsAIsBack`, with and without `--cold`. An inventory from before that start would pass; I did not try it | before a real use, at the latest T16 | `unjoined`: a launch in `Present` that no record names is asked about too. If the broker recorded its stop as well, both are over and it is no obstacle. If not, at A's node order that stop, with an approval. It must not simply pass: the record can be stale, and then the old daemon runs in that very launch. Until then part 21 says: leave A's guest down until `FINISHED` |
| 5 | Medium, limit that is not named | **A stop in the middle of a write leaves an own journal with a cut end, and then there is no cold start.** The command waits with `discovery`. By the text, `journal-repair-tail` sets the end aside, and that is a mark that nothing clears (`end-set-aside`). The rule is older (9c), but here the hard stop of B's and C's guests is the *required* way in. Test: `TestReviewT15ShowsAnOwnEndThatIsCutStopsIt` (the file of the next frame is there, without bytes). Safe, but closed | the text before the merge; a cure before T16 | Name it under *Not covered*. Cure: the release of a torn end under the seal (R17, G-04), which both whole reports and the closed launches allow. Until then: end the daemons cleanly before the broker stops their guests |
| 6 | Low, limit that is not named | **The set-back of one disk is seen by one witness less.** If C's disk lost synced frames of its own and B's copy lags by the same ones, nothing in the pair shows it. A living B can know it; here only A's disk could, and nobody asks it, even if A runs. Part 19 has this limit for a lost A. It needs a disk that breaks its sync | any time | A sentence in rule 7: *as long as a disk keeps what it synced*. Better: if A's node answers, its journal ends are held against those of the pair, as a reason to stop only |
| 7 | Low | **B with a build from before T15 is found behind `C1`.** Such a build takes the `COLD` asks, but wants the trigger `SEQUENCER` in the manifest: `manifest-invalid` at `I2`. `AsksLast` was not raised, so `D1` does not see it. The new build and one more cold start help. By reading | before two builds run beside each other | raise `AsksLast`, or refuse `--cold` for a node that does not say it knows it |

## The cures

On branch `ad5-cold`, 2026-12-30, each with the test named above unless it says another.

| # | State | Commit |
| --- | --- | --- |
| 1 | **Cured.** `Endpoint.NamesLaunch` of the other thread took the place of `Node.meets` at the merge: each of the pair holds the other one to the launch that the authority names, but leaves a session that already has it | `f0e029e1f` |
| 2 | **Cured.** `heldMost` tells the first reason that does not pass | `e67cc0e73` |
| 3 | **Text done.** The way on ends at `I4` in both warnings, `NeedsCold` and part 21. Since the last commit it opens again with the first write of the successor (`TestAColdStartOfASuccessor`); between the two it stays closed for good (`TestReviewT15DownBehindEachStep/I4-3`) | `9105ae119`, `0023b6a92` |
| 4 | **Cured.** `proveNext`: the present launch gets a recorded stop of its own, with an approval. The test is `TestReviewT15AIsBack` now. On the way: an approval counted only at the next question to the broker | `0ad723a89`, `060b0cfc3` |
| 5 | **Cured,** behind the same keys: the report names the cut end, and it is no mark if no word on either disk denies it ([part 13](../spec/Takeover/13-building-the-messages.md#an-end-that-was-never-written)). The test is `TestReviewT15AnOwnEndThatIsCut` now, turned round | `f6eed35d1` |
| 6 | **Text done,** rule 7. The better one, to ask A's node, is not built | `9105ae119` |
| 7 | **Cured.** `AsksLast` is one higher | `2014af6c7` |

## The questions

- **An acknowledged write behind a cold start: none missing.** By reading: the origin appends and syncs fragment, `COMMIT` and result before it answers (`choose`,
  `HandleSelection`, `maybeReply`), so the certificate in a RAM is not needed to find the write. *Read by one, acknowledged to nobody:* A selects only from the
  origin's durable choice, so it is on that disk and is adopted. *Origin C or B, the other disk behind:* `S2` brings the frames. In 13 real runs (two
  with the cure of 1) with clients at B and C every acknowledged write was there. *Torn end, lost end:* 5 and 6; it waits, but for the case in 6.
- **`noOwnClients` is true today:** every command at A is refused, reads too. The word counts only with `Cold`.
- **`--cold` while an old launch lives.** *A living or cut off:* its guest is stopped by an approval before `C4`; until then nothing is activated. *B living:*
  `NOT_A_COLD_START`. If B is cut off and another launch answers in its name, the old one needs its recorded stop. *C living:* closed by its own answer; safe,
  but finding 1. *A daemon started again in its living guest:* `guestsOf` comes before the missing stops in `Look`, so the waiver for `NoRecordedStop` hides no harder reason.
- **A wrong word of the operator** loses nothing. At worst it closes a volume that a living C could still read, and then waits.
- **A missing stop** is a wait or a refusal in every way that I tried or read.
- **All down again behind each step** (before or behind `D2`, `C1`, `C2`, `C4`, `S2`, `L2`, `M3`, `I2`, `I3` and the INTENT of `I4`): the next cold start finishes each time, with
  every write. That covers the attempts that ended at `C1`, `I3` and in the open `I4`; etcd says whether that one was activated. Behind the commit: finding 3.
- **Two commands at once:** one gets `WAITING(other-look)` or loses the reservation in etcd. One attempt finished.
- **Serving before `V1`:** none, at no crash point (writes, reads, `Ready`).
- **The changed tests are no weakening.** In `takeover_install_test.go` both launches of the world are new, so `COLD` is right, and the new row refuses the other trigger.
  `review_ad5_cures_test.go` only lost a constant. `takeoverseat_linux_test.go` looks for the new advice, still by name and line.
- **A takeover that is not cold is unchanged,** by reading: each new branch asks for `Cold`, the word for A's clients stays unset, and the trigger is the same. Only the advice differs.

## What ran, what did not

My tests, plain. With `-race`: two commands at once, the cut end, all down at `I3` and behind `I4`; no race. `go vet` for Linux and FreeBSD, the linter. Not run: the author's tests, whole packages, a real broker,
host or guest, FreeBSD, two builds together, `journal-repair-tail` behind the cut end, the restart of C alone behind finding 1 (by the text of part 21), more than one volume.

## The cures and the cold start of a successor

Independent review of 2026-12-30: commits f0e029e1f to c8f1ea066 on 3a7d94dac, and the merge 29d6b16c2. Report and tests only: `review_ad5_t15b_linux_test.go` in
`internal/daemoncli` (three daemons, a real etcd, a host that only pretends), `review_ad5_t15b_test.go` in `internal/recovery/exclusion`.

**Verdict: PASS.** Nothing is due before the merge. I found no acknowledged write that is lost, no two successors out of one, and no right for a restarted launch.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 8 | Low, a stop too many | **`proveNext` orders a stop that proves nothing.** It hands no other launch to `prove`, so `alone` has nothing to look at. A's guest had a launch with a recorded stop, then one that joined and ended unseen, and is in a third one that no record names. The third is stopped with an approval, though the second stays unproven. Then the attempt asks a person again and again for a stop of the second, which is over: each ends `UNKNOWN`. It names the right launch each time, never one of the pair, and C3 never passes. It depends on the order of the launches: the other way round nothing is ordered. Test: `TestReviewT15bShowsAStopForNothing` | before T16 | give the guests to `proveNext`, and let `alone` ask about each other joined launch of the guest before the stop. Behind a proven later launch, say that no stop helps instead of asking for one |
| 9 | Low, tests | **`comesBack` writes before C's gate is open.** `FINISHED` comes a moment before the gate opens, as part 21 says, and the helper calls `must` at once: `the etcd gate is closed: UNAVAILABLE`. Red in 2 of 5 at a load of 19, green alone. Each test of the cold start of a successor begins with it | before the next batched run | wait there for `etcdgate.Open` at C, as `has` and `servesAgain` do |
| 10 | Low, by reading | **`Opens` does not ask for the keys.** `onlyCopiesUnder` takes every authority that is not a first one for one of a takeover. `ReplaceAuthorityFile` makes such a one without any key, and there the third node has rights. Its first flush then writes the opening frame before there is a checkpoint. The frame is the usual one, so nothing breaks. The other two uses are behind `ErrNoBase` | any time | ask `roles.succeeds(hash)` too, or `onlyCopies` |

**The decisions of the author**

- **A missing copy at A's node: holds.** C answers a client only behind its own synced frame, grant, `COMMIT` and result, C's disk is always in the pair, and there every copy but that of A's journal is still
  wanted. B is a sequencer and serves nobody. A copy that A had confirmed and lost is still a doubt (`compareWords`), as the waiver is for a stream of which nothing was ever seen.
- **An acknowledged write behind a lagging A: none missing.** A had copies and went down, C told clients of 40 more, then B and C went down (`TestReviewT15bTheDiskOfALags`, led by A and by C). A lacked over 40 frames
  before the attempt, and has every file behind it.
- **A launch that wrote and has no join record there:** it cannot be. `serves` and `follows` join before the install, and every install asks `mayHaveRights`. If a frame of one were there all the same, `runs`
  stops C3 (`Creators`), and behind it the report counts as unread (`sealer.place`). Both hold the volume closed and lose nothing.
- **A restarted B or C has no right, and is in no quorum.** The authorizer, the client path and each other node compare the whole launch with the named one, and `gated` refuses first. Its sessions do not open, so no receipt of it
  arrives. With B and A alive beside a new C, 8 s of tries gave no write, no read and no `Ready` (`TestReviewT15bOnlyCIsNew`). It can get a right only as one of the next pair.
- **The frame of A's node** is asked for permission like each other one, so none is written behind the close.
- **An approval that counts at once:** only behind the broker's own last word that it knows no stop, and that word is not kept over a start. If the guest was stopped since, the request names a launch that is over, and stops nothing.
- **The base:** the file names its successor, has a sum and the digest. At a node with the bases of two takeovers the older one under the newer name and a torn one were refused, the good one was taken without a start, and
  a cold start of the third authority with B's node and A's kept every write of three authorities (`TestReviewT15bBehindTwoTakeovers`).
- **Two commands at once,** at A's node and at C's: one reservation, one successor (`TestReviewT15bTwoCommandsAtOnce`).
- **All down again** at `C1`, `S2`, `L2`, `I3` and behind the INTENT of `I4`: the next cold start finishes, led by the other node with `--node-gone` (`TestReviewT15bDownBehindEachStep`). Behind the commit and before the first write it is closed for good, as part 21 says.
- **The merge is right.** `NamesLaunch` does all that `meets` did: it leaves a session of the named launch alone, and also sets the expectation of a peer that never greeted. `HoldsTo` went with it.
- **A daemon without the keys** is unchanged but for 10: the facts, the report and the plan are asked only with them, and a first authority takes the old way in each new branch.
- **The changed tests of the first part are no weakening.** `TestReviewT15AIsBack` now wants the end that was missing, and the closed case behind `I4` still has to be closed.

**What ran:** the tests named here, plain; the three tests of the author for the cold start of a successor and the two of finding 1, at the merge; the tests of `next.go` with `-race`; the list tests; `go vet` for FreeBSD, the linter, the checks of the docs.
With `-race` also the lagging disk of A, led by A: no race. The first tries of two of my own tests were red by mistakes in the tests (A alone gets no join record; `--node-gone` was missing), and two by 9.
**Not checked:** a real broker, host or guest, FreeBSD, two builds together, a mount at a node that was started again, checkpoints behind a cold start, more than one volume, whole packages.

## The cut end

Independent review of 2026-12-30: commits f6eed35d1 to 88bb6dad2, at the merge 38b1894f0, with main's own handling of a cut end in a copy. Report and tests only:
`review_ad5_cut_test.go` in `normalnode`, `journal/record` and `journal/segment`, `review_ad5_cut_linux_test.go` in `daemoncli` (three daemons, a real etcd).

**Verdict: PASS with conditions.** Nothing is due before the merge; 11 is due before T16. As long as a disk keeps what it synced, no acknowledged write is lost by it.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 11 | Medium, a witness that nobody asks | **The beginning of a frame in a copy says that the origin had that frame, and the takeover does not ask it.** A node sends a frame only behind the return of its append. Main takes it so: `atOrigin` waits, as "that disk is in an older state". Here such an end is read up to its last whole frame and dropped, in its place and once a start set it aside. So B's journal cut at frame 4 beside C's copy with a part of frame 4 passes without a mark; a whole frame 4 there denies it. It needs a disk that lost what it synced, at a moment when B's copy was behind. If the `COMMIT` and the result behind it are gone, and the acceptance was in RAM only, this end is the only word of an acknowledged write. "Who denies it: a copy" promises more than the code. `TestAColdStartBehindACutCopy/at` makes that very state and wants `FINISHED`. Test: `TestReviewT15ShowsACutCopyThatDeniesNothing` | before T16 | in the look and the report, a statement without a hash for each cut frame of a copy, in its place or in `replica-v3/torn-evidence` (`segment.AsidePlace`): that journal had this frame. As with the checkpoint, `more` and the survey then give `QUARANTINED(conflict)`. No cut seal, and nothing of another epoch. The case `at` has to be turned round |
| 12 | Low, two rules for one disk, by reading | **Behind such a takeover a recovery of transactions says something else of the same journals.** `cutEndMark` still makes an own cut end a doubt, unless what the partner kept came in, and `atOrigin` waits for good in the case of 11. A volume can be `FINISHED` here and `WAITING(disk)` there. It loses nothing, and no daemon has both on | before transactions run over a takeover | ask both by one function, or let the recovery take the reports of the takeover, which name the ends |
| 13 | Low, text | **`Versioning.md` (S3) says "exactly the one minor for the kind".** Kind 12 has 0 and 7 now, and kind 14 has had 1 and 6. No byte of minor 7 was pinned; `TestReviewT15TheBytesOfCutEnds` does that now | any time | name both in that row |

**The questions**

- **What a crash leaves, and what passes.** One append at a time under a lock; create, one write, sync of the file, sync of the directory, and only then the next number. The seal goes the same way before the first frame behind it.
  The frame of a release comes by a rename, so it is never cut. So: no file, the first bytes, or a file of the full length whose bytes did not all come. The first is no end at all, the second passes, the third waits.
  Each of the lengths of a frame passes, and no file of the full length or longer with other bytes (`TestReviewT15EachBeginningOfAFrame`). The set lies inside of what a crash leaves.
- **What an acknowledged frame can become that passes:** a last file that is too short, and the short seal behind which every frame is gone. Both need a disk that lost synced bytes, or one that was set back to a moment within a write.
  A clean stop notes the last *whole* frame, so behind one the start finds it and leaves the trace of a loss. Behind a power cut only the other disk tells. A lost seal with a lost frame is denied by a copy as a lost frame is (`TestReviewT15ACutSealBeforeALostFrame`).
- **A frame that only RAM knew.** An origin sends its fragment, `COMMIT` and result behind their own sync, so a cut one was never sent, and no client was answered by it. A cut acceptance of B can have been sent. It says nothing, and rightly:
  the origin's own synced `COMMIT` decides, and the acceptance only repeats it. A grant or certificate is of the sequencer, whose launch never reports in a takeover by the pair.
- **Each witness, at its time.** Copies, `DurableThrough`, `COMMIT`, results, receiver and closure checkpoints, and the forwarded reports of earlier attempts go through one reader, at the look and at `S1`, and those of the other disk
  behind `S2`. A noted loss and an end set aside come first. What was sealed is held against the disk again at each step. Not asked: the cut copies (11), and the agreed starts of a recovery, which no daemon has on.
- **One digest.** Yes. The ends are in the report frames, and each node adds its own only if they are those of its report. With the power gone at each sync of `S2` at B, and a second attempt that then finds one more end, both nodes agree (`TestReviewT15ASecondAttemptBehindACutForward`).
- **Afterwards.** Nobody writes behind the end. C started again beside a living A and B, B went on, all went down with one more cut at B, and the cold start had the writes of before and of between (`TestReviewT15ACutEndThatLivedOn`).
  A node that has nothing but a cut first frame says so at each launch and attempt, and gets a mark once it is gone (`TestReviewT15NothingButACutFirstFrame`). The successor has journals of its own, so its trims do not wait.
- **Without the keys** the three new branches (`cutEnds`, `lookAtOwn`, `mark`) take the old way. A node that loses the keys behind such a report refuses it, and goes on with them. A report without ends keeps its bytes.
- **An older build** refuses minor 7 as an unknown version, also within kind 17, and `AsksLast` stops the attempt before the close. A node that is set back to an older build behind the report cannot read that journal; it waits.
- **The creators for `C3`:** of an end that is shorter than its header nobody knows the launch. It is then as with a file that was lost: the join record names it, which every launch has before it writes.
- **The merge with main is right.** `neverConfirmed` asks the checkpoints of an own journal up to its cut end. A checkpoint that is cut itself was never told to anybody, so that is enough. The two paths share `FindOwnCutEnd` and nothing else.

**What ran:** the tests named here, plain; those outside of `daemoncli` also with `-race`; the list tests, `go vet` for FreeBSD too, the linter, the checks of the docs. Not repeated: the runs of the author.
**Not checked:** power that really goes, ZFS or UFS, two builds together, a report near its limits, a cut end beside a trim or a checkpoint in a running daemon, whole packages.
**Since:** 13 is cured (row S3). 11 is cured on 2026-12-30 (`receiver.BegunAside`, `ReportHoldings.Began`, `more` in `takeover/survey_frames.go`): the holdings of each node name the beginnings in its copies, and `S2` and `S5` hold them against the report. The test of 11 is `TestReviewT15ACutCopyDeniesTheEnd` now, and the case `at` is `TestABeginningInACopyIsAWord`. Reviewed: [the cure of 11](#the-cure-of-11).

## The cure of 11

Independent review of 2026-12-30: commit 9b86f93fa alone. Tests: `TestReviewT15Begun*`, `review_ad5_begun_test.go` in `normalnode`, `journal/record` and `recovery/takeover`.

**Verdict: PASS with conditions.** I found no false conflict on sound disks, and the case of 11 is held. Nothing is due before the merge.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 14 | Low, a word that is still dropped | **A seal at the end of a copy says the same, and nobody asks it.** `rollIfFull` writes one only once the next frame came, so a seal, cut or whole, with nothing behind it proves that the origin had the next frame. `BegunAside` and `began` drop it ("says nothing"). It needs a disk that lost what it synced, and a cut just between two instances. Test: `TestReviewT15BegunShowsASealThatDeniesNothing` | before a real use | name the frame behind such a seal, with kind 0. One that was set aside has the number of its instance: it counts if the copy still ends there. `run_recovery_cut_copy.go` has the same gap |
| 15 | Low, the code does less than part 13 | **A journal that the report names only by its cut end counts as not named.** If all that a node has is a cut first frame, the set has no frontier, and `more` skips a beginning without a kind. Test: `TestReviewT15BegunShowsAFirstFrameThatDeniesNothing` | with 14 | in `more`, take the streams of `s.Cuts()` as named, as `noWork` does |
| 16 | Low, by reading | **The raise stops one direction only.** The plan refuses a node with a lower `Asks`. An older C with a newer B passes, closes at `C1`, and cannot decode B's holdings, also without a beginning, as the list is always there: it waits, closed, until C has the new build and a new attempt begins. No write is lost. Earlier raises have it too | before two builds run together | refuse each other number, and write into the upgrade order that no takeover starts between two builds |

- **False conflicts.** A node sends only behind its sync, no journal goes away under an authority, and a trim keeps its end, so an old end aside is never behind an honest journal. Of a later attempt the report covers earlier reports and forwarded frames. With the power gone at C at each of 155 syncs of a second attempt, in two models of loss, and two more attempts behind it, no conflict came (with torn bytes 15 of them wait for a person, as for each file with zeros); the committed test takes one sync of three. So for the first frames of a report, cut at 0, 13, 14 and 60 bytes, in place and aside. Another epoch, a node that is not admitted, notes and own ends are not read. A journal with an end that a repair set aside is UNKNOWN before that.
- **Missed words.** An open receiver has set its cut end aside, or holds the copy as lost or refused; then, as for each copy in doubt, there are no holdings and the attempt waits. The look comes before the list of what is aside, so a move between them hides nothing.
- **Each attempt.** Both directions ask in `S2` and again in `S5`, each time from the disk. A beginning that shows up at any message up to the last such ask ends or holds the attempt, and so with a controller that starts again at each write before the activation. So the digest need not have it: behind `S5` nobody writes to these copies.
- **Wire.** `ReportHoldings` is in no journal and no log.

**What ran:** these tests, plain, the linter, `go vet` for FreeBSD too, the checks of the docs. **Not checked:** real daemons, two real builds, ZFS or UFS, more than 8,192 beginnings, whole packages.
**Since:** 15 is cured (`TestReviewT15BegunAFirstFrameDenies`). 14 is cured in the takeover (`segment.SealedFor`, `segment.SealAside`; its test is `TestReviewT15BegunASealDenies` now); `run_recovery_cut_copy.go` still has the gap.

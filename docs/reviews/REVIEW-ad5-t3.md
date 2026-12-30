# Review of ad5, T3: the plan of a takeover

Independent safety review of f6c2bd38 against 42c877fd, 2026-12-27. Report only: no product code or text changed. Read it before `takeover-plan` is merged or changed. Tests: `review_ad5_t3_test.go` in `internal/normalnode`, `internal/admin` and `internal/journal/segment`, `review_ad5_t3_linux_test.go` in `internal/daemoncli`. A test with `Shows` in its name passes **while the finding is there**; the cure turns it round.

**Verdict: PASS with conditions.** Findings 1, 2, 3 and 8 are due before the merge. The plan writes nothing, opens nothing and no program decides by it, so none of them can lose a write. But three of them let it say `NO_BLOCK_FOUND` where it does not know or where it saw a contradiction, and that is the one thing that it is for.

Today every plan away from A has the block `REFUSED(all_origin_nameless_end)`, unless a checkpoint of A was copied there by hand. So nobody meets the wrong verdict before T7 puts the setting into the authority. **The wrong lines beside it are met now.**

**After the cures (2026-12-27):** 1, 2, 3, 6, 7, 8, 10 and the lint are cured, and their tests turned round, so without `Shows` in the name. 4, 5, 9 and the memory are open, with their dates in [part 15](../spec/Takeover/15-the-status-of-a-takeover.md#the-plan-of-a-takeover).

## Findings

| | Finding | Severity | Due |
|---|---|---|---|
| 1 | An error of the disk that comes after the 12 s is thrown away | medium | before the merge |
| 2 | At a disk that hangs the plan never ends, and holds up the end of the daemon | medium | before the merge |
| 3 | The grant of another node and launch passes | medium | before the merge |
| 4 | The plan holds the lock of the catch-up round while it reads the disk | medium | before the key is set on a volume in use |
| 5 | Journals of another install count for the authority of the plan | low | before T9 |
| 6 | The policy can be older than the rest | low | before T9 |
| 7 | Control characters from U+0080 to U+009F reach the terminal | low | with the next change here |
| 8 | A frame that was not read is no block, and a long journal is never read | medium | before the merge |
| 9 | A checkpoint counts as cover for any trimmed stream | medium, not reachable today | before T7 |
| 10 | The proof of "writes nothing" misses a file that the first plan makes | low | with the next change here |

**1.** `planDisk.read` takes each error for `errPlanTime` once the context is over. A failing disk retries for seconds, so its `EIO`, or a frame that does not verify, comes just then. It is in no line of the answer; `onlyLate` is true, there is no `WAITING(discovery)`, and the advice is to ask when the disk is less busy. The same error in time is a block. *Cure:* only an error that **is** the end of the context counts as late; any other is kept. Test: `ShowsALateDiskErrorIsTakenForBusy`.

**2.** `vfs.OS` asks the context before a call to the disk, not during it. So `planFacts` waits in `wg.Wait` for as long as the disk hangs. Then: no answer; each later plan is refused with *ask again*, for good; and `replicationServe.run` waits in `s.admin.close()` without a limit, so SIGTERM does not end the daemon. The comment at `takeoverPlanHook` promises the opposite. No other read of this socket goes through journals and checkpoints, and an outage is when a person asks. *Cure:* the disk part runs by itself and hands over a value; the plan leaves it behind at its time and says so as a block; no second one starts while one is left behind; the end does not wait for it. A smaller matter with it: an asker who gives up leaves the plan running, and the next one is refused for up to 12 s. Tests: `ShowsAPlanHangsWithTheDisk`, `ShowsAPlanThatHangsHoldsTheEnd`.

**3.** `recordBlocks` compares only the history of the grant. `Owner` and `Incarnation` are not looked at, though part 15 says *for exactly this authority* and F3 asks for it. Somebody who wrote a grant for C beside an activation for A gets no block. The good case of the author's own tests has a grant without any owner. *Cure:* compare both with the sequencer. Test: `ShowsAGrantOfAnotherOwnerPasses`.

**4.** `CopyExtent` holds `CatchUp.mu` for reading while it reads `CURRENT`, manifest, the whole baseline and a frame, once for each copy. The plan is its first caller in a daemon. An install that needs the lock meanwhile waits, and as Go lets no new reader pass a waiting writer, every frame of a peer (`ingest`) waits behind it: acknowledgements stop for as long as the read takes. Without an install at the same time nothing waits. *Cure:* read the cuts once and without the lock, then compare under it. Test: `ShowsAPlanHoldsUpAnInstallAndTheFrames`.

**5.** `planStreams` does not compare the round's generation with that of the authority that `planFacts` or `Discoverer` read before. Its copies are judged against what is installed **now**. After an install in between, the journals of the new round are read for the slots of the old hash, and nothing is in doubt. etcd shows another activation then, so a plan is blocked; `D1` reads no etcd and gives its evidence. *Cure:* carry the generation along; another one is unknown. **Cured in T9,** before and after the read. Test: `JournalsOfAnotherInstallAreUnknown`.

**6.** Grant and activation are of one revision. If an attempt is reserved, or is activated, between any two reads, the plan has `ATTEMPT_LIVE`, `OTHER_GRANT` or `OTHER_ACTIVATION`. But an emergency or a new policy written right after the first read is not seen, so the plan can join facts that were never true together. *Cure:* read the policy again at the end, or all four keys in one read, and refuse if it changed. Test: `EtcdChangesBetweenTheReads`.

**7.** Reasons are cut to 400 bytes and the JSON quotes what is below 0x20, but U+009B (one character that begins a terminal command) goes out as it is. It needs a hostile etcd or peer. *Cure:* replace what is not printable in `planText`. Test: `TextOfOthers`.

**8.** For the same facts `D1` says `WAITING(discovery)` and the plan `NO_BLOCK_FOUND`, exit code 0. Part 15 says so openly, but a script reads the exit code. It is also no rare case: here 12 s were enough for about 150,000 frames on a RAM disk, and on a disk with writes beside it for less than half, and a stream may have 4 million. Such a node says it in each plan, and its advice never helps. *Cure:* a block of its own, or at least no exit code 0; and the advice names the number of frames. Test: `ShowsThePlanPassesWhatD1Refuses`.

**9.** `readAll` takes a stream whose first frames were released for known as soon as **any** checkpoint can be used; whether its cut reaches the first frame left is not asked. The last case of `TestPlanReadsStreams` has just this: first frame 7, a checkpoint of slot 3, and all is known. Frames in the gap can have a transaction. *Cure:* keep the cuts of the manifest; a stream is covered only if its cut goes to `first-1` or further. By reasoning; a real gap needs a checkpoint older than the trim.

**10.** `readsOnly` takes its first picture after a dozen plans have run. I had the hook write a file: with bytes that change the test fails, with the same bytes each time it passes. *Cure:* the picture before the first plan.

**Lint**, which the quick set runs too, names two lines of the change: `takeover_plan_blocks.go:224` (ST1005) and `takeover_plan_disk.go:140` (QF1001). Due with the merge.

## The questions

| Question | Answer |
|---|---|
| Does it say "no block" where it does not know? | Yes: 1, 3, 8; later 5, 6, 9. What only A, the broker or the other node knows is always in `not_known` |
| Does it delay writes? | Not by a lock of a journal: it is taken for a moment, and frames are read without it. By the load: an append on a real disk had a median of 0.9 ms beside a reader, and 0.6 ms alone; the worst was 3.6 ms and 3.4 ms. With an install at the same time: 4 |
| A `D3`, an install, the end? | Three real daemons made 27 plans without a pause: 16 writes in 0.6 s, the steps of a controller in 10 ms, three ends in 12 ms; also with `-race`. An install: 4. The end at a disk that hangs: 2 |
| Many callers? | One plan at a time. 40 askers beside one were refused at once and `status` answered. A loop of plans keeps the disk busy without a break; only the daemon's own user can do that |
| Is it read only? | Yes. A disk that notes each call which is no plain read saw none, over real journals and copies. For etcd it has three reads; the client of a daemon refuses each write by its capability, before the certificate does. See 10 |
| Are the reads of etcd consistent? | Grant, activation and reservation: no mix without a block. The policy: 6 |
| Who can ask? | The user of the daemon, and with a policy only who has `Read`. That is asked before anything is read |
| Is text of others bounded? | Yes, by length and in all; the largest answer that I could make fits into 128 KiB, and a larger one is an error, never a part. Quoted: but for 7 |
| Without the key? | As before. Five requests, with and without the loss operations, get the same bytes as from 42c877fd and the same audit events; `status` has no new field. Only the usage text of the program has a new command |

## What ran, and what was not checked

The tests above, each also with `-race`; `go vet` for Linux and FreeBSD on the four packages. The author's tests were not repeated, but for `TestTakeoverPlanRefusals` with the planted writes. No quick set and no suite.

Not checked: a real disk that hangs, below a real daemon (by the code, and in two halves); FreeBSD at run time; ZFS; memory with a large checkpoint. The last matters on a node with 2 GiB: a plan holds a whole baseline, up to 1 GiB by the format, beside that of the producer, and a daemon that is killed for its memory at B ends the takeover that was planned. Measure it before T9.

## Second part: the cures (6dc46cb4 to cf215fe8)

**Verdict: PASS. Nothing is due before the merge.** Findings 1, 2, 3, 6, 7, 8 and 10 are cured. 4, 5 and 9 stay as dated above. One new finding:

**11 (low, before T9).** `planLooks.begin` hands over the value first and counts the look as over after it. Who asks at once again can hear `DISK_HANGS` at a healthy disk: 1.3 % of 200,000 looks back to back. A plan by hand hardly meets it; `Verify` right behind `Perform` of `D1` does. It blocks too much, never too little. *Cure:* close `done` first, then send (`out` has room for one). **Cured.** Test: `AHealthyDiskNeverHangs`.

| Question on 4312b74d | Answer |
|---|---|
| A daemon without the key | Ends as before: `EndSteps` returns at once, and the server has one more channel that nobody waits on |
| With it and a healthy disk: something unclosed? | No, a look ends with the frame that it reads. Only one single read or decoding that takes longer than an ask (20 s), as of a very large checkpoint, ends the process as a crash; that is safe, and one more reason to measure before T9 |
| A store used after its close? | No. `EndSteps` lets no look begin and waits for the one that runs, before anything closes; if it cannot, nothing is closed. What the server leaves behind then has only RAM, the etcd client, which counts its readers and is closed by the last, and the emergency look, which has handles of its own |
| An answer after the close? | No. `Close` still waits for each connection; the asker of a plan hears *the daemon ends* before it returns. One who does not read holds it up for 5 s |
| Counted twice? | No. The next plan cannot begin before the one left behind returns, and `leave` names its own by number |
| Another hook left behind? | No. Only `planInTime` hears `closing`. A status that runs is waited for, with and without the plan's hook (`TheEndStillWaitsForOtherHooks`); snapshot, emergency and fault hooks take the same way by the code |

Ran: all `TestReviewT3` of `internal/normalnode`, `internal/admin` and `internal/daemoncli`, also with `-race`; the three real daemons that end amid plans six times with `-race`, each time in under 50 ms. Not run: a real daemon at a disk that hangs, and the author's tests.

## T9a and T9b

Independent safety review of 0f22d3ab against b6cb34ae, 2026-12-29: the log of the asks, the controller `D1` to `D5`, the new write path of the attempt log, `SuccessorFiles.Room`, the shared check of etcd, and [part 18](../spec/Takeover/18-building-the-controller.md#the-slices-of-t9). Report only, no product code changed. Tests: `review_ad5_t9_test.go` in `internal/recovery/takeover`, `participant` and `transition`; `Shows` in a name as above.

**Verdict: PASS with conditions.** I found no way to a second reservation that anybody acts on, to other bytes under a key, to an ask of a dead attempt, or to a lost first answer. No daemon calls any of it. What is wrong is mostly **what an operator is told**: three texts lead into a takeover that can never end. Findings 12 and 13 are due before the merge; both cures are text.

| | Finding | Severity | Due |
|---|---|---|---|
| 12 | The advice at three refusals ends the takeover for good, or is what the spec forbids | medium | before the merge |
| 13 | Rule 11 names a way on that a controller at B does not have | medium | before the merge |
| 14 | An end does not say which nodes stay stopped, and can say that nobody needs to look | medium | before 9e |
| 15 | Two `Store`s over one control root replace each other's records; before this change the second was refused | medium, no caller | before a daemon opens the attempt log |
| 16 | A `Kept` can be lost without the log counting as failed; the controller then waits for etcd for ever | medium, needs a second user of the log | before 9e |
| 17 | A damaged attempt log blocks the volume, and no text has the way out | medium | before 9e |
| 18 | A timeout of anything is called `ETCD_NO_ANSWER` | low | before 9e |

**12.** (a) `REGISTRY_BEHIND_KEPT` says *raise the registry of both nodes to that revision and restart them*. `participant.WayOut` and [part 15](../spec/Takeover/15-the-status-of-a-takeover.md#what-a-refusal-needs) say of the same refusal: raise nothing, there is no safe way today, do not restart. (b) `CONTROLLER_LIVES` says *or stop its daemon*. If that is B, its RAM is gone, and each later command is `OTHER_LAUNCH_OVER`. (c) `OTHER_REGISTRY_REVISION` says *restart them*, B too. *Cure:* (a) the text of `WayOut`; (b) and (c) never B's daemon, and say what its restart costs. **Cured,** also in three texts of the plan. Tests: `TheAdviceForAKeptRevision`, `TheAdviceKeepsTheLaunchOfB`.

**13.** *The way on is a new command that names the old attempt.* If the controller was at B, its restart is the end of B's launch: at B the command is `OWN_LAUNCH_OVER`, at C `OTHER_LAUNCH_OVER`. The author's test that ends the process at every write sits at C only. At C the new attempt does come to `D5`, but C's old launch is over too and still needs its own exclusion at `C4`; nothing notes that launch. *Cure:* rule 11 says so for both nodes, and the command of 9e prefers C. **Cured** in rule 11; there is still no way on. Tests: `NoWayOnAfterARestartOfB`, `TestAControllerAtBEndsAtEveryWrite`.

**14.** After four answered asks the end can be `NEEDS_OPERATOR(TRANSACTION)`, and no field of `Stand` says that B and C have stopped and serve nothing until a successor is installed. After `NEVER(registry-revision)` it is `SUPERSEDED`, of which `Stand.Hold` says *nobody needs to look*, though no other attempt has the volume. The node that refused is in the log (`AskEnd.Node`) but not in `Stand`. Each node's own status does show its stop. *Cure:* `Stand` lists every node that was sent a `D3` (also without an answer) and the one that refused; *nobody needs to look* only if none was asked or another attempt has the volume. **Cured** (rule 13 of 9b), and for the nodes of earlier attempts too. Tests: `AnEndNamesTheStoppedNodes`, `TestAStandNamesWhoMayHaveStopped`.

**15.** `write` was an exclusive create under the final name. Now it is a look and then a rename, and a rename replaces. The comment says *the log has one writer*, but nothing holds it: `transition.Store` has no lock, `placement.Begin` takes a `Store` of its own, and the lock of `asks-v1` keeps out only another takeover. Two at once: both own the volume, and the synced record of one is gone. With the store of b6cb34ae the same order is refused with *file exists*. *Cure:* the lock of the directory, as `AskStore` has it, or one `Store` for the process and a test for that. **Cured:** the lock of the log's directory from the look to the end of the write. Test: `ASecondStoreReplacesNoRecord`.

**16.** `Asker.save` gives the write one read timeout. `AskStore.append` asks that context first, and returns without marking the log. If the lock was held for so long, as by the `End` of a command at a disk that hangs, the end with its `Kept` is only in RAM, `Reconcile` has nothing to write, and the next `Asker` reserves. The controller does not even come so far: the error is a `DeadlineExceeded`, which `noAnswer` takes for etcd, so the stopped asker is kept and never replaced. Today the controller is the only user, so it cannot happen; 9e gives the log a second one. *Cure:* `Sync` marks the log failed, with its record pending, whenever it returns without having written a reply; a stopped asker is never a wait. **Cured:** the write waits for the disk; a reply to a failed log, an ended attempt or a full log is not lost either (rule 6 of 9a). Tests: `AKeptRevisionOutlivesItsTime`, `AStoppedAskerIsReplaced`, `TestAKeptRevisionBesideAnotherUser`, `TestAKeptRevisionInAFullLog`.

**17.** One bad byte in the last attempt's log at B: `Start` and `Last` give a bare error without a name; a command at C is `CONTROLLER_LIVES` as long as B lives, so no node can take over. Rule 9 has a way out for `asks-v1` only. Moving `transition-v1/<cluster>` away by hand works: the next command, naming the attempt, comes to `D5`. *Cure:* a name for it, and that way out in part 13. **Cured:** `NEEDS_OPERATOR(attempt-log-damaged)` with the one directory to move, and rule 14 of 9b. Tests: `DamageOfTheAttemptLogHasAWayOut` (both kinds of directory, the store stays open), `DamageUnderAnAttempt`.

**18.** `noAnswer` takes every deadline that is over. The `Verify` of `D1` and `D5` asks the own node; if its disk is slow, the wait is called one for etcd. *Cure:* mark the errors of etcd where they are read. **Cured** (rule 15 of 9b); an emergency look that is late no longer ends the attempt either. Tests: `EachTimeoutHasItsName`, `ACallerWhoLeavesInTheEmergencyLook`.

### The questions of T9

| Question | Answer |
|---|---|
| Can a repeat send other bytes, or the first answer get lost? | No. The request is read from the log, and another one under the key is refused. Every byte of a record counts |
| Can the highest `Kept` get lost? | With the process, before the reconciliation: yes, as rule 7 says; it costs a round. With two failures in a row, each at every operation, and a power cut behind them: no. Else only 16 |
| A second `D2` for one attempt? | Only if the first one's answer is lost **and** an old etcd comes before the record is read. Then nobody has seen the first, so nobody can act on it. Once the record was read: never |
| A restarted or a second controller? | An earlier launch gets no intent. A replaced attempt asks nobody, wherever it was left. A second process is kept out by the lock of `asks-v1`. For a second `Controller` in one process see 9d below |
| An old etcd between any two calls? | Put back at every call, also with another attempt reserved or activated in it: never `D5`, and at most the ask that was already on its way. Also after a crash at every write and a power cut: once anybody was asked, the next command is `etcd-restored`. If nobody was, it is taken, which is safe |
| An `I4` between `D1` and `D2`, `D2` and `D3`, `D3` and `D5`? | The first loses the race, as `D2` compares the grant. Behind `D2` the other attempt has no reservation any more, so its `I4` fails; one that is there all the same ends ours before the next ask |
| Gates stopped and the operator not told? | Yes: 14 |
| Two attempts that both stop nodes, and neither can end? | No. Only the one that reserved asks. The loser has asked nobody. The other node cannot replace a winner whose launch lives; if that launch is over at B, nobody can go on: 13 |
| Does damage block for good? | `asks-v1`: the way out is written. The attempt log: 17 |
| Is each wait bounded or named? | A round of asks and each call to etcd are bounded. Nothing bounds `Facts`, `Emergency` and the disk. A wait has a name, but `Run` gives it only when it ends |
| A new `Asker` without the reconciliation? | Not over a log that failed. Over one that does not know it: 16 |
| Does the new write path harm others? | A log written before is read as before. A build before it would call a left `.tmp` damage, but no daemon of any build opens this log. A left file, of any content or mode, is never in the way. Placement: 15. The emergency and promotion do not use this store |
| The check of etcd that the plan shares? | The same lines as before, by reading; the plan drops only the ID of the store |
| `Room`? | Reads names only, refuses after a failed sync. It says nothing of the free space of the disk |

### What the rules for 9c to 9f do not have

**Written into part 13** on 2026-12-29: a decision for each point under 9c to 9f, and T19 for `C1`, `C2` and `C4`.

- **Nobody owns `C1`, `C2` and `C4`.** Part 13 gives their duties to *the first slice that sends `C1`*, and the design's T10 is `C3` alone. The slice table needs one before T10: the promise's bytes with their exclusions, the send of `C1` and `C2`, a `C2` without a last frame, and `C4` over **every** launch, that of a restarted C too. An answer *superseded* or *conflict* gets no reason in the log today; that is due there.
- **9c:** a time bound for `Facts` and for the emergency look; names of blocks only from the known list, and text of the other node cut and printable; a stored answer that cannot be read is a block, not a missing entry of `Answered`; a bound for that list. An emergency look that merely failed ends an attempt for good, also after `D3`: say whether it may.
- **9d:** the client is opened for a command, but `Config` takes one for the life of the controller. A `Controller` for each command would undo *not the current one*. So: one `Controller` for a launch, and the client is changed in it.
- **9e:** how a command ends an attempt that waits (`Start` is `ErrRuns` meanwhile); who calls `Run` again after an error, and when; that a damaged log keeps the daemon running, with the damage in its status; the wait and the stopped nodes while it runs; one attempt log for takeover and placement (15).
- **9f:** the controller at B **and** at C, each killed at each point, with what the operator can do then.

### What ran for T9

The tests above, also with `-race`; `ShowsASecondStoreReplacesARecord` also over the store of b6cb34ae, where it fails as it should; two of T3's turned tests; `go vet` for Linux and FreeBSD. Not repeated: the author's tests. Not checked: a real etcd or a real restore of one, a real disk, FreeBSD at run time, ZFS, three daemons. No quick set and no suite.

### T9, second part: the cures (be2256c4 to e2a431df)

**Verdict: PASS. Nothing is due before the merge.** 12 to 18 are cured. No new finding; one remark for 9c.

| Looked at | Answer |
|---|---|
| The lock of a log (15) | Two `Store`s with roots of their own, begun at once 60 times on a real disk: never two owners, and who was told that it has the volume has it. Another process that holds the lock and hangs: the write is refused at once and nothing is written; after its `kill -9` the same log goes on. Reads take no lock; one that sees a record before its name is synced can only be refused by it, or its next write syncs the name too. FreeBSD: the same `flock` as for the other stores, by reading |
| A stopped asker (16) | `Run` drops it and `renew` always reconciles first. The end of a command fails at every operation, the reply with its `Kept` comes to the failed log, and the reconciliation fails at every operation too: nobody reserves before one succeeded, and then nobody below `Kept`, also after a power cut |
| A failed emergency look (18) | It waits, and no ask and no reservation goes out behind it, at any of the looks. A real emergency afterwards ends the attempt. Only one round of asks, a minute, goes on without a new look, as before; the door of each node looks itself |
| The texts (12, 13, 14, 17), T19 and the rules of 9c to 9f | Read against the code and my findings: right and complete |

**For 9c:** only `ErrEmergencyUnknown` and a deadline are a wait. An error of the disk that 9c does not mark so still ends the attempt as `EMERGENCY`.

Ran: all `ReviewT9` tests of the three packages with `-race`, `go vet` for both systems, the lint. Not run: FreeBSD, ZFS, the author's other tests, any suite.

## T9c and T9d

Independent safety review of the commits of T9c and T9d up to a665fc46 against `origin/main`, with their merge into T19, 2026-12-29. T19 itself is another review. Tests: `review_ad5_t9c_test.go` in `internal/normalnode` and `internal/daemoncli`, `review_ad5_t9d_test.go` in `internal/recovery/takeover`. `Shows` in a name means as above: it passes while the finding is there.

**Verdict: PASS with conditions.** Nothing is due before the merge: no daemon has a controller, nobody sends kind 52, and nothing here can lose a write or give two nodes a right. 19 to 23 are due before 9e.

| | Finding | Severity | Due |
|---|---|---|---|
| 19 | A store of answers that failed is *no block* once an attempt was answered before | medium | before 9e |
| 20 | A question that is told *busy* takes away the stop of the look that runs | low | before 9e |
| 21 | An emergency that came and went is a wait that never ends | medium | before 9e |
| 22 | The certificate files at a disk that hangs hold every command | low | before 9e |
| 23 | Nobody can tell whether the daemon's own user has the controller's rights | low | before 9e |
| 24 | The last selected slot is read in the look, without the time of a look | low | before a daemon sets `Close` |
| 25 | A held node says a closed floor only after its next try to install | low | before 9f |
| 26 | Eight comments name part 13 for text that is in part 18 | trivial | next change |

**Done** (2026-12-29; none of it was cured by 9e or 9c-2 before). The names below in the text of a finding are those of the review; a test that held the faulty behaviour was turned round.

| | What was done | Commit | Test |
|---|---|---|---|
| 19 | cured as proposed: `Store.Takes` says failed, closed and full, and the facts ask it | `5cf880ba` | `TestReviewT9cAFailedStoreBehindAnAnswerIsABlock`, `TestStoreIsBounded` |
| 20 | cured as proposed: only a look that begins sets `stop` | `5cf880ba` | `TestReviewT9cABusyQuestionLeavesTheStopOfTheLook` |
| 21 | cured as proposed: `NEEDS_OPERATOR(emergency-changed)`, with its cost in the text. The plan still calls it `EMERGENCY` | `6620ac8d` | `TestReviewT9cAChangedRegistryIsAClassOfItsOwn`, `TestAnEmergencyLookThatFailedIsNoEmergency` |
| 22 | cured as proposed: a command waits 10 s for the files, and the next one is told that they are still being read | `4145cb9b` | `TestReviewT9dAnOpeningThatHangsHoldsNoCommand` |
| 23 | cured, each key singly: one right too many, or an etcd without access control, is `DAEMON_MAY_WRITE_ETCD`. Asked with each command, not at the start | `4145cb9b` | `TestTheDaemonsUserHasNoRightToWrite`, `TestCheckWritesNothingAsksEtcd` |
| 24 | cured as proposed | `831f1d6a` | `TestReviewT9cdTheSelectedSlotHasTheTimeOfALook` |
| 25 | cured as proposed; a promise of an answered attempt is no block (finding 1 of the review of T19) | `5cf880ba` | `TestReviewT9cAHeldNodeSaysAPromiseBeforeItsNextTry` |
| 26 | the comments name part 18 | `4145cb9b`, `2760a7d1`, `6a7b8f2b`, `d9d71570` | none |

**19.** `Gates.Held` gives only `ErrGatesStopped` if an answer is stored, and drops the failed store. So the reason is `GATES_STOPPED`, `factsOfNode` takes it for *stopped by an attempt*, and its own question for `participant.ErrFailed` gets the same short answer. D3 is answered, the write of D4 ends uncertainly: the facts name no `STOPPED_HERE`, and the next attempt is refused at the door with `ErrFailed`. The text says that a store that failed stays a block. The next command would reserve and supersede for nothing. *Cure:* the store says by a method of its own whether it can take an answer (failed, closed, and full too: 4,096 answers are 1,024 attempts of four steps, so the list still fits then), and the facts ask that. `TestReviewT9cShowsAFailedStoreBehindAnAnswerIsNoBlock`.

**20.** `factsDisk` calls `endsWith(stop)` before it knows whether its look begins. A second question is refused as busy, but its `stop` has replaced that of the first. At the end of the daemon nobody ends the first look. One of the own node has up to 54 s, `EndSteps` waits 20 s, says that the disk hangs, and the process ends without a close. *Cure:* set `stop` in `begin`, under the same lock, only for a look that began. `TestReviewT9cShowsABusyQuestionTakesTheStopOfTheLook`.

**21.** `hostreg.ErrChanged` says itself that only a new start can judge it. `isEmergency` does not know it, so it is `WAITING(emergency-unknown)`: at `D1`, and also after `D3`, with both nodes stopped. No leave is given, so it is safe. But the operator is told to wait for what cannot come, and at B the restart costs the takeover. *Cure:* a third class with a name of its own, `NEEDS_OPERATOR(emergency-changed)`, and its cost in the text. `TestReviewT9cShowsAChangedRegistryIsAWaitThatNeverEnds`.

**22.** `Rights.Begin` calls `open` itself, without the context, and `open` reads five files. At a disk that hangs it does not return when the caller leaves, and each later command is `ErrRuns` without a reason. *Cure:* as `reopeningGrants` does: the opening runs by itself, the command waits a short time and names it. `TestReviewT9dShowsAnOpeningThatHangsHoldsEveryCommand`.

**23.** By reading. The start and each command compare file, key and user name. Two routes stay: the user of the daemon has the role `Controller` in etcd as well, and a person puts the controller's certificate into the daemon's files later (the daemon's client reads them again after a failed call and compares nothing). `coord.Client` refuses each write of a daemon all the same, so only the second lock is gone. *Cure:* `Begin` sends the transaction that is never true with the daemon's certificate too and wants the refusal of etcd itself, not that of `coord.Client`. That also finds the etcd without access control, of which the text says that the check cannot tell.

**24.** The merge put `lines.selected` into the look, and `Config.bounded` limits only `Facts` and `Emergency`. `Selected` is to read a verified copy from the own disk. If that hangs, `Start` and `Run` keep the lock of the controller for good, and `Last` is `ErrRuns`. *Cure:* put it under `oneLook` too. `TestReviewT9cdShowsTheSelectedSlotHasNoTimeOfALook`.

**25.** `held` and its causes are of the last try. A promise since then closes the authority, and for up to one pause (5 s) the facts say no block; the epoch beside it is right. A loss record and damage are seen at once. *Cure:* `factsOfNode` asks `promises.Shut` itself. `TestReviewT9cShowsAHeldNodeHidesAPromiseUntilItsNextTry`.

### The questions of T9c and T9d

| Question | Answer |
|---|---|
| An unreadable, hanging, lying or restarted node becomes *no block* | 19 and 25, else no. What was not read is a wait or a refusal at each branch of the disk. An unknown name blocks and never waits. A later launch of B is refused by the pair, one of C has no open journals and waits. A node of the authority that lies on purpose is believed: nothing in the design protects from that |
| Bound to launch, attempt and look | To the launch that sends it, the session and the random ID. Not to an attempt: it says none, and `D5` compares both looks with `D1`. A look that was left behind hands its answer to nobody |
| Bytes and limits of 52 and 53 | Each byte of the body changed in ten ways, each length cut, a byte put in at each place, all with a right checksum: refused, or one form only and the block still there. The body is limited before it is allocated |
| An older build; asks in flight | It ends the session and the asker waits, naming both causes. A new dial of the same node ends its older session, but the lock of the controller lets no ask be open beside a look. **9e:** nothing else may dial, for example the status |
| Can a question disturb a serving node | It waits for no lock that is held over the disk, takes 4 MiB and one look at a time, and writes nothing. How often it comes has no limit; the text has that as open |
| The checkpoint read by its header | `CheckCurrent` checks length, digest, chunk root, mode and links as `ReadCurrent`, and looks again for the same reasons. `closureCuts` never decoded, so it is as strong as before. The plan loses only what is written: a baseline with right bytes that a faulty writer made. Its setting for nameless objects then comes from the header alone. It is right that T11 has to decode it |
| *Stopped by an attempt* hides another reason | A closed floor, a loss record, damage of the promises, an unreadable answer: no, they come first by `heldReason`, or stand in `Also`. The failed store: yes, 19 |
| The emergency classifier | Active at the start, in the registry, in the gate: an emergency. No policy, a slow look: unknown. 21 is the third case |
| Keys in logs and errors | None: Go's texts for a pair have no bytes of it, and the reasons have paths only |
| The files between check and use | Read twice, so they can differ. Then the user is another one: etcd denies it, or all have the rights anyway. No finding |
| The client taken out, leaks, a second controller | Taken out only between two calls. A caller that leaves beside each of three looks that hang ends nothing, and the next `Run` comes to `D5`. No goroutine stays but the one at the disk. A second `Controller` over the same `Rights` is refused; over a second `Rights` it is not, so **9e** has to call `takeoverRights` once |

Ran: the eight tests, also with `-race`; `go vet` for Linux and FreeBSD on the changed packages; the lint. Not repeated: the author's tests, the measurement of the memory. Not checked: a real etcd with roles, a real disk that hangs, FreeBSD at run time, ZFS, three daemons, two builds against each other. No quick set and no suite.

## T9e

Independent safety review of 2ad6de24, 190a8195, f2818ed9 and dae422de, read at ee7cbfaf, 2026-12-29: the Runner, the two commands, the controller in the daemon, the journal repair. Tests: `review_ad5_t9e_test.go` in `internal/recovery/takeover` and `internal/daemoncli`. `Shows` in a name means as above. The findings have letters here, as others count on at the same time.

**Verdict: PASS with conditions.** Nothing is due before the merge: a released daemon begins no attempt by any route that I found, and nothing here can lose a write or let two authorities act. E1 and E2 are due before 9f, as that slice proves what an operator is told. 19 to 23 were due before 9e and are not in this branch; now they are due before anything lifts `TAKEOVER_NOT_BUILT`.

| | Finding | Severity | Due |
|---|---|---|---|
| E1 | After a damaged directory was moved away, the status forgets who is stopped, and can say that nobody needs to look | medium | before 9f |
| E2 | An error that is over still tells the person to move the log of the attempt that runs | medium | before 9f |
| E3 | `takeover-end` writes the end, then says that there is no such attempt, and the audit has `rejected` | low | before 9f |
| E4 | In a released daemon *the next command opens the log again* is not true for `takeover-start` | low | next change |
| E5 | Without the certificate an audit that hangs holds the command and the end of the daemon | low | next change |
| E6 | One refused or denied command keeps an older build from its start, and no text has the way out | low | before a release with the key |
| E7 | A command that is told *another one runs* or *another volume* has no line in the audit | trivial | next change |

**Done** (2026-12-29). The names below in the text of a finding are those of the review; a test that held the faulty behaviour was turned round.

| | What was done | Test |
|---|---|---|
| E1 | cured by both proposals: whom an attempt asked comes from the attempt log if the log of the asks does not have it, also after a restart; if neither has it, every stand says that it is not known. A line in the log of the daemon for each attempt that is forgotten | `TestReviewT9eAMovedLogKeepsTheStoppedNodes`, `TestWhomAnAttemptMeantAStepFor` |
| E2 | cured as proposed: `At.Fails`. `last_error` stays | `TestReviewT9eAnErrorThatIsOverIsSaidToBe`, `TestReviewT9eTheStatusMovesNoLiveLog` |
| E3 | cured as proposed, also for an attempt that only the attempt log has. The reply names the attempt that has the volume, the audit has *applied* | `TestReviewT9eAnEndThatIsWrittenIsTold`, `TestReviewT9eAReplacedAttemptWithoutAsksIsKnown`, `TestReviewT9eTheNoteOfAnEnd` |
| E4 | cured: a command that is refused opens the logs first, and looks at them again behind a refusal | `TestReviewT9eARefusedStartOpensTheLog`, `TestReviewT9eARefusedStartShowsTheLogAgain` |
| E5 | cured by the same leaving behind. The end of the daemon knows of it too, and closes nothing then | `TestReviewT9eAnAuditThatHangsHoldsNoCommand` |
| E6 | the text and both helps have the way back | `TestReviewT9eTheHelpHasTheWayBack` |
| E7 | cured: one line, *rejected*, written beside the command that is at work | `TestReviewT9eEachCommandIsInTheAudit`, `TestOneThingAsideIsLeftBehind` |

**E1.** `Reopen` forgets the whole attempt, and with it `Stops`. `Controller.End` and `last` then read the list again, so `stopped` is empty, though B was asked for `D3`. That breaks rule 13. If the next attempt is given up before its first `D3`, its end is `ended-by-a-command` with nobody stopped, and `needs` says *nobody needs to look*. Both nodes serve nothing. The status of each node still shows its own stop. `Reopen` also forgets every other directory that is missing, not only the damaged one, and tells nobody. *Cure:* the attempt log still has the `INTENT` of each `D3` with its node: take the stopped nodes from there too. Or a stand says *not known* once a directory was forgotten, and never *nobody needs to look*. And a line in the log for each attempt that is forgotten. `TestReviewT9eShowsAMovedLogHidesTheStoppedNodes`.

**E2.** `At.LastErr` stays until another attempt comes, and `shownController` takes a `Damaged` in it for damage that is there now. One read that came back short is enough (`tree.read` calls it corrupt, also with an `EIO` beside it). `Run` is called again after a second, all is well and the attempt goes on, and `directory` and `needs` say for good: *move this directory, and nothing else, out of control_dir*. No command is at work, so the person may do it. The attempt still comes to `D5`, but writes on in a new directory that has a hole: the log is damaged at the next look, and the next attempt costs another round. *Cure:* the Runner says whether the last call failed (cleared by the next word of the controller), and only then the damage is shown. `last_error` can stay. `TestReviewT9eShowsAnErrorThatIsOverStays`, `TestReviewT9eShowsTheStatusAsksToMoveALiveLog`.

**E3.** The attempt log fails in the middle of a `Start` that replaces an attempt: the new one has the volume, and the old one has no end yet. `takeover-end` for the old one writes `ended-by-a-command` in `endEarlier`, then compares with the owner of the volume and gives `ErrNoAttempt`: *neither log has it*. The audit says `rejected`, which is *nothing was done*. A replaced attempt gets the same wrong words. It is safe, since nobody runs the old one. *Cure:* if the log of the asks has the attempt, give its own stand, and say which attempt has the volume. `TestReviewT9eShowsAnEndThatIsWrittenAndDenied`.

**E4.** `missing` refuses before the Runner is asked, so a refused start opens nothing. The status goes on with `LOG_UNREADABLE` and a directory that is gone; only `takeover-end` helps. The same after a start that is refused by the look, if the logs were open and only the first look at them had failed: `begin` does not call `lookBack` then. *Cure:* open the log before the refusal, or name `takeover-end` in the text; and `lookBack` after a refusal. `TestReviewT9eShowsARefusedStartOpensNoLog`.

**E5.** `TakeoverHook` has to return soon after its time, also if the audit hangs. With a Runner it does. With `runner == nil` the audit is written in the goroutine of the connection, and `Server.Close` waits for that. Other operations with an audit have the same wait, but this one promises more. *Cure:* the same leaving behind, or correct the comment. `TestReviewT9eShowsAnAuditThatHangsHoldsTheCommand`.

**E6.** By reading. `validateAuditLine` refuses unknown fields, and `OpenAudit` refuses the start. This version writes two such lines for each refused start, and one for a peer with only `Read` that is denied. So a try that did nothing ends the way back to the older build, and at B a start that fails costs the takeover. Part 18 says that it is so, not what to do. *Cure:* the text and the help say it: with the daemon stopped, move the audit file away and keep it. `snapshot` and `csi_refused` lines are of the same kind.

### The questions of T9e

| Question | Answer |
|---|---|
| Can a released daemon begin an attempt? | No. `unfinishedTakeover` has one reader and no writer outside of tests; each form of it as a key is refused by the configuration, and as a field by the strict request. A command is refused each time, also repeated and with every option. A restart only reads the last attempt: `launch` is reached from `Start` and from `goesOn`, which needs an attempt of this launch. `takeover-end` asks nobody and needs no etcd. `Config.Close` is nil, so nothing goes behind `D5` |
| Who may use the socket? | The user of the daemon, and with a policy only who has `Control`. That and the node are asked before the hook |
| Two commands at once, and an end beside them | 25 runs, each with six callers that did twelve things at random (start, supersede, end, B mute or not), with the end of the daemon in the middle of every second one, also with `-race` and repeated: one at a time, no ask of an attempt after its end was told, no ask and no open client after `Stop` |
| An end or a supersede while `D2` is on its way | `Run` returns first. Etcd may have the reservation, also later; then the next command has to name it, and a `D2` that comes in between loses the race. No second right |
| Right after a `D3` was sent | The intent was synced before, so the node is in `stopped` of the reply, also without an answer. The words are right: no gate opens. But see E1 |
| A `Run` that never returns | The command says so after 20 s and begins nothing. The turn is free again, the status answers, the attempt stays interrupted. A command that hangs itself keeps the turn, and the status names it. 22 still makes that one likelier |
| The goroutine that calls again | One for an attempt. It ends with its context in a wait, in a pause and in a call, and `Stop` waits for it. None after an end |
| Rights left open | Closed at each end that I made, and at `Stop`. An attempt that a command interrupted and could not end keeps the client, until the next command or the end of the daemon. It is used by nobody meanwhile |
| The end of the daemon | The controller first, then steps and sessions, then the admin server, the logs last. If it hangs, nothing is closed. A start that fails closes the node first, but nobody could have given a command by then |
| Does `Reopen` forget what it must know? | A `Kept` and the reservation, as rules 7 and 9 of 9a say: one more round. The stopped nodes: E1. An attempt that runs is over by it |
| Can the journal repair now repair what it had to refuse? | I found nothing. It refuses less only for three names, and each file under them is read and searched. A frame that an answer in the log of the asks names is found (`TheRepairFindsAFrameInTheAsks`). Damage, a hole, a file in a wrong place, a newer version: no answer. A row that lost its end cannot be told, as at a load. What a person moved away is not searched; the node that answered has the same answer in its own store |
| A damaged log at the start, at B | The daemon starts and serves. E4 for the words |
| Without `all_origin_takeover` | Line by line in `replserve.go`, `w1keys.go`, `takeoverstart.go` and `server.go`: a nil control returns at each call, the hook is nil, so the operations are unknown ones, and there is no directory and no field. New are only the two words of the program and its usage text |
| FreeBSD | `go vet` only. The same lock and the same calls as the other stores |

Ran: the nine tests above, also with `-race`; `TestAWaitingTakeoverIsEnded` with real daemons and a real etcd, once; `go vet` for both systems on the five packages; the lint. Not repeated: the author's other tests. Not checked: a real disk that hangs below a daemon, kills and lost power (9f), an older build over a new audit, FreeBSD at run time, ZFS, how long a start takes with a full log of the asks. No quick set and no suite.

### Second look at the last cures

Independent, 2026-12-29 at 252cf6c9: only 45d24887, 7b0983a1 and de2f1cf0. Tests: `review_ad5_last_test.go` in `takeover`, `daemoncli` and `normalnode`.

**Verdict: PASS. Nothing is due before a merge to `main`:** a released daemon refuses `takeover-start`, so it stops no node, and L1 and L2 cannot arise there. E1 is cured but for L1 and L2; E2 to E7, 1, 2, 3 and 5 of T9c-2 and the name of a busy look are cured, E7 but for L3.

| | Finding | Severity | Due, cure |
|---|---|---|---|
| L1 | Both logs of the only attempt were moved away: `beside` knows that something is missing, but `last` finds no attempt and gives no stand. After a restart the status is `NO_ATTEMPT`, with no word of the stopped nodes (tested) | low | before `TAKEOVER_NOT_BUILT` is lifted: a stand without an attempt that has `Unsure` |
| L2 | `shownController` puts other words in place of `needs` for an attempt that nobody runs, a damaged directory and `LOG_UNREADABLE`. *Not known who was stopped* is lost then, against part 15 (tested) | low | with L1: add it to each of these words |
| L3 | A third command at the same moment as a second one that is refused has no line in the audit. It is told, and the log has it; part 18 says that only the end of the daemon does so (by reading) | trivial | next change: the text |

All three are cured: [what was done](REVIEW-ad5-t18.md#what-was-done-with-the-cures).

- **An attempt without the certificate?** No. That Runner has no `Open`, and `missing` refuses before any call.
- **The end of the daemon:** 60 rounds of six callers beside it, also with `-race`: it does not wait for its patience, and no line of the audit comes behind it. What hangs is an error, and nothing is closed.
- **Stopped nodes** of a moved log are named while the next attempt runs too. A refused command does not hide damage that is still there.
- **Facts:** only words about nodes outside `Admitted` are dropped (tested). A trim needs its stream in the cut of the checkpoint, so a healthy node is covered; a trim between the two reads of an open round is a wait that passes (by reading).
- **The trace** is looked for before and behind the journals, and an error or no time is a wait. Healthy trimmed nodes have none (tested). Only a loss or a doubt writes it (by reading).
- **Without `all_origin_takeover`:** the control is nil at each call, and nobody else calls the look (by reading).

Ran: my tests, also with `-race`; the T9e tests of `daemoncli`; vet and lint. Not checked: real daemons, a real disk that hangs, FreeBSD at run time.

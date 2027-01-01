# Review of ad5: what takeovers leave behind

> **Summary (not normative; the text below decides).** What: the independent review of "A volume can be taken over more than 16 times, and
> old bases go". When: before work on `successor_over.go`, on the files beside the authority file, or on any bound that counts takeovers.
> Sections: Findings, Cured by the author, Can a base go that somebody needs, The epoch rule, Other questions, What ran, Not checked, Second look, The rollback behind many takeovers.

Review of 2027-01-02 of a2d99ef87 and 49f654e34, on aff7ecd94. Report and tests only, no product code changed. The tests are in
`internal/normalnode/review_ad5_over_test.go`. Four were red and hold what should be; the fifth only measures.

**Verdict: PASS with conditions: findings 1 and 2 before the merge.** No base goes that anybody needs, and the epoch rule holds. But the new
bounds are wider than others that count the same takeovers, and one of those is found only behind `C1`.

## Findings

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 1 | **Medium** | **The join records end before the line does, behind `C1`.** Each authority that came to `I3` has a directory of join records for good, and the store takes 1,024 (`maxJoinsAuthority`). The first authority is one of them, so the takeover number 1,024, which `Room` lets through, fails at `I3`: `ErrFull`, each time, and the volume stays closed. Each attempt that ended behind `I3` counts too, so with one for each takeover it is the 512th. `Room`, the plan and `D1` ask nothing of it. `TestReviewOverTheJoinRecordsFitTheLine` | **before the merge** | The plan and `D1` refuse when the store has no place for one authority more. And `maxJoinsAuthority` not below `maxSuccessorsEver` + 1 |
| 2 | **Medium** | **Behind 31 authorities no rollback is possible any more, and nobody says so.** `rollback-plan` ends every authority that the directories have, those of ended attempts too, and takes 31 (`maxPredecessors`, by the limit of one transaction in etcd). With 16 files for a node that was hardly to be reached. Now the 31st takeover goes through, and the last way back to a snapshot set is gone. Part 21 says that the authorities stay *because* a rollback reads them. `TestReviewOverARollbackStaysPossible` (41 authorities, `Room` says yes) | the text and a line in the plan **before the merge**; the cure before a volume has 20 takeovers | Say it in part 21 and in the takeover plan, as a warning and no block. Then let a rollback name only those that could still be activated or that a slot names, or split its transaction |
| 3 | Low | **The fences of an authority have a bound too.** Each takeover adds one for each launch that it excluded, and an authority takes 4,096. The one above fails at `L1`, behind `C1`. That needs four launches for each takeover over the whole line. `TestReviewOverTheFencesFit` | with finding 1 | `Room` refuses if the present authority has less room than the launches that one takeover can exclude |
| 4 | Low | **A failed sync of the removal holds the next takeover,** against "it holds nothing up". `dropBases` syncs by `syncNames`, and that sets `unsynced`: `Room`, `Store`, `Choose` and `KeptActivation` refuse until the daemon is started again, and "tried again after a minute" can only fail. What serves goes on. `TestReviewOverAFailedSyncHoldsNothing` | with the next change here | Call `syncDir` itself. Nobody relies on the removal: a file that comes back goes at the next start |
| 5 | Low | **`Room` reads all authorities at each ask,** under the lock of the files. 2,000 of them with 1,000 fences each took 1.3 s here (`TestReviewOverHowLongRoomTakes`). The plan has 12 s for its whole look, and the lab is some ten times slower | with finding 1 | Keep what was found to be over, by its hash: that never changes under one present authority |
| 6 | Low, text | `ErrSuccessorRoom` says "an operator must look which can go", also when the line is full. Then no file helps | with finding 1 | Another text for the line |

Also, older than this change: the answer store takes 4,096 answers for good, and `D1` asks only whether it is full now. So an attempt can begin with room
for one answer and stop behind its first. More takeovers for a volume make that nearer. `D1` should want room for all answers of one attempt.

## Cured by the author

1, 3 and 6: the line takes 256 and not 1,024, so the join records have room for twice as many authorities, which the build checks; `Room` refuses at the end
of the line and near that of the fences, with a text of its own (`ErrNoMoreTakeovers`). 2: part 21, the notes of `or3` and the plan
(`WHETHER_A_ROLLBACK_IS_POSSIBLE`) said it; since the evening of 2027-01-01 a rollback ends up to 1,599 authorities, and that line of the plan is gone. 4: a failed sync of the removal sets nothing. 5: at most 512 authorities are read,
0.35 s with 1,000 fences each. The older one: the plan and `D1` want room for all answers of one attempt.

## Can a base go that somebody needs

By reading, for each reader of `BasePath`: no.

- **Between `I3` and `I4`, and up to `I5`:** the base of the attempt is in a higher epoch than the kept activation, so it stays. If the activation is kept and the
  successor is not installed yet, `now.hash != installed`, and nothing goes at all. A start there begins at the same place.
- **A node that missed the activation** keeps an older one, so all above that stays.
- **A returning node, a new disk, `disk-fill`:** they want the base of the present authority and the *authority file* of the one before (`FilesForANewDisk`, `CanGoOnWith`).
  Both stay. A disk two takeovers behind is refused with or without old bases.
- **`takeover-base` and a person who copies meanwhile:** one more takeover leaves the file there, as it is then the one before.
- **A rollback:** it begins from a view made of the set, not from a base. `rollback-state` reads each base, and takes from it the last slot of the authority
  *before* its own. That slot is also in the journals of that authority. They go only on a volume with transactions, whose bases `rollback-state` cannot read
  anyway. So `slots_lost_at_most` stays true.
- **Snapshot packs and recovery bundles** take the authority file and no base.
- **Transactions:** the evidence is in the stores of the node. The file is made for the third node, for the present authority alone, by `takeover-base`.
- **A restored authority** has no file of a successor, so its base is never over, and stays for good. That is safe, and is one base that never goes.
- **`--owner-stays` and a cold start** are takeovers like others: a higher epoch, the same generation.

## The epoch rule

It holds at each place that writes an activation.

- **`closure.go`:** a reservation takes 1 + the highest epoch of policy, grant and the last reservation, and `Activate` compares the revision of that reservation. So an
  attempt below a later reservation never lands, and no epoch is given twice. `resolved.Successor` and `follows` want a higher epoch as well.
- **`rollback.go`:** above every epoch that etcd and the statements know, and in a new generation, which `isOver` never compares.
- **`first.go`:** only where no other authority is active, and never beside stored successors. That they stay is needed here too.
- **An etcd that was set back** can give an epoch twice. The kept activation refuses it, so the older authority is not taken up again.

## Other questions

- **A crash** between the removal and its sync leaves the base or not, and both are right. The next start tries again.
- **The loop:** the removal runs in the one that dials. It is once for an authority, and some files. On UFS a large one can take seconds, and no peer is
  dialled meanwhile.
- **A mixed cluster:** each node asks its own bound, so an older one refuses at 16 files as before. A line above 64 is unreadable for it, as part 21 says.
- **FreeBSD:** nothing differs that I can see. Names, modes and the sync of a directory are used as before.

## What ran

`go test -count=1 -p 1 -run '^TestReviewOver' ./internal/normalnode`: four red as above, one green. `go vet`, also for FreeBSD, and the linter: clean.

## Not checked

No real daemons, VMs or race run. The author's tests were not repeated. That a volume really reaches 1,000 takeovers was not tried: the tests fill the stores.
The time on a slow disk is an estimate. How many answers one attempt stores was not counted.

## Second look

2027-01-02, the cures in 5d8e06174 and the merge 8cf081ea5. **PASS with one condition: finding 7 before this goes to `main`.** Findings 1, 3, 4, 5 and 6 are cured,
and 2 is said where it matters.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 7 | **Medium** | **The room for 32 answers ends an attempt at `D5` that `D1` let through.** `D5` and each later look ask `Takes` again, behind the answers of `D3` and `D4` of the same attempt. At 4,064 stored answers `D1` says yes, at 4,066 `D5` says `STOPPED_HERE`: the attempt ends with both nodes stopped, and the next command is refused at `D1`. So the volume stays closed, with room for 30 answers. An attempt stores four, so a store of whole attempts alone comes to exactly 4,064. An attempt that ended and is given again meets it too. Before the cure it would have gone through. `TestReviewOverTakesAtD5WhatD1Took` in `internal/recovery/participant`: red | **before `main`** | Want the room for a whole attempt only while this node has answered none against this authority (`TakeoverFacts.Answered` is empty). Behind that only a full store is a block, as before |
| 8 | Low, text | An attempt stores 4 answers and not "some 17": only `D3`, `D4`, `C1` and `C2` go into that store (`participant.isStep`). So it ends after about 1,000 attempts, and the line of 256 comes first | with finding 7 | Part 21, and `answersOfOne` can be 4 |

- **The other new refusals do not hit `D5`.** The line and the fences are those of the present authority, which changes only behind `I4`. The number of files grows only at `I3`, where a
  repeat finds its own file before it asks for room, and behind that the controller leaves `NO_ROOM_FOR_SUCCESSOR` out.
- **A healthy node that starts** asks none of them: `Room` and `Takes` are only for the plan and the facts. No build on `main` ever wrote a line above 64, so 256 makes nothing unreadable.
- **The join records:** the build checks 512 and the first one against 1,024. Right.
- **The merge:** `takeover_start.go` and parts 19 and 21 have both sides whole. The new `disk-fill` of a partner goes through `FilesForANewDisk` as before, and wants no older base.

Ran: the new test (red), and `TestReviewOver*` of `internal/normalnode` (green). Nothing of the author's again, no race run, no VMs.

**Cured by the author:** 7, `Store.TakesAttempt`: room for the 4 answers of an attempt is asked only while this node answered none against the authority
and stopped for none; from then on only a full store blocks. 8: part 21 is corrected.

## The rollback behind many takeovers

Review of 1f5c57505 on 093f80e8c, the cure of finding 2. **PASS with one condition: finding 9 before this goes to `main`.** 767 authorities go through each
step that I followed, and a takeover still takes no more than 32. Tests: `TestReviewMany*` in `internal/coord`, `internal/recovery/rollback` and its
`olddir`, in files `review_or3_many_test.go`. Three are red and hold what should be, two are green.

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 9 | **Medium** (far from the lab's sizes) | **`L2` goes through and `L7` never does, beside a policy of more than about 1,009,000 bytes.** The etcd client sends at most 1 MiB + 64 KiB (`MaxCallSendMsgSize` in `etcd.go`). `L7` now sends the policy and two values of 51 KB, `L2` only one. With 2,781 volumes in the policy and 767 predecessors `L7` had 1,140,382 bytes of 1,114,112. It says `ErrUnavailable`, "call it again", each time. The old disks are shut by then. The hold refuses a smaller policy, and a rollback that supersedes this one meets the same. Before this change the values were 8 KiB at most, and everything fitted. `TestReviewManyCommitFitsWhereTheBeginningDid`, a real etcd: red | **before `main`** | Let the client send 1 MiB + 256 KiB, which is still below the 1.5 MiB of etcd |
| 10 | Low | **Three disks can have more than 767, and now nobody says so before.** The build compares one disk (513). A plan takes the union of all. An attempt that ended between its two stores leaves its authority on one disk only. With 256 in common and 256 of its own on each disk there are 1,025, and the plan refuses, with no way out. That needs hundreds of attempts that ended at just that point; where both nodes of the pair stored, it is nearly impossible. So the old warning is no loss as it was. But "**a rollback ends them all**" in part 21 promises more than the code. `TestReviewManyThreeDisksWithinTheirBounds`: red | the text with this change; the rest when such a volume is in sight | Say in part 21 and at `MaxRolledBack` that 767 is for all disks together and one disk can have 513. Warn in the plan of a takeover only from some 400 on |
| 11 | Low | **An order can be too large before there are 767.** It has every predecessor whole, in base64 twice, and takes 64 MiB. A restored authority begins with up to 768 fences, and each takeover of it keeps them. Behind 512 more with 6 fences each (3,840, and 4,032 are allowed) an order has 67,571,470 bytes. With 4 each the plan went through. It is refused in the plan, so nothing is shut, but that volume has no way back. `TestReviewManySecondRollbackFitsAnOrder`: red | with 10 | Raise `maxPaper` to the 256 MiB that a node takes for the same record (`maxStartBytes`) |
| 12 | Low | **`rollback-retire` opens the whole promise store three times for each predecessor.** With 767 of them and 512 promises the first call took 38 s and a repeat 12 s, on a RAM disk. Each opening also syncs its directories, so a slow disk takes longer. It has no time limit, and a stop in between is safe | no hurry | Open the store once for each recovery generation |
| 13 | Low, text | `docs/spec/Coordination.md` still says "a reservation or activation value at most 8 KiB" and, of the values of a rollback, "at most 8 KiB". The activation and `committed` can have 64 KiB | with 9 | Correct both, and the sum |

## What I followed for it

- **Sizes in etcd.** 767 hashes are 51 KB in the attempt, the activation and `committed`, each below its 64 KiB, also with 32 superseded names. The record of the loss
  in etcd names no predecessor. They add no compare and no write, so the 128 operations stay as they were. A reply takes 2 MiB, which is enough for `L7`'s read.
- **The record of the loss** (kind 19) takes 4,096 predecessors, and a frame 8 MiB. The plan makes it once before `L2`. The retirement keeps only its hash.
- **The start** reads and checks the record once for each launch, and holds only the hashes afterwards.
- **The next takeover** has one predecessor, the restored authority. The line in the kept activation begins anew with it, and so does the count of files on the new disks.
- **A second rollback** names what the new directories have, and begins with the fences of those alone. They do not add up from one rollback to the next.
- **An ordinary takeover:** `Reserve`, and the reader of its stored attempt, still refuse 33 (`TestReviewManyATakeoverHasNoMoreThanBefore`, green). The reader of an activation
  cannot tell who wrote it and takes up to 768 from both. Only `Activate` writes one of a takeover, from an attempt of at most 32.
- **The first authority** is registered with 32 as before. A restored one never goes that way.
- **An older build** refuses such an activation as invalid: it starts nothing and gives no right. An older daemon among the three new ones is seen only behind `L7`,
  where it waits until it is upgraded. The design says that no node may go back; it should also say that all three need the new build before `L2`.
- **The two bounds that the build compares** are right for one disk, see finding 10.

Ran: the tests above, one at a time. **Not checked:** real daemons and VMs, a race run, FreeBSD at run time, the time of a start with a record of tens of MiB,
and the author's tests, which I did not repeat.

**Cured by the author:** all five. 9: the client sends up to 1 MiB + 256 KiB. 10: a rollback ends up to 1,599 authorities, more than the 1,537 that three disks can
have with only the first one in common, and the build compares that; so no warning is needed. 11: a paper takes 256 MiB. 12: each look opens the store of a
generation once. 13: corrected, and the design says that the three new daemons need the new build before `L2`.

**Second look** at b053c2c3c. **PASS.** All five are cured, and the three red tests are green. One new finding, which can wait:

| # | Severity | Finding | Due | Cure |
| --- | --- | --- | --- | --- |
| 14 | Low | **A rollback that begins again behind 20 others can be refused.** The plan and `L2` read the attempts of all superseded ones in one reply, and 32 are allowed. With 1,599 predecessors in each, 20 came to 2,181,004 bytes of 2,097,152 (`MaxCallRecvMsgSize`). It says `ErrUnavailable`, and the volume is held by the last of them. `TestReviewManyBeginsAgainBehindLargeOnes`, a real etcd: red | with the next change here | Let the client receive 8 MiB. With that the test is green |

- **`L7` fits:** 1,600 hashes are 107 KB. With a policy of 1 MiB that leaves some 45 KB of the new limit, and etcd's own is higher.
- **One store for several calls** does what fresh ones did. The same generation again finds its retirement and writes nothing. Each generation has its own store, and no store needs to
  see what another wrote. A failed write poisons the store, but the loop ends at it, and the next call opens anew. The look behind the loop opens anew too, so it still reads the
  disk. `TestReviewManyRetiresTwoGenerations` ends it behind each write, with two generations in turn: green.
- **767 predecessors** with 64 promises are retired in 0.14 s. The bounds and the texts agree with each other.

Ran: `TestReviewMany*` in the three packages and three older tests of `olddir`. Not checked: as above.

**Cured by the author:** 14, a reply takes 8 MiB.

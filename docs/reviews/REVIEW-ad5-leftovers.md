# Review of ad5: what takeovers leave behind

> **Summary (not normative; the text below decides).** What: the independent review of "A volume can be taken over more than 16 times, and
> old bases go". When: before work on `successor_over.go`, on the files beside the authority file, or on any bound that counts takeovers.
> Sections: Findings, Cured by the author, Can a base go that somebody needs, The epoch rule, Other questions, What ran, Not checked, Second look.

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
(`WHETHER_A_ROLLBACK_IS_POSSIBLE`) said it; since the evening of 2027-01-01 a rollback ends up to 767 authorities, and that line of the plan is gone. 4: a failed sync of the removal sets nothing. 5: at most 512 authorities are read,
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

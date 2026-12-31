# Independent review: `broker-run` (task mb5)

> **What:** the independent review of the command that answers the asks of a takeover on the host of the guests, with its findings, their cures and the verdict.
> **When:** before curing a finding, or before `broker-run` is used on a real host. **Sections:** Findings; R1 to R7; The seven questions; Cures; Not checked; Second look. This summary is not normative; the text below decides.

2026-12-31, of `e45acb9e5` and `496c8fd2a`, against [part 11](../spec/Takeover/11-broker-process.md), [Looks and ends](../spec/Fence-store.md#looks-and-ends) and [runbook 06](../lab/Runbooks/06-takeover.md). My tests are `review_mb5_brokerrun_test.go` in `internal/fencebroker/brokerrun` and `internal/fencebroker/sshexec`.

**Verdict: PASS with conditions.** I found no way to stop a guest without an approval file for exactly that launch, attempt and run, and none to stop twice under one. But a run can hold the lock for good (R1), the approved plan is not compared with its digest (R2), and one round can stop a second guest beside an open operation (R3). These three, and the text of R7, are due before the merge.

## Findings

| # | Finding | Severity | Due |
| --- | --- | --- | --- |
| R1 | An accepted request that the broker cannot go on with keeps the run, and the lock, for ever | **high** | before the merge |
| R2 | Nothing compares a plan with its `plan_sha256`, so an approval holds for more roles than the person read | medium | before the merge |
| R3 | Two requests in one round: the second guest is stopped while the operation of the first is open | medium | before the merge |
| R4 | Without `-approvals`, a question behind a recorded exit waits for ever | low | before a real use |
| R5 | `-end-unproven` takes an operation without a recorded exit, and gives up the exit that this very run brings | low | before a real use |
| R6 | An ask that was half there once is an error to the end; one that was cut on its way stays cut | low | before a real use |
| R7 | The runbook has `broker-run` tried at a time when there is no plan for it | text | before the merge |

**Seven tests were red,** green since the cures: two for R1, one each for R2 to R6. They have to be green, or be turned round, when these are cured.

## R1: the lock for good

`TestReviewAPlanMadeAnewDoesNotHoldTheLockForGood` and `TestReviewAStoreThatTakesNoWriteDoesNotHoldTheLockForGood`, **red**: five hours on the clock of the test, and no end.

`round` leaves out `EndExpiredOf` for an operation whose request is asked, as "the same request goes on with it below". That is only so if `Submit` comes to `resume`. It does not if

- the plans file has the run, but with another digest, attempt or guest: `needsStop` asks only whether there is a plan of that run, and `bind` refuses each time. So it is after a kill, when the operator made inventory and plan of the same run anew;
- the store takes no write, as a full pool.

`client.Submit` then says `ErrLater` without `never`, and the next round is the same. The 120 s mean nothing, the operation never ends, and no guest of the host starts. Ctrl-C ends the run, and the next one does it again. `broker-end` does end such an operation, or leaves the guest alone after an error.

**Cure:** an error of `Submit` for an accepted request that is not `ErrOpen` goes to `watch.Fail`, as beside it for `EndExpiredOf`. And `needsStop` compares the whole plan (`OpenOperation.Planned`, or the same for a new request); an operation that is asked but not planned goes to `EndExpiredOf`, which needs no plan for one without an exit.

The test of the author that should see the second case does not: `TestAKillAtEachWrite` sets `onSleep` to a `Fatal` ("it waits over a broken store"), and `interrupted` overwrites it.

## R2: the plan is not the approved one

`TestReviewAPlanWithMoreRolesUnderTheApprovedDigest`, **red**. A mount is added to `plans.json` below the same `plan_sha256`. The guest is stopped under the approval of the plan without it.

Part 11 says that the digest is "of just that", so that "an approval is for these guests with these roles, and an inventory that finds more later is refused". Only `EncodePlan` ever computes it. The operator who meets *collateral not enumerated* in the middle of a takeover has the file under the hand, and adding the role to it is just what lets the stop through. The file is root's, so this is a slip and no attack from outside.

**Cure:** `broker-run` computes the digest of each plan of form 1 that a request names anew, and refuses another one. Not in `DecodePlans`: `broker-end` has to take plans from elsewhere.

## R3: a second stop beside an open operation

`TestReviewNoSecondStopBesideAnOpenOperation`, **red**. Two requests lie there, for two guests, each with its approval. Both are found ready in one look, as nothing is open. The first guest is stopped, its approval is taken away before the proof, and its operation stays open. The same round then stops the second guest.

Part 11 refuses "a new request while an operation of any guest is open". One node has one request at a time, so the second is one that an older attempt left in `CALLS/ask`. The runbook tells the person to take those away; the code does not depend on it for its own rule. Both stops were approved.

**Cure:** end the round after a request that was not answered, or ask `behind` again right before each `Submit`.

## R4: a wait for nothing

`TestReviewAQuestionBehindAnExitWithoutApprovalsEnds`, **red**. An exit has no proof and the run has no `-approvals`. `look` puts it in what stays, rightly. But `behind` finds it among `Waits` and takes the question about that guest for one that waits. The run never ends, without the lock. Part 11, point 4: without `-approvals` "the ask stays without an answer and the run names it at its end".

**Cure:** `behind` counts `Waits` only if there are approvals.

## R5: a word about an exit that is not there

`TestReviewGivingUpNeedsARecordedExit`, **red**. The option names an operation that was accepted and is not stopped yet. The run takes it, goes on with the request, stops the guest, and the approval goes away. As `givenUp` is true, the exit is no wait: it ends `UNKNOWN` 120 s later. The option is the word that the exit *is* recorded and its documents never come. Here nobody could know that.

**Cure:** at the first look, refuse it unless the operation has `Exit` and no `Proof`.

## R6: an ask that is half there

`TestReviewAHalfAskThatBecomesWhole`, **red**. A run that waits looks every 10 s, and the carrier may write meanwhile. What could not be read once stays in `left`, also after it was whole and was answered. The run ends with an error about a thing that is settled. The safe side, but the operator looks for a fault that is not there. **Cure:** set that entry anew at each look.

The pipe of part 11 makes worse of it. `tar -x` writes under the last name at once. I cut the stream with GNU tar: the ask is there with a part of its bytes, and the next `tar -k` leaves it so (exit code 2, *File exists*). It never becomes whole, and the node waits. The same GNU tar also ends with 2 each time that an old ask is still there or nothing is asked. FreeBSD's own `tar` I could not try. **Cure:** unpack into a new folder beside `ask` and rename, or say in the text that a file that *cannot be read* is removed and carried again.

## R7: the trial of step 12

Section 2, step 12, has one run of `broker-run` with nothing asked, before there is any attempt. `-plans` is required, and a file without a plan is refused, also if nothing is asked (`TestReviewTheFirstTrialNeedsAPlan`, green: it shows that). **Cure:** say in step 12 that the plan comes from the trial inventory of step 10, by `hfs-fence plan` with a run and an attempt that nobody uses, and is thrown away after it.

## The seven questions

1. **Approvals.** The file is read anew at each look, and its bytes, attempt, number, run, plan digest and launch are compared; the requests in the store tell which number is used. Killed at each of the first 14 writes, then with a file for another guest under the same number: neither the old request nor the new one got a stop that it should not (`TestReviewASwappedApprovalOverKills`, green). Form 2 ends before the broker. Beside R2 and R3, nothing.
2. **Proofs.** `fresh` and `Ready` keep an exit whose approval or inventory is *not there*. Two edges stay, both inside the text. An inventory that answers and finds a role that the plan has not is no wait for `documents`, though its comment says "as the broker would ask them": the proof is given up after 120 s, without `-end-unproven` (`TestReviewAnInventoryWithMoreGivesTheProofUp`, green, shows it). Step 3 allows that, "the 120 s are for that"; the text as built should say it. And an exit seen in the last moments of the 120 s of its operation, refused after them, ends at once, also in this very run: read, not tried.
3. **Errors.** A request that is in the store is never answered with an error. *No stop is recorded* comes only from `RecordedStop`; there a lost proof is `ErrIncident` and an error of the inventory loses its kind, so no other `ErrNotFound` gets through, as I read it. A refusal makes the node ask for the recorded stop and send the request again: right for the passing errors of `before` too.
4. **Loops.** R1 and R4. I found no round without a sleep: each new session behind another one begins with something new.
5. **`broker-end`, `broker-show`.** The same decisions. Only the reason differs in one case: an exit without proof **and** without plan is now named by its plan.
6. **Command line.** Nothing is read before `-apply`, and no guest's name is taken in an argument. The enrolment has to make the exact allowlist, and the helper is the pinned one. The ask files themselves are not looked at for their owner, only their folders; that is enough.
7. **Text.** R7, and the sentences named in R2, R4 and R6.

## Cures (the author)

- **R1:** a request that the broker cannot go on with for another reason than a refused look has its guest left alone, as beside it, and the run ends. The whole plan is compared before; an operation without its plan is ended after its 120 s. `TestAKillAtEachWrite` has no `Fatal` that is overwritten any more: the run has to end by itself.
- **R2:** `broker-run` refuses a plan that does not fit its digest, before it asks anything. **R3:** a request without an answer ends the round. **R4, R5, R6:** as proposed; the asks go through a folder between. **R7** and the sentence on an inventory that finds more: in the text.

## Not checked

No VM, no real helper on FreeBSD, no real `etcd`. I did not repeat the tests of the author, and read the changes under `fencehost` and `daemoncli` only as far as they show how the command is used. No race run.

## Second look

2026-12-31, of the cures alone (`c5ffd2b02`), by the same reviewer. **Verdict: PASS. Nothing is due before the merge;** one new finding, S1, is due before a real use.

- **R1 holds.** `ErrOpen` can come together with a store that takes no write, and that is no loop: after the 120 s the look is not asked any more, and the failed write alone comes back, without `ErrOpen`. An accepted request without its plan is left, and `EndExpiredOf` ends its operation. As read, one loop stays that nothing can reach today: an accepted request of form 2 without its plan has no `Fail`, as only form 1 is decoded there. No command accepts form 2.
- **R2 holds.** The digest is taken in the order of the file, so what `hfs-fence plan` wrote fits. All plans of the file are asked, also those of earlier runs. The check is in the command, not in `brokerrun.Run`: another caller has to do it.
- **R3 holds.** Requests are the last asks of a round by their names, so ending it there keeps no question waiting, and the next look finds what is open.
- **R4, R5 hold.** So does **R6:** `left` is made anew at each look, and what is in `tried` stays, so nothing swings between the two. The commands of the carrier, tried with GNU tar: cut in the middle, cut between two files, twice, and with nothing asked, `ask` never had a part of a file and no old one was replaced. **R7** is in the text.

**S1, low, before a real use: an old ask can hold a new one up.** `TestReviewAnOldAskDoesNotHoldTheNewOneUp`, **red** in its second half; cured by the author as proposed, green since. An operation ended, and the run was killed before the answer had its name. Then comes another run with its plan, for the same guest. The old ask is still there, and the broker refuses it, as its run is not in the plans. `watch.Fail` then leaves the guest alone, though nothing of the old request is under way. If the new request was accepted and killed before, and the old name comes first, no run ends or proves it as long as the old ask lies there: here a recorded exit without its proof. Nothing is lost, and the message names the old ask; to take it away helps. Without the kill the new request is answered (green). **Cure:** `Fail` only if the operation of this very request is still open (`StepOf` is neither completed nor `UNKNOWN`); `never` stays for both.

Not checked: as above, and FreeBSD's own `tar` and `mv`.

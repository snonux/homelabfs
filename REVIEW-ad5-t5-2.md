# PASS with conditions: a node's side of `D3`, `D4`, `C1` and `C2`, `ad5-t5` bfafee9d

> **What:** second review of T5: the cures of `REVIEW-ad5-t5.md`, and the four steps (`internal/recovery/participant/node.go`), tested with `main` (fdca8ec0, `ad5-promise-sync` in it) merged in.
> **When:** before the merge, and before T6 sends a request or a daemon makes a `Node`.
> **Sections:** Verdict; Conditions; The questions; Findings; The cures; What held; Not checked; What ran; The cures of this review, `ad5-t5-cures` c0eff55d; Before T6, `ad5-t6-before` 6626ca5e, with the cut of T6 (each with its own verdict and conditions).

## Verdict

**PASS with conditions.** Nothing calls the library, so the merge is safe. I found no order and no power cut in which a node gives an answer that is not true of the launch that made it.
Two gaps show after a restart: rights can be open in a node that gave `CLOSED(P)` (finding 1), and the reason in the spec for the damaged `D3` answer is not the whole reason (finding 2).
A controller can wait for ever on a healthy node (findings 3 and 4).

## Conditions

| | Condition | Due |
|---|---|---|
| C1 | Finding 1: `NewNode` asks the promise store and stops the rights of every predecessor that its floor closes or cannot judge | before a daemon makes a `Node` |
| C2 | Finding 2: the spec says that a right of a **later** launch must be closed too, or that such a launch gets none, before `C4` is complete. The text on the damaged answer names this rule | the text with T6; the check with the controller's `C4` (T9) |
| C3 | Finding 3: "never under this promise" and "not yet" are different answers, at `C1` and at `C2`. Part 7 says one thing about a refusal above the floor, not two | before the first answer is sent (T6) |
| C4 | Finding 4: the size is checked before the first effect, or an answer can hold what a request can | the same |
| C5 | A `C2` without a last frame: decide what completes it. It is an ordinary case (see the questions) | before the controller reads a `C2` (T9) |
| C6 | Left of the old C5: the rule for a newer build that writes to another directory | as before: before a second version or another step is written |

## The questions

**A step that answers although a right still acts?** Not in the launch that answers. After a restart, yes, in the sense of finding 1.

**The damaged `D3` answer: is it safe not to close again?** The result is safe today, the reason is too short. See finding 2.
Closing every authority of the node instead would be worse: one bad sector in an old, finished attempt would then stop the node for good.

**`CLOSED(P)` and older copies.**

- *Only the answers are older:* P is still there and closes the authority, but the rights are open (finding 1).
- *Only the promises are older:* the stored answer is not given. Right.
- *Both are older:* etcd's grant closes the authority at the start. Without etcd the floor is incomplete, which refuses as well (`TestReviewT52BothStoresOlder`).
- *Both copied without a sync:* `CLOSED(P)` can be given on a promise that the next power cut tears. The torn file is quarantined, so the old authority stays refused in all 32 tries.
  This holds because `OpenStore` syncs the control root. A person must then act. C4 of `REVIEW-ad5-promise-sync.md` cures the rest.

**A promise that is refused above the floor.** Yes, the controller can wait for ever, and it can take a healthy node for a silent one (finding 3). It cannot take a right for closed.

**The lock when the holder is killed.** Free at once, also while a child process of the holder lives on. The next process opens the store and has the answer (`TestReviewT52TheHolderIsKilled`, real directory, Linux).

**`C2` without a last frame does not complete.** Safe for now. But a node that only ever took copies has no frame of its own. So the first takeover of a volume that C never wrote to waits for ever, although every node answered.

## Findings

All in `internal/recovery/participant/review_t5_2_test.go` on `ad5-review-t5-2-tests` (e1b08709). A test named `Shows` passes while its finding is open.

**1. Medium: rights are open under a promise that is on the disk.** `TestReviewT52ShowsRightsOpenUnderAKeptPromise`.

1. C answers `C2`: P is synced, the rights are closed, the controller has `CLOSED(P)`.
2. C starts again. Its answer cannot be read (or an older copy of `participant-v1` was put back).
3. `NewNode` stops only the rights that a **readable** answer names. The promise store says that the authority is closed, and `fence.Participant.Admit` admits work under it.

The same happens without any damage if the power goes after P was synced and before the answer was stored; then no answer was given.
The daemon's `Authorizer` asks the floor at each frame and refuses, so today a second guard is there. But the package says that a gate that was closed stays closed, and whoever trusts `Admit` alone is wrong.
*Cure:* `NewNode` has the authority and the promise store at hand. One call of `Closed` for each closure is enough.

**2. Medium, for the controller: a complete close set beside an open gate.** `TestReviewT52ShowsACompleteCloseWithAnOpenGate`, with the real `Closer`.

1. C's first launch answers `D3`. The controller has it in its log.
2. C's daemon starts again. The `D3` file is damaged, so the gates of the later launch are open. No promise is on C's disk.
3. The attempt gets no answer from C any more. The controller closes the first launch by exclusion, as [one close per old launch](docs/spec/Takeover/08-rc01-close-and-notes.md) wants. An exclusion covers that launch only.
4. Every domain of the inventory from `D1` is closed. The later launch still has its choice right under the old authority.

With the file readable, step 2 stops the gates. The spec says that the damage is safe because the node gives no `CLOSED(P)` for the attempt. That is true, but step 3 does not need one.
What makes it safe is another rule: a restarted node serves nothing until a transition (design, row 2 of the crash table), and a larger inventory restarts discovery (P6). Neither is in this code, and `rightsOf` gives the later launch its choice right.
The same hole is there when C ends before it answers `D3` at all.

**3. Medium for liveness: a refusal for good looks like a wait.** `TestReviewT52ShowsARefusalForGoodLooksLikeAWait`.

- A promise with a registry revision that is too low is refused each time and by every launch. It gives `ErrNoAnswer`, "no answer yet". So does etcd being away, which ends by itself.
- At `C2` the wait for etcd is not even `ErrNoAnswer`, but a plain error.
- RC01 calls an error silence, so the controller marks the node `UNKNOWN` and then wants an exclusion: a stop of a healthy guest. That is not unsafe, but it is the wrong thing to tell a person.
- Part 7 disagrees with itself. The table of P2 says "a lower registry revision: refuse with `SUPERSEDED(Ef, Tf)`; the attempt must rediscover". The new text says that this is an error.

*Also* (`TestReviewT52ShowsTheVolumeOrderDecidesTheAnswer`): with two volumes under one predecessor, one floor above the promise and the other with a higher revision, the promise **is** superseded. The node says so or gives an error, depending on which volume comes first, because the promise store names the first refusal.

*Cure:* a third outcome, "refused, start a new attempt", with floor and reason. It need not be stored, as it closes nothing. The author is right not to call it superseded by that floor.

**4. Medium for liveness: an effect that can never be answered.** `TestReviewT52ShowsAnEffectWithoutAnyAnswer`. Two promises with 4,096 exclusions each are allowed. `C1` syncs both and stops all rights. Then the answer is over 1 MiB, and each repeat fails with `corrupt record`.
The node is closed and can never say so. The design lists this as open, but without a date. `D4` has the same limit at about 5,800 frames.

## The cures

I took each cure out again, one at a time, in a build overlay, and ran the tests. **Each of the turned-round tests is still the attack that I meant, and fails without its cure:**

| Condition | Taken out | Of the turned-round tests, fails |
|---|---|---|
| C1 | the lock | `SecondWriterIsRefused` |
| C2 | sync of the root; sync of the files | `ACopyPutBackIsDurableBeforeItIsGiven`, both times |
| C3 | the copy in `get`; the second `put` | `ACallerCannotChangeAStoredAnswer`; `ASecondPutDoesNotEndTheStore` |
| C4 | the check of a refusal; the order of frames | `RefusalsAreChecked`, both times |
| C5, C7 | the error for a newer format; blocking one attempt only | `ANewerBuildLeftSomething`, both times |
| C6 | the giver of a `D3` or `D4`; the check of the promise | none of mine; the author's `HandedOnAnswerNamesItsGiver` and `AnswerWithoutItsPromise` |

`SecondWriterIsRefused` no longer has my two interleavings. That is right: with the lock they cannot happen.
I also took out both stops of the rights, the drain in `D4` and the check above the floor. Each made a test fail.

## What held

- Random histories: 60 with eight launches each, three attempts, steps in any order, 158 power cuts, all four ways to lose data (a longer run: 150 and 385). After any answer no right was admitted again, also not in a later launch; `C1` and `C2` left the authority closed; no key got a second answer.
- Work that is admitted without a pause from eight or more sides had ended whenever `D4` or `C2` answered (40 rounds, race detector).
- A refusal comes before the first effect; all predecessors are stopped before the first one is worked on (read, and the author's tests).

## Not checked

FreeBSD and ZFS for the lock and the syncs; a real `Ledger`, as there is none; the messages (T6); views (`C3`).

## What ran

Ten new tests, about 2 s without the race detector. Quick set of e1b08709 against the merge without my tests (9f8cfff9): PASS, 93 s. The fence traces of `simtest`, F01 and F02 among them, with `main` merged in and the race detector: PASS. Full suite: not run, by the rule. No product code was changed.

## The cures of this review, `ad5-t5-cures` c0eff55d

**PASS with conditions.** Findings 1 and 4, the text of 2 and the rest of the old C5 are cured. Finding 3 is cured in its form; one of its new words is not true yet (finding 5).
None of what is left opens a right or gives a wrong `CLOSED(P)`. Nothing calls the library, so the merge is safe.

| | Condition | Due |
|---|---|---|
| C7 | Finding 5: the counter-floor row of P2 looks at the registry revision too, or the spec and `ErrNever` stop saying "for good" for it | before `ErrNever` is sent (T6) |
| C8 | Finding 8: `fence.Participant.Close` gives the new outcome a name of its own; part 8 (the answers of a close, "all or nothing across volumes") names it | before anything but `Node` calls `Close` (`C3`), at the latest T6 |
| C9 | Finding 6: `ErrNotYet` only for an etcd that cannot be reached | before `ErrNotYet` is sent (T6) |
| C10 | Finding 7: a request, or a `NewNode`, whose predecessors share a volume is refused before the first effect | the same |

C2 (the check in `C4`, T9) and C5 (a `C2` without a last frame, T9) stay open as they were.

### Findings

In `internal/recovery/participant/review_t5_3_test.go` on `ad5-review-t5-3-tests` (ca4aff7c). `Shows` passes while the finding is open.

**5. Medium (corrected later: low, see [the correction](#a-correction-of-finding-5)): "never" is taken back after a restart.** `TestReviewT53ShowsNeverIsTakenBackAfterARestart`.

1. C keeps a promise with revision 4 at (2,2). Attempt 9 reserves (5,5) in etcd, and asks C with revision 3: `REFUSED(registry-revision)`, "no launch of this node ever accepts this request".
2. C's daemon starts again. `Startup` finds the reservation of attempt 9 and writes it as a counter floor (5,5).
3. The same promise, sent to the new launch, is **kept** and answered with done. The row for equal counters over a counter file compares the grant and not the revision.

~~Step 2 is the ordinary case, as an attempt always reserves before it asks.~~ (Wrong, see the correction.) No authority is opened by it and the counters still rise. But the node then keeps revision 3 where it had 4,
and a controller that took "never" at its word has an attempt that it gave up, with a promise at C. The hole in the row is older than this change; the word "never" is new.

**6. Low: a wait that does not end.** `TestReviewT53ShowsADeniedGrantLooksLikeAWait`. Every error of `GetGrant` but "not found" becomes `ErrNotYet`: also `ErrDenied`, and by reading a stored grant that cannot be decoded.
The controller then repeats for ever, where a person should look. `Startup` does the same.

**7. Low: a conflict inside one request.** `TestReviewT53ShowsAConflictWithinOneRequest`. The spec says that a volume has exactly one predecessor, but neither the request nor `NewNode` is checked for it.
With two predecessors over one volume, the first promise is kept and makes the second a conflict. The size check had not seen it: 855,214 bytes counted, 1,282,116 needed. So the effect is there, the first reply is `corrupt record`, and the next says conflict.
Only a wrong request does this. With small promises the attempt would quarantine itself.

**8. Low now, medium with `C3`: `Close` itself is silent.** `TestReviewT53ShowsCloseIsSilentOnALowRevision`. A low revision gave `SUPERSEDED` there, which makes the controller rediscover. Now it is a plain error, which the controller takes for silence.
`Node` is not hit, as it asks for the promise first.

### The questions

- **A floor that moves between the question and the work.** `Admit` asks without waiting, in the same step as it counts the work. After the promise is answered nothing new gets in (60 rounds, race detector). The own `C1` and `C2` stop first, so nothing slips between.
  One limit: if **another** authority over the same volume is closed, work that is already admitted here is not waited for. That is right, as `CLOSED(P)` speaks for its own predecessor only, but whoever reads "no right under the volume" into it is wrong.
- **An incomplete or failed floor.** Both refuse. The first ends when `Startup` succeeds; nothing in this package calls it again, so the daemon must. The second needs a new start.
- **Can a healthy node be stopped for good?** Not by etcd being away: nothing is stopped then, and it admits as soon as the floor is complete. Not by an older copy of the promises either: that only lowers the floor.
  `NewNode` stops only for this launch, on words that the same promise store never takes back: closed, retired, quarantined, failed.
  Two things do close a healthy node, both by older rules: a newer **grant** in etcd (not a reservation, as I wrote first) closes the old authority at the next start, and an unreadable promise file does until a start can read it.
- **`REFUSED(registry-revision)` for `SUPERSEDED`.** The changed expectation in the order table is right: the floor does not supersede that promise. Both words end the attempt, and a new one is needed in both, so no attempt ends that went on before. What can be concluded wrongly is finding 5 and, outside `Node`, finding 8.
  The other change is right too: a grant that does not match is now `SUPERSEDED` with the promise's own counters, whichever volume is first.
- **`ErrNever` and `ErrNotYet`.** True for exhausted, retired, invalid, size and conflict. Not true for the revision (finding 5), and too wide for "not yet" (finding 6). After "size" a repeat can still get `SUPERSEDED` if the floor rose; that is no harm, as both refuse.
- **`C2` that adds more than `C1` counted.** I found none. With 5,850 exclusions, close to the limit, `C2` fits behind `C1` after a restart and after a floor that rose. A later launch never has more rights than the first. The only way past the count is finding 7.
- **`participant-v2` beside v1.** The older build refuses the whole store, also after a power cut, and answers again when only its own directory is there. The price: a newer build that was only started, and never answered, already bars the way back. That is the safe side; the runbook of the first build with a v2 should say it.

### What ran

Nine new tests, about 3 s, but about half a minute with the race detector, nearly all of it for the size of `C2`. Quick set of ca4aff7c against c0eff55d: PASS, 116 s. No product code was changed.
Not checked: FreeBSD and ZFS, a real etcd, and the comparison of every reflowed line of part 7 with the old text; I read the changed statements.

## Before T6, `ad5-t6-before` 6626ca5e

**PASS with conditions.** Findings 5, 7 and 8 are cured. Finding 6 is cured for "permission denied", "auth failed" and a damaged grant, but not for the refused certificate, although the code and the spec name it (finding 9).
Nothing here opens a right, and no daemon calls it, so the merge is safe.

| | Condition | Due |
|---|---|---|
| C11 | Finding 9: `GetGrant` gives the reason of a refused certificate, or the spec stops saying so | before a node repeats `Startup` by itself (T6, step 4) |
| C12 | Finding 10: the replies of the table get a name, or an endless wait is shown to a person after a time | the same |
| C13 | Finding 11: a node refuses a promise whose revision is above its own registry's; the refusal names the kept revision; the spec has the way out | T6: the message in step 1, the check in step 5 |
| C14 | Finding 12: an attempt that was told to rediscover, or is in conflict, closes nothing more | before a controller uses `Closer` (T9) |

### A correction of finding 5

I wrote that an attempt's own **reservation** becomes a counter floor at the next start, and that this is the ordinary case. **That is wrong.** `coord.Reserve` writes no grant, and `Startup` reads only the grant.
The floor (5,5) comes about only after `I4` (`Activate`), or by the older `Allocate`. My test set the grant by hand. So finding 5 was low, not medium, and a reservation that was given up closes nobody.
The cure is still right, and costs nothing. But its words repeat my mistake: "`N`'s own reservation as a counter floor" in the P2 table of part 7, and the comments in `decide` and in two tests, should say "own grant". Due with T6, step 1, as the row otherwise explains a case that does not exist.

### Findings

On `ad5-review-t6-before-tests` (de0608ad), in `review_t6_before_test.go` of `internal/recovery/promise` and of `internal/recovery/participant`. The first two use the real etcd client over TLS against members that give a chosen reply.

**9. Medium for liveness: a refused certificate is still a wait.** `TestReviewT6ShowsARefusedCertificateIsStillAWait`.
`grantError` looks for `coord.RefusedTLS`. Only `etcdBackend.read` adds it, which the etcd watch uses, and only in a `Quiet` client. `GetGrant` goes through `get`, which does not. The author's test makes the error by hand.
Against a member that refuses the certificate, the watch's read says so and `Startup` says "waiting", without an error.

*When curing it:* the client keeps the last refusal until a read of the other kind is answered. If `get` only adds it, **one** member with a wrong certificate gives "denied" for as long as the others are briefly away, and that does pass by itself.
So name it only if every endpoint refused, or treat it as a hint beside the wait. In both cases `Startup` must go on repeating. Today this mistake cannot happen, as the reason never arrives. With one good member the read works, whatever the other refuses.

**10. Low: replies that are taken for a wait.** `TestReviewT6ShowsRepliesThatAreTakenForAWait`.

| Reply | Now | Passes by itself |
|---|---|---|
| no leader, timeout, old auth revision | wait | yes |
| permission denied, auth failed | named | no |
| user name is empty, user not found | **wait** | no |
| corrupt member, `DataLoss` | **wait** | no |
| `Unimplemented` (not an etcd, or a wrong one) | **wait** | no |

No list will be complete. A wait that also says since when and with which last error is better than more names.

**11. Medium: one wrong, high revision closes a node for every later attempt.** `TestReviewT6ShowsAWrongRevisionClosesTheNode`.

1. C takes a promise with revision 1,000,003, or 2^64-1. Nothing compares it with the registry that C itself has.
2. Each later attempt with the true revision is refused for good, on this volume and in this generation.
3. The refusal gives the floor but not the kept revision. "Rediscover" finds the same registry again, so **it can go round for ever**. Each round leaves the answers to `D3` and `D4` at C. After 2,048 rounds its store of 4,096 is full and it answers nothing any more.

*Who gets it out:* only an operator, and nothing says how. The registry's revision must be raised to the kept one, in the policy and in the static configuration of **all** nodes, as the transport compares it exactly. At 2^64-1 that works once, and then the registry can never change again; else only a new generation.
A correct controller does not cause this, as both sides of a session have the same revision. So one comparison at the node is enough to shut it out. The controller stops after the first refusal for the revision, if its registry is not newer than in the last round.

**12. Medium for T9: an attempt that must end can still be completed.** `TestReviewT6ShowsARefusedAttemptCanStillBeCompleted`.
After `AnswerLowRevision` the `Closer` returns `ErrRediscover` and forgets it. An exclusion of that launch is then accepted, and `Complete` is true. So yes, it can lead to a wrong fence: the guest of a healthy node is stopped for an attempt that this node never accepts, and the attempt goes on to install.
It is the same after `SUPERSEDED` and `CONFLICT`, and older than this change.

### The other questions

- **The changed "what held" test: right.** Mine recorded that the revision fell, which was part of finding 5 and no virtue. The new one says that neither the revision nor the floor falls, and that an attempt with the kept revision is taken.
  The change in the fake etcd (`coord.ErrUnavailable` for "away") is right too: the old error would now count as damage.
- **What held:** a low revision is refused in the same words at and above another attempt's grant, also with etcd away; below it the answer is superseded. Two predecessors over one volume are refused before any effect (read, and my turned-round test).

### The cut of T6

The order is good on the whole. What I miss, the first three most:

1. **Who may ask.** `D3` stops a node's gates for good, and any admitted peer could send it. Step 1 must say what the node checks: that the attempt exists in etcd, names the sender's launch as controller and has this volume; and what it does while etcd is away. Checked in step 5.
2. **`Ledger` has no step.** Nothing real stands behind it (open since T5), so a daemon cannot answer `D4` and `C2`. Either a step of its own before 5, or T6 says that it carries `D3` and `C1` only, and step 7 does not count for the others.
3. **A new launch.** The transport pins the first incarnation of a peer, and `ExpectIncarnation` is refused under a closed authority. Step 3 must say how a restarted node gets a session, and that this session neither moves the pin nor closes the normal ones.
   It must also keep apart the launch at the other end and the launch that is asked, as a later launch hands on `C1` and `C2`.
4. **Split step 4, and put its first half before 3.** Today `Startup` runs only when an authority is installed, and an install that fails leaves no node to talk to. "Starts, installs nothing, offers nothing" needs no message, can be tested alone, and is what step 3 stands on.
   The node must know the volumes and the old authority from its own disk. `Startup` is repeated after a **named** error too, not only when "etcd is back"; until then the old name stays. It gets no promises from the node's own stream yet (`nil` in `promiseStartup`): wire that here, or say who does.
5. **One request at a time needs an end.** `D4` and `C2` wait for admitted work and hold the only place. A limit of time, an answer "busy", and the end of the wait when the session ends belong in steps 1 and 5. Else a lost asker blocks the next attempt.
6. **Steps 5 and 6 before 3?** Not needed, but both can be built over a fake carrier while 3 is reviewed. The key belongs in step 2 and not at the end: each step then shows that nothing changes without it.
7. **Step 1:** the size of the **request** too, not only of the answer; the kept revision in the refusal; "not yet" with its cause.
8. **Step 7:** add a power cut between effect and answer, etcd away and denied, an asker that is not the controller, and two attempts at once.

### What ran

Five new tests, about 8 s, nearly all of it waiting for the etcd client. Quick set of de0608ad against 6626ca5e: PASS, 189 s. No product code was changed.
Not checked: a real etcd cluster with several members (mine are stand-ins with the real client), FreeBSD, ZFS. The cut was read as given in the request, not as a document.

# PASS with conditions: a node's side of `D3`, `D4`, `C1` and `C2`, `ad5-t5` bfafee9d

> **What:** second review of T5: the cures of `REVIEW-ad5-t5.md`, and the four steps (`internal/recovery/participant/node.go`), tested with `main` (fdca8ec0, `ad5-promise-sync` in it) merged in.
> **When:** before the merge, and before T6 sends a request or a daemon makes a `Node`.
> **Sections:** Verdict; Conditions; The questions; Findings; The cures; What held; Not checked; What ran; The cures of this review, `ad5-t5-cures` c0eff55d; Before T6, `ad5-t6-before` 6626ca5e, with the cut of T6; T6 step 1, the messages, `ad5-t6-1` 3327ada5; T6 step 2, the codecs, `ad5-t6-2` cd9d1b40; T6 step 3, the held node, `ad5-t6-3` e3fae822 (each with its own verdict and conditions).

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

## T6 step 1, the messages: `ad5-t6-1` 3327ada5

Text only: part 12 of the Takeover spec, and the corrections in parts 1, 7, 8 and in P2's table. Read against the code of the same commit. No test was written, no product text changed.

**PASS with conditions.** I found no way in which one of the four steps closes a right that still acts, takes an old launch's answer for a new one's, or lets anybody but the attempt's controller cause a **new** effect.
What I found costs liveness, or tells an operator less than the truth. The text can be merged; each condition says when it is due.

### Conditions

| | Condition | Due |
|---|---|---|
| C15 | Finding 13: the text says who goes on after the controller's restart, with what, and what it costs; the design's crash rule and refusal 8 agree with it. A node whose gates an attempt stopped shows attempt, controller launch and the time of its last request | text: before step 6; status: step 6; the start of the next attempt: T9 |
| C16 | Finding 14: the way out for the registry says that it restarts every daemon, and what follows | text: before step 6, which sends this refusal |
| C17 | Finding 15: takeover sessions are kept by peer **and** by who dialled; "a newer one replaces the older" only within the same direction | step 4 |
| C18 | Finding 16: an ask is sent only on a session that will live as long as the reply may take, else on a new one | step 4, used in step 7 |
| C19 | Finding 17: "who asks" is a point of its own in the order, for all four steps; refused by test at `D3` too | step 6 |
| C20 | Finding 18: a controller that repeats reads its own reservation again, and stops if it is lost | step 7 |

Of the older ones: C13 has its text here; its check stays due in step 6. C11 and C12 have their text, and are due in step 3. C5 and C14 stay with T9.

### Findings

**13. Medium: after a restart of the controller the gates stay stopped, and the way out is dearer than the text says.**

1. The operator starts attempt X on B. `D3` is answered by B and C. (If A was healthy after all, by A too.)
2. B's **daemon** restarts, its guest runs on. B is another launch. It gets stored answers, and `NEVER(not-the-controller)` for all else.
3. C lives, its gates are stopped for good, and nobody asks it again. No part says that C or B shows this. "Supersedes its attempt by a new one" sounds automatic, but by decision 1 of the design only an operator starts an attempt.
4. The operator starts Y on B. Y needs a close of B's **old** launch. [Part 8](docs/spec/Takeover/08-rc01-close-and-notes.md) leaves only a stop of B's guest for it, or `COLD`. That stop ends B's new daemon, the controller of Y, and [part 3](docs/spec/Takeover/03-fr3-promotion-and-admission.md) keeps a launch in such a guest out of the pair.
   With A lost, C alone is no pair. So a restart of one daemon after `D3` turns a `SEQUENCER` takeover into a wait for a partner or a `COLD` one.

So the default is safe, and I would keep it: going on with the old attempt would not help, as the pair is lost with the launch. But three texts do not fit:

- The design still says that the open step "is asked for by its key" after B's crash. That is now refused.
- Refusal 8 says "the attempt is another's and is left alone". For a restarted controller it is its own, and nobody else will end it.
- "In the first version the controller is always in the pair" holds with A lost. The scope of the first version also names `COLD`, where all three nodes live and the controller can be the third. There the rule ends an attempt that could go on. That costs one attempt, no safety.

**14. Medium: the way out for a kept registry revision ends every launch.**
The text: raise the registry in the policy and in the static configuration of every node, "then start a new attempt". `Endpoint.InstallRegistry` has no caller in the daemon; the registry is read at the start. So each daemon has to be restarted.
Then every launch that holds rights under the old authority is gone without a close for the new attempt, and each needs its exclusion, as in finding 13. In practice the way out is: stop the guests in order under the guard, raise the registry everywhere, then `COLD`.
An operator who follows the text as it is restarts healthy daemons and only then learns that their guests must be stopped too. The same holds for `PERSON(revision-ahead)`.

**15. Medium for liveness: two controllers cut each other's sessions.**
"At most one per peer", "a newer one replaces the older", and "the controller dials". Nothing says that the two directions are apart.

1. X runs on B, and the operator lets C supersede it by Y, although B still lives.
2. B dials C for X. At both ends this is **the** takeover session with that peer.
3. C dials B for Y. It replaces the first one, at both ends. X's request at C ends with it.
4. B takes the lost session as uncertainty and dials again, 1 s later. That ends Y's request at B. And so on.

Short requests get through. A `D4` or `C2` that waits for admitted work is cut off each time, and both sides see lost sessions instead of `BUSY`. Step 8 wants to prove exactly this pair of attempts.
The rule itself is right for its purpose, an asker that restarted; it needs only the direction in its key. The place in the connection limit is then two per peer.

**16. Low: the 20 s do not fit into a session that has waited.**
The limit counts from the receipt of the ask. The asker's read deadline counts from the frame that it received last (`readFrame` sets it when the read begins, and nothing else moves it).

- After a `BUSY` and a pause of 16 s, the asker's own connection closes 14 s after the ask. A reply after 14 to 20 s is lost, although the node kept its limit. The node sees the session end and stops waiting.
- After a `NOT_YET(work)` at 20 s, the node's connection closes 10 s later. Each repeat with a pause of 10 s or more meets a closed one.

Nothing unsafe: it is uncertainty, and a new session helps. But the text gives 20 s as the cure for just this. *Cure:* no ask on a session whose last received frame is older than a third of the timeout.

**17. Low: the order can be read as if `D3` were not checked.**
Point 7 of the order: "At `C1` and `C2`: the promise's registry revision … Then who asks." The section before it wants the check before the **first** effect, and that is `D3`. Read by itself, point 7 has it at `C1` and `C2` only, which would open again the hole that this part closes.

**18. Low: an attempt that lost its reservation can go on asking without end.**
The check is kept in RAM, so a node never tells X that Y has replaced it, before X comes to `C1`. If X hangs at `D4` in `NOT_YET(work)`, it repeats for ever and holds the node's place up to 20 s in every 50.
Y still gets in, as X's pauses are longer than its turns. But nothing ends X, and the status shows two attempts at work. X's controller can read its own reservation; the node need not.

### The questions

**Who may ask.** *Can anybody else stop a healthy node's gates for good?* Not by mistake, and not with an old, lost, foreign or invented attempt: record, launch, trigger, predecessor, members and reservation must all fit. A daemon's certificate may read these keys and not write them (`coord.Permissions`).
Two can: whoever holds a controller's certificate, and an admitted node that lies about its incarnation. The text says the second. A right attempt started by mistake can too; that is finding 13.
*Can a real controller be refused for ever?* Only after its restart (13). A failed check should not be kept in RAM; the text says so only for `PERSON` ("decides afresh").

**The attempt ended or replaced meanwhile.** Safe:

- `transitions/<attempt>` never changes. A reservation is lost only to an attempt that covers **all** its members (`checkSuperseded`), so there is no half-lost one. It is enough to have read them once.
- A late `D3` or `D4` of X stops only rights under a predecessor that Y closes as well. If Y is installed, the new authority is another predecessor and is not touched.
- A late `C1` of X before Y's: Y's counters are higher and win. After Y's: refused. X's `CLOSED(P)` counts for X only.
- What is left is finding 18.

**The separate session.** An old launch's answer cannot be taken for the new one's: the stored bytes name their maker, the header names the sender, `To` names the asked one, and `ReadResponse` compares. It does not get round the exclusion: `OTHER_LAUNCH` closes nothing, and a new launch hands on only what the old one had on disk.
An old node really does refuse 18 before its table of sessions is touched, so its normal session stays (`decodeHello` comes before `install`).

**No revocation.** Right, and said in both places (part 1 and here). Nothing in the four steps relies on one: the asker counts a launch as closed by its own answers or by exclusion, never because a newer launch showed itself.

**A sync longer than 20 s.** Safe. Both stores go on after the end of the request (`context.WithoutCancel`), so a limit cannot leave a store marked as failed. The repeat has another `Ask`, but that is not in the digest, so it gets the stored bytes.
Two words to make sharper: "until **that work** has ended the place is not free" must mean the sync, not the admitted work, else one stuck write holds the node for every attempt. And the real `Ledger` (step 5) must keep the same rule for its syncs.

**`BUSY` and two attempts.** They do not wait for each other: a turn ends after 20 s, and neither holds anything that the other needs. Only a sync that never returns keeps the place for good; that is a dead disk, and `Waiting` shows it. The pauses should have some chance in them, so that two askers do not keep step. The real trouble is the session (15).

**A revision above the node's own.** The check is right and at the right point, before any effect. Rounds end: a refusal by counters may come first and names no `Kept`, so there can be two rounds, not more. The way out is finding 14.

**Sizes.** They fit: envelope 144 and header 128 bytes in the 4,096 that are left free; the answer's 8 KiB leave room for the rest of the body; the limit is the one of kinds 47 and 48 (`MaxOrderControl`). 4,096 exclusions at about 178 bytes are 729,000.

**The five defaults.** The branch does not number them; these are the ones I found and judged:

| Default | |
|---|---|
| A restarted controller is another launch | keep; finding 13 |
| A revision above the node's own is `PERSON`, not `NEVER` | right, the guest is not to be stopped for it; finding 14 for the way out |
| A session of its own, `features` 18, without pin and without revocation | right; finding 15 |
| One request at a time, 20 s, `BUSY` at once | right; finding 16 |
| Smaller sizes, never a split message | right |

### Summary and text

The summary block of part 12 names every section, in order, and says nothing that the text does not. "Text only" is true of the messages; the text itself marks what the code does today. One thing is worth a word there, as a reader decides by it: all of it is behind a key that is off.
`Takeover.md` now says 12 parts, which is right. Its row for part 12 leaves out "Scope" and "Open".

### The corrections

- **P2's table, part 7:** right. `Reserve` writes no grant; `Activate` and the old `Allocate` do. This takes up my correction above.
- **Part 7, the refused certificate:** right, it is a "not yet" today.
- **Part 1 and part 8:** right. Normal-format, Transport and Versioning say the same as part 12: kinds 49 to 55, bit 4, 18 refused today.

### Not checked

Whether the real `Ledger` can keep the limit (step 5), and how one daemon offers two descriptors on one listener: today an endpoint has one offer, and its `Authorizer` learns the peer but not the kind of session. That is for step 4. No test, no quick set: no code to run.

## T6 step 2, the codecs: `ad5-t6-2` cd9d1b40

Kinds 49 to 51, `features` 18, the key `all_origin_takeover`, and C15, C16, C19 in the text. My tests are on `ad5-review-t6-2-tests` (192394ff). No product code changed.

**PASS with conditions.** Nothing old passes on 18, no step kind passes on 3, 7 or 15, and the change in `wire.go` changes nothing for the old types. Nothing sends or reads the new bodies yet, so no finding acts today.

### Conditions

| | Condition | Due |
|---|---|---|
| C21 | Finding 19: the reason of an unknown verdict is never read by the table of `PERSON` | step 7, before anything reads a refusal |
| C22 | Finding 20: `OTHER_LAUNCH` from the very launch that was asked is refused | step 7, the same |
| C23 | Finding 21: a refusal that must name `Kept` or `Own` does not pass without it | step 6, before a node sends one |
| C24 | Finding 22: one function makes a `Detail` from an error, and always gives one that the codec takes | step 6 |
| C25 | Finding 23: the age of a session leaves room for the way of the message | step 4 |

C15 (text), C16 and C19 (text) are met. The status of C15 and the test of C19 stay due in step 6, the start of the next attempt in T9. C17, C18 and C20 stand in the steps where they are due.

### Findings

A test named `Shows` passes while its finding is open.

**19. Medium, for step 7: an old build can take a foreign reason for its own.** `TestReviewT62ShowsAForeignReasonReadAsOnesOwn`.
`ReadVerdict` makes `PERSON` of an unknown verdict, but `Reason` keeps its number, and the numbers are counted per verdict.

1. A later node sends verdict 6 with reason 10.
2. An older controller reads `PERSON`, looks up reason 10 and finds `revision-ahead`.
3. It holds with `NEEDS_OPERATOR(<node>:revision-ahead)`. The way out for that one restarts every daemon and stops the guests.

It opens and closes nothing by itself, but it sends a person the wrong way, at the highest price there is. *Cure:* one method gives verdict **and** reason together, and says "unknown" for the pair.

**20. Medium, for step 7: a launch that denies itself is believed.** `TestReviewT62ShowsTheAskedLaunchDenyingItself`.
`CheckStepReply` takes `OTHER_LAUNCH` although the header's sender is exactly `To`. The asker then leaves "the old launch" to `C3`, which stops the guest of a node that lives. Only a faulty node sends this, but the asker has both launches at hand, and one comparison is enough.

**21. Low: a named field may be missing.** `TestReviewT62ShowsARefusalWithoutItsNumber`.
`NEVER(registry-revision)` passes with `Kept` 0, and `revision-ahead` with `Own` 0. Neither can be 0. With `Kept` 0 rule 3 of the registry section never holds a controller back, and the rounds without end of finding 11 are back.
The codec refuses what is too much and not what is missing; only `Reason` is checked both ways.

**22. Low, for step 6: real errors do not fit into `Detail`.** `TestReviewT62ShowsARealErrorIsNoDetail`.
"`Detail` is the last error", without control characters. This package joins errors with `errors.Join`, which puts a line end between them; an attempt with two unreadable answers already has one. The codec refuses such a body, so a node that puts its error in as it is sends nothing, and the asker sees a lost session instead of `PERSON(damage)`.
A cut at 1,024 bytes can also split a character, which is refused too. The codec is right to be strict; whoever fills the field needs a helper.

**23. Low, in the text of C18: no room at the edge.**
An ask may go onto a session whose last frame is a third of the timeout old, and the node may take two thirds. Together that is the whole timeout, and the way there and back comes on top. A reply at the limit is lost again. A quarter, or a limit for the node that is some seconds shorter, is enough.

**24. Low, in the way out of C16.** Step 3 says "Start the guests". It should say that they start **under the guard** too, as step 2 does for the stop. The design never boots a guest outside of it, and the later proof (`guard-recorded-stop`, `host-boot-succession`) hangs on the guard's record. Words only; with the next change of part 12.

### The questions

**The tables against `stepFields`.** I typed them off from the text again and tried each verdict 0 to 5, each reason 0 to 13 and each of the seven fields alone (`TestReviewT62TablesOfPart12`). They agree in every row. The one gap is what is missing (21).

**Unknown verdicts and reasons with any fields.** The decoder hands them out, which is what part 12 wants. By verdict:

- *Unknown reason at `NOT_YET`:* the old build repeats and shows the number. It closes nothing.
- *At `NEVER`:* the attempt ends. *At `PERSON`:* it holds. The foreign fields must simply not be read; that is 19.
- *Unknown verdict:* finding 19.
- *`BUSY` and `OTHER_LAUNCH` take no reason at all.* So a later version cannot add one: the old build ends the session. The same for a new field at a known reason. That is strict and right, but worth a sentence in part 12: a later version needs a **new reason** for a new field.

**18 and the old kinds.** Held. The transport reads the first frame with its own capability, so a greeting with 18 fails before the peer's launch is looked at: no pin is set, no session touched. `Negotiate` compares whole descriptors, `compat` knows bits 0 to 3 only, and the `Authorizer` ends in "unknown control body".

**`wire.go`.** Held. The new early return only leaves a loop in which every later call returned at once anyway, and the name of the field is added for the three new bodies and `StepClose` only.
To be sure I ran one test in both trees, bfc46988 and this one (`TestReviewT62WireSaysWhatItSaid`): 103 types, 97,300 damaged payloads, 36,963 of them decoded in part. The error texts, the half-decoded values and the bytes written from them are the same to the last one. The test keeps the hash.
A journal of an older build so reads as before, damaged or not.

**The new limit and stored answers.** An answer between the two limits is taken for **damage**, not for a newer format. Its attempt is blocked, all others go on, and the file stays as it is (`TestReviewT62AnAnswerOverTheNewLimit`).
That would be the wrong name if such a file existed. None does: outside of tests nothing opens the store. The other two records with this limit, the P7 record and `FENCE_COMPLETED`, stay far below it.

**The changed T53.** The change is right and weakens nothing. But the test is called "the largest size", and it is not: my old number was 36 exclusions below the true edge, and the new one is 37 below. The edge is 5,840; `TestReviewT62T53IsStillAtTheEdge` holds it, and shows that one more is refused before anything stops.

**The key.** Read and checked, used nowhere else. An older build refuses a configuration that has it, as with every key.

### What ran

- Quick set of 192394ff against 3327ada5: PASS, 156 s.
- `internal/normalnode` in full: PASS on cd9d1b40, once, without `-race`, 1,037 s beside the quick set.

Not checked: FreeBSD at run time, the fuzz targets beyond their seeds, a real older binary at the other end of a connection.

## T6 step 3, the held node: `ad5-t6-3` e3fae822

Tests: `ad5-review-t6-3-tests` (af16514f). **PASS with conditions.** A held node serves nothing, and without the key a start is as before. C21 to C25 are met.

| | Condition | Due |
|---|---|---|
| C26 | 25: the floor of **every** volume is completed, and `COMPLETE` is said only then | before step 4 |
| C27 | 28, 30: another install error reaches the status; the flaky test waits longer | before step 4 |
| C28 | 26: no `D3` is answered between the last look and the install | step 6 |
| C29 | 27, with the author's second point: a stored `D3` holds the node also without the key, and if it cannot be read | step 6, in the change that first stores one |
| C30 | 29: status or document says what to do for each reason, and `error` is not cut before the second one | step 6, with C15 |

### Findings

**25. Medium: with two volumes the second one is never asked** (`...ShowsTheSecondVolumeIsNeverAsked`).
1. The node starts; the grants of both volumes are above its floor.
2. The first one gives `RECOVERY_ONLY`, and `completeFloor` returns.
3. From then on `Closed` stops at volume 1 with `ErrClosed`. That is taken for "known in full": `COMPLETE`, and nothing is asked again.

So this launch can never take a promise (`ErrIncomplete`), while its status says that all is well. The same if etcd goes away between two reads. An authority may have 64 volumes.

**26. Medium, for step 6: an install over an answered `D3`** (`...ShowsAnInstallOverAnAnsweredGate`). `installOrHold` forgets the steps only **after** the install. A `D3` that comes after the looks is stored and answered, and then the node installs and has its rights. A promise in the same place is safe: the `Authorizer` asks the floor under its lock. *Cure:* forget the steps first, under a lock that `D3` takes too, and then look for a stored `D3`.

**27. Medium, for step 6: a stored `D3` holds nobody without the key either** (`...ShowsAStoredGateHoldsNobody`). There the answer store is not even opened. After `C1` the floor protects such a start, after `D3` nothing does. By reading only: a damaged answer must hold too, as nobody knows whether it was a `D3`.

**28. Low: a stale reason** (`...ShowsAStaleReason`). If the install fails for an error without a name, `installOrHold` returns before `hold`. The status goes on with the old reason, here a wait for etcd that is over. `OTHER` is hardly ever shown. The error was put in by the test; the log has the right one.

**29. Low: why, but not what to do.** Neither status nor document says it: `STORE_FAILED` needs a restart, `CLOSED` only a successor, `NO_AUTHORITY` the file. "`error` has all of them" is not so: it is cut at 120 bytes, mostly inside the first.

**30. Low: a flaky test.** `TestReviewT6ARefusedCertificateHasItsName` failed 1 of 25 times. A refusal is sometimes not seen at the first try, and the next one comes later than the test's 700 ms. With a daemon's 5 s the name was there in 100 of 100 reads, so the product is fine.

### The questions

- **Serves a held node anything?** No. I restarted A, and in another run the node of the guest, with acknowledged data and a promise on the disk. All guest operations on three objects, control and live connections from both peers and the admin operations: nothing served, no byte of the journals changed. Status, readiness and lag answer. NFS and CSI are not wired into this daemon.
- **Leaves it the hold wrongly?** Not by an old read: each install has a fresh one, also after the file changed. Only by 26 and 27.
- **`everywhere`:** right for two causes, a late refusal, one bad member beside a good or a slow one. A member that refuses only after the read ended is told as "1 of 2" and stays a wait. A renewed certificate is found, as each failed read brings a new client; none is opened after the end of the daemon.
- **Key off:** the system calls of two starts, with install and close, in the old and the new tree: the same, but for noise that two runs of the old tree have too. One text differs: `ErrIncomplete` keeps the name of a refused read.
- **The two open points: step 6 is right for both.** Steps 4 and 5 store and answer nothing, so the second need not come before the session. But it must be in the very change that first stores a `D3`, with 26 and 27.

### What ran

Quick set of c8a7a5e0: PASS, 197 s. `normalnode` in full on e3fae822, four parts at once, without `-race`: all but one of 878 pass, one is skipped. `TestPlacementStalledRefusalStillCounts` failed once ("duplicate control session"). It is older: under load it fails as often on cd9d1b40 (35 of 1,800; here 30).
Not checked: FreeBSD, a real etcd of three members, power loss.

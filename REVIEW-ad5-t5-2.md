# PASS with conditions: a node's side of `D3`, `D4`, `C1` and `C2`, `ad5-t5` bfafee9d

> **What:** second review of T5: the cures of `REVIEW-ad5-t5.md`, and the four steps (`internal/recovery/participant/node.go`), tested with `main` (fdca8ec0, `ad5-promise-sync` in it) merged in.
> **When:** before the merge, and before T6 sends a request or a daemon makes a `Node`.
> **Sections:** Verdict; Conditions; The questions; Findings; The cures; What held; Not checked; What ran; The cures of this review, `ad5-t5-cures` c0eff55d (its own verdict and conditions).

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

**5. Medium: "never" is taken back after a restart.** `TestReviewT53ShowsNeverIsTakenBackAfterARestart`.

1. C keeps a promise with revision 4 at (2,2). Attempt 9 reserves (5,5) in etcd, and asks C with revision 3: `REFUSED(registry-revision)`, "no launch of this node ever accepts this request".
2. C's daemon starts again. `Startup` finds the reservation of attempt 9 and writes it as a counter floor (5,5).
3. The same promise, sent to the new launch, is **kept** and answered with done. The row for equal counters over a counter file compares the grant and not the revision.

Step 2 is the ordinary case, as an attempt always reserves before it asks. No authority is opened by it and the counters still rise. But the node then keeps revision 3 where it had 4,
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
  Two things do close a healthy node, both by older rules: an etcd reservation of an attempt that was given up closes the old authority at the next start, and an unreadable promise file does until a start can read it.
- **`REFUSED(registry-revision)` for `SUPERSEDED`.** The changed expectation in the order table is right: the floor does not supersede that promise. Both words end the attempt, and a new one is needed in both, so no attempt ends that went on before. What can be concluded wrongly is finding 5 and, outside `Node`, finding 8.
  The other change is right too: a grant that does not match is now `SUPERSEDED` with the promise's own counters, whichever volume is first.
- **`ErrNever` and `ErrNotYet`.** True for exhausted, retired, invalid, size and conflict. Not true for the revision (finding 5), and too wide for "not yet" (finding 6). After "size" a repeat can still get `SUPERSEDED` if the floor rose; that is no harm, as both refuse.
- **`C2` that adds more than `C1` counted.** I found none. With 5,850 exclusions, close to the limit, `C2` fits behind `C1` after a restart and after a floor that rose. A later launch never has more rights than the first. The only way past the count is finding 7.
- **`participant-v2` beside v1.** The older build refuses the whole store, also after a power cut, and answers again when only its own directory is there. The price: a newer build that was only started, and never answered, already bars the way back. That is the safe side; the runbook of the first build with a v2 should say it.

### What ran

Nine new tests, about 3 s, but about half a minute with the race detector, nearly all of it for the size of `C2`. Quick set of ca4aff7c against c0eff55d: PASS, 116 s. No product code was changed.
Not checked: FreeBSD and ZFS, a real etcd, and the comparison of every reflowed line of part 7 with the old text; I read the changed statements.

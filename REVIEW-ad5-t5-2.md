# PASS with conditions: a node's side of `D3`, `D4`, `C1` and `C2`, `ad5-t5` bfafee9d

> **What:** second review of T5: the cures of `REVIEW-ad5-t5.md`, and the four steps (`internal/recovery/participant/node.go`), tested with `main` (fe0adc0e, `ad5-promise-sync` in it) merged in.
> **When:** before the merge, and before T6 sends a request or a daemon makes a `Node`.
> **Sections:** Verdict; Conditions; The questions; Findings; The cures; What held; Not checked; What ran.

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

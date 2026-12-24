# PASS with conditions: the store of a participant's answers, `ad5-t5` 0ff49408

> **What:** independent review of T5, first half: `internal/recovery/participant` (store and codecs) and its text in part 7 of the
> takeover spec. **When:** before the merge, and before the four steps (`D3`, `D4`, `C1`, `C2`) use the store.
> **Sections:** Verdict; Conditions; Findings; The author's two points; What held; Not checked; What ran.

## Verdict

**PASS with conditions.** Nothing calls this code, so the merge is safe. With one writer and a directory that nobody touches, a node gives one answer per key and keeps it over every power cut that I tried.
Two different answers to one key are possible with two writers (finding 1), and after a copy of the directory was put back (finding 2).
The codecs are canonical, but some refusals are taken that no honest node writes (finding 5).

## Conditions

| | Condition | Due |
|---|---|---|
| C1 | Finding 1: `OpenStore` holds a lock on the directory until it is closed | before the first code outside of tests opens the store |
| C2 | Finding 2: `OpenStore` syncs each file that it reads, and the control root. The spec says what an older copy of the directory means | the same |
| C3 | Findings 3 and 4: `get` returns copies, and a second `put` under an answered key does not end the store | with the four steps (second half of T5) |
| C4 | Finding 5: the decoder checks `CONFLICT`, `SUPERSEDED` and the order of frames | before the first answer is sent to another node (T6): later it changes a format in use |
| C5 | Finding 6: a newer format has its own error, and the spec has the rule for a newer build | before a second version or another step is written |
| C6 | Handed-on answers: the reply says which launch gives it, and a stored `Done` at `C1` or `C2` counts only while the promise store still has that promise | the four steps, and T6 for the message |
| C7 | A damaged file with a valid name blocks its attempt, not the node. The spec says what a person may do | before a daemon answers from this store (T6) |

## Findings

All in `internal/recovery/participant/review_t5_test.go` on `ad5-review-t5-tests`. The `...Shows...` tests pass today and say so when the finding is cured.

**1. Medium: two writers give two answers.** `TestReviewT5ShowsTwoWritersGiveTwoAnswers`. "The only writer of its directory" is a sentence, not a check. Two stores are open over one directory, and neither has an answer for the key.

- *Overwritten:* the second looks for the file and finds none. The first writes and gives its answer. The second goes on and renames its own file over it. Both returned without an error, with other bytes.
- *Another's file:* both use the same temporary name. The second replaces the first one's temporary file and its process ends. The first then renames the **second one's** file: it gives its own answer, and the disk has the other, also after a restart.

The daemon holds a lock on `node.json` for its whole life (`cluster.Start`), so two daemons cannot do this. A tool, or a second store in one process, can. *Cure:* `vfs.Locker` is there, and `closurestore` uses it already.

**2. Medium: an answer from a copy that was put back can go away.** `TestReviewT5ShowsACopyPutBackIsGivenBeforeItIsDurable`.

1. A person puts the directory back with a plain copy, without a sync, and starts the node.
2. The store reads the answer and gives it.
3. The power goes. The answer is gone, and the store takes another one for the same key.

`OpenStore` syncs the directories so that it can trust names, but not the files, nor the control root, which has the name `participant-v1`. With the files synced it still happens, because of that name.

*An older copy, or an empty directory (read):* nothing in the store can notice. Then the node, always as a new launch, may make another answer. It stays harmless only while two rules hold: a launch answers only requests to itself, which the asker checks today,
and the controller keeps the first answer in its own log. The spec should say this, and that nobody may put back or remove this directory alone, without the promises beside it.

**3. Low: a caller can change a stored answer.** `TestReviewT5ShowsACallerCanChangeAStoredAnswer`. `get` returns the store's own bytes, and `put` keeps the caller's lists. `put` already returns a copy of the bytes.

**4. Low: a second `put` ends the store.** `TestReviewT5ShowsASecondPutEndsTheStore`. Two identical requests at the same time both find no answer and both `put`. The second gets `ErrFailed`, and from then on no attempt gets a new answer until the store
is opened again. It is safe, but a doubled message is an ordinary case. *Cure:* the steps hold one lock per key, or `put` returns what is stored if the request is the same, and refuses otherwise. The spec says "refused", not "ended".

**5. Medium once answers are sent: refusals are not checked.** `TestReviewT5ShowsRefusalsThatAreNotChecked`. The bytes are canonical, as each value has one form. But `DecodeAnswer` **and** `ReadAnswer` take:

- `CONFLICT` with one byte that is no promise, with the *same* promise, or with one at other counters. The spec's rule is "a different promise with the same counters", and the attempt then goes to `QUARANTINED`. A wrong one stops an attempt for nothing.
- `SUPERSEDED` with the floor (0, 0), or one below the promise that was asked for.
- The frames of `D4` in any order, and one of them twice. So one set has many forms; other lists in the record formats are marked `sort`.

*Cure:* decode `Existing`, compare counters and bytes; the floor is not below the promise; frames strictly rising.

**6. Low: a newer build's file.** `TestReviewT5ANewerBuildLeftSomething`. Version 1.1, step `C3`, or any mark in the directory: the older build refuses the whole store. That is the safe side. Two gaps:

- The error is the same as for damage. A person who believes in damage may remove the file, and with it an answer that was given.
- A newer build that uses another top directory (`participant-v2`) is not seen at all. The older build then answers the same keys anew. The rule for the spec: whoever writes elsewhere leaves a mark in `participant-v1` first. An older build refuses such a mark already.

*Note:* one answer has at most 1 MiB, so about 5,800 frames at `D4`. A promise may have 4,096 exclusions, about 730 KB, so two large ones do not fit into one `C2` or `CONFLICT`. The node would then do the step and could never answer. The steps should check the size before the effect.

## The author's two points

**A later launch hands on a stored `CLOSED(P)` (F8): right.** The statement is about the past of one launch: that launch closed its rights and synced P. That stays true after its end, and the answer is the only proof of it. I tried it with the real `Closer`:
the answer closes the four domains of the earlier launch and leaves the four of the later one waiting. As an answer to a request to the later launch it is refused. Two things have to be added (C6):

- **`D3` and `D4` are weaker.** Before `C1` no promise binds the node. C answers `D3` and `D4`, restarts, and is installed again under the old authority while A still lives. It can then choose and accept as the new launch. A repeat to the old launch still gets "gate closed" and the old list of frames.
  Each word is true of the old launch, but not of the node. So the message *around* the stored bytes must name the launch that gives it, and a controller that sees another one than it asked must not go on as if nothing had happened. (Read; the steps do not exist yet.)
- **The answer must not outlive its promise.** The author found that `promise.Open` can report a promise that a power cut then takes away. The answer is synced properly, so afterwards the disk can say `CLOSED(P)` with the floor at 0, and the later launch hands that on.
  The repair of `promise.Open` is due before that. A check on top, when the store is opened, also finds a copy where only one of the two directories was put back.

**One damaged file blocks every attempt: safe, but wider than needed.** To refuse is right, as the node cannot know what it answered. But the file's name still says which attempt and step it was, and every other file has its own checksum.
Today one bad sector in an answer of an old, finished attempt keeps B or C out of **every** later takeover. With A gone, that means no takeover until a person acts, and the obvious act, removing the file, is the one that allows a second answer.
The promise store beside it already does it more narrowly: damage blocks one volume, and only an unknown name in the levels above stops the whole store.

*Proposal:* a file with a valid name that cannot be read, a newer version included, blocks its whole attempt for good, and this is reported. A new attempt has another UUID and is not concerned. Unknown names still refuse the store. As a library it can stay as it is until T6.

## What held

- 40 random histories of up to twelve lives each, with four answers in four attempts, each life with other bytes, 120 power cuts and all four ways to lose data: each answer that was given stayed, and no key got a second one.
- Eleven more power cuts while the store was being opened: nothing changed.
- An answer that was given only after `put` or from an opened store is durable: file sync, rename and directory sync come first, each parent directory before its child.
- Fields that do not belong to the step, wrong nodes, and lengths that are too large are refused before anything is allocated (read, with the author's tests).

## Not checked

A real disk and FreeBSD; the memory of a store with 4,096 large answers, which are all kept in RAM; the four steps, which are not built.

## What ran

Eight tests, under 1 s together. Quick set of `a26d5ff0` against `0ff49408`: PASS, 179 s. Full suite: not run, by the rule. No product code was changed.

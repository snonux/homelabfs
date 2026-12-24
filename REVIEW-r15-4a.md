# Review: r15 slice 4a, the Machine as the one order

`r15-one-order`, dd38ac04, against main 0cd7dd01. I wrote neither the text nor the code; F1 to
F8 are my findings on the text. Tests: branch `r15-review-4a-tests`. Report only; drop this file at
the merge.

## Verdict: PASS with conditions

The slice can be merged: runs are off, only this package's tests can switch them on, and without
them the Machine is the same to the byte. No attack gave two grants for one serial inside one Machine.
Three faults exist only with runs on. They block 4d, not this merge.

**With this merge (text only):** the sentences of C1 to C5 go into item 8 of
`05-one-order.md`, so that no later part can forget them.
**Before 4d:** the code of C1 to C3, with my three red tests green.

## Conditions

### C1. A run that holds the closure without a grant cannot be taken back (tried, red)

A run on its turn whose gate says "wait", and a successor's first run without room, have given out
nothing. Yet `Between` and `Quiescent` are false, and neither `DenyWaiting` nor `DenyQueued` takes
it back. For the first run this is F5 again: it waits for room, room comes from a trim, a trim needs a
checkpoint, a checkpoint needs `Between`. Nobody can go on, under this or the next authority. For the
gate it means that one silent domain stops all writes before anything was claimed.

Part of this is my own sentence: "one that holds makes `Between` false" is too strict.

Cure: `Between` asks for a held run with a grant (`held.granted > 0`), as it does for an ordinary slot,
and `DenyWaiting` takes back a run without a grant that is not the first. Text, item 2: "and one that has
a grant makes `Between` false."
Test: `TestReviewARunWithoutAGrantDoesNotBlockACheckpoint`.

### C2. What waits behind a stuck run is refused and never told (tried, red)

The origin of a run is gone and the run stays, as the text says. The node then calls `DenyQueued`. The
waiting write gets its answer. A waiting rename is taken back at the Machine, but the engine looks at
refused runs only when no run is active (`take`, `activate`). Its client hears nothing, and PENDING when it
asks again. This is the one case that `DenyQueued` is for.

Cure: `Advance` drops refused runs first, also while a run is active.
Test: `TestReviewWhatWaitsBehindAStuckRunIsAnswered`.

### C3. An ended session does not take its run back (tried, red)

`Withdraw` removes the queued requests of a session that ended, "as a grant for a node that is gone would
hold the closure's one slot". `RunRequest` has no session, so a queued rename of that node still gets its
turn, claims, and holds the closure for ever.

Cure: a session in `RunRequest`, and `Withdraw` takes back queued runs, and a held one without a grant.
Test: `TestReviewAnEndedSessionTakesItsRunBack` (it uses a made-up session, as a run cannot name one yet).

### C4. The condition on `Spent` in 4b is too narrow (tried)

Today it is safe that nobody asks `Spent()`: runs are off, and for ordinary slots a view that will not
close (`errHeld`) or one that published (`errGone`) prevents a second Machine. With runs on, a second one under
the same authority is accepted by `allowRuns` and gives serial 1 again; my test shows both grants in the
stream. The condition is written in 4b, but only as "after a run", without the name, while item 5 says "any
slot". The answer is also lost when the closure is dropped.

Text for 4b: "`normalnode` asks `Spent()` before it lets a Machine go, remembers a yes for the life
of the process, and builds no second Machine under that authority."

### C5. The room for a run has no size that can work (read)

`Reserver` keeps room for frames "each as large as a frame can be": 8 MiB (`record.MaxFrame`). One
rename in a closure of two volumes asks for 40 slots x 5 frames = 200 frames, so 1.6 GiB in *each* stream of A.
A successor asks for 40 frames more for each session, floor and tombstone. A bounded journal will refuse
every rename, and a first run then waits for ever (C1).

Text for the part that builds `Reserver`: "It counts bytes by the largest frame of each kind, not
`MaxFrame`." And a successor whose first run can never fit must say so as an error instead of waiting.

## Your questions

- **The sentences.** All replacement sentences of F1 to F8 are there word for word (compared by program).
  The cut in item 8 is sound: 4a needs nothing, 4b and 4c need 4a, 4d needs both. F1 and F3 are correctly
  left to 4c and 4b.
- **F2 and F4, rewritten.** As strong as mine, and in part stronger. I broke the code in two ways: all phase
  frames into one stream, and each work of a group as its own run. Six and four of the author's tests fail.
  One gap in F2: their ledgers are fakes that accept any stream. I added a run through two real
  `StreamAllocator`s, with O = A too; it passes. In F4, one thing stays with the caller: if a successor's
  Machine grants one write before the engine submits its first run, that run is refused for good. 4d must
  say who prevents it.
- **Two grants for one serial.** None in 25 random histories with writes, renames, barriers, declines,
  repeated messages, a gate that waits or refuses, and denials. The final chain has no gap and no fork, and
  each barrier names a protected slot of that chain.
- **Doubt beside waiting writes.** At each of the 60 frames: nothing is granted after it, no barrier goes out, and
  the waiting write can still be refused.
- **A full stream at each frame.** The author's test covers it, and I did not repeat it. It repeats the lost message
  by hand: the engine does not. That is right only as long as the reservation holds.
- **DECLINE.** Right at every phase, also in random histories. Session loss: C2 and C3.
- **A coverage that counts too much.** No. In the random histories no barrier covers a phase frame that a remote origin
  had not synced. For O = A this is from reading: a frame counts only after the ledger took it.

## Without transactions: the same to the byte

- The recording is honest: I recorded it again on 0cd7dd01 with the author's test file; the bytes are equal.
- It covers replies, errors, order, frames and state, in one history. It lacks an ended session, a failing store,
  an operation sent twice and `CancelBarrier`.
- So I recorded 60 random histories on 0cd7dd01 with all of these: 24603 lines, 401 published slots,
  1097 errors. The slice gives the same sum. One thing is sorted first: `DenyQueued` answers in map
  order, before the slice as well.
- The phase engine without an `Order`: 9120 frames and the traces of 60 simulated histories have the same sum on
  both commits (throwaway, not on the branch).
- Allocations: 20 writes from an empty fixture need as many as before (599876; 599874 to 599876 in the slice).

## Notes, no conditions

- N1. `NewSuccessor` marks the recovered history as used before it submits the first run. If the Machine or its
  budget refuses that run, the caller must recover again.
- N2. `Transfer` does not carry the base. 4b or slice 5 must hand it over with the placement.
- N3. `Machine.Cancel` says UNKNOWN for the operation of a queued run, while `InUse` says yes. The engine must
  answer cancels of transactions, not the Machine.

## What I ran

`tools/quickset.py dd38ac04` on the tests branch: build, vet and lint pass, for FreeBSD too, and the fixed
tests pass. It ends in FAIL by the three red tests only, which are red on purpose. My other tests are green.
Not run: the full suite, the whole package `origintxn`, the lab.

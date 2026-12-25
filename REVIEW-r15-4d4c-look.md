# Review of r15 slice 4d-4c (bbcc224f), a second look

Independent durability review of `r15-one-order-4d4c` bbcc224f against 4d-4b on `main`
(cadde787): the conditions of 4d-4b, and the real transaction service over A's roles
(`internal/normalnode/run_service.go`) with A's own journal as its log, behind
`RoleConfig.runs`, which only tests set. My own attacks; the author's runs were not
repeated; no product code changed.

- Tests: branch `r15-review-4d4c-look-tests` (from bbcc224f),
  `internal/normalnode/review_4d4c_look_test.go`.
- Host: `vm` (`uname -n`).

## Verdict

**PASS with conditions.** 4d-4c may go to `main`, off.

| ID | Condition | Due |
|----|-----------|-----|
| E1 | The proof of "no history" has two halves, and the roles ask for only one. `runLog` reads this epoch's journals of this node. An earlier epoch's journals are in another directory and it does not see them: a run that was written there leaves the log of the next epoch empty (`TestLook4d4cTheLogBesideWhatElseIsOnTheDisk`). The look at the disk (`CheckEarlierData`) sees them, and so does the wait for every node; both belong to the client path. The roles ask for the client path's room (D1), not for its look: with a room and no planner `FirstWriteWait` is nil at once, no node is asked, and runs begin. In the product the two come together (`client.go`), so nothing is open today. Refuse runs without the look by name, as D1 does for the room, or let the log look itself. | 4d-4d, with Recover |
| B1 | `closure.release` waits, with the lock of the Replication, for the service's barrier goroutine. A cache domain whose `Hold` does not end with its context holds the install, and everything that needs that lock, for as long as it is silent (`TestLook4d4cAnInstallBesideABarrierThatIgnoresItsContext`; the rule that `Hold` honours its context is written down, nothing enforces it). The late word is harmless: the one who asked has heard INDETERMINATE by then, and nothing is written or shown on it. So either the release need not wait for that goroutine, or the first real domain is shown to end with its context. | before a daemon builds a cache domain for runs |
| H1 | `sequencer.Held` names whoever has the service's lock now, not the caller. A call through the handle from a second goroutine is taken while the service has the lock (`TestLook4d4cTheHandleInASecondGoroutine`), and refused at any other time. That is as exact as a mutex allows, and far narrower than 4d-4b (L1 is met). What is left is the service's own rule that each call into the Machine comes under its lock; say so at `Held`, and keep the handle unexported outside the service's config. | 4d-4d (a comment and no new holder of the handle) |

## The conditions of 4d-4b

- **P1** met: the pins go in one step with the mark, and under the stream lock behind
  the fence. **A test that catches the mutant each time exists**:
  `TestLook4d4cAPinBetweenTheTwoStepsOfARelease`. The window has no hook, but a
  `sync.Mutex` hands itself to a waiter that could not get it for a millisecond. The test
  holds the stop's lock while a step of the Machine waits, then unlocks and releases at
  once; the release has 200000 pins to drop, which takes milliseconds, so the step asks
  for the hand-over and gets the lock between the two steps of a two-step release. With
  the two-step release put back in the working tree, only to try the test, it failed in
  30 of 30 runs and in 10 of 10 under `-race`, each in the first round; the old test
  with 20000 rounds passed against the same mutant in that run. With the one-step release
  no order of the two leaves a pin, so the test cannot fail for timing. It skips on one
  processor.
- **D1** met: an install with runs and no room is refused.
- **L1** met, see H1.
- **C1** met for a barrier that ends with its context and for a reader that stays (the
  author's tests); see B1 for one that does not.
- **D2** met: one list of domains goes to the view, the gate, the barrier and the
  verifier.

**My file `review_4d4b_look_test.go`:** the new expectations are right. Three tests held
facts of 4d-4b and now ask for the cure (the ledger refuses a call that names no holder;
no pin stays; an install without the room is refused). The sweep compares the service
itself instead of a counter, lets the net settle before it changes `lose`, and also takes
`ErrNotReady` as the error of a message for a session that the install ended: all three
are sound.

## What was attacked, and what held

1. **`runLog` as the proof of no history.** Own journal with a run: found (author).
   Earlier lifetime of this epoch with a run: found. An earlier journal that does not
   open (a file that is no frame): the chain is refused and the journal is named; a torn
   one is refused the same way, since `Earlier` hands out only journals that open, and
   `newChain` takes its error as a refusal (read). A name beside the journals that is no
   journal: refused. Trimmed: refused (author). Set aside: the frame that was cut was
   never synced, so the engine never had it (read). A journal that appears between the
   look and the install: the look is in the build of the closure, inside the install,
   under its locks, and only this process writes journals of this node, each lifetime its
   own; a copy put there by hand afterwards is not seen (read, not run). Foreign: frames
   of this node as a replica are other streams and no history, which is right as long as
   A's gate refuses runs of other nodes. An earlier epoch: E1.
2. **`closureRuns.look` inside `drive`.** Every caller of `drive` holds no lock: the
   carrier's worker (`enqueue`, `accept`, `cancel`, `deliverPhase`, `Said`, each after
   its `Sequence` or `Locked` returned), the look at the holder (after `clientClosure`
   gave the Replication's lock back), and the snapshot gate's own goroutine, beside
   which runs are refused. The gate reads the result through an atomic pointer under the
   stream lock. An install never waits for one of these callers while it has its lock.
   Two callers may store an old error over a nil; the next look asks again. Run: my
   stress of 4d-4b (an install beside a driven run) passes with it under `-race`.
3. **`sequencer.Held`.** After the lock: refused. Beside a foreign `Sequence`: refused.
   Second goroutine while the service holds: taken (H1). A turn keeps the handle's
   function, not a token, so a turn kept after its run names nobody once the lock is free.
4. **An install that ends the service while it waits.**
   `TestLook4d4cAnInstallThatEndsARunAtEachFrame`: an install of another authority
   behind each number of frames of a run, 81 cuts. Every asker got an answer; COMMITTED
   only where A's view showed the rename before; never REJECTED (the grant is written
   before the first frame leaves); 18 cuts hit the barrier with the view shut; a request
   behind the release was never COMMITTED. A barrier that fails
   (`TestLook4d4cABarrierThatFails`): PENDING, nothing shown, the same request again
   holds the barrier again and commits. A word that its proof does not take
   (`TestLook4d4cABarrierWhoseWordIsNotProved`): the service fails closed, the asker
   hears INDETERMINATE, the view shows nothing. A barrier that ignores its context: B1.
5. **The wait for every node.** The author's test, not repeated. The result stays once
   it was nil, as for writes ("once a node said it"), and belongs to one closure; an
   install of another authority builds a new one. Without the client path it is empty: E1.

## With runs off

Read every changed line of today's paths. `drive` returns before `look`; `close` and
`letTrim` do nothing on nil; the view gets a nil list of domains as before; the Machine's
own `place` and `SubmitRun` use `context.Background()` as before; `fsservice` changed in
comments only; `AttachRoles` sets one pointer. No byte, no order and no lock differs.
`runs`, `runsConfig` and `runDomain` are unexported, no product code sets them, and no
key, flag or file reaches them.

## 4d-4d: order, and one slice or two

Two slices.

1. **4d-4d: `Recover`, then phase cuts in `PublishedLog`.** Both are A's side and both
   are about what survives. Recover first: today a restart of A over a run is refused,
   and a decided COMMIT stays unshown; E1 belongs here. Phase cuts next, in the same
   slice, because a recovered A publishes behind phase slots at once, and until the
   manifest can name such a cut every read behind a transaction is refused or old.
2. **4d-4e: B's ordinary role for A's own writes, then who asks the service.** B's
   ordinary role changes an inbound path on B that today's daemons have, so it wants its
   own look at "off is as before". Who asks comes last: it is the one part that makes the
   service reachable, and it should find a service that survives a restart and whose
   results can be read.

## Seen, no condition

- One word of a cache domain that is not proved ends the service for the authority. That
  is the safe side; with Recover it should not need a new authority.
- A rename that A's view showed already can still be answered INDETERMINATE if the role
  goes before the answer. That is no wrong answer.

## Not checked

The full suite and the lab (quick set only); real sockets; a real torn tail on an
earlier journal beside the service (read only); more than one volume; a journal copied in
by hand while the daemon runs; the barrier of a real front end; Recover, which does not
exist yet.

## Quick set

`python3 tools/quickset.py origin/main`, once:
`RESULT PASS quick set of a9b00bdf against daaacd0e, 361 s`. It is over the five minutes
because the branch is compared with an older `main` and carries 4d-4b's packages too.

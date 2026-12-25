# Review of r15 slice 4d-4g, parts 2b to 2h

> **Summary (not normative; the text below decides).** The later looks at part 2 of slice
> 4d-4g, continued from [REVIEW-r15-4d4g.md](REVIEW-r15-4d4g.md) (part 1 and part 2). Read it
> for the verdict on a commit and for the conditions that are open.
> Sections: 2b (7753c27b, the release under B's right), 2c (0fbd3715, A1 and H1, text of
> part 9), 2d (709cdafc, F1 and G1; BLOCK, lifted in 2e), 2e (8c6fdb84, B1 and B2), 2f
> (e8ae0f48, K1, X1b, X2b), 2g (2101cdd7, slice 3a: the recovery reads an own write), 2h
> (bb51bb23, slice 3b: the successor's images take the own writes; K2).
> **Open at the end of 2h:** Z1 and K3 (both before a daemon sets `OwnWrites` or makes a
> write of A's own; Z1 at the latest with slice 3c), P3 (rule text in part 9, item 4;
> built with slice 3c). K2, Y1 and Y2 are cured, X2c is met by the text (2h).
> **Of part 1:** S1 was cured before part 2 (on main with part 1). M1, R1 and R2 were
> cured by part 2 and looked at there. T1 (what no test shows: `RESULT_ACCEPT`, the
> certificate at B, the limit of eight frames) was due with part 2, which brought tests
> of all three; I did not hold part 8's list against T1 line by line.
> **Of part 2:** A1 and H1 are cured (2c), Q1 is cured (2b).
> **Of 2b to 2f:** F1, G1 (2d), B1, B2 (2e), K1 (2f) are cured; W1, X1, X1b, X2, X2b, X3
> are met by the text.

# Part 2b: the release under B's right (7753c27b)

Subject: `r15-one-order-4d4g2` 7753c27b, only what changed since 842abaf2 (dd5b1172 and
7753c27b). Tests: branch `r15-review-4d4g2b-tests`, file
`internal/normalnode/review_4d4g2b_test.go`. No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** The merge need not wait for either. **Q1 is cured**: my test of it
now reports that the seal has no frame twice and the role keeps the slot.

| | What | Due |
|---|---|---|
| F1 | Two releases at once lose a receipt. The second notes the receipt again, hears `ErrState` from the role ("it went meanwhile") and drops the receipt, which is the first one's. The slot is then neither in the role nor in the receipts. Only the catch-up releases, one step at a time, so it needs a second caller. | Before anything but the catch-up's step calls the release; at the latest with part 3 |
| G1 | A stopped A answers B's acceptance with an error, which ends the session with B. A stopped B says nothing and keeps the session. With `OriginChoice` not stopped the origin sends again on each new session. | Before a daemon makes a write of A's own |

A1, H1 and P3 of part 2 stay open with their due times.

## A stop, a drain, a D4 and a seal between the steps

The steps: the role is read; B's disk is asked, with no lock and no right; then the right,
then B's lock, the seal looked for, the receipt noted and the role's release, in one step.

- **A stop or a seal** before the release and inside the question to the disk: the author's
  tests. Read: both are asked where the role forgets, and nothing can come between the
  receipt and the release, which are under one lock.
- **A drain** waits only for the step that forgets, which asks no disk.
- **D4** before the release, inside the question to the disk, behind the release and behind
  a stop: lost each time, the same frames (`TestLook4d4g2bD4AroundARelease`). `Holds` is
  of the order, which a release does not change.
- **Behind a stop** a second release changes nothing, and a repeat of a slot that B let go
  is not answered. The seal then gives no frame twice.
- **A receipt without a release:** if the role refuses, the receipt is dropped under the
  same lock. **A release without a receipt:** only F1.
- **Lock order:** the right, then B's lock, then the Recipient's; the same order as
  `ownStep`. The seal and the watcher of the stop take B's lock without the right, and none
  waits for a drain inside it. `VerifyCoverage` reads `onDisk` under B's lock and no disk.
  No cycle.
- A release by any other way than `forget` finds `onDisk` empty and is refused: closed.

## A's side inside c.sequence

`TestLook4d4g2bAStoppedAKeepsNothingOfBsAcceptance`, for `PREPARED_ACCEPT`, `COMMIT_ACCEPT`
and `RESULT_ACCEPT`: with `SequencerGate` stopped A keeps no frame of evidence more, the
write is not shown and the origin has no reply. The call returns the stop as an error (G1).

## The two tests of 6f-2 and the lists

- `TestAStoppedMemoryTakesNoOwnWrite` and `TestDrainWaitsForAnAnswerToAnOwnWrite`: their
  bodies are as before. Only the two places of the result changed: certificate and result
  are A's own now, held back on the wire, where the test made them by hand. They prove what
  they proved, on real frames.
- `TestWhoAsksTheStreamOfA`: `ownAccepted: c.sequence` and `stepOwn: machine.Choose`,
  `machine.Protect` are under "under the right". Right.
- `TestWhoShowsACut`: `VerifyCoverage: memory.Coverage` is a type name and no view. Right.
- `TestWhoRunsTheService`: `forget: p.Writes` has the right; `release: p.Writes` and
  `releaseOwn: partners.of` read. Right.

## Not checked

- The author's runs. A stop exactly between the right and B's lock in `forget` by a test:
  read only (the right is held, so a drain waits for the step).

## Runs

- `python3 tools/quickset.py origin/main` on 7b44ef2f: `RESULT PASS quick set of 7b44ef2f against b4bb6c40, 248 s`.
- My tests under `-race`, three times: ok. golangci-lint 2.16.0, strict, on
  `internal/normalnode`: 0 issues.

# Part 2c: the cure of A1 and H1, and the text of part 9 (0fbd3715)

Subject: `r15-one-order-4d4g2-a1h1` 0fbd3715 against 7753c27b. Tests: branch
`r15-review-4d4g2-a1h1-tests`, file `internal/normalnode/review_4d4g2_a1h1_test.go` (it has
the tests of part 2b merged in). No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** **A1 and H1 are cured**: my tests of part 2 report that A goes
on behind all 8 cuts, and that the new session lives. None of the conditions holds the
merge up. F1 and G1 of part 2b stay.

| | What | Due |
|---|---|---|
| W1 | Part 8, item 6 says of `RestartWait`'s own slot "no path known leads there". One does: a stop of A's right to choose (`OriginChoice`, 6f-2) in the middle of an own write gates the origin for good, and A then names the slot (7 of 8 cuts). The code is right; the sentence is not. | With the next change of part 8, at the latest with part 3 |
| X1 | Part 9, item 2, "no choice anywhere: the grant has no effect". With A's disk not readable and a B that lost its roles (a new launch), an answered own write has no choice anywhere either: it was in B's RAM. Item 5 refuses a lost B only "with a result in A's journal". The rule must refuse by name when neither A's journal is read whole nor B's seal is whole, and say what B's disk copy counts for then. | In the text, before the code of part 3 begins |
| X2 | Part 9, item 4: the pin of B's copy is "the oldest own slot that B released", and the receipts go with B's launch. The text does not say how a new launch of B knows the pin. It must be durable, or a new launch trims nothing of A's stream until a checkpoint or a successor frees it. | In the text, before the code of part 3 begins |
| X3 | Part 9, item 3 says "never in both and never in neither". With two releases at once it is in neither (F1). | With F1 |

## A1: A's own origin is kept with A's closure

- My test of part 2: behind 0 of 8 cuts A stands still (before: it stood behind those
  with a grant).
- `TestLook4d4g2cInstallsOnAAndBInTurn`, at each of 7 cuts: two installs on A with
  nothing between, sessions again, one on B, one on A. A's origin is the same object, B's
  roles are the same, the write has its reply and is shown or has no grant and is not
  shown, the next own write and a write of C go through, and A names no wait.
- Read: `keepsOwnOrigin` needs runs, the same hash for origin and closure, and a closure,
  which only A has. An install of another authority and every node without runs go the
  old way. `reset` has the lock around the question and the release.

## H1: a handed-over message belongs to its session

- My test of part 2: a control message of an ended session ends no session now.
- A grant or a certificate carries the header of the moment of the hand-over, and is
  asked first, before the frame is looked at.
- What a dropped grant leaves: the Machine's slot is open and the origin has no grant.
  `TestLook4d4g2cAGrantThatWasDroppedWithItsSession` makes that state. On the next
  session the origin cancels, A declines the slot, the write has its reply with no effect
  and is not shown, and the next own write and a write of C go through. No slot stays.
- A message of the session of now whose step fails ends that session: `fail(m.session())`
  names the right one, where it asked for the header of now before.

## RestartWait's own slot

- `TestLook4d4g2cAStopOfTheOriginInTheMiddleOfAnOwnWrite`: before the stop A names no
  wait; behind a stop of `OriginChoice` it names the slot exactly when the Machine has
  one open (7 cuts), and nothing when none is (1 cut). Never a wait without a slot, never
  an open own slot behind a gated origin without a wait.
- It reads what the last look at the holder noted. Between two looks it is one look old,
  and inside a look it is empty for a moment. Both err to "no wait"; the next look
  corrects it. Only `checkSlotHolder` looks.

## Part 9 against what is built

- Item 3 (Q1) is what 7753c27b does: see part 2b. Its last line is of part 3.
- Item 2 keeps the slot rule: a choice that B's seal lacks was accepted by nobody, so
  nobody was answered; taking A's durable choice as written is the safe side for a
  COMMIT that a reader may have seen. `Recovered.Volatile` and the refusal "ordinary
  operation" exist as named. X1 is its one hole.
- Item 4 (P3) names who keeps B's copy, its two ends, its room and its refusal. X2.
- Item 5 keeps part 8, item 5 for everything else. Item 6 lists the tests; none exists,
  as said.
- The Parts table and `docs/Index.md` have the new part; 79 lines, no summary needed.

## Not checked

- The author's runs. A second seal giving the same frames (item 3) by a test.
- Part 9 has no code; items 1, 2, 4 and 5 are judged as text only.
- Nothing in a daemon reaches this: unchanged from part 2 (`runs` has no setter).

## Runs

- `python3 tools/quickset.py origin/main` on 149747ed: `RESULT PASS quick set of 149747ed against b4bb6c40, 167 s`.
- My tests under `-race`, twice: ok. golangci-lint 2.16.0, strict, on
  `internal/normalnode`: 0 issues.

# Part 2d: F1 and G1, and the texts of W1, X1, X2, X3 (709cdafc)

Subject: `r15-one-order-4d4g3`, 149747ed..709cdafc. Tests: branch
`r15-review-4d4g3-tests`, file `internal/normalnode/review_4d4g3_test.go`. No product code
changed. Host: `vm`.

## Verdict

**BLOCK for the merge**, for one reason that is small to cure: the package
`internal/replication/sequencer` is red on this branch (B1, B2). The quick set found it:
it is the first one of this series that has the sequencer among the changed packages.
The slice itself holds: **F1 and G1 are cured**, W1 and X3 are met by the text, and the
other conditions do not hold the merge up.

| | What | Due |
|---|---|---|
| B1 | `TestWithoutRunsTheMachineIsTheOneBefore` fails since 709cdafc: the state that the transcript notes is 392 bytes where it was 380, from line 3 on. The new field `Holder.Run` is in what the test prints of `Machine.Holder()`. Passes at 76f36324. | Before the merge |
| B2 | `TestAFailedSyncInARun`, `TestCrashesInTheRunOfASuccessor`, `TestACrashInARunOnRealFiles`, `TestAFirstRunSaysWhyItWaitsAtTheGate` fail, and `TestTheServiceDiesAndItsSuccessorGoesOn` hangs until the package's time is over. First red at 8d995511 (part 2, the certificate before the result): the harness of these tests builds its `orderwire.End` of A without `Config.Frame`, and A's result is then refused with `ErrNoCertificate`. Green at the merge base b4bb6c40 and on main af8560b3, which does not have part 2. The one End of the product has `Frame`. Cure the harness, or say in the rule what an End without `Frame` does with a result; no test weakened. | Before the merge |
| K1 | With only A's right as the sequencer stopped, in the middle of an own write: the slot is open, the client waits on, and `RestartWait` names nothing (7 of 8 cuts). It names the slot only when the right to choose is stopped too. A right does not come back, so nobody here ends that slot either. A takeover stops both; one that ends between its two stops leaves this. | Before a daemon makes a write of A's own |
| X1b | Part 9, item 2, "unless that copy ends at a frame behind which A granted nothing more": the text names nothing that proves it. Without A's disk and B's RAM only A's own word of its issued grants could (its answer to the takeover, of the same launch). Name the proof, or drop the exception; until then it is never true. | In the text, before the code of part 3 begins |
| X2b | Part 9, item 4: what a new launch of B keeps pinned is bounded "by the room of B's copies". That is no number in this text, and no number is named where it points. Name the limit (bytes or frames, and whose setting), and the refusal's name. | In the text, before the code of part 3 begins |

## G1: a stopped A keeps the session

`TestLook4d4g3AStopASessionAndANewStop`, behind each of 8 numbers of frames: the stop of
the sequencer, a new session, a second install, then the stop of the right to choose.

- The session with B lives behind the stop, and no carrier has an error at any step.
- **B's room does not fill:** B holds at most the one slot, at most its three frames, and
  no more than `ownWaiting` early ones, also behind a new session and an install.
- An install gives a stopped A no right back; what A says is the same before and behind.
- **Behind both stops nothing waits for ever:** the one at A's origin hears of the stop
  (or has its reply), and A names a slot exactly when the Machine has an own one open.
- **Behind the first stop alone** the client does wait: K1. B waits for nothing: it sent
  its acceptance and holds the slot until a new authority, as the text says.

## The sweep of a stopped A

- `noteHolder` in `denyLeft` runs under the stream lock (`quiet`), where every step of
  the Machine runs too; `denyLeft` read and changed the Machine there before. So it reads
  at no moment when it may not.
- `TestLook4d4g3TheSweepOfAStoppedAAtOnce`: sweeps, `RestartWait`, B's acceptance and the
  two stops at once, 200 times with `-race` under load: no race, no error, and at the end
  a slot is open exactly if A names one.
- The list: `noteHolder: machine.Holder` under "builds it, or tells" is right. It
  changes nothing of the stream, and one of its two callers has no right.
- `Holder.Run`: read; `ownWait` skips a run's slot, whose wait is the service's.

## F1: many releases, a seal and D4

`TestLook4d4g3ReleasesASealAndD4AtOnce`, 200 times with `-race` under load: releases, one
seal, D4 and repeats of A's results at once over three slots.

- D4 says lost each time. A repeat is answered, or refused by name behind the seal.
- Each slot is in the role or in the receipts, never both or neither.
- The seal gives each frame once and the choice of each of the three slots once. **A
  second seal gives the same frames** (not checked in part 2c). Behind the seal a
  release moves nothing.
- Read: the step asks the role again under B's lock, so a receipt is noted only for a
  slot that is there, and only that step can take it back.

## The texts

- **W1:** says the path and that the wait is one look old. Met.
- **X3:** item 3 holds for any number of releases. Met.
- **X1:** says what I asked: neither whole is no proof, refused `UNAVAILABLE` by name,
  B's disk copy counts up to its synced prefix, no operator's word empties the slot. Its
  one exception has no proof: X1b.
- **X2:** says what I asked: a new launch does not know the pin, so it trims nothing
  until a checkpoint or a successor frees it; more than the old pin, never less; the
  status names it. The bound is not a number: X2b.

## The red package, and what I missed

B2 is of part 2 and I did not find it there. My report of part 2 says that I looked at
the change in `orderwire` for callers other than the slice; I looked at the product's
callers and not at the Ends that the sequencer's tests build, and no quick set since had
that package among the changed ones. Found by: the quick set on ff16d7a0, then each test
alone at b4bb6c40, at each first-parent commit up to 7753c27b, at 76f36324, at 709cdafc
and on main, in worktrees of their own.

## Not checked

- The author's runs. A takeover's own order of the two stops (K1 is made by hand).
- Parts 8 and 9 beyond the lines that changed.

## Runs

- `python3 tools/quickset.py origin/main` on ff16d7a0:
  `RESULT FAIL quick set of ff16d7a0 against b4bb6c40, 369 s`. The only failure is
  `package internal/replication/sequencer` (B1, B2); every other part passed, with
  `internal/normalnode` and my tests among them. Not run again.
- The two tests with goroutines: 200 times each with `-race`, with three more such loops
  beside them on 4 CPUs: PASS in all four. golangci-lint 2.16.0, strict, on
  `internal/normalnode`: 0 issues.

# Part 2e: the cures of B1 and B2 (8c6fdb84)

Subject: `r15-one-order-4d4g3`, 709cdafc..8c6fdb84 (eb6cb257 and 8c6fdb84), only that.
Tests: `r15-review-4d4g3-tests` has 8c6fdb84 merged in; one line of my test asks
`Machine.RunSlot` where it read `Holder.Run`. No product code changed. Host: `vm`.

## Verdict

**PASS. The BLOCK of part 2d is lifted:** B1 and B2 are cured, and the sequencer's
package is green. K1, X1b and X2b of part 2d stay, with their due times.

## eb6cb257: an End without a frame store

- **Each caller that makes an End of A.** The product has one, `run_roles.go`, and it
  always gives `Frame`: there the certificate still goes directly before the result, and
  an End that has the store and not the certificate still refuses (`ErrNoCertificate`).
  The Ends of A without `Frame` are all in tests: the sequencer's two harnesses, and in
  `normalnode` `carrier_order_test.go` and my `review_4d2_look_test.go`. They get what
  they had before part 2. B's Ends send no result of A.
- **A result without its certificate at B.** B's memory role checks a result against the
  selection that it holds for the slot (`checkResult`: `Selected` must name B's own
  certificate reference). Without the certificate it holds none, so the result is
  refused whoever sent it. My test of part 2, `TestLook4d4g2AResultBeforeItsCertificate`,
  sends exactly that over the wire and is in the run below. So the safety is B's, as
  before part 2; the End's step is the order on the wire, and only the product's End
  owes it.

## 8c6fdb84: Holder as it was, RunSlot

- `Holder` has its two fields again, so the transcript of
  `TestWithoutRunsTheMachineIsTheOneBefore` is the old one.
- `RunSlot` reads one field of the Machine. Its one caller is `noteHolder`, which both
  of its callers reach under the stream lock: in `checkHolder`'s `c.sequence`, and in
  `denyLeft`'s `quiet`. It reads where `Holder` reads, in the same step.
- A run's slot is now not noted at all, where `ownWait` skipped it before: the same
  answer, and my test of part 2d agrees behind every cut.
- The list: `noteHolder: machine.RunSlot` under "builds it, or tells" is right; it tells.

## Runs, whole, on 4ded0fa8 (8c6fdb84 with my tests)

- `go test -count=1 ./internal/replication/... ./internal/origintxn/...`: all 11
  packages with tests ok; `sequencer` 293 s, `simtest` 239 s, `origintxn` 187 s,
  `receiver` 148 s, `origin` 44 s.
- `internal/simtest` does not exist in this repository; the simulation tests are
  `internal/replication/simtest`, which is in the run above.
- `go test -count=1 ./internal/normalnode`, the one other package that uses `orderwire`
  and `sequencer`: ok, 1057 s.
- No `-race` and no quick set in this look. golangci-lint 2.16.0, strict, on
  `internal/normalnode`: 0 issues.

## Not checked

- 8289f757 on main itself: I read eb6cb257 on the branch, not the commit on main.

# Part 2f: the cure of K1, and the texts of X1b and X2b (e8ae0f48)

Subject: `r15-one-order-4d4g3`, 8c6fdb84..e8ae0f48. Tests: `r15-review-4d4g3-tests`, file
`internal/normalnode/review_4d4g3_k1_test.go` (e8ae0f48 is merged in there). No product
code changed. Host: `vm`.

## Verdict

**PASS with conditions.** **K1 is cured** where the sweep runs; X1b is met; X2b is met but
for one name. Nothing here holds the merge up.

| | What | Due |
|---|---|---|
| K2 | The cure is in the sweep, and the node's look at the holder sweeps only at a node with the client path (`checkSlotHolder` asks `clientClosure`, which needs `resumes`). At an A with runs and without that path, a stop of the sequencer alone leaves what K1 was: the slot open, the client waiting, nothing named. Part 8 says "the sweep of a stopped A, which runs at each look at the holder" without that condition. Make runs need the client path, or sweep without it, and say which. | Before a daemon makes a write of A's own |
| X2c | Part 9, item 4 names the bound `Limits.PartnerPin`. Eight types here are called `Limits`; say whose it is. | With the code of part 3 |

## The stops in each order

`TestLook4d4g3K1TheStopsInEachOrder`: the sequencer alone, the origin alone, one behind
the other with a sweep between, and both at once with a sweep beside them; an own write
under way behind each of 8 numbers of frames; then the looks at the holder and a new
session.

- **No client waits on**, for the write under way or for the next one, in any order.
- **No client is told a result that the volume does not keep:** a reply with an effect
  only for a write that A's view shows, a reply without one only for a write that it does
  not show. In each order 1 cut ends with the result and 7 with the stop.
- **The operator** is told `WAITING(restart)` with the slot and the authority exactly when
  the Machine has an own slot open, and nothing else. Behind a stop of the sequencer the
  reason reads "the right to choose is stopped: the sequencer's right is stopped: ...
  sequencer-gate/... is closing"; behind a stop of the origin it names `origin-choice`.
  So the operator can tell which right went.
- The session with B lives and no carrier has an error.
- Both at once, 200 times with `-race` under load: no race, the same answers.

## The sweep and a right that stands

- `TestLook4d4g3K1TheSweepStopsNoOriginWhoseRightStands`: looks at the holder in the
  middle of an own write, with rights that stand and without rights at all, gate no
  origin; the write ends as without them and the next one is published.
- **A new right, read:** `stopOwnOrigin` asks the stream of the closure that was swept,
  which hangs on the right of that authority, and stops only an origin of the same
  authority. An install of another authority has a new closure, a new origin and a new
  right; the look sweeps the installed closure only. An install of the same authority
  keeps the stopped right, and so the stop. Not made by a test with a second authority.
- The origin is called outside the stream lock and outside the roles' lock; a second stop
  changes nothing. The list entry `stopOwnOrigin: serial.stopped` under "builds it, or
  tells" is right: it asks, and takes a right away.

## A restart behind the sweep

`TestLook4d4g3K1ARestartBehindTheSweep`, on a disk that loses what was not synced: the
sequencer stopped, the sweep, then A's power goes, behind each of 8 numbers of frames. 2
successors begin and 6 are refused by name for the own write (part 8, item 5). A
successor that begins shows the write exactly if its client was told a result. The sweep
writes nothing, so a restart finds what a power cut without it finds.

## Anything on with the default configuration

No. `stopOwn` is set and called only with `runs`, which still has no setter outside
tests. `Origin.Stop` has the one caller. Without rights the stream is never "stopped".

## The texts

- **K1's rule in part 8:** says what the code does (the stop outside the stream lock, a
  DECLINE still allowed, `RestartWait` names the slot), except for K2.
- **X1b:** the exception is gone, with the reason. Met.
- **X2b:** the bound is a number now: 64 MiB unless set, per authority, for both pins,
  with what B's receiver does at it (`Blocked`, nothing dropped) and the status
  `PIN_FULL`. 64 MiB is what the phase role's memory is in the code (`phaseMemory`), and
  `Blocked` is the receiver's answer at a cap. Neither `PartnerPin` nor `PIN_FULL` is in
  the code, as part 9 says of itself: text only. X2c.

## Not checked

- The author's runs. A takeover's own two stops (made by hand here).
- A sweep that meets an install of another authority at the same moment: read only.

## Runs, once, without `-race`, on be199a3c

- `internal/normalnode` in three parts by name: the 1153 names of `-test.list`, all
  different, split into 392, 372 and 389, each part run by its exact names. 1152 passed.
  `TestRetentionCompactsAnchors` failed once ("retention observation never matched", a
  wait of 120 s) while three parts and six more packages ran at once on 4 CPUs; alone it
  passed 3 times of 3. It is retention and has nothing of this change; I take it as load,
  and it is not proved to be only that.
- `internal/daemoncli` ok (960 s), `internal/recovery/transition`,
  `internal/replication/allorigin`, `origin`, `sequencer` (177 s) and `simtest` ok: these
  are all packages that use `normalnode` or `replication/origin`, their tests counted.
- The test with goroutines ("at once") 200 times with `-race`, three more such loops
  beside it: PASS in all four. golangci-lint 2.16.0, strict, on `internal/normalnode`:
  0 issues. No quick set in this look.

# Part 2g: slice 3a, the recovery reads a chosen own write of A (2101cdd7)

Subject: `r15-one-order-4d4g3`, e8ae0f48..2101cdd7. Tests: `r15-review-4d4g3-tests`, file
`internal/normalnode/review_4d4g3_3a_test.go` (2101cdd7 is merged in there). No product
code changed. Host: `vm`.

## Verdict

**PASS with conditions.** Nothing holds the merge up: the switch is off in every daemon,
and with it on no successor begins over an own write.

| | What | Due |
|---|---|---|
| Y1 | Not attacked, for want of a harness that makes such frames in the time of a short look: two different choices for one grant (A's journal against B's seal), a certificate of another authority, and own writes under two authorities one behind the other (in 3a no successor begins over one, so a second term cannot be made by the nodes). The code that meets the first two is the engine of before the slice, which the slice does not change. Tests of these at the level of `origintxn`, by the author or by a review. | With slice 3b, which lets a successor begin |
| Y2 | The author's gap stays in the author's tests: in each power-cut sub-test one cut is behind an answer. My test of two own writes closes it for 11 cuts (below); it should be in the product's tests, not only in the review's. | With slice 3b |

K2 and X2c of part 2f stay.

## An answered write that is read as nothing, as another one, or twice

- **On disks that keep, tear or lose at random** what was not synced, A's power cut at
  each of 11 syncs, alone or with B, with A's real end (the hand-over, B's acceptances,
  the certificate): the write is read once under its operation or not at all, an
  answered one as COMMIT with its result; a client that was told "no effect" is never
  read as COMMIT; two recoveries from the same evidence say the same. Some torn cuts
  are refused `UNAVAILABLE`, none begins over an answer.
- **Two own writes**, the first answered, the second cut at each of 11 syncs, alone or
  with B: the first is read each time, first, as COMMIT with its result; the second
  behind it in 5 of 11 cuts, with a higher slot and another grant; never three, never
  one twice. That is 11 cuts behind an answer for each variant (Y2).
- **X1 with a journal of A that is there and went back**: an answered write, then the
  newest k frames of A's journal gone, for each k up to all 60. With B's power gone too:
  refused `UNAVAILABLE` 60 times of 60. With B's seal: read as COMMIT once, refused 59
  times. Never "nothing read, a successor would begin".
- **B's seal changed**: each frame twice, and the copy twice: read once, as COMMIT with
  its result. Without the choices: refused, "a copy ... without the choice of a result".
  Without the results: read once with A's result. Of another holder: refused, "which
  was not its memory holder". No copy and B not ended: refused, "seal it, do not stop it".

## A write that was never answered and is read as answered

`OwnWrite` says what was chosen, not what was answered: a COMMIT that is durable at A
counts although no client heard of it, as part 9, item 2 has it. `Result` is set only
from a result frame of that grant, and a result is taken only behind the choice of its
grant (`decisions`). So "answered" is never said of less than a durable result.

## The refusals

- Each refusal that my tests met has a code (`UNAVAILABLE` or `UNSUPPORTED`) and says
  what is missing. `ErrOwnUndecided` is `ErrWaiting` with X1's sentence.
- **No path goes on over one.** `Recover` has three callers' worth of code: `fsservice`
  refuses a history with an own write by name (`OwnWritesRead`, `UNSUPPORTED`) right
  behind `Recover` and before any image; `normalnode` reaches `Recover` only through
  that; the third is the sequencer's test harness. `OwnWrites()` has the one reader.

## With the switch off: the same as before the slice

Read, line by line: `granted` is the loop that was in `choose`, with the same order of
its steps; the one new branch needs `evidence.OwnWrites`. `covered`'s new branch needs
`in.OwnWrites`. `ownWrites` adds only a chosen ordinary grant of A that is in the cut,
and with the switch off `granted` has refused every chosen ordinary grant before a cut
exists (the second `choose` of `resolve` leaves out a grant that has no choice). The
switch is `runsConfig.ownWrites`, set by tests only. The whole packages below hold the
earlier inputs.

## The summary block

It now says where the conditions of parts 1 and 2 stand.

## Not checked

- The author's runs. Y1. The sequencer's harness with the switch on beyond the author's
  test. `Recovered.Volatile` for an own write whose choice only A's journal has.

## Runs, once, without `-race`, on 2a299816

- `internal/normalnode` in three parts by name: the 1159 names of `-test.list`, all
  different, split into 394, 373 and 392, each part run by its exact names: all passed.
- The 16 other packages that use `fsservice`, `origintxn` or `normalnode`, their tests
  counted, all ok: `daemoncli` (1207 s), `fsservice` (1187 s), `storage/storagecrash`
  (363 s), `powercut` (350 s), `replication/sequencer` (172 s), `origintxn` (144 s),
  `nfsfront` (132 s), `replication/simtest` (106 s), `nfsfront/nfsdev` (96 s), `sim`,
  `checkpoint/closure`, `fuseadapter`, `nfsbudget`, `recovery/transition`,
  `replication/allorigin`, `replication/orderwire`.
- golangci-lint 2.16.0, strict, on `internal/normalnode`: 0 issues. No `-race` and no
  quick set in this look; my new tests start no goroutines of their own.

# Part 2h: slice 3b, what a successor shows over own writes; K2 (bb51bb23)

Subject: `r15-one-order-4d4g3b`, 2101cdd7..bb51bb23 (slice 3b cb54e2e5; K2 77507ac2; X2c's
text c39a1dae; Y1 and Y2 bb51bb23). Tests: branch `r15-review-4d4g3b-tests` (24da83a2, from
bb51bb23), file `internal/normalnode/review_4d4g3b_test.go`. No product code changed. Host:
`vm`.

## Verdict

**PASS with conditions.** In no history that I made was an answered own write lost or
shown twice, and none that was refused or never granted was shown. **K2, Y1 and Y2 are
cured; X2c is met by the text.**

| | What | Due |
|---|---|---|
| Z1 | The refusal of an own write behind an open transaction is still shown by no test, and neither is the order of `Recovered.Effects` in a test of its own package: no test in `internal/origintxn` names `OwnWrites` or `Effects`. I could not make the history (below). A test in `internal/origintxn` over evidence built by hand is the place: an own slot behind the claim of an open transaction, and own slots before, between and behind results under two authorities. | Before a daemon sets `OwnWrites`; at the latest with slice 3c |
| K3 | The sweep that the stop of a right starts drops its error (`_ = c.checkHolder(...)`, "its error is the next look's too"). At an A without the client path there is no next look, so there nobody hears it. Log it, or keep it for `RestartWait`. | Before a daemon makes a write of A's own |

P3 stays open with its due time.

## (1) The place of an own write among the transactions

Read: `place` is (number of predecessors folded so far, serial); a transaction stands at
its result's slot, an own write at its own; the sort is stable and both lists come in
order. An own slot between a claim and its result does not exist while a run holds the
Machine, and an own slot that is open holds it against a claim, so one place per effect
is enough. `Effects` is the only reader for the images; `Visible` has no other caller in
product code.

Attacked over A's real end (`TestLook3bOwnWritesBetweenTransactions`): rename, own write,
rename, own write, A's power cut at each of 110 syncs from the first own write on, alone
and with B. Each successor begins, gives the answered renames their answers again, does
the rest of the script behind the own writes, shows each answered own write and none that
was denied, withdrawn or without a grant.

## (2) `replayOwn`, a retry, and a cut in the middle

- A cut in the middle of the redo (`TestLook3bASecondTakeoverInTheMiddleOfTheStart`): two
  answered own writes around a rename, then the successor's own power goes at each of the
  30 syncs of its start, alone and with B. The next successor shows both, and the script
  goes on behind them. The images are built in RAM from the first baseline each time, so
  there is no half redo on a disk to meet; a redo done twice would not fit and would
  refuse the install, which never happened.
- A retry (`TestLook3bARetryOfAWriteThatWasNeverAnswered`): at each of 10 syncs of one own
  write, with A and B dark. Where the successor shows the write, the same request under
  the same operation gets no second grant, whether its client had an answer or not.
  Behind 4 of the 10 cuts the successor shows a write whose client had no answer: each had
  a grant and a durable COMMIT, which part 9, item 2 counts. That client's retry hears a
  repeat and not the first reply; the text says so as the default taken.
- The position: under a successor an own write's redo is projected over the rebuilt image,
  and the next recovery applies it at "the next slot" again. My third test and the
  author's two-authority test do that and the redo fits. I did not hold the successor's
  images bit by bit against A's last view.

## (3) The rule that is gone

`RecoverTransactions` has one caller, `recoverRuns`, and `origintxn.Recover` one, in
`RecoverTransactions`. Every history that 3a refused with `OwnWritesRead` now goes into
`Effects`: a COMMIT is applied, a DECLINE is nothing. The refusals before it (`granted`,
`covered`, `ErrOwnUndecided`, the contradiction) are unchanged and still come first, by
their names; my 3a tests pass with the changed helpers. With the switch off nothing is
read differently: `Effects` is then `Visible` in its old order, since results stand in
the order of their slots.

## (4) An own write behind an open transaction

Not made, in three ways:

- By nodes (`TestLook3bAnOwnWriteBehindATransactionThatIsOpen`): A's power goes at each of
  91 syncs of a rename, alone and with B; the successor begins, and an own write is asked
  for before anybody asks for the rename again; then the power goes once more. The next
  recovery went on 182 times of 182 and was never refused: the successor has ended the
  open transaction before it takes a write.
- By reading: under one authority the Machine's slot keeps an own grant and a claim apart.
- By changed evidence (`...ByChangedEvidence`): with the rename's last result taken out
  of every journal, copy and ledger, the recovery is refused, but by an older rule
  ("recovery evidence is missing: grant 96 is on the sealed disk of the sequencer and not
  in the ledger"). So a hole is not read as clean; the new rule itself is not reached.

Hence Z1. The rule is the safe side, and I found no way past it.

## (5) Y1, Y2 and the changed helpers

- Y1: met. `run_own_evidence_test.go` calls `origintxn.Recover` directly over a real own
  write's frames with one changed: a DECLINE in A's journal against B's COMMIT and a
  result of another authority are both `ErrContradiction`; own writes under two
  authorities are read in order, twice the same, and the next successor shows both. "A
  certificate of another authority" is tested as a result that names another authority's
  slot; a forged certificate of B is still mine from 2g (`...BsSealChanged`).
- Y2: met by `TestTheRecoveryReadsTwoOwnWritesAtEachPowerCut`, read, not run.
- `lookOwn` now returns the history's own writes, "began" is "none was read", and a
  refusal comes back by its own error: that is what my tests ask, except that they no
  longer show that no successor begins over an own write, which is the rule that went.
  `lookSay` prints the redo by value, so two recoveries are compared with it. Both right.

## K2 and X2c

- `TestLook4d4g3K1TheSweepNeedsTheClientPath` now logs "K2 is cured".
- `TestLook3bK2TheStopsWithoutALook`: at an A with runs and without the client path, and
  with no look by the test, the sequencer's right alone, the origin's alone, both in each
  order and at once, at each of 8 cuts of an own write. No client waits on, none is told
  a result that the view does not keep, and A names an own slot exactly when one is open.
  "At once" 200 times with `-race`, four loops side by side: PASS.
- Read: `sweep` is set where `closureRuns` is made, the only place; `watchRights` returns
  early without rights, so nothing runs with the default configuration. The sweep is the
  watcher's own goroutine and takes the stream lock behind `gate.Close()`. It uses
  `time.Now` and an hour: on a closure whose `sequence` still goes it is one ordinary
  look, and with a client whose clock is not `time.Now` (tests) `hold.since` then mixes
  two clocks. No effect found.
- X2c: the text now says whose `Limits`: the node that is B, as it started. Met.

## Not checked

- The author's runs; whole packages and the quick set (not asked for this look).
- The successor's images bit by bit against A's view; more than one volume in
  `replayOwn`; `fsapi.NoSpace` at the last sequence; `Recovered.Volatile` with own writes.

## Runs

My seven tests once without `-race`: pass (the five first in 95 s). golangci-lint 2.16.0,
strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.

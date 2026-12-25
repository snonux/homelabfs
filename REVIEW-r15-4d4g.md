# Review of r15 slice 4d-4g, part 1: B's ordinary role for A's own writes

> **What:** an independent durability review of `r15-one-order-4d4g` 43c39e77 against
> `origin/main` 9f30847e. **Verdict:** PASS with conditions S1, M1, R1, R2, T1.
> **Sections:** Verdict; Findings; What held; Nothing in a daemon reaches it; The tests
> that changed; Rights (ad5 6f-2); Not checked; Runs. Tests: branch
> `r15-review-4d4g-tests`, file `internal/normalnode/review_4d4g_test.go`. No product code
> changed. Host: `vm`.
> **Part 2** (below, at the end): `r15-one-order-4d4g2` 6e767606 against ba69f72f, A's end,
> the release and the seal. PASS with conditions A1, Q1, H1, P3. Tests: branch
> `r15-review-4d4g2-tests`.
> **Part 2b** (at the end): 7753c27b, the release under B's right. PASS with conditions F1,
> G1; Q1 is cured. Tests: branch `r15-review-4d4g2b-tests`.
> **Part 2c** (at the end): 0fbd3715, the cure of A1 and H1 and the text of part 9. PASS with
> conditions W1, X1, X2, X3; A1 and H1 are cured. Tests: branch `r15-review-4d4g2-a1h1-tests`.
> **Part 2d** (at the end): 709cdafc, F1 and G1 and the texts. BLOCK for the merge: the
> sequencer's package is red (B1 of this slice, B2 of part 2). F1 and G1 are cured;
> conditions K1, X1b, X2b. Tests: branch `r15-review-4d4g3-tests`.
> **Part 2e** (at the end): 8c6fdb84, the cures of B1 and B2. PASS; the BLOCK of part 2d is
> lifted. K1, X1b, X2b stay.
> **Part 2f** (at the end): e8ae0f48, the cure of K1 and the texts of X1b and X2b. PASS with
> conditions K2, X2c; K1 is cured where the sweep runs.

## Verdict

**PASS with conditions.** Part 1 may go to main, off. No client is answered for an own
write, and after a power cut nothing of one counts: I found no way around that. One
sentence of the spec is not held by the code (S1).

| | What | Due |
|---|---|---|
| S1 | A sealed B still takes a new slot of the ordinary role. Part 8 item 4 says that it refuses. | Before part 2 (A's end), or the sentence of the spec is changed with a reason; in any case before part 3 reads an ordinary chain |
| M1 | What B's ordinary role holds is never released: the kept role has no coverage verifier, and nothing calls `Release` for it. The room fills over the life of the process, and B then refuses each own write for good. | With part 2, which makes results come; with a test of the limit |
| R1 | DURABLEs that wait for their frame are never forgotten. Eight that name frames which never come make B refuse each DURABLE that overtakes its frame, for the life of the process. Needs an A that is wrong. | With part 2 |
| R2 | A fragment forgets the choice that B keeps, also a repeat that B answers as before. Behind it the DURABLE waits, and B neither answers nor refuses until the session ends. | With part 2 |
| T1 | The spec's list of what no test shows is shorter now (below); `RESULT_ACCEPT`, the certificate at B and the limit of eight frames stay unshown. | With part 2, which makes them reachable |

## Findings

**S1.** `KeptPartners.Seal` ends the phase role and tells A that B is lost. It does not
lose the order: `memory.OneOrder.Lose` is called only for an order that was made again. So
a fragment that A sent before it heard is prepared and answered behind the seal, and so is
the choice (`TestLook4d4gASealedBBehindAGrant`: two acceptances). The author's
`TestALostBRefusesAsOwnWrite` returns before it comes there, because A hears first. In
part 1 this costs nothing: the seal gives nothing of the ordinary role, and a chosen own
write is refused by the recovery. It matters as soon as a seal is taken as all that B held.

**M1.** `KeptPartners.For` refuses a config with a coverage verifier, and `Release` needs
one. `client_release.go` releases A's recipient only. In part 1 no own write gets a result,
so nothing could be released anyway.

**R1.** `partnerWrites.early` is cleared by nothing: not by a fragment, a session or an
install (`TestLook4d4gEightDurablesThatWaitForEver`). With the frame first B stays well.

**R2.** `partnerWrites.keep` clears the frames for every fragment before `Prepare` has
looked at it (`TestLook4d4gAFragmentAgainBetweenTheChoiceAndItsDurable`). The choice sent
again ends it. A well A sends a fragment twice in one session only if a resume races a
grant; I did not build that race.

## What held

- **An acceptance that B cannot keep.** A new session and a second install of the same
  authority find the role with what it holds. A frame or a DURABLE on a session that ended
  is refused, not READY, and changes nothing. A restarted B is another launch: it is not
  the authority's partner and takes nothing. A new epoch is a new authority and a new
  role. All of it is RAM, and item 5 says so.
- **A DURABLE before its frame** waits, is not answered, and is answered when the frame
  comes; both again are answered as before, nothing is held twice.
- **The session ends before A's DURABLE:** the origin says so, the slot stays as on the
  disk, and the next session brings all of it again; B takes it then.
- **Power cuts on disks that keep or tear** what was not synced, of A and of both, at each
  sync: the successor begins without the write or is refused; it never shows it.
- **Two roles, one order.** Read: both admit through one `OneOrder` under one lock; a phase
  frame is taken by the carrier before `Replication.Data` sees it, so neither role answers
  for the other. A certificate is B's ordinary role's only if its choice was made by A.
- **A fragment of another stream, creator or revision.** Creator and origin are checked
  against the sender; the grant's authority hash and sequencer against the installed one.
- **A counts B's answer once.** A repeat gives the same bytes; the acceptance names its
  target frame.
- **No lock over a send.** The answer is sent outside B's lock and outside the
  Replication's. It is sent from the carrier's receive worker, as the phase role does.
- **A cut of a transaction between two own writes** cannot be built in part 1: A's own
  slot stays open, and the Machine grants nothing behind it.

## Nothing in a daemon reaches it

`RoleConfig.runs` is unexported and has no setter. The one `RoleConfig` built outside
tests is in `internal/daemoncli/replserve.go`, another package. `partnerOf` returns
"not mine" without runs, before it looks at the session, so `Data` and `Control` go the way
they went; the only difference is one more lock and unlock of the Replication.

## The tests that changed

`TestCertificatesGoBeforeAnOwnGrantToB` (about 100 lines less):

| Assertion that went | Where it is held now |
|---|---|
| A gives one grant for its own request | `runWorld.own`, which the test calls |
| What goes to B: certificates, fragment, DURABLE | kept, same list |
| The slot is `Staged` behind the grant | kept |
| On the next session the same goes again, and nothing behind it | kept, with the choice in the list |
| B ends the session before A's DURABLE: the origin says not READY | nowhere in the author's tests; now `TestLook4d4gTheSessionEndsBeforeAsDurable` |
| B refuses A's own fragment | the rule changed (part 8). For a B without runs nothing shows it; by reading the path is as before |

`catchup_review_test.go`, `checkpoint_lease_test.go` and `checkpoint_test.go` (four
places): each receive now names its error. No assertion went; three fail as before if the
channel answers, and the fourth only logs.

## Rights (ad5 6f-2)

Places where B's right as memory holder must be asked, and nothing asks today:

1. `Replication.partnerData`, before `Prepare`: a `PREPARED_ACCEPT` is a promise.
2. `KeptPartner.asserted`, before `Choose` and `Result`, on both ways to it: from
   `partnerDurable` and from `partnerData` when the DURABLE came first.
3. `Replication.answerOwn`, before the send, also for a repeat that is answered as before.
4. `roleState` where it calls `KeptPartners.For` at the install (`run_roles.go`): a role
   whose right is missing is not built, and the kept role outlives installs as rights do.
5. `KeptPartners.Seal`: whoever seals ends these too. That is S1.

## Not checked

- normalnode whole and the author's quick set on 43c39e77; the full race suite.
- `RESULT_ACCEPT` and A's certificate at B, and the limit of eight frames.
- A registry revision other than the installed one, by a test: read only.
- The room limit by a test (M1 is from reading).

## Runs

- `python3 tools/quickset.py origin/main` once, on c0a35208:
  `RESULT PASS quick set of c0a35208 against fda38c89, 187 s`. The last test was added
  after it and ran alone.
- My tests under `-race`: ok. golangci-lint 2.16.0 with
  `--max-same-issues 0 --max-issues-per-linter 0` on `internal/normalnode`: 0 issues.

# Part 2: A's end, the release and the seal (6e767606)

Subject: `r15-one-order-4d4g2` 6e767606 against `origin/main` ba69f72f. Tests: branch
`r15-review-4d4g2-tests`, file `internal/normalnode/review_4d4g2_test.go`. No product code
changed. Host: `vm`.

## Verdict

**PASS with conditions.** Part 2 may go to main, off. I found no reply before B's
`RESULT_ACCEPT`, no `RESULT_ACCEPT` without the certificate, and no seal that gives less
than B acknowledged. One thing makes A stand still (A1).

| | What | Due |
|---|---|---|
| A1 | A second install of the same authority on A in the middle of an own write leaves the slot open for good: the install builds a new origin, which knows nothing of it. A then grants nothing, to itself or to C, and `RestartWait` names nothing. | Before a daemon makes a write of A's own, or `runs` goes on |
| Q1 | A seal in the middle of a release gives the slot's choice twice, and the role lets the slot go behind the seal. The rule says that a sealed B releases nothing. Nothing is missing. | With part 3, which reads what a seal gives |
| H1 | A handed-over control message of an ended session ends the session that A's origin has now, not its own. A handed-over grant or certificate carries no session at all and is taken under the one of now. It costs one session. | Before a daemon makes a write of A's own |
| P3 | A released slot is the choice in B's RAM and the rest on B's disk. Nothing says yet who keeps that copy on B's disk until a recovery has read it. | With part 3 |

M1, R1, R2 and S1 of part 1 are met. T1 is met but for a power cut of B alone at each step.

## Findings

**A1.** `TestLook4d4g2ASecondInstallOnAInTheMiddleOfAnOwnWrite`: behind each of seven
numbers of frames the old origin is gated ("role state released") with its grant, its
write is not shown, the next own write stays a request, and a write of C is not shown
either. Only behind the whole write A goes on. Two installs on B at each step are well, and
so is a session that ends (the author's test). A run of A's own ends over such an install
(4d-4b); an own write does not. No client is answered, so nothing is lost: it is
availability, and the client of the old origin hears a doubt.

**Q1.** `KeptPartner.release` notes the receipt under B's lock, then asks the disk and lets
the role forget outside it. `TestLook4d4g2ASealInTheMiddleOfARelease` seals inside the
question to the disk: ten frames, one twice, and the slot is gone from the role afterwards.

**H1.** `SessionCarrier.handOwn` fails `ownHeader().Session`, which is the session of now
(`TestLook4d4g2AHandedOverMessageOfAnEndedSession`). `ownData` takes its header when the
frame is handed over, not when it was queued. The next write went through on the session
after.

## What held

- **A result before the certificate or before B's word.** With certificate, result and its
  DURABLE held back the origin has no reply and the view does not show the write. The
  DURABLE first and the result before its certificate are refused, INVALID. In their order
  the write is published once; all three again change nothing.
- **A seal at each step,** alone and behind a stop of B's right as the memory: each frame
  that B accepted as chosen or as result is in the seal, with its fragment. Behind the seal
  B gives no acceptance on two more sessions, a write without a reply gets none, and a
  second seal gives the same count.
- **A stop of B's right (6f-2):** B sends nothing behind it; the seal is as above.
- **Two installs on B at each step:** B keeps its roles, the write ends once, the next goes
  the whole way.
- **A frame of an ended session at a new End:** the End is read first and the session asked
  second, under the Replication's lock. A session that is READY then was never ended by an
  install, so the End is the one of its install. The reasoning holds.
- **Memory:** what waits at B is eight frames and eight DURABLEs for one session; receipts
  4096; A's queue to itself has the inbox's limit.
- **Locks:** read, no cycle. The hand-over takes a leaf lock only; the release asks the disk
  outside B's lock and outside the Recipient's; the seal takes B's lock, then the
  Recipient's.
- **Other callers.** `Partner.Seal` and `Recipient.Retained` have no caller outside B's kept
  roles. `End.Data` adds the certificate only for a `NormalResult` that A sends to B, which
  is A's own. `origin.Config.Evidence`, `Own` and `Newest` write nothing.
- **An old peer:** no kind, no bit and no body changed on the wire. An old B refuses A's own
  frames as before.

## Nothing is reachable with the keys off

- `RoleConfig.runs` is unexported and has no setter; `Node.startCarrier` sets
  `CarrierConfig.Order` only with it, and `toSelf`, `phaseFrame` and the hand-over ask for
  that first.
- `RoleConfig.holds` can be set by a daemon (A's own release). B's use of it is behind
  `runs`: `releaseOwn`, and `joinOrder` behind its guard.
- Without runs the new code on shared paths is `ownClosure` (one lock and unlock for an
  acceptance, then nil), `releaseOwn` (the same, then nothing is reported), and
  `originReturns`, which takes M's cut as before.

## The rule text against the code

- Part 8 item 4, "a sealed B releases nothing": not at each moment (Q1).
- Part 8 item 6, "a handed-over message is taken only while the session of A's origin with
  B is READY": true. "Counts as one of that session": true for control bodies; a grant and
  a certificate are of whatever session is there when they are taken (H1).
- Part 8 item 6 says nothing of an install on A in the middle of an own write (A1).
- Takeover part 14, the row for `Own` and `Newest`: both read only, and
  `TestEveryMethodOfTheOrigin` lists them as needing no right. Agreed.

## The tests that changed

- My part 1 tests: three acceptances where it was two; R1 and R2 turned round and now fail
  without the cure; the ninth DURABLE on one session is still refused. Right.
- `TestLook4d4gTheSessionEndsBeforeAsDurable`: B's answers now wait until both ends closed
  the session. That holds the order and not a time. Right.
- `TestLook4d4bASecondInstallInTheMiddleOfARun`: cured in the product (`phaseFrame`), see
  above.

## Not checked

- normalnode whole with `-race` and the author's quick set; the full race suite.
- A stop of A's rights (`OriginChoice`, `SequencerGate`) at each step of an own write.
- A power cut at each step with A's end (part 1's cuts are with A's end by hand).
- The bound of A's frame store for its own frames and B's acceptances: read only.
- `receiver.Holds` itself: taken as it is for A's release.
- A grant of another authority that waits in A's queue over an install.

## Runs

- `python3 tools/quickset.py origin/main` on 842abaf2: `RESULT PASS quick set of 842abaf2 against ba69f72f, 192 s`.
  A first start failed at once: golangci-lint 2.14.0 was first in the path.
- My tests under `-race`: ok. golangci-lint 2.16.0 with
  `--max-same-issues 0 --max-issues-per-linter 0` on `internal/normalnode`: 0 issues.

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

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

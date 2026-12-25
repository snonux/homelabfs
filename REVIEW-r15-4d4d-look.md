# Review of r15 slice 4d-4d (independent look)

> Summary (not normative; the parts below decide). An independent durability review of the
> one order's recovery and visible cuts. Read it before merging 4d-4d or 4d-4e, or when a
> condition named here comes due. Part 1: slice 4d-4d (Recover, B1, H1, E1), PASS with
> conditions B2, E2, O1, M1, C1. Part 2: slice 4d-4e (the cut of a COMMITTED COMPLETE,
> WAITING(restart), C1, O1), PASS with conditions O2, N1, V1. Part 3: slice 4d-4f (B2, E2,
> O2, the phase frame of an ended session), PASS with condition T1; N1 and V1 stay open.

This file gets one part per part of the slice. "A new part in your review file of r15" is
taken as this: a file of its own for 4d-4d, so that the second part can be added below.

## Part 1: Recover of the transaction service, B1, H1, E1

Subject: `r15-one-order-4d4d` d43f84c9 against main 2d9b911f. The slice's own commits are
cab2fd31 (B1, H1), 7cc21f7a (recovery, E1), ee793a89 (tests), 6b870366 (limits).
Tests: branch `r15-review-4d4d-look-tests`, file `internal/normalnode/review_4d4d_look_test.go`.
No product code changed. Host: `vm`.

### Verdict

**PASS with conditions.** Nothing was found that loses an answered write, brings back a
refused one or uses a generation twice, with evidence that is true. The conditions:

| | What | Due |
|---|---|---|
| B2 | An install still waits, with the lock of the Replication, for a cache domain that is silent in `Clean`. `Clean` has no context and is asked under A's stream lock, which the release of the roles takes. B1 is cured for the barrier only. | Before a daemon builds a cache domain for runs (as B1 was) |
| E2 | The look of an install (`beginRuns`) is taken before the lock, and nothing compares it with what was installed since. With true evidence the look is refused, so this needs a control plane that calls a launch ended too early; then an answered write is missing without an error. The node can see it itself: the evidence names its own launch as ended, and the generation changed. | Before anything but a test hands evidence in (second part of 4d-4d) |
| O1 | The refusals do not tell an operator what to do; see below. | Before runs can be reached by a key |
| M1 | The two mutants are caught by no test of the author; keep the two tests of this review that catch them. | With the merge of this part |
| C1 | The comment at `installChanging` says that a refusal leaves the installed authority as it is. With runs that is no longer so: the old roles go before the look. | With the second part |

### The two places the author named

**`sealedDisk.read`, the cut-off end.** Held.
- Only a true beginning of the frame counts as cut off: the last byte gone, one byte, an
  empty file. A wrong byte at the end, in the middle or in the first bytes, an end of zeros,
  a byte more, and a cut frame with a wrong byte in what is left are all refused, with B's
  copy there (`TestLook4d4dADamagedFrameAtTheEnd`, 11 cases).
- A cut frame with whole frames behind it is refused at each frame (99 of 99).
- A cut frame with everything behind it gone, at each of 100 frames: the recovery goes on
  from B's copy, and each answer and each rename is as the client was told (100 of 100).
  That rests on B keeping every slot of the authority in RAM, which it does today.
- A copy opens the way only if it is B's: one of B's next launch, of the third node, of A
  itself, for B's journal, of the epoch before, and that one under this hash are refused, by
  `origintxn.Recover` and not by `read`, which looks at the hash and the node only.
- B's copy older than A's journal (B sealed while A, which does not hear of it, writes on):
  the request gets one answer after the recovery, and it stays through one more recovery.

**`recoverRuns`, the serials.** Held. The base is the sum of the highest serial of each
authority, which is the generation chain. Eight lives one after the other went on behind
0, 11, 22, 33, 35, 37, 39, 41, never behind a generation that was given out. With one frame
cut off no serial is in B's copy alone, since A syncs the fragment before B hears the choice.

### The two mutants, done properly

Both were made in the working tree only, compiled, run and taken back
(`git diff --quiet` afterwards); neither was committed.

| Mutant | The author's `TestRecover*` and `TestRunsLook*` | This review |
|---|---|---|
| "trimmed goes on": the check of the sequence in `diskLook.frames` removed | all pass | `TestLook4d4dARecoveryDoesNotReadATrimmedJournal` fails: 3 frames and no error after a real trim |
| "copies unread": the loop over `e.Copies` in `recoverRuns` removed | all pass | `TestLook4d4dAnEndCutAtEachFrameOfTheJournal` fails: goes on behind 18, B's copy speaks of serial 20 |

The second one shows only when more than one frame is lost; with a single cut frame the
copies add no serial, so there the mutant changes nothing.

### B1, and the author's change to my test

The change is right. `TransactionService.End` does not wait for the barrier's goroutine,
and the late word of the domain is dropped under the service's lock. A cache cannot keep
serving a cut that it may not serve: the commit behind the barrier was shown to nobody, the
one who asked hears INDETERMINATE, and the old cut is the right answer until a successor
has asked `Hold` again and has whole evidence. `Hold` has no second half that a late return
could undo. The test still checks what it was written for.

What is left is B2: `TestLook4d4dAnInstallBesideADomainThatIsSilentInClean` shows the
install waiting with the Replication's lock until `Clean` answers.

### H1 and E1

H1 is met by a rule and a list, not by a check: nobody but the service's configuration gets
the handle, and `TestNoProductionPathAllowsRuns` lists `HeldBy`. One use in product code.
E1 is met: every node with runs looks at its whole disk in every install. See E2 for the
look against a second install.

### The hang "carriers did not settle"

By reasoning, with one test for the first point:
- No endless talk between a living A and a B that is sealed or lost: one envelope, then
  quiet, idle and in a run (`TestLook4d4dASealedBAndALivingADoNotTalkForEver`).
- The worker's wake-up cannot be lost: the wake channel keeps one token, and the worker
  reads `orderDue` after each token.
- `Settled` is false for ever on a carrier that is told `TellOrder` after its worker ended.
  The power tests take such a carrier out of the list before they settle again, so I do not
  think this is it, but it is the only state I found that never settles.
- In the product a worker can stand still behind an install: the install holds the
  Replication's lock while it waits for the stream lock (B2). In the tests `Clean` returns
  at once, so this is not the hang that was seen.
- The recovery itself waits for the disk and for the evidence without a lock, and
  `KeptPartners.Seal` for B's one lock. I found no cycle.

So the one hang stays unexplained. The stack dump that the author added is the right tool.

### Is each refusal told with what to do? (O1)

| Refusal | Says what to do |
|---|---|
| A launch may still hold choices: "seal it, or prove that it ended" | yes |
| Data of the same authority: "only a new one goes on" | yes |
| `WAITING(run-evidence)`: nothing was handed in | no, and nothing but a test can hand it in |
| The last write was cut off (doubtful-disk) | no: B's copy is what helps |
| An authority that the control root does not name | no |
| A journal that was trimmed, an ordinary write, more than 256 MiB | no |
| Nobody has the ledger of A | no |

Two texts mislead. Each refusal of the recovery comes behind the text of the earlier-data
look, which says that a new authority needs new, empty directories; and that look calls a
healthy phase fragment damaged ("a fragment without a grant: journal stream corruption").
And a refused install does not say that the node now has no authority
(`TestLook4d4dARefusedInstallBesideARunningAuthority`; every answer is recovered afterwards).

### Off

No product code sets `RoleConfig.runs` or `runsConfig.evidence`. Without runs
`installChanging` takes the old branch, and `lookForEarlierData` is as before.

### Not checked

- A transaction decided on one disk and not on the other, beyond the copies above; the
  witnesses of the third node's disk were not attacked.
- A second power cut inside the recovery: the author's sweep was not repeated.
- B's ordinary role, the phase cuts in `PublishedLog`, who asks the service: second part.
- The spec text of 06-one-order-joining.md against the code, and its summary.
- The sweeps ran once in full (every frame, every message); in the quick set they take
  every 24th step. The full race suite was not run.

### Quick set

`python3 tools/quickset.py origin/main`, once, on 1383dc1d:
`RESULT PASS quick set of 1383dc1d against 5f2591e5, 355 s`. My tests alone under `-race`:
ok, and `golangci-lint` 0 issues.

## Part 2: slice 4d-4e, the cut of a COMMITTED COMPLETE in the published log

Subject: `r15-one-order-4d4e` 0a40b815 against 1383dc1d; what came in from main was not
looked at. Tests: branch `r15-review-4d4e-look-tests`, file
`internal/normalnode/review_4d4e_look_test.go`. No product code changed. Host: `vm`.

### Verdict

**PASS with conditions.** Nothing was found that shows a cut before the view does, keeps a
cut that was taken back, or lets a view begin empty over what transactions wrote.

| | What | Due |
|---|---|---|
| O2 | The refusal for a living B says "seal it, or prove that it ended". The second half costs the recovery when A's journal ends in a cut frame: ending B loses the only copy, and the volume then stays refused for good. That refusal still asks for "what B sealed of its RAM", which no longer exists. Say: seal it, do not stop it. | Before a key can reach runs (as O1) |
| N1 | A manifest made between the note and the view names the noted cut as visible (`roleState.coverage` reads `Newest()` under the Replication's lock, not the stream lock). If the view refuses, a peer was told a visible cut that never was. A read that names it is INVALID then and gates nothing. | Before anything trusts `Coverage.Visible` of A as a cut to read at |
| V1 | The look of `begin` skips foreign volumes. After transactions alone, an authority of this closure that names another volume passes `begin` as a first one; only the committed store refused it (STALE). `errGone` refused it for the whole process before. | Before a Replication with runs can be given a second volume |

### `transactionPlanner.show`

Held. A reader that names the noted cut before the view shows it is not answered early: the
read waits for the view's step. If the view shows the cut, the read is answered at it with
the new names. If the view refuses, the read ends without a reply, the cut is INVALID for
this reader and for another one, the log is empty again, and the gate stays shut
(`TestLook4d4eAReaderNamesTheCutBetweenTheNoteAndTheView`). The read server gates the
reader's session at the noted cut for that time; with the view shut for good that changes
nothing. N1 is the one way I found to hear of the cut in between.

### `answers.wrote` and `roleState.reset`: what stands where `errGone` stood

Held. Before this slice a view of transactions alone had no cut in the log, so `errGone`
never stood behind it; the change keeps that, and does not open anything new. What refuses
instead, tried in one process after two committed transactions and a release
(`TestLook4d4eAfterTransactionsAloneNoInstallBeginsEmpty`):

| Install | Refused by |
|---|---|
| the same authority again | `errSpent` |
| the same with a new revision | the look: data of this authority, roles gone (STALE) |
| the next epoch, no evidence; roles that take none; this node as B or as third node | `WAITING(run-evidence)` |
| the next epoch, evidence without disks | the recovery waits |
| another volume | the committed store (V1) |

After all of them a restart with true evidence has every answer. A second view in the same
process needs a control plane that calls this launch ended (as in E2); then it begins from
the disks and shows every rename, behind serial 20, never empty
(`TestLook4d4eASecondViewInTheSameProcessBeginsFromTheDisks`).

`noteTransaction` sets its mark after `record` gave the lock back. An install in that
moment sees an ordinary cut and sets `errGone`: the safe side.

### Callers of `Newest()`

Read, not tested except the first:
- `roleState.coverage`: names a transaction's cut now, also one that is only noted (N1).
- `checkpointer.gated`, `due`, `take`, the snapshot cut: go one step further than before for
  a closure of transactions alone and end at `errCutRuns`; that sets the producer's error,
  so `makesRoom` is false and the Machine does not wait for room that never comes.
- `unproven`, `roomLow`, the heal: compare serials only.

### `recoveryRefused` and `phaseSlot`

`recoveryRefused` keeps `ErrEarlierData` and the reason, and drops the look's text. The
start of a node treats it as before (unready, no error). `phaseSlot` makes the look know a
phase frame. One effect to know: a journal of phase frames of the authority that is asked
for now ends the look as "the same authority" where it was "damaged" before. With runs
`begin` still refuses A and B over it (STALE), and a launch that restarted is no longer the
A that the authority names.

### The author's probe: A's last synced frame gone whole, and no copy

Only a disk that lied about a sync. An append syncs the file and then its directory before
it returns, and A acts on nothing before that, so an honest disk loses a whole frame only
if the append never returned. A witness of the end helps only if it is durable somewhere
else: a copy on another disk is read and refuses already. With B's RAM gone in the same
power cut nothing else exists, so no rule in A's own journal can show it. The spec should
say that a recovery from A's disk alone trusts each sync of A.

### The texts

- `WAITING(restart)`: followed. A is started again and the decided transaction is
  COMMITTED once, none aborted (`TestLook4d4eTheTextOfWaitingRestartIsFollowed`).
- "Do not empty or replace the directories": right, and the look's advice of new
  directories is gone from these refusals.
- "seal it, or prove that it ended": O2 (`TestLook4d4eEndingBInsteadOfSealingIt`). It loses
  nothing silently, but it can leave the volume refused for good.
- C1 and O1 of part 1 are met. B2 and E2 are open with their due time, as the spec says.

### Not checked

- The spec text of part 7 against the code, beyond what the tests above touch.
- The checkpointer and the snapshot beside runs: read only, no test.
- The author's power sweeps were not repeated. The full race suite was not run.

### Quick set

`python3 tools/quickset.py origin/main`, once, on 0395ab14:
`RESULT PASS quick set of 0395ab14 against 2d9b911f, 346 s`. My tests alone under `-race`:
ok. `golangci-lint run --max-same-issues 0 --max-issues-per-linter 0`: 0 issues.

## Part 3: slice 4d-4f, B2, E2, O2 and the phase frame of an ended session

Subject: `r15-one-order-4d4f` 39e89f6e against 0395ab14. Tests: branch
`r15-review-4d4f-look-tests`, file `internal/normalnode/review_4d4f_look_test.go`. No
product code changed. The author's run of normalnode whole was not repeated. Host: `vm`.

### Verdict

**PASS with one condition.** B2, E2 and O2 are met. I found no order of look, install and
commit in which an answered write vanishes without an error.

| | What | Due |
|---|---|---|
| T1 | A transaction waits for a domain's word for up to the limit (1 s by default) with A's stream lock, so every write of A waits with it. A domain that is slow, not silent, costs that again for each transaction that comes after its late answer. | Before a daemon builds a cache domain for runs: choose the limit there, or ask before the stream lock is taken |

N1 and V1 of part 2 stay open with their due time.

### B2: a silent domain

- An install does not wait: my test of part 1, whose domain ignores its context, now
  reports "the install did not wait for Clean", and the one who asked hears REJECTED.
- The word of an old question cleans no later gate. The first gate gives up and ends, as
  in an install; the next gate asks the domain itself while the old call is still open; a
  late clean word in between counts only if it is the answer to the new gate's own
  question inside its limit (`TestLook4d4fTheWordOfAnOldQuestionCleansNoLaterGate`). The
  gate that ended takes no transaction any more.
- The old cut in the domain's cache: a transaction that was refused for Clean made no new
  cut, so the old one is the right one. What ends a cut in a cache is the barrier after the
  commit, and nothing is shown without its whole evidence (part 1, B1). The late word of
  Clean is about a time before and is thrown away; the next run asks anew.
- One goroutine stays for each question that a domain never answers: one per domain and
  install at most.

### E2: the look against what was installed since

Held. The generation is counted under the lock by every install that gets there, and by
nothing else; no other code installs an authority.
- An install in between that fails behind the lock, with the roles touched and none
  installed: the successor is refused (`errOldLook`), nothing is changed, and installed
  again it has every answer (`TestLook4d4fAnInstallBetweenLookAndLockThatFailedHalfWay`).
- An install in between that fails in its own look does not count, rightly: it released
  roles that were gone already and wrote nothing.
- An authority that is installed, answers a client and is taken away again before the lock:
  at the lock no authority is installed, as at the look, and the successor is still
  refused (`TestLook4d4fAnAuthorityThatCameAndWentBetweenLookAndLock`).
- Two installs of two authorities at once, 60 times under `-race`: no hang; one won 27
  times and two 33 times; what is installed always began from a look of its own.

Nothing installs again by itself after `errOldLook`; the text tells the caller to.

### b70e4fe9

- The sender is as before. The receiver's refusal ends the session in both cases, and the
  one order sends the frame again on the next one, as it did; only the name of the refusal
  at the receiver changed. My test of 4d-4b that was red once is the test of that path.
- A session that is really foreign does not get "not READY": a phase frame on a READY
  session at a node without a part in the order is refused as not routed (UNSUPPORTED),
  each time (`TestLook4d4fAPhaseFrameAtANodeWithoutAnEnd`).

### Lock order

Read, no cycle found. The install: Replication's lock, then the gate's end (no lock), then
the service's lock, then the stream lock. A transaction: stream lock, service's lock, then
the wait for a domain, which the gate's end stops. The carrier's worker takes the
Replication's lock in `Admit` with no lock of the carrier. The look for the other nodes'
disks is asked where no lock is held.

### O2

Met: "seal it, do not stop it", with the reason; behind an ended B the refusal asks for
nothing that is gone and says that the volume stays refused. My test was changed to ask for
both; the change is right.

### Not checked

- The whole of normalnode (the author's run), the full race suite.
- The spec text of item 8 against the code, beyond what the tests touch.
- `holdRun` under the stream lock, which this slice did not change.

### Quick set

`python3 tools/quickset.py origin/main`, once, on 6c26bee2:
`RESULT PASS quick set of 6c26bee2 against 2d9b911f, 413 s`. It notes that
`internal/origintxn` changed (the text of O2) and no test of that package did. My tests
alone under `-race`: ok. `golangci-lint run --max-same-issues 0 --max-issues-per-linter 0`:
0 issues.

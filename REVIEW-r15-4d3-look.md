# Review of r15 slice 4d-3: crashes in a run, and the joining of the one order

Subject: branch `r15-one-order-4d3`, commit 4cc245ad (base on main: e146ebd7).
Independent durability review with my own attacks; no product code changed. Tests: branch
`r15-review-4d3-look-tests` (from 4cc245ad). Earlier reviews of mine:
`REVIEW-r15-4d1-look.md`, `REVIEW-r15-4d2-look.md`.

## Verdict

**PASS with conditions.** The slice is still off and no program builds the service or an
End. For a daemon with everything off I found no byte and no order that differs. The
conditions are about the service over the real Machine and about what the crash tests
can show.

| | Finding | Due |
|---|---|---|
| X1 | A request queued behind the affinity's run is claimed and rejected for good (PLACEMENT_CONFLICT) if the order refuses that run | before 4d-4 builds the service in a daemon |
| X2 | The crash harness does not lose what a power cut loses; a torn frame cannot be read again in it | before the first lab window of 4d, at the latest with 4d-4 |
| X3 | The crash world drives the engine, not `TransactionService`; the service over a real Machine has no crash and no successor test | 4d-4 |
| X4 | `TransactionService.Frames` without a lock holds by reading only; no test can run readers beside the chain | 4d-4, with the daemon's harness under `-race` |

## X1: a request behind a refused affinity

`submit` takes a request as soon as the affinity's run is *submitted* (`s.affinity` is
set in `publishAffinity`), not when it is protected. The request's run is queued behind
it. The order may refuse any run that was granted nothing (gate, no room, a session that
ended). If it refuses the affinity's run, the request still gets its turn: its claim is
granted and protected, then `txn.resolve` finds no affinity and rejects it with
`PlacementConflict`. That answer is terminal and claimed; the same request again gets it
again. Nothing unsafe happens (no effect), but a client is told for good that its request
is impossible, where "not now, come again" is true. `settleRefused` then sets
`s.affinity = false`, and `missingAffinity` publishes it for the next request only.

Test: `TestLook4d3ARequestBehindARefusedAffinity` (sequencer), red on purpose: state
REJECTED, claimed, code 11.

Cure, one of: take requests only when `AffinityOpen`; or let a transaction whose session
has no protected affinity give its turn back before the claim (unclaimed, as a refused
run); or submit the request together with the missing affinity as one run.

## X2: what the crash harness loses

- The segment journal syncs each frame inside `Append` (create, write, fsync, syncdir),
  and the origins' `Log` in the world is a no-op (`journalLog`). The world crashes a node
  only between two messages. So in `TestACrashAtEveryMessageOfARun` and
  `TestCrashesInTheRunOfASuccessor` no byte is ever unsynced at the crash: the simulator's
  `Random` loss has nothing to act on. These sweeps test the protocol against loss of
  RAM and of sessions, which they do well; they are not power-cut tests of the disk.
- `TestAFailedSyncInARun` is the power cut in an append, but only as all of the frame
  (`Keep`) or nothing (`Lose`). The torn frame is left out by a comment.
- With `Tear`, or `Random`, the journals as the world opens them
  (`normalnode.SegmentJournals.Open`) do not open again: in my runs after 10 of 20 power
  cuts (`Tear`) and 6 to 8 of 20 (`Random`), with "normal incomplete bounded frame" or
  "journal stream corruption". Where the disk can be read, the next authority goes on
  and all of the author's checks hold (10 to 14 of 20). The way of
  `docs/design/Torn-tail-repair.md` is not in this world, so nothing shows a run that goes
  on behind the usual end of a power cut.
- The sweeps take every eleventh message by default (`HFS_CRASH_EVERY`). I did not run
  the whole one.

Test: `TestLook4d3ATornFrameInARun`, red on purpose; it counts the disks.

## X3 and X4

X3: `crashWorld` has `origintxn.Sequencer` and the Machine, no `fsservice`. So
`settleRefused`, `missingAffinity`, `Advance` and `Stuck` are tested with a real Machine
only in `joined_test.go` (no crash, no successor), and `ResumeTransactionService` only
over `Alone`, which never refuses a run. What a recovered session or request gets when
the successor's first run is taken back is read, not run (see below).

X4: `Frames()` returns the engine itself. The verifier reads it in `Descends` (the view's
`Stage`) and in `TransactionPublished` (the planner's `Publish`); both run under
`TransactionConfig.Lock` if every caller of the Machine holds it, which no type enforces.
The handle check of readers and the recovery phase do not read it. I tried readers from a
second goroutine in the joined harness: there a reader makes the harness's publish BUSY
(`store.go`, `s.readers != 0`, as before the slice; the harness has no reader barrier), so
the race detector could not be the judge.

## What held

1. **`repeat` and `RunHolds`.** A turn's grant is never taken back (`granted` only
   grows, `refuse` needs `granted == 0`), and the slot names A's launch, so no other slot
   takes a number while the Machine lives. The session of the open slot broken at every
   seventh message, broken again after 0 to 3 messages of the repeat, and the session to
   the node without a part broken too: one answer, the same 27 slots, no role and no
   carrier refuses anything. Behind the ended slot a run of another origin goes through
   with new sessions before and in it (39 slots). A repeat after the slot's certificate,
   while the run still holds, is only answered again.
2. **`settleRefused`.** By reading, the Machine refuses only what was granted nothing, and
   the engine forgets a transaction only then. With a claim protected and B lost, the
   request and one queued behind it get INDETERMINATE from the waiter, from status and
   when sent again; never REJECTED.
3. **The view.** `Stage` differs only where a reservation exists. A transaction queued
   directly behind an unpublished write (of O and of A, four in a row, with a write behind
   it too) waits for its turn and commits. A state with the old mark is refused with
   UNSUPPORTED before anything is taken; the same state without it restores and takes a
   reservation.
4. **Off.** No program builds the service, the engine or `Alone`. The recovery state of
   an ordinary view (16818 bytes) has the same hash in e146ebd7 and 4cc245ad. The 21
   envelopes of an ordinary carrier run are those of f4922955 still (my test of 4d-2).
   Changed for today's paths: `SessionCarrier.Settled` is exported, `SendPhase` asks for
   the End before the link (both errors, no caller), `OneOrder` lost a flag that was
   always true.
5. **W1 and W2 of my last review** are cured: my two tests of 4d-2 pass on this commit.
6. **`TestAttackTheOriginDiesAndASurvives` is slow, not stuck.** Alone on 4 cores: 12.5 s
   plain and 119 s under `-race` on 4cc245ad; 11.6 s and 134 s on e146ebd7 (that one
   beside another build). The slice did not make it slower. About ten times under
   `-race`, and beside other packages it can pass the ten minutes of a package.

## Observations, no condition

- With the real Machine a run whose B is lost has `TurnFailed`, so the engine and the
  service fail for good. "INDETERMINATE, and as proved later" (4d-2) is then only open
  for an ordinary slot at a lost B. The answers are the same (INDETERMINATE).
- By reading: if a successor's first run without a decided COMMIT is taken back, a
  recovered session with a waiter is answered SESSION_REJECTED / AUTHORITY_UNAVAILABLE
  and dropped from the service's table, though an earlier authority protected it. Its
  requests stay INDETERMINATE. I found no wrong answer in it, and could not run it (X3).
- `repeat` sends under A's lock. A slow link holds the Machine for the carrier's send
  limit.

## Not checked

- The whole sweep (`HFS_CRASH_EVERY=1`); the author's tests were read, not run again,
  except by the quick set.
- A successor of the service over a real Machine; A's daemon wiring (4d-4).
- Two binaries over real sockets; FreeBSD at run time; the lab.
- The full suite and the full race suite (quick set only, as told).

## Runs

- `python3 tools/quickset.py origin/main`, once, on 0d2d3eca (tests branch) against
  e146ebd7: **RESULT FAIL, 325 s**. The only failures are my two tests that are red on
  purpose, `TestLook4d3ARequestBehindARefusedAffinity` (X1) and
  `TestLook4d3ATornFrameInARun` (X2), both in `internal/replication/sequencer`; all other
  steps pass (build and vet for Linux and FreeBSD, lint, the doc checks, logicalview,
  fsservice, origintxn, memory, orderwire, daemoncli, storagecrash, powercut, csidriver).
  325 s is over the five minutes of the rule: the sequencer package alone takes 153 s
  with the author's crash tests, of which mine add about 25 s.
- Single runs of my tests, and `TestAttackTheOriginDiesAndASurvives` with and without
  `-race` on both commits, as given above. Logs in new `mktemp -d` directories.
- Host: `vm` (`uname -n`), Linux, 4 cores. No lab, no other host.

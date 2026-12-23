# Review of r15, resume part (round 1)

Branch `claude/homelab-fs-r15-resume`, head `ccb0fedd`, compared with
`207495c9`. No repository code was changed. Verdict at the end: **BLOCKED**, on
two findings, A and B.

## Checks

- `go vet ./internal/... ./cmd/...`, Linux and FreeBSD, and the FreeBSD build: clean.
- `golangci-lint` on the two packages: one old issue, `reopen_budget_test.go:488`.
- Docs checks: size and links pass. The index check fails for `REPORT-r15.md`
  and this file only.
- `-race`: `origintxn`, `fsservice`, `logicalview`, `txconformance`,
  `recovery/selection` and `replication/simtest` pass. In `normalnode`,
  `TestPlacementOffByDefault` failed once while the other suites ran beside it:
  its goroutine count went 3, 3, 2 where it wants 3, 4, 3. It then passed 30
  times alone and in 3 runs of the whole package. The diff does not touch that
  package, so I count it as a test that is sensitive to load.
- My tests from slice 1 (`TestReview*`, `TestRound2*`) pass on this head.
- **My own restart model:** up to 5 restarts in one run, at any step, also in the
  middle of a resumption. It loses A's disk, fails appends and syncs, loses,
  repeats and reorders messages, and delivers old ones from every earlier
  lifetime. 2,300 seeds with more than 5,000 restarts: no violation. In 700 of
  them the disk could also keep part of an unsynced tail. All runs used a scratch
  fix for finding B, because without it the model stops at that panic.
- **Mutants of the recovery rules:** 102, against the author's tests. 60 were
  killed, 9 ended as a test that hangs, 33 survived. My tests killed one more.
  See item 9. As a control I ran four killed mutants against my model alone: it
  found three and missed the one that lets a sealed origin take new grants.
- Not run: the CRAP script (not on this machine), and anything on the lab.

## BLOCKING

### A. One recovered history can start two services of the same authority

- **Where:** `ResumeTransactionService`, `internal/fsservice/transaction_recovery.go:151`.
- **Steps:** recover, start the successor, commit request 1 and answer
  COMMITTED. Stop the service. Call `ResumeTransactionService` again with the
  same history, the same configuration and a new view over `history.Images()`.
- **Result:** the second service starts, also against the same memory holder.
  - It answers `UNKNOWN_ID` for request 1, and its view lacks the effect.
  - It commits other bytes under the same ID.
  - The next recovery fails for good: `STALE`, two frames at one journal position.
- **Why it blocks:** this is an acknowledged commit lost and an ID used twice. A
  retry after a failed service leads straight to it. Only a comment, "for one
  successor", warns the caller. The new-chain constructor checks that its log is
  empty; this one checks nothing.
- **Fix:** let a history start one service only, and refuse a log that already
  holds frames of this authority.

### B. A status query during a resumption panics

- **Where:** `Progress`, `internal/origintxn/access.go:56-65`, reached by
  `GetStatus`, `internal/fsservice/transaction_service.go:543`.
- **Steps:** crash after the claim is durable and before the bind. Restart. When
  the session is protected again and the new claim is not, call `GetStatus`.
- **Result:** `panic: fsservice: invalid transaction reply: INVALID: pending
  without claim/stage`. The process ends. It happened from 6 of 90 crash points
  of one move.
- **Cause:** the request counts as claimed, because its origin is the old
  launch, but its stage is still zero.
- **Fix:** report stage `Claimed` in that case. With that one-line change my
  test for it and the restart model pass.

## NON-BLOCKING

1. **A journal with a hole at its end is accepted.** If the last choice is
   missing and its result is still there, a durable, selected COMMIT becomes
   ABORT. The caller vouches for completeness, but this hole is visible: refuse
   a result without its choice. Of 165 holes tried, 144 were refused, 18 changed
   nothing and 3 changed the outcome, all three at the last slot.
2. **A lost tail cannot be seen in the journal alone** and also gives ABORT.
   Adding the memory holder's sealed copy restored COMMIT in every case I
   tried. Recommend that copy whenever the holder is alive.
3. **An equivalent that lacks one fragment is accepted.** Its COMMIT choice is
   skipped as another authority's (`internal/origintxn/recover.go:337`). The slot
   in the choice names its authority, so the two cases can be told apart.
4. **After one restart the older history is only on A's disk.** Commit, restart
   to the end, lose A's disk: recovery answers `UNAVAILABLE` for good. That is
   safe, but the answer was given. State this limit, or copy the old journal to
   the partner.
5. **CLOSED sessions fill the session limit for good,** also after a restart.
   With a limit of 3, no new session is possible after three closed ones.
6. **The view is compared before the order is claimed** in
   `ResumeTransactionService`. An ordinary change in between is not seen. Claim
   first. Found by reading.
7. **Images are checked by epoch, generation and configuration only,** not by
   content. Choosing the right image is the caller's duty, but nothing finds a
   wrong one. Found by reading.
8. **The author's short mode fails on every run:** `go test -short -run
   Transaction ./internal/fsservice` ends with "a weak run" in
   `TestTransactionRandomFaultsEnd/0` (8 commits, 10 wanted). Full mode passes.
9. **Rules without a test.** Each of these can be removed and all tests pass. By
   reading, most are a second check behind another one. A direct test is worth
   most for:
   - the Baseline digest: outcome, grant and authority in it (3 mutants);
   - an equivalent that names another authority;
   - a result that reverses an older decision;
   - `Seal` without the results it holds;
   - publishing the affinity again when only old sessions exist;
   - a larger floor that arrives while a smaller one is under way.

## What holds

1. **Decisions.** Apart from A, no decision was reversed, applied twice, shown
   in part or lost after its answer, given complete evidence (items 1 to 3). An
   older COMMIT wins over a newer chain that only shows the bind. Under different
   authorities two sequencers cannot both go on: the sealed memory holder and
   origin refuse the old one. Finding A is the case under one authority.
2. **Late messages.** Messages from earlier lifetimes changed nothing, also when
   readdressed to the new launch.
3. **The log.** Failed and partly kept syncs recover correctly, and a missing
   journal is refused. The limits are items 1 to 4.
4. **Floors.** No number at or below a floor was accepted as new. A floor covers
   finished requests only, and it holds from the first moment after a restart.
   The client gives up the covered answers by asking for the floor.
5. **CLOSED sessions.** They stay closed over restarts, no ID came back, and the
   client sees CLOSED with the floor. The limit is item 5.
6. **An adopted ABORT.** I lost each of its 96 messages in turn, and each of the
   114 of an adopted COMMIT. One `Resume` always finished it, and then export,
   view close and the next request worked. Still open from my earlier point:
   after a crash in the middle the old view cannot be closed (busy at 12 of 13
   sampled points) and keeps its budget until the process ends. That is safe. The
   author's harness makes a new budget for each successor, so it does not show it.
7. **The random model and the mutants** are under Checks.
8. **Default path: unchanged.** The diff is empty for `cmd`, `internal/daemoncli`,
   `internal/normalnode`, `internal/logicalview`, `internal/replication`, `tools`
   and `go.mod`. Outside tests, only `fsservice` calls the new constructors.

## Verdict

**BLOCKED** on A and B. Both have small fixes.

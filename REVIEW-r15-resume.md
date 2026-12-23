# Review of r15, resume part (round 1)

Branch `claude/homelab-fs-r15-resume`, head `ccb0fedd`, compared with
`207495c9`. No repository code was changed.

**IN PROGRESS.** One blocking finding so far. The random restart model, the
mutants and the race runs are still to come.

## BLOCKING

### A. One recovered history can start two services of the same authority

- **Where:** `ResumeTransactionService`, `internal/fsservice/transaction_recovery.go:151`.
- **Steps:** recover, start the successor, commit request 1 and answer
  COMMITTED. Stop the service. Call `ResumeTransactionService` again with the
  same history and a new view over `history.Images()`.
- **Result:** the second service starts. It does not know request 1, its view
  lacks the effect, and other bytes under the same ID are committed. The next
  recovery then fails for good with `STALE` (two frames at one journal position).

## NON-BLOCKING, so far

- A journal that lacks the last choice but still has its result is accepted. A
  durable, selected COMMIT decision then becomes ABORT.
- An equivalent that lacks one fragment is accepted, and the COMMIT choice is
  ignored.

## Verdict

Not final.

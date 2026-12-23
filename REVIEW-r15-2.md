# Review round 2 for r15, slice 1 of 7

Branch `r15-fix`, head `81ab90c0` (fixes `3f39ff19` and `81ab90c0`). Round 1 is
`REVIEW-r15.md` on branch `r15-review-1`. No repository code was changed; my
tests and mutants ran through Go's `-overlay`.

**PASS.** A, B, C and N1 to N3 are closed, each by a test that fails without its
fix. N4 is closed in the spec text; there is no code to test yet. I found no new
blocking problem.

## Round 1 findings

"Fails without the fix" means: I took out only that fix and ran the author's
tests.

| Finding | Closed by | Fails without the fix |
| --- | --- | --- |
| A. Moved file cannot move again | `Stat` returns its own copy of the references | `TestTransactionServiceConformance` (new case `rename/there-and-back`) |
| B. Late duplicate plus loss blocks for good | an older message no longer replaces the newest one | `TestTransactionRetryResendsTheNewestMessage`, `TestTransactionRandomFaultsEnd` |
| C. Ordinary write in a slot of the chain | the chain claims the view's order for good; the reservation lasts until the result is protected | `TestTransactionViewRefusesOrdinaryStages`, `TestTransactionOrderExcludesTheOrdinaryPath`, `TestTransactionReservationOutlastsARefusal` |
| N1. False `FreshHistory` | the constructor asks the log | `TestNewTransactionServiceRefusesAWrongBinding` |
| N2. Guards without a test | new tests | 21 of 24 guards, see R1 |
| N3. `Cancel` does not resend | it resends | `TestTransactionCancelResends` |
| N4. Closure gate from 9b5 | listed as required before wiring, in item 8 of the W7 addendum | not applicable, nothing is wired |

My own round 1 reproductions of A, B, C and N1 pass on this head too.

## Attacks on the fixes

**Resending under loss, repeat and reorder.**

- My liveness run: 1000 seeds, none stuck. That includes the 100 seeds of round
  1, of which 9 stuck then. With fix B taken out the run fails again.
- I lost each of the 90 messages of one move in turn, replayed all older
  messages in random order, and repeated 60 more during recovery. **One** retry
  was enough every time.
- 400 random runs with one loss and one to three late messages: one retry or one
  `Cancel` was enough every time.
- By reading, the rule in `newer` is right: one slot is outstanding, a grant
  leaves A once, and only the origin's answers can repeat.

**Can the reservation stay held for good?** I failed, closed or cancelled at
every point of a move, then asked the view.

| Event | Reservation afterwards | Reads |
| --- | --- | --- |
| Cancel at each of 90 messages | always released | open |
| Cancel of a request that is rejected | always released | open |
| Failed cache barrier, then a retry | always released | open |
| Failed append or sync, 75 points | held at 70 | shut at 10 of them |
| `Close`, 90 points | held at 84 | shut at 12 of them |

- After any final answer the reservation was free, and export and view close
  worked. Every waiter was answered.
- It stays held for good only when the service itself has failed or was closed
  in the middle of a request. That is right: the outcome is then unknown.
- Four queued requests, one of them rejected, over 60 runs with repeats: the held
  reservation never refused the next request.

**Does it block ordinary writes?** Yes, but the reservation is not the reason.
Once a transaction service is built on a view, that view refuses ordinary writes
for good, also after a clean `Close`. The spec says so, and nothing builds the
service. A constructor that refuses leaves ordinary writes working: I checked
five refusals.

**Is the default path unchanged?** Yes, without a transaction service.

- `cmd`, `daemoncli`, `normalnode` and `replication` have no difference from
  main. Only `fsservice` claims the order, and a test guards that.
- The new checks in `Stage`, `Begin`, `Close` and the export depend on two
  fields that only the claim and a reservation set.
- The new export field is left out when false, so the exported bytes stay the
  same. An older program refuses an export that has it.
- The older view tests are unchanged and pass.

**Evidence of an empty log.** A used log, an unsynced frame and an unreadable log
are each refused before the view is claimed. The log cannot show a lost log or a
second writer; the caller must still assert those, and the text says so.

## Remarks, not blocking

- **R1. Three guards still have no test:** the discard in `Release` for a request
  that the engine rejects after planning, the sequence overflow check, and the
  check in `Publish` that the gate is shut. I found no way to reach the first
  through the service.
- **R2. No real log has `Empty` yet;** only the test log does. The durable journal
  of slice 4 must also count unsynced and torn frames.
- **R3. After a failure in the middle of a request the view cannot be closed,**
  so its memory budget stays taken until the process ends. This is safe. The
  restart slice (5) needs a way out.
- **R4. Without the fix, three guards show up as a hang** until the test timeout,
  not as a clear failure: open session, append error and engine error.

## Checks

| Check | Result |
| --- | --- |
| `-race` logicalview, origintxn, txconformance, apply, fsservice, closure, replication/sequencer, replication/verify, normalnode | ok |
| `-race` my round 2 tests | ok (303 s) |
| My permission comparison, link counts, evidence bound, 18 two-step sequences | ok |
| Mutants, author's tests only | 40 of 45 killed; 3 of the 5 survivors are R1, the other 2 change nothing I could observe |
| linux and freebsd/amd64 `go vet`, freebsd build | ok |
| `golangci-lint` on the five packages | 1 issue, older than this change |
| Doc size, links | ok |
| Doc index | fails only because this report is not indexed |

Not run this round: the other race suites of round 1, such as simtest, storagecrash
and controlledruntime, because the fixes do not touch their code; and the CRAP
check, whose script is not on this machine. Main has since gained `1c5`. It
merges without conflict and, by reading, changes only SETATTR errors; I did not
test the merged tree.

## Verdict

**PASS**

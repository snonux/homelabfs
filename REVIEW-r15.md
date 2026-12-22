# Review round 1 for r15, slice 1 of 7

> What: independent durability and atomicity review of the cross-volume Rename
> and Link service. Code head `36c29e3e`, merge base `fc30ad6e`, branch
> `claude/homelab-fs-cloud-task-30b34b`. Read it before fixing or merging r15.
> Sections: Checks, BLOCKING, NON-BLOCKING, What holds, Verdict.

**BLOCKED**: three findings, each reproduced. None of them half-applies a
transaction or loses a durable decision. Line numbers are those of `36c29e3e`.
No repository code was changed; my tests stay outside the repository.

## Checks

| Check | Result |
| --- | --- |
| linux/amd64 and freebsd/amd64 `go build ./...`, `go vet ./...` | ok |
| `golangci-lint` on fsservice, logicalview, origintxn, txconformance | 1 issue, older than this change (`reopen_budget_test.go:488`) |
| README size, doc size against main, live links | ok |
| doc index check, docs unit tests | FAIL, only because `REPORT-r15.md` is not indexed; this file adds the same failure. Both go away if the two files are dropped at merge |
| `-race` fsservice, sharded `-run Transaction` and `-skip Transaction` | ok (160 s, 1796 s) |
| `-race` logicalview, origintxn, txconformance | ok |
| `-race` importers: closure, guestbridge, replication/*, normalnode, fuseadapter, nfsbudget, nfsfront, sim, controlledvalidation, runtimeprep, retained9plab, storagecrash, daemoncli, viewcontrol | ok |
| `-race` controlledruntime | ok when run alone (1539 s). A first run beside my other jobs failed: `TestZQ3R12StoppedACKObservationHoldsPollsEmpty` and the 50 min package timeout |
| CRAP check | not run: `crap-check.sh` is not on this machine |

My own tests:

- **Random schedules.** Lost, repeated and reordered messages, failed append and
  sync, failed barrier, cancelled callers, `Close`, readers and a second
  transaction, several faults in one run. 300 seeds on the original code and
  1000 seeds with a scratch fix for finding A: no safety violation. In a
  separate liveness run on the original code, 9 of 100 seeds never recovered
  after the faults stopped (finding B).
- **Permissions.** 260 random rounds against my own POSIX oracle: no difference.
- **Two transactions in a row.** 18 sequences: 4 fail (finding A).
- **Mutants.** With the author's tests alone, 27 guard mutants were killed, 18
  survived and 8 did not compile. I repaired those 8 and ran 26 again with my
  tests added: 12 killed, 14 survived (see N2).

## BLOCKING

### A. A file moved to another volume cannot be moved out again

- **Task:** r15. **Where:** `internal/fsservice/transaction_planner.go:213-219`
  (`closureCatalog.Stat`), with `internal/apply/operation.go:175-189` and `:279`.
- **Problem:** `Stat` returns the object with the image's own `References`
  slice. `mutation()` edits that slice in place with `slices.Delete` and
  `append`. When `homes()` then reads the "old" object, the old parent is
  already gone, so its home is missing from the participants. The storage check
  (`operationHomes`, `internal/storage/catalog.go:641`) refuses the operation.
- **Steps, no fault needed:** rename `one:d/f` to `two:t/n`: COMMITTED. Rename
  `two:t/n` to `one:d/f`: REJECTED with `TRANSACTION_IO` (code 14), and the
  request ID is used up.
- **Fails:** there and back; back under a new name; replace, then back; onward
  to the anchor volume. Files and symlinks are affected, directories are not.
- **Effect:** a valid rename always fails with an I/O error. It fails closed.
- **Fix that worked in my copy:** clone `References` in `Stat`. All 18 sequences
  then pass. The conformance suite never moves one object twice; add that case.

### B. One late duplicate plus one lost message blocks the service for good

- **Task:** r15. **Where:** `internal/fsservice/transaction_service.go:556-570`
  (`route`, `resend`), with `internal/origintxn/origin.go:130-131`.
- **Problem:** `route` stores every message to B in `s.last`, including the
  answer to an old duplicate. A late `PREPARED_ACCEPT` of a finished slot makes
  the origin send its old choice again, which replaces the current message in
  `s.last`. If the current message was lost, each retry resends only the old
  choice, and B's answer to it changes nothing.
- **Steps:**
  1. Start a rename. Deliver B's first `PREPARED_ACCEPT` and keep a copy.
  2. Lose a later grant from A to B.
  3. Deliver the copy.
  4. From now on lose nothing, and retry the same ID 100 times.
- **Result:** still PENDING, and `Err()` is nil. If the lost grant is the view
  barrier after COMMIT, the view also stays gated (`Busy`) for good. There is no
  resume or restart path yet.
- **Contradicts:** `docs/spec/Transactions/03-sn20-schemas-sn23-phases.md:376`
  ("A lost message only stalls; a same-ID retry sends it again"), the comment
  "safe at any time" on `resend`, and `TransactionCarrier`, which allows loss
  and demands no order. The report lists reordering as not tested.
- **Limit:** a strictly ordered wire does not reach this.
- **Fix that worked in my copy:** resend the newest distinct message. All 9
  stuck seeds then finish. Requiring an ordered carrier is the alternative, but
  it must then be stated in the interface.

### C. The view accepts an ordinary write in a slot the chain already used

- **Task:** r15. **Where:** `internal/logicalview/transaction.go:184`
  (`Publish` ends the reservation) and `validation.go:33-42` (`validateStage`
  accepts the visible cut's serial + 1).
- **Problem:** the visible cut is COMPLETE. The next serial belongs to
  `TxnResult`, but it is also the serial that `replication/sequencer`'s `plan`
  gives the next ordinary write. The view therefore accepts it.
- **Steps:** commit one rename. Plan a `chmod` with `LogicalPlanner` and build
  its stage as `Machine.plan` does. `Stage` accepts it in slot 19, which already
  holds `TxnResult` of request 1. This happens before and after that result is
  protected. With the permissive test verifier, `Select` and `Publish` also
  succeed, so an operation is visible that A's chain does not contain.
- **Contradicts:** `docs/spec/Logical-views.md:56-58` ("An ordinary candidate
  cannot follow it yet"), the report's "refuses ordinary candidates as stale",
  and `02-transitions-recovery-durability.md:42-43`, which keeps the reservation
  until the anchor result is protected.
- **Limit:** by reading, the production verifier would refuse this evidence, and
  nothing wires the two paths together. The view's own promised guard is still
  missing, and slice 4 would build on it.
- **Fix:** hold the reservation until the result is protected, and refuse
  ordinary stages after a transaction until one sequencer serves both. Add a
  test. The same gap exists for ordinary slot 1 before the first publication.

## NON-BLOCKING

- **N1. A false `FreshHistory` is not noticed.** A second service on the same
  log and a fresh view commits request 1 again: two COMMIT decisions, two
  COMPLETE, two results. This is a documented duty of the caller. Let the
  constructor require evidence that the log is empty.
- **N2. Guards without a test.** The author's tests do not notice when these are
  removed: sticky-bit inputs for source and replaced object, write access in the
  Link source rule, the pending-candidate check in `ReserveTransaction`, the
  `Deliver` role check, the open-session check, the latch after a failed append,
  the evidence bound. My tests catch these.
  Neither set catches: the engine-error latch, the session limit, anchor
  membership, `Discard` in `settle`, "ABORT shuts no gate", the message-kind
  default, position overflow, the install, publication and gate rechecks, the
  identity limit, one home twice, and `Discard` by another reservation. Most of
  these only matter if the engine itself is wrong.
- **N3. `Cancel` does not resend.** After a lost message a `Cancel` waiter hangs
  until somebody executes the same ID again.
- **N4. Closure gate from 9b5.** `normalnode/snapshot_gate.go` is not on this
  branch. Add the check of that gate to the remaining slices before wiring.

## What holds

- **Atomicity and durability.** In all random runs an effect was never partial
  or applied twice. It became visible, or COMMITTED, only after a durable
  decision and COMPLETE. A final answer came only after a durable `TxnResult`.
  An aborted or rejected request never applied later. No journal call followed a
  failed one, and `Close` answered every waiter.
- **Reservation.** Before publication it excludes ordinary stages, exports and a
  second transaction. The gate waits for open readers, and publication is one
  step. Without a reservation the changed `logicalview` code does nothing new.
- **Permissions and names.** Sticky bit, groups, search permission, moving
  directories, cycles, non-empty targets, link to a directory or symlink, link
  counts and the same-object no-op match POSIX and the stated Link rule. The
  4096 link limit is refused cleanly.
- **Conformance oracle (decision 8).** The change is right. A directory's
  platform link count is documented as outside the oracle, and the directory
  must still disappear. It hides no failure. The 7 named gaps are real and
  pinned to exact details; an unexpected pass or failure fails the test.
- **Limits.** Request, session, version and evidence limits refuse before a
  decision. Missing `FreshHistory` builds nothing.
- **Default path.** Only `fsservice` uses the constructors. `cmd`, `daemoncli`
  and `normalnode` are unchanged, and by reading the production verifiers
  refuse the new publication phase.

## Verdict

**BLOCKED** on A, B and C. Each needs a small fix and a regression test; the
engine and the atomic publication need no redesign.

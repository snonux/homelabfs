# Report r15: restart, resume and takeover; session retirement

> **What:** result of the second r15 (W7) branch. **When:** at review and merge;
> drop this commit afterwards. **Sections:** Update 2, Update, Result, Proof, Crash points and
> failures tested, Not tested, Decisions, Remaining slices, Notes for the
> reviewer.

## Update 2: the fixes of the resume review (`r15-resume-fix`)

Answers `REVIEW-r15-resume.md` (`8c78fe45`), on top of `ccb0fedd`. Where this
section and the older text differ, this section is right.

| Commit | Content |
|---|---|
| `97d0ac5e` | the fixes and their tests |
| `003ee4b0` | tests for the last checks that mutants could remove |
| `8628d3c3`, `1ecf84e0` | merges of `origin/main` at `8203bd29` and `e840dd35` |

The fix itself: `git diff 8628d3c3 003ee4b0`, 14 files. New: `origintxn/evidence.go`
(reading the evidence, moved out of `recover.go` and changed) and two test files.
Still a library: no daemon path, no key.

**Blocking**

- **A.** `NewSuccessor` starts one successor from a history, and
  `ResumeTransactionService` refuses a log that holds any frame of the
  successor's authority, unsynced ones too, or that it cannot read. The second
  check also covers the same evidence recovered twice. Both answer `STALE`.
  `TransactionLog` has a new method for it, `Holds`.
- **B.** `Progress` reports a recovered claim as CLAIMED until it is protected
  again. The old test compared launches, so it also failed when A stayed the same
  launch and only its partner changed; it is now an explicit mark.

**Evidence that is missing at the end (1 to 3)**

- `Recover` now asks for the memory holder's copy for every authority and origin,
  even if the journal is readable. If the holder may still have one, it waits
  (`UNAVAILABLE`). `RecoverInput.Gone` lists the launches that are positively
  ended or reported their RAM lost. Unreachable is not gone.
- A result without its choice is a hole and waits. Journal and copy complete each
  other, so a copy can fill it.
- A copy that lacks a fragment waits; one with another authority's frames, or for
  an unknown authority, is a contradiction.
- **What remains:** if the holder is really gone and the journal lost its end, an
  answered COMMIT still becomes an ABORT, and nothing here can show it. The
  caller then vouches for the journal alone. Spec, W7 addendum, items 6 and 12.

**The rest**

| Item | Done |
|---|---|
| 4 older history on one disk | stated as a limit in the spec |
| 5 CLOSED sessions fill the limit | a note: they count for good, a restart with a higher limit admits new ones (tested). Not counting them would make every restart protect an unbounded number again; that needs the checkpoint of slice 2 |
| 6 order claimed after the comparison | claimed first now. By reading; no test |
| 7 images checked by position only | stated in the comment and the spec |
| 8 short mode | with 10 seeds the test asks for 5 commits, not 10. Full mode is unchanged |
| 9 rules without a test | direct tests for all six named rules |

**Red first**, with the reviewer's steps:

```
the same history: a second service started; request 1 is {... State:5 ...}
the same evidence read again: a second service started
a log that cannot be read: <nil>
panic: fsservice: invalid transaction reply: INVALID: pending without claim/stage
0 frames lost, B not asked: <nil>, want waiting
frame 115 of 117: no choice: <nil>, want waiting
the copy under the next authority's name: <nil>, want a contradiction
```

Not red first, because the rule was there without a test: digest, reversed
result, `Seal` with results, affinity again, larger floor, session limit.

**Proof**

| Check | Result |
|---|---|
| `go vet ./...`, docs links and sizes | clean |
| `golangci-lint` | the old issue only |
| `go test ./internal/origintxn`; `go test -short -run Transaction ./internal/fsservice` | ok; ok |
| `-race`, `origintxn` | ok, 1086 s beside other suites (needs a -timeout above the default 10 minutes, as before) |
| `-race`, `fsservice`, transaction tests | ok, 906 s |
| `-race`, other `fsservice` tests | not repeated here: this branch does not change their code. They pass on the published branch with the same main (3117 s) |
| 28 mutants of the new and the named rules | all caught, 3 of them only after a further test |
| Together with `claude/homelab-fs-r15-published` | merges cleanly; its tests and these pass on the combined tree |

`normalnode` was not run: not touched. On plain main its
`TestAnchorsCompactedUnderOwnLock` misses its deadline under `-race` with load and passes on a quiet machine.

**Failure cases tested:** every length of a lost tail with, without and beyond the
holder's copy; every single hole of one request's journal, with and without a copy
that fills it; a copy without each of its fragments; a restart with a live A and a
new partner; a status query at every message between claim and bind.
**Not tested:** real logs and nodes; a tail lost on a real disk; that `Gone` is
true, which only the later controller can know (slice 5).

**Cost for slice 5:** the controller must seal every reachable holder and keep each
copy, or the proof that its launch ended, for as long as the authority is in the
list. `Retain` is now needed in ordinary restarts as well.

## Update: the fixes of review 1 are merged in

`r15-fix` (findings A, B, C, N1 to N4) is merged, and `origin/main` at
`17e25868` with it. Where this section and the older text below differ, this
section is right.

- **B, a lost message, after a restart:** resume meets it. The successor uses the
  same rule (resend the newest distinct message) and refuses what is addressed
  to an earlier launch. Tested by losing each message of a resumption with late
  duplicates, and by random restarts in the liveness run.
- **C, the held reservation, after a restart:** a COMMIT met it, an adopted ABORT
  did not: the view could be exported before the result was protected again.
  `Adopter.Adopt` now gets every fixed outcome and the planner reserves the view
  for both. The successor's view also refuses ordinary stages.
- **Correction:** the race runs listed under Proof missed two data races in the
  tests of this branch (a counter in a callback, no service code). The full run
  found them; fixed in `eb0eb3f7`. On that commit the full `-race` runs of
  `fsservice` (1317 s) and `origintxn` (670 s) exit 0. They were not repeated
  after the last merge of main.
- **Remaining slices:** slice 4 also needs `TransactionLog.Empty` for the stream
  on disk, and the closure gate check of `normalnode/snapshot_gate.go` (N4).

## Result

r15 is **not finished**. This branch adds, on top of slice 1's code head
`36c29e3e` (the review fixes came later, see "Update"):

| Commit | Slice |
|---|---|
| `4c20c9dd` | Old slice 5: restart, resume and takeover of the transaction chain, and the closure-gate check from 9b5 |
| `2162de10` | Part of old slice 2: retirement floors (kind 41) and CLOSED sessions (kind 40) |
| `2cdab44e`, `409b9e6f` | Tests only: fewer default seeds; service schedules that really commit |
| `59981af0`, `56ddbfbc` | Merges of `origin/main`, at `afbd2fd5` (9b5 is in it) and `2979fa3a` |

Branch: `claude/homelab-fs-r15-resume`. `uname -n`: `vm`.

It is still a library. **No daemon path builds it, there is no key, and the
normal3 rejection of foreign-home grants is still in place.** `daemoncli`,
`normalnode` and `cmd/homelabfs` are untouched, and
`TestNoProductionPathBuildsATransactionService` now also names the two resume
constructors. Old slice 1 (aliases, locks, handle pins, foreign homes, other
origins) is not started.

**How resume works.** It reads the existing origin streams (fragment, choice,
result). There is no second journal and no new record kind. A successor cannot
continue the old chain, because a slot names one authority. It issues every
unfinished record again in its own chain: same identity, operation, redo and
outcome, higher term. `Recover` reads the chains of all earlier authorities,
since after a crash halfway the newest one alone would turn a durable COMMIT into
an ABORT. Each chain's `Baseline` is a hash of the history before it, so a
rolled-back or changed journal is found. Details:
`docs/spec/Transactions/03-sn20-schemas-sn23-phases.md`, last section.

## Proof

| Check | Result |
|---|---|
| `go vet ./...` and `go test ./...` on `59981af0` | exit 0; 90 packages ok, 15 without tests |
| After the second merge (`56ddbfbc`): `go build ./...`, the packages it changed, `logicalview`, `txconformance`, `recovery/selection` | ok; the full suite was not repeated, the merge touches none of this branch's packages |
| `go test -race -short` on `origintxn` | ok |
| `go test -race -short`, the 29 transaction tests of `fsservice`, 3 parts, on `409b9e6f` | exit 0 each |
| `go test -race` on the other `fsservice` tests | exit 0 (on `59981af0`) |
| `go test -race` on `logicalview`, `txconformance`, `recovery/selection` | ok |
| `tools/docs` checks and unit tests | OK before this report; `doc_index.py check` fails on this commit, because a report has no index line |

`replication/simtest` and `viewcontrol` are in the full run; `viewcontrol`, flaky
in slice 1's run, passed.

**The first race run of the transaction tests failed,** without a data race: a
short random shard had 14 crashes but no commit. The test was weak, not the
engine: its script mostly named absent sources. Fixed in `409b9e6f`; the full
schedules now have 296 crashes and 114 commits in 40 runs.

**Red first.** With stubs that return "not implemented":

```
resume_test.go:218: sync 1: not implemented
transaction_resume_test.go:156: message 25: UNSUPPORTED: not implemented
transaction_resume_test.go:203: sync 9: UNSUPPORTED: not implemented
transaction_conformance_test.go:40: closure-recovery/crash-after-decision:
    FAIL "UNSUPPORTED: not implemented", want PASS ""
session_test.go:51: an open request: not implemented
session_test.go:191: closed false, 4 points
transaction_session_test.go:152: only 0 messages
transaction_conformance_test.go:39: duplicates/unknown-and-retired:
    FAIL "retirement: state 5 floor 0", want PASS ""
```

The gate test hung until its timeout, because the stub ignored the gate. Not red
first: the tests added for surviving mutations, listed below.

**Conformance (SN25, 21 cases): 16 pass, 5 named gaps.** New passes:
`closure-recovery/crash-after-decision` and `duplicates/unknown-and-retired`. The
5 gaps all need ordinary alias operations.

**Mutations: 46 changes that each remove or break one check or step; all are caught.**
Four survived at first and got a test: the memory holder's seal, the comparison
of two decisions, the epoch of a baseline image, and a claim below a floor under
way. One more (forgetting known requests after a restart) survived the narrow
test selection and is now caught there too.

## Crash points and failures tested

Engine (`origintxn`), by restart of A and by takeover:

- A crash in every distinct state (journals, answers given, effects seen) of a
  COMMIT, a COMMIT through A itself, a cancel and a rejection.
- A crash just before and just after every sync.
- A second crash at every durable choice of the resumption, for every such first
  crash.
- 120 random schedules (400 passed once) with up to 5 crashes of several nodes, reordered and
  repeated messages, retries, cancels and floors.
- A's disk lost in every state, B taking over from its RAM copy, then B lost too.
- A crash at every durable choice of three requests, their floors and a close,
  then a second crash during the resumption.
- Refused: missing journal, hole, choice without its fragment, damaged frame,
  swapped or doubled journals, unknown authority, wrong baseline, old epoch or
  revision, a journal rolled back after it was adopted, two different decisions,
  a returning disk with a choice nobody accepted, a holder that lost its RAM.

Service (`fsservice`), over the real view and planner:

- A crash at every message of a replacing cross-volume rename, then restart. The
  effect is whole, the durable decision stands, the answer never changes.
- Failure of every sync, then takeover. Loss of A's disk at every message, then
  takeover and one more restart.
- Loss of each odd-numbered message of a resumption, then `Resume`.
- 40 random schedules with crashes in requests and in resumptions, failed syncs,
  cancels, takeovers and floors. The final view equals that of a service which
  ran only the committed requests and never crashed.
- A crash at, and the loss of, every message of a floor with a close.
- The gate: closed before a request, session or floor, closed during a request,
  and during a resumption.

## Not tested

- Real journals, networks, processes or disks: logs and wires are in memory, and
  a torn frame is refused, not repaired.
- The snapshot barrier's own gate: the service is tested with a stand-in.
- Seals across real nodes. That the journals are complete, the old writers fenced
  and the list of authorities complete are statements of the caller.
- Long histories. Recovery replays everything since the first baseline.
- A resumed COMMIT whose view or cache barrier fails during the resumption.

## Decisions

All fail closed; the owner may override.

1. A restart is a new authority with a higher epoch on every member, like a
   takeover. There is no in-place resume.
2. Bound but undecided becomes ABORT with `AUTHORITY_UNAVAILABLE`; only claimed is
   planned afresh; decided is finished (SN24's verdicts).
3. A view with an open COMMIT admits no reader until the effect is published
   again, because a reader before the crash may have seen it.
4. Missing evidence waits (`UNAVAILABLE`), conflicting evidence quarantines
   (`STALE`). Neither decides anything.
5. Evidence that exists in RAM only must be made durable through a required hook
   before anything is served.
6. The service cannot be built without a gate. A closed gate answers
   `AUTHORITY_UNAVAILABLE` and claims nothing.
7. `RetireSession` answers PENDING, changing nothing, while a covered request is
   open. One call retires at most 1024 numbers.
8. Slice order: floors came before old slice 1, because they are small and a
   resumed chain had to know them. Old slice 1 puts ordinary operations into the
   chain and is far larger.

## Remaining slices, in order

1. Alias operations, shared locks and handle pins at the object's home, ordinary
   mutations at a foreign home, requests from other origins. Recovery must then
   learn ordinary kind 3 grants, which it refuses today.
2. Kinds 46 and 47 and orphan reclaim, with their recovery; a checkpoint, so that
   recovery need not replay the whole history.
3. Verifier check for `TransactionPublished`; lift the kind 3 foreign-home
   rejection (`normal_validate.go`, `memory.parseGrant`).
4. One runtime sequencer for ordinary and phase grants, multi-volume closure in
   `normalnode`, phase authorizer rules, the origin stream on disk, and the
   adapter from `snapshotGate.closed()` to `TransactionGate`.
5. The takeover controller calling `RecoverTransactions`, with the authority list
   from the control root and the seals of the surviving nodes.
6. The off-by-default daemon key and the native socket.

## Notes for the reviewer

- **Correction to the slice 1 report.** It said the race run over the other 139
  `fsservice` tests had exited 0 in every shard. One shard was still running when
  that was written. It passed later, so the statement is true now.
- Read `recover.go` (`fold`, `transaction`, `digest`) and `resume.go` first: a
  mistake there loses or reverses a decision.
- `golangci-lint` has one finding, there before: `reopen_budget_test.go:488`.

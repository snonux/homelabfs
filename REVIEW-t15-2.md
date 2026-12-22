# Review round 2 for t15

> **What:** second look at t15 after round 1 (`REVIEW-t15.md`, branch
> `t15-review-1`): fix commit `c8e4d512` on the merge of main `fb37a27d`.
> **When:** before merging t15. **Sections:** Checks run; Round 1 findings;
> Paths the fixes opened; BLOCKING; NON-BLOCKING; Verdict. Drop this file at
> merge.

No code was changed and no lab host was contacted.

## Checks run, at `c8e4d512`

| Check | Result |
| --- | --- |
| `go build ./...`, `go vet ./...` | clean |
| `go test -race` on `internal/admin/...`, `internal/snapshot/...`, `internal/daemoncli/...` | ok |
| `go test -race ./internal/replication/simtest -run 'S01\|S02'` | ok, 27.1 s |
| README size, doc size (`--base b85afb6c`), index, live links, `unittest` in `tools/docs` | ok, 62 tests |
| 29 own mutants: 16 of the new code, 13 survivors of round 1 | all killed |
| Round 1 probes and four new ones | below |
| `fb37a27d` against git's own merge of its parents | same tree, no hand edits |
| Merge with `origin/main` `5847f5f7` | no conflict; the result was not built |

Not run: the full simtest package, FreeBSD vet, golangci-lint. On the branch
head the index check fails because of the report and review files, until they
are dropped.

## Round 1 findings

| Finding | State | Probe repeated | Test fails without the fix |
| --- | --- | --- | --- |
| B1 | resolved | Same gate, new service: reopened, both when held and when a reopen was pending | yes, `TestServiceRestartReopensASurvivingGate`, `TestRecoverOpensOnlyAfterTheAbort` |
| B2 | resolved | A 700 ms `Open` succeeds | yes, for the driver bound, the admin bound and the end on `Close` separately |
| B3 | resolved | All 9 failed acks reopen; 199 failed `RELEASED` then `ABORTED` reopen | yes, for the truncate, its sync and the `dirty` mark separately |
| N1 | resolved | | yes, each of the 13 mutants |
| N2 | resolved | A request over missing pins gets `barrier-busy` | yes |
| N3 | resolved | | yes, for the abort, the refused ack and the late ack |
| N4, N5, N7 | resolved in the text | | |
| N6 | resolved as a hard precondition of any daemon key, in the spec and `doc.go` | | |

## Paths the fixes opened

- **Reopen after a restart.** It follows the durable aborts; opening earlier is
  killed by tests. A crash between the abort and the reopen is covered, because
  the next start opens whenever the log holds a set. That makes it open a gate
  this barrier may not have closed; the `Gate` contract now forbids `Open` from
  ending another owner's closing. The gate slice must test that.
- **Reopen bounds.** `driving` is set and read only under the machine lock. The
  driver's 60 s attempt ends on `Close`, and record writes still do not. After
  an admin call's 500 ms the driver takes over at once.
- **Log overwrite.** A crash sweep on the simulated disk covered the failed ack
  (write, failed sync), the abort (truncate, sync, write, sync) and the next
  request (write, sync), before and after each of the 8 operations and with no
  crash, over 40 seeds and random data loss: 720 runs. The log always opened,
  no earlier record was lost, every answered `ABORTED` and `REQUESTED` was
  found, all 4 pins came back and the gate was open.
- **Default daemon.** Unchanged. No non-test code imports
  `internal/snapshot/barrier` or sets `admin.Config.Snapshot`, and `c8e4d512`
  changes no non-test file outside that package and the docs.

## BLOCKING

None.

## NON-BLOCKING

- **R1. Status can show the end while admission is still closed, and three
  tests assume it cannot.** The driver now publishes before `Gate.Open`. With a
  fast gate and a tight poll, 10 of 150 barriers read as ended while closed.
  `TestServiceGateNeverDrains`, `TestServiceHoldTimeout` and
  `TestS01TempDirBarrierFaults` (B1, B2 and B4 deadline) check the gate once,
  right after status ends. They passed 22, 120 and all finished repeats in 70 s
  under `-race`, but a 20 ms pause between the publish and `Open` makes all
  three fail. They can fail on a loaded machine: poll with `eventually`. State
  in the spec too that an ended set does not mean admission is open; a client
  has no field for it today.
- **R2. The restart reopens admission before it reinstalls the pins.** If
  `SetPins` then fails, `NewService` returns an error with the gate open and 0
  pins (probe). Part 2 of the spec says the new A applies the pin rule "before
  it grants anything". A fresh process has an open gate at that point anyway,
  so this is no worse than a crash. Install the pins first, but still attempt
  the reopen when that fails; or require in the wiring slice that a failed
  `NewService` stops retention and serving.
- **R3. A slow driver reopen delays missing pins.** `abort` reopens before it
  installs pins, and the retry of failed pins waits for the machine. With a gate
  that does not open, pins that would have succeeded were still missing after
  4 s, and can be for 60 s per attempt, while status says `pinned: true`. Only
  sets that ended before their pins were installed are affected. Trying the
  pins first in `abort` and `advance` removes it.
- **R4. A record whose sync failed can be accepted by a later open.** The report
  names this. It is older than t15 and gives no wrong outcome for a barrier: the
  gate was still closed, and a client that got an error must read status. But
  the open then appends behind an entry that it never synced itself. Sync the
  file once in `OpenLog` after replay, when the log moves to a real stream or
  before a daemon key.

## Decisions judged

All four are right: the short first `Open` in `NewService`, 60 s for the driver,
refusing a request over missing pins, and syncing the truncate before the
append.

## Verdict

**PASS.** B1, B2 and B3 are resolved and each fix is held by a test. R1 is worth
fixing before the merge, to avoid flaky tests; R2 to R4 can go to the wiring
slice.

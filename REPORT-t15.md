# REPORT t15, round 2: fixes for REVIEW-t15.md

Worker report; drop this commit at merge. Round 1's report is in `548b8717`.

- Branch `claude/homelab-w10-admin-g5gx2k`: round 1 code `fd6c9abd`, merge of
  `origin/main` (`b85afb6c`) `fb37a27d`, fixes `c8e4d512`.
- `uname -n`: `vm`
- `admin.Config.Snapshot` stays unset; no non-test code builds a `Service`.

## Fixes

| Finding | Change | Tests |
| --- | --- | --- |
| B1 | After the restart aborts are durable, `Open` reopens admission whenever the log holds a set. A failed open stays pending for the driver | `TestServiceRestartReopensASurvivingGate`, `TestRecoverOpensOnlyAfterTheAbort` |
| B2 | 500 ms only inside an admin call and `NewService`; 60 s in the driver, ended by `Close`. Both in the `Gate` contract. Status shows the end before the driver's reopen finishes | `TestServiceDriverGivesASlowOpenItsTime`, `TestServiceAdminCallDoesNotWaitForASlowOpen` |
| B3 | After a failed write or sync: truncate to the known size and sync, then append. If either fails nothing is written | `TestLogReopensAfterAFailedAckAndAShorterAbort` (nine entries, failed sync and failed write, clean stop and crash), `TestLogAppendsNothingOverAFailedTruncate` |
| N1 | Tests only | `guards_test.go`, `snapshot_guard_test.go` |
| N2 | A new request is refused with `barrier-busy` while pins of an ended set are missing | `TestServiceMissingPins` |
| N3 | A durable abort answers with its status, so it is audited `applied`; a refused or late hold-ack keeps its reason | `TestServiceMissingPins`, `TestLateAckKeepsItsReasonWithoutPins` |
| N4, N5, N7 | Backup-policy parts 2 and 3, Administration, `Pinner`, `Capturer` and `Service.Close` comments | |
| N6 | Hard precondition of any daemon key, in Backup-policy part 3 and `doc.go` | |

## Red first (B1-B3, before any fix)

- B1: "never happened: admission reopens after the restart abort" and "... after
  the restart" (4 cases); "open after the abort: <nil>, gate closed true"
- B2: "never happened: a slow gate reopens"; "never happened: the driver
  finishes the reopen"
- B3: "barrier log: damaged entry 16 before the tail" for the three journal
  entries with a failed sync, as in the review. The other 15 cases passed
  before the fix. "append over bytes that could not be removed: <nil>"

The N1-N3 tests were written with or after the code. Each guard was then
removed on its own: 28 mutants, all killed, each by a test for that guard. They cover the
B1-B3 fixes, N2, N3 and the 14 non-equivalent survivors of the review.

## Proof, on the merged and fixed code

| Command | Result |
| --- | --- |
| `go build ./...`, `go vet ./...` | clean |
| `GOOS=freebsd GOARCH=amd64 go vet` on admin, snapshot, daemoncli, simtest | clean |
| `golangci-lint run` on the same packages | 0 issues |
| `go test -race` on `internal/admin/...`, `internal/snapshot/...`, `internal/daemoncli/...` | ok |
| `go test -race -count=5 ./internal/snapshot/barrier` | ok, 47.0 s |
| `go test -race ./internal/replication/simtest -run 'S01\|S02'` | ok, 24.4 s |
| README size, doc size, index, live links, `unittest` in `tools/docs` | ok, 62 tests, without this file |

This file makes the index check and one docs unit test fail, because it is not
in the index. That ends when it is dropped. Not run: the full simtest package
and the other packages' tests on the merged code.

## Decisions taken

1. At start the first `Open` also gets the short bound, so `NewService` does
   not block for a minute; the driver takes over at once.
2. The driver's bound is 60 s, twice the longest `gate_ms`. While a slow
   reopen runs, controls are refused with `step-running`.
3. N2: refuse, rather than retry during a barrier: a gate drain or capture
   holds the machine for up to 30 s, which would only lengthen the gap.
4. The truncate is synced before the append, so a crash during the append
   cannot bring the old bytes back behind the new record.

## Open

- After a failed sync and a stop with no further append, the reopened log can
  still take the complete entry it finds as valid, although its sync failed.
  This is how the log behaved before; it is not one of the review's cases.
- The remaining slices of round 1 are unchanged. The authority change is now a
  precondition of the daemon key, not a later slice.

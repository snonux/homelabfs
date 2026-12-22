# REPORT t15: W10 snapshot barrier admin operations and temp-dir S01/S02

Worker report; drop this commit at merge.

- Branch `claude/homelab-w10-admin-g5gx2k`, code commit `fd6c9abd`, based on `5a6e29a8`.
- `uname -n`: `vm`

## What changed

- `internal/admin/snapshot_serve.go`: with `admin.Config.Snapshot` set (nil by
  default), the server serves `snapshot-barrier-request`,
  `snapshot-barrier-status`, `snapshot-hold-ack` and
  `snapshot-barrier-release`. `rollback-preview` and `backup-release` stay
  denied and audited. `admin.CallSnapshot` is the client.
- `internal/snapshot/barrier/service.go`: `barrier.Service` runs the SN09
  machine for the socket. One goroutine advances the barrier, so deadlines
  fire without a client and no admin call waits for a gate, capture or hold.
- Bug fixed in the merged machine (`steps.go`): when `Gate.Close` stopped
  admission but never drained, the gate-timeout abort left admission closed.
- `simtest/trace_snapshot_admin_test.go`: S01 steps 1-7 and S02 with the
  barrier behind the real Unix socket, the real clock, and the barrier log and
  control roots in real directories. In S02 the first rollback uses the S1 set
  that barrier captured. The S01/S02 sim files were refactored to share steps.
- Docs: Administration, Backup-policy parts 2 and 3, Simulation part 5.

## Red first

- `TestGateTimeoutReopensAPartlyClosedGate`: "admission stays closed after
  gate-timeout: closed true opens 0"
- `TestSnapshotHookServesBarrierOperations` and five more admin tests, with the
  types present but no dispatch: "invalid request", or a broken pipe for the
  large frame. `TestSnapshotHookAbsentKeepsAdmin10` passed before and after.
- `TestSnapshotCompletionOutlivesTheRequest`: "audit completion failed;
  inspect audit and status before retry"
- `TestServiceGateNeverDrains`: "barrier-busy ... after 2.000425198s" (the
  refusal came too late for the socket deadline)
- The other `barrier.Service` tests were written after the service. Mutation:
  letting a record write follow the caller's context fails
  `TestServiceRecordOutlivesItsCaller` ("barrier log: sync: context canceled").
- The temp-dir S01/S02 tests passed on their first run. Mutation: never marking
  the gate closed fails the B1, B2 and B4 deadline cases of
  `TestS01TempDirBarrierFaults` ("admission stays closed").

## Proof

| Command | Result |
| --- | --- |
| `go test -race -count=5 ./internal/snapshot/...` | ok (barrier 41.5 s) |
| `go test -race ./internal/admin/... ./internal/daemoncli/...` | ok |
| `go test -race -timeout 40m ./internal/replication/simtest` | ok, 1008.7 s |
| `go test -race -count=2 ./internal/replication/simtest -run 'S01\|S02'` | ok, 111.2 s |
| `go test` on cmd, emergency, metrics, normalnode, recovery, retention, controlledruntime, labrunner, retained9plab, runtimeprep | 28 packages ok |
| `go build ./...`, `go vet ./internal/...` | clean |
| `GOOS=freebsd GOARCH=amd64 go vet` on admin, snapshot, daemoncli | clean |
| `golangci-lint run` on admin, snapshot, simtest | 0 issues |
| doc size, README size, index, live links, `pytest tools/docs` | ok, 62 passed |

- The full simtest race run started before the last `service.go` change (the
  500 ms bounds). The S01/S02 race run, the only simtest users of that file,
  was repeated on the final code. The full run shared the machine with other
  tests, so its time is not a benchmark.
- The FreeBSD vet also ran before that change and was not repeated.
- `split_doc.py verify` was not usable here: it needs commit `ef4ac25b`,
  which this clone lacks, and it already failed on Simulation part 2.

## Decisions taken

1. No daemon key: no closure gate or capture view exists in the daemon, so a
   key could only fail. The hook stays unset, as `replication-lag` did.
2. These four operations use frames up to 512 KiB, because a 256 KiB allowlist
   travels with the request. This deviates from SN08's "keep the existing
   frame limits". All other operations keep their bounds.
3. Release without `abort` only reports. New refusal `step-running`: the
   machine was not free within 500 ms; nothing changed.
4. Closing the service writes nothing; the next open ends the set with
   `ABORTED(restart)`.
5. Corrected Administration.md: without the hook the Read-level names are also
   denied and audited, which is what the code already did.

## Overlap

- 105 (`claude/daemon-retention-gc-resync-6d3rgc`, `445581f1`) and oa5 (merged
  on main): no common file. `git merge-tree` against that branch and against
  `origin/main` `e078dd98` is clean. Merged trees were not built or tested.

## Open

- S01 step 7 covers B1, B2 and B4 over the socket; B3 (pins) only in the
  barrier package's tests.
- S02's second and third rollbacks keep the harness cut under G1.
- The world, gate and snapshot tool are test glue: no ZFS, daemon or lab
  evidence.
- Existing weakness, not changed: after a failed write or sync, a shorter
  record can overwrite a longer one in `barrier.Log` and leave old bytes
  behind it. Reopening drops them as a torn tail or refuses the log.

Remaining slices:

1. Closure gate (`I6` equivalent) and capture view in the daemon, then an
   off-by-default key that sets `Config.Snapshot`.
2. `transition` abort, and a new service when the authority changes.
3. `backup-release` with its REPLACE checks and approval, and
   `rollback-preview`.
4. Kinds 24-26 in A's stream, and the scan of earlier sequencer streams.
5. An `hfsctl snapshot` command.
6. Lab S01/S02 (local orchestrator).

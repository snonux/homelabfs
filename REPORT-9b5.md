# REPORT 9b5: snapshot barrier in the daemon

Branch `claude/homelabfs-cloud-worker-eceis1`, code head `2d3a1e4` (this report is a separate last commit; drop it at merge).
`uname -n`: `vm`. 9b5 was large, so `bb5` and `ab5` are **not started**.

## Result

The barrier runs inside `replication-serve` behind `all_origin_snapshot_holder`, off by default. **With the key on, the daemon
still refuses every barrier request** (`barrier-conflict`, before any effect): it has no checkpoint producer (fb5) and no durable
copies of the other origins' streams. Everything behind that refusal is wired and tested with an injected producer.
Nothing ran on the lab.

## Commits

| Commit | Content |
|---|---|
| `e987882` | `internal/snapshot/barrier`: R2, R3, R4, the transition abort (`Service.Supersede`, `Config.Current`), `ReinstallPins` |
| `139d7b7` | `internal/normalnode`: closure gate (`snapshot_gate.go`) and capture view (`snapshot_view.go`), `sequencer/quiesce.go` |
| `35cd04f` | `internal/daemoncli/snapshotserve.go`: the key, one service per install; specs updated |
| `703d20e`, `2d3a1e4` | a test comment; merge of `origin/main` |

Shared files have small hunks only: `config.go`, `w1keys.go`, `replserve.go`, `node.go`, `replication.go`, `inbound.go`.

## Proof

- **R2-R4 were red first** (`go test ./internal/snapshot/barrier` before the fix):

```
--- FAIL: TestRecoverInstallsPinsBeforeTheReopen   open without pins: pin table unavailable, gate closed false, opens 1
--- FAIL: TestRecoverHoldsPinsWithoutTheAbort      0 pins after the failed open, want 2
--- FAIL: TestAbortTriesPinsBeforeTheReopen        fail 0: <nil>, gate closed false, order [open pins]
--- FAIL: TestServiceAdvanceTriesPinsBeforeTheReopen   order [open pins]
--- FAIL: TestOpenLogSyncsWhatItReplays            reopen: <nil>, 0 entries, want 1
--- FAIL: TestOpenLogRefusesAnUnsyncedReplay       open: <nil>
```

- **Transition, gate and daemon tests were not red first**; they were written with the code. I broke the code on purpose instead,
  and each of these made at least one test fail: `Current` ignored; no check before RELEASED; Supersede without preemption; `Open`
  clearing every hold; no hold at install; `Close` without drain; request not checked; install not ending the service; service
  replaced without a durable abort; no pins on a node that is not A; no refusal without a producer.
- `go test ./...` before the merge: exit 0. After the merge, `go test` on the packages it changed: ok.
- `go test -race`, all ok: `snapshot/...`, `admin/...`, `replication/sequencer` (before the merge); `snapshot/barrier`,
  `normalnode`, `daemoncli`, `simtest -run 'S01|S02|Snapshot'` (after it). New daemon and gate tests also with `-count=5`.
- Build and vet for linux and freebsd/amd64: ok. `golangci-lint`: 10 issues, none in a file 9b5 touches.
- Documentation checks: ok without this report file, which has no line in `docs/Index.md`.
  `split_doc.py verify docs/spec/Backup-policy.md` fails, as it does on `origin/main` (the t15 edits).
- **Key absent:** `TestW1KeysAbsentChangeNothing` (wiring, control-directory listing, goroutine counts) and
  `TestSnapshotKeyAbsent` (admin socket on: no log, gate or service; operations denied).

One existing test changed its expectation: `TestCrashDuringRecovery` asserted that no pins exist before the restart abort; R2 reverses that order.

## Crash points and failures

Tested:
- a crash at every barrier step and during recovery (existing simulator tests, still green);
- an authority change after REQUESTED, gate, capture, CUT, pins, the first ack, and between the last ack and RELEASED;
- Supersede during a gate close, a capture and HELD; its record failing, then retried; its pins failing;
- pins or the abort record failing in recovery; a complete but unsynced log entry followed by power loss; a replay sync failure;
- the drain with an outstanding grant, a busy stream lock and an ended context; another owner's hold; the identical authority
  installed again; a failed install; a stale generation;
- a daemon restart under HELD, as non-A and then as A; a log that fails during replacement; a damaged log at start.

Not tested:
- a killed daemon process or real power loss (the restart test stops cleanly);
- a promise that closes the authority during a barrier (same check as an install, but no end-to-end test);
- a poisoned Machine, or a PUBLISHED that cannot be sent, during the drain;
- a real capture inside the daemon (it is tested in the three-node `normalnode` world);
- the refusal while a transition is attached; real peer partitions; FreeBSD at run time.

## Decisions (safest default; also in the spec, "Daemon wiring decisions (9b5)")

1. One key: the hold tool's name turns the barrier on; it needs `all_origin_admin`.
2. A request that finds admission closed gets `BUSY` and keeps its session. Closing the session would stop the drain.
3. Every install, the identical authority included, closes admission and ends the barrier.
4. A set is complete at the authority check after the last ack. A later install does not undo it.
5. A failed pin install does not prolong the pause after an abort; the driver retries it before any reopen.
6. The log is one file per node, under a fixed stream name. A log with another closure's sets keeps admission closed.

## For the reviewer

- The log is not synchronous with B. An A that has not learned of a promotion can still end a set RELEASED. This needs bb5.
- A PUBLISHED that cannot be sent keeps the gate from draining until `gate_ms` aborts: nothing in `normalnode` resends it today.
- fb5 must read `snapshotServe.Pins` in its lease and report SNAPSHOT as not surveyed while it fails.
- r15 must check the same gate before its transactions are wired.

## Remaining, in order

1. 9b5 rest, after fb5: a production `SnapshotEvidence` set as `serveOptions.capture`, then a real capture in the daemon.
2. bb5: kinds 24-26 in A's stream, and the scan of earlier sequencer streams.
3. ab5: `backup-release` with its REPLACE checks and approval, `rollback-preview`, `hfsctl snapshot`.
4. The independent durability review, before merge.

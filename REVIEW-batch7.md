# Batch review 7: ic5, jc5, uc5, nc5, 7b5 (last commit)

Reviewed tree: main at `5b775355`. Report only; no code was changed.

Result: **0 BLOCKING, 10 NON-BLOCKING** (N1 to N10).

| Task | Text met | Correct | A test notices the undone change | Findings |
|---|---|---|---|---|
| ic5 (`3ba36e16`, `2b0c3256`) | yes; batch 6's N4 to N6 were left out on purpose | yes | yes | N10 |
| jc5 (`97920c89`) | yes; nc5 later replaced its mechanism | yes | yes | none |
| uc5 (`bef638be`) | yes | yes | yes | N5 |
| nc5 (`aa0ee030`) | yes | yes, with two limits | partly | N1 to N4 |
| merge `00fc0a0b`, by hand | - | yes, nothing lost | yes | none |
| 7b5 (`93c22b4`, `5b775355`) | for the lock file only | yes | yes | N6 to N9 |

"Tried" means run. "By reading" means not run.

## Findings (all non-blocking)

### N1 (nc5): a fault that alternates with successes logs every time

- Where: `internal/daemoncli/faultlog.go:56-61`. A success deletes the whole
  memory, with the time and the four-text limit.
- Tried: 100 rounds of `report("dial", peer, refused)`, then
  `report("dial", peer, nil)`, one second apart: **100 lines in 200 s**. The
  old rule dropped a text equal to the last one, so it gave 1 (by reading).
- Effect: more log lines, no unbounded memory. It affects `dial`,
  `accepted session` and B's answers. `serveHostAPI` is protected by
  `csiSteady`.
- Fix: end a fault only after it was good for some time, as `serveHostAPI` does.

### N2 (nc5): the fifth cause and the last count can be lost

- Where: the same `delete`, with `faultlog.go:95-97`.
- Tried: errors e1 to e4, then "fifth cause" three times, then a success, then
  e1. The log has 5 lines; "fifth cause" is in **none**, and
  `suppressed_before` is in none.
- Effect: an operator does not learn that a further cause existed.
- Fix: log the open count when a success ends a fault.

### N3 (nc5): three of its success reports have no test

Each was undone alone. The whole `internal/daemoncli` package passed, for the
third also `internal/snapshot/...`:

- `replserve_loops.go:158` and `:162`: a session or a dial that succeeds ends
  the peer's dial fault. (Undoing `:158` alone ran with the logging tests only.)
- `replserve_loops.go:150`: an authority install that succeeds ends its fault.
- `internal/snapshot/barrier/service.go:334`: an operator's abort ends a
  failing step. The comment at `:317` promises this.

Effect: if one is lost, a returning fault stays silent for up to an hour, which
is what nc5 was to prevent. Reproduce: delete the line, or wrap it in
`if err != nil`, and run the package.

### N4 (nc5): a stale document line, and faults that end only by time

- `docs/spec/Configuration.md:164-166` says B's log has the cause "once until
  the operation works again". It is now also logged each hour with
  `suppressed_before`, up to four causes in an hour, and the line ends in
  `(fetch|store|decide)`. Reproduce: compare with `faultlog.go:92-101` and
  `snapshotserve.go:126-139`.
- The commit names its gap: the fault of a node that stops being A ends only by
  time. By reading, the same holds for `dial` to a peer that is no longer
  dialled: its memory stays, and the same error can be silent for up to an hour.

### N5 (uc5, both older than the task): two cases the comment does not name

- Where: `internal/normalnode/node.go:314-321`.
- Tried: an attached service whose `Close` calls `node.Close()` **hangs** (3 s
  wait), now in `sync.Once`, before in the mutex (by reading). No caller on
  main does this.
- Tried: a service panics in `Close` and the caller recovers. The second
  `Close` returns **nil**, but the next `Start` says "exclusive node lifecycle:
  resource temporarily unavailable". So "returns its result" is not true then.
- Fix: one sentence in the comment ("a service must not call it").

### N6 (7b5): "a full home disk must not keep Rocky down" is true for the lock only

- Where: comment `tools/lab/fence-window.sh:108-109`.
- Tried with the suite's fakes, `finish --apply` on a run that owes one:

| What cannot be written | rc | Rocky |
|---|---|---|
| the lock (the suite's own test) | 1 | started |
| `finish/f3.txt` in the evidence (`/dev/full`) | 1, "f3 gives no answer about Rocky" | **not started** |
| `driver.log` (`/dev/full`) | 2, "cannot write" | **not started** |
| the lock cannot be opened (a directory) | 2, "cannot open" (`fence-owed.sh:179`) | **not started** |

- The evidence is in the checkout by default, usually on the same home disk.
  So a really full disk still keeps Rocky down.
- `docs/lab/Fence-exercise-sheet.md:431` says so ("later down; free space,
  repeat `finish --apply`"). The behaviour is documented; the comment is too
  wide.
- The message of the second row points at f3, though the disk is the cause.
- Fix: narrow the comment to "a lock that cannot be written", and name the disk
  in the message.

### N7 (7b5): an interrupted window does not name the unwritable lock

- Where: `on_exit`, `fence-window.sh:132`: the result of `note_lock end` is
  ignored. The commit says the failure "at the end of any step is named".
- Tried: SIGTERM during `window`, with `sync` of the lock failing from then on.
  Rocky was started and healthy, and the log ends in `RESULT STOP window`, but
  no line says "cannot be written".
- Fix: the same message as at `:1032`.

### N8 (7b5): the sheet has no row for the new message

- `grep "cannot be written" docs/lab/Fence-exercise-sheet.md` finds nothing.
  The message itself says what to do (free the disk, then `owed`).

### N9 (7b5, by reading): a failed write can leave the lock empty

- Where: `fence-owed.sh:203`: `>` truncates the file before the write.
- On a full disk the names of other runs that owe can be gone. `known_runs`
  still finds those whose folder is there, and an empty file counts as damaged,
  so it fails closed (`OWES FINISH ?`).
- Fix: write a new file beside it, or check for space first.

### N10 (ic5, nit): two functions over 50 lines grew by about 3 lines

- `attempt` (`internal/nodemount/unmount.go:179`, 60 lines) and `runCase`
  (`internal/storage/storagecrash/harness_test.go:704`, 62). Both were over 50
  before. uc5's file has older ones too: `Start` (56) and `startReplication`
  (65), not changed by it. nc5 and jc5 changed no function to over 50.

## What was asked and is right

- **uc5, what runs while services close** (by reading, unless a test is named):
  - Installs: `InstallAuthority` never took this lock, so nothing changes. In
    the daemon the dial loop has returned and the admin socket is closed before
    `node.Close`. `Replication` closes last and then refuses installs.
  - Admission: `Attach`, `AttachTransition` and `TransitionParticipant` are
    refused, because `closed` is set before anything closes.
  - Sessions: the endpoint still closes first, then the services in reverse,
    then the lifetime.
  - New is only that reads such as `SnapshotCurrent` go on. That is the fix.
  - A second `Close` waits for the first and returns its result.
  - `-race -count=5` over the close and fault-log tests found nothing.
- **nc5, memory:** at most 64 memories plus one for each operation, with four
  hashes each. Tests hold both limits.
- **Merge `00fc0a0b`:** the diff to its first parent has only the topics' own
  hunks and three hand edits: `supervise_api.go:113` and `nfscsi.go:459` pass
  `ListenAndServe`, and jc5's test uses `report`. 7c5's part is complete. Every
  run of the refusing API gets its own memory, as before.
- **jc5:** its test stays and still notices when the success report is removed.
- **ic5:** the superseded wait is reported from its own index. The three
  corrected documents now match the code. `apply_local_test.go` measures at
  least 3 rounds. The storagecrash package took 306 s of Go's 600 s, beside
  other work.

## Main lines undone, one at a time (`go test -overlay`)

| Undone | Noticed by |
|---|---|
| ic5: index of the superseded wait | `TestFailedWriteReportsNoSupersededWait` |
| ic5: at least 3 rounds | `TestApplyWorkTimeFailsForGrowth` |
| ic5: product refuses each reuse with a progress leftover | `TestCrashCoverage`, the 4 `apply.after_apply#3/live/progress-*/reuse` cases |
| uc5: lock held while services close | `TestCloseHoldsNoLockWhileServicesClose`, `TestSnapshotDaemonStopsDuringABarrier` |
| uc5: no `closeOnce` | `TestStartupOrderingAndDrain` |
| uc5: `closed` not set | `TestCloseHoldsNoLockWhileServicesClose` |
| jc5, nc5: A's opening reports no success | `TestSnapshotAReportsAReturningError` |
| nc5: a success keeps the fault | `TestReportSuccessEndsTheFault` and 3 more |
| nc5: no peer in the key | `TestReportSuccessEndsTheFault`, `TestReportBoundsTheTexts`, `TestReportBoundsTheMemories` |
| nc5: no limit of memories / of texts | `TestReportBoundsTheMemories` / `TestReportBoundsTheTexts` |
| nc5: no hourly repeat | `TestReportALastingFaultRarely`, `TestServeHostAPIReportsAFaultOnce` |
| nc5: one memory for all B answers | `TestSnapshotBReportsAReturningError` |
| nc5: host API never ends a fault | `TestServeHostAPIReportsAFaultOnce` |
| nc5: driver's step / pins report no success | `TestServiceReportsTheEndOfAFault` |
| nc5: dial / authority / idle step report no success | **nothing** (N3) |
| 7b5: `finish` refused like the others; end message removed | `test_only_finish_goes_on` |

For the reuse case the filter is
`-run 'TestCrashCoverage/cases/apply.after_apply#3'`. The parent test fails on
any filtered run, because cases that did not run count as failures. A control
without the mutant had no failure in the cases that ran.

## Runs

Linux, 4 CPUs, no lab host.

| Run | Result |
|---|---|
| `go test` daemoncli, normalnode, snapshot/..., nodemount | ok |
| `go test` storage/storagecrash | ok, 306 s |
| `go test -race -count=5`, close and fault-log tests of normalnode and daemoncli | ok |
| `python3 tools/lab/test_fence_owed.py` | 22 tests, ok, 205 s |

Not run: the whole of `internal/storage` (only `TestApplyWork*`, under the
mutant), the other fence suites, a full `-race`, FreeBSD, a truly full disk.
The probes and mutants are not in this branch.

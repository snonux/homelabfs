# Review round 1 for 9b5 (first slice)

> **What:** independent durability review of the snapshot barrier in
> `replication-serve` behind `all_origin_snapshot_holder`, code head `2d3a1e41`,
> merge base `6540ad9d`. **When:** before merging 9b5, and before fb5 supplies a
> checkpoint producer. **Sections:** Checks; BLOCKING; NON-BLOCKING; What holds;
> Verdict. Drop this file at merge.

No code was changed and no lab host was contacted. Probes and mutants ran in
scratch copies and are not on this branch.

## Checks

| Check | Result |
| --- | --- |
| `go build ./...`, `go vet ./...`, linux and freebsd/amd64 | clean |
| `golangci-lint run ./...` | 10 issues, none in a file 9b5 touches |
| README size, doc size (`--base 6540ad9d`), index, live links, `tools/docs` unittest (62), at `2d3a1e41` | ok; this file and the report add an index failure until they are dropped |
| `go test -race`: `snapshot/...`, `admin/...`, `normalnode`, `daemoncli`, `replication/{sequencer,origin,allorigin}`, `recovery/transition`, `checkpoint/closure`, `emergency/admit`, `retained9plab`, `runtimeprep`, `cmd/homelabfs` | ok |
| `go test -race ./internal/controlledruntime` | ok, 1596 s |
| `go test -race ./internal/replication/simtest -run 'S01\|S02\|Snapshot'` | ok, 48 s |
| 64 mutants of the guards | 38 killed by the tests of their package, 26 not (N2) |
| Own probes with `-race`, and a random fault sweep of the Machine without it | below |

Not run: `crap-check.sh` (not installed here), the rest of `simtest`, FreeBSD at
run time, real power loss.

`Red first:` the report shows it for R2, R3 and R4. It says openly that the
transition, gate and daemon tests were written with the code and checked by
breaking it. I accept that for new, off-by-default code, except where N2 shows
that nothing fails.

### The items the report lists as not tested

| Item | What I did | Result |
| --- | --- | --- |
| Killed process | SIGKILL of a daemon process with 0, 5 and 9 acks, 3 times each, then a restart | `ABORTED(restart)`, or still `RELEASED` with all 9 acks; pins held; admission open |
| Promise during a barrier | under `HELD` with 8 of 9 acks, with no further ack, and during the drain | last ack refused; `ABORTED(transition)`; pins kept; gate open after 55 ms, not after `hold_ms` |
| Poisoned Machine | poisoned, then `Close` | fails at once with `ErrPoisoned`, no cut; `Open` leaves no hold |
| `PUBLISHED` that cannot be sent | sending blocked during the drain | `Close` ends with its context, no cut. The next write then waits exactly as it does without a barrier; a resend frees it, and the next `Close` succeeds |
| Attached transition | attached before the request, and under `HELD` | before: `barrier-conflict`. Under `HELD`: the barrier goes on (N1) |

After SIGKILL the old admin socket file refuses the next start ("existing admin
socket path preserved"). That rule is older than 9b5; the probe removed the
file. SIGKILL does not lose the page cache, so only the simulator covers power
loss.

### Other probes

- **Fault sweep of the barrier Machine** (2774 seeds, 40 s): random requests,
  steps, acks, aborts, authority changes, service replacements, failed writes,
  syncs, truncates, pin installs and gate opens, and power loss. 265 sets were
  released and about 5800 aborted. No record was lost or changed. No set was
  `RELEASED` without 9 acks or after its authority changed. No pin of a set with
  a `CUT` was missing unless its install had failed and was reported. The gate
  was closed exactly when a barrier or a pending reopen needed it, and every
  seed recovered.
- **Requests racing `Close`** (40 rounds): 10 admitted, 230 refused. Neither the
  stream nor the cut moved after `Close` returned nil.
- **Identical installs racing a whole barrier** (204 rounds, 1 to 4 installs):
  133 `ABORTED`, 71 `RELEASED`, each of those with every ack; pins held and
  admission open at the end.
- **Identical reinstall that loses an outstanding grant:** `Close` does not
  report drained, and no hold is left.
- **No producer, over a log with an old set:** a new set gets
  `barrier-conflict`, a repeat of the old request returns its status only, acks
  are refused, and the log and the gate do not change.

## BLOCKING

none

## NON-BLOCKING

**N1. A transition attached during a barrier does not end it. Fix or state it
before fb5.** `Conflict` is read only at `B0`. `SnapshotCurrent`
(`normalnode/snapshot_gate.go:144`) looks only at the install and the promise.
Steps: reach `HELD` with an injected producer, attach a transition over the
closure, send the last acks. The set ends `RELEASED`, although part 02 ("Abort")
lists a transition among the causes of `ABORTED(transition)`.
It does not block: no production code attaches a transition, and a producer is
needed to reach `HELD`. The set was also complete under an unchanged authority,
and the transition's own install would abort a barrier still running.
Related: `SnapshotConflict` (`snapshot_gate.go:275`) checks readiness and
transitions, but not loss, emergency, membership change or trim lease, which
part 02 also lists.

**N2. Guards that no test in the suite covers.** The mutants below pass their
package's tests. The daemon ones also pass the whole `daemoncli` suite. My
probes kill those marked *. The two `Close` mutants of the daemon did not run
against the probes (time limit).

- Daemon (`daemoncli/snapshotserve.go`):
  - **`AdmitSnapshots` never called\*.** With the key on, such a daemon answers
    `BUSY` to every write for ever, and no test notices. Add this test first;
  - `AdmitSnapshots` called before the service holds the pins;
  - `Pins` never failing while the pins are unknown. fb5 will rely on this;
  - `Current`\* or `Conflict`\* not wired; no retry after a failed reconcile;
    `Close` not closing the service.
- Gate (`normalnode`):
  - a promise ignored by `SnapshotCurrent`\*; transitions or readiness ignored
    by `SnapshotConflict`; `Close` without the generation check;
  - a drain step that does not pump\*, treats poison as transient\*, or uses the
    caller's context (which could poison the Machine);
  - `Quiescent` ignoring queued work or barriers; the cut taken without the
    hold, or without quiescence\*;
  - an operation the Machine already has refused as `BUSY`; no hold before the
    first install; `StopSnapshots` not waiting.
- Barrier: no authority check at the start of a step, or at a hold-ack;
  `Supersede` not preempting a running step; `Publish` errors ignored in the
  capture. The report says a "Supersede without preemption" break made a test
  fail. Mine, which removes the `preempt` calls in `Supersede`, does not.

Some are second lines of defence: the check before `RELEASED` also catches what
the hold-ack check would. `Close skips the drain step` made
`TestNFSServeFailForGood` fail once. That test does not use the key and passed 8
of 8 on the clean head, so I count the mutant as surviving.

**N3. Part 02 is out of date** (`02-restore-plan-and-barrier.md`). Correct it
with the merge:

- line 201 says that no daemon command sets the hook. `replication-serve` does
  now, as Administration.md says;
- line 239 says that no merged code has an equivalent closure gate;
- "Deadlines and restart" gives the abort before the pins. Part 03 and the code
  install the pins first.

The reviewer card lists a false doc claim as blocking. I apply this review's
narrower rule, a concrete failure with steps, and there is none here.

**N4. `Pins` can say "known" when an install failed.** `snapshotServe.set` marks
the pins as installed for every caller. After an abort whose pin install failed,
`Supersede` returns nil and `reconcile` calls `set(nil, 0)`, so `Pins` succeeds
without that set's pins until the next service or `pinOnly` run. It cannot
happen today, because `MemPins.SetPins` never fails. It matters once fb5 uses a
table that can fail.

**N5. `Pins` also succeeds between the durable `CUT` and `SetPins`.** Retention
that reads it in that moment misses the new set's floors. The daemon runs no
retention. fb5 must take the lease or the table so that this window is closed.

**N6. R4's limit.** The sync after a replay is right. On a filesystem that marks
pages clean after a failed `fsync`, a later sync can succeed without writing
them. This is reasoning, not a test. Name it beside R4 if such a filesystem is
ever supported.

## What holds

- **RELEASED.** It needs every ack, installed pins and a valid authority at the
  check after the last ack, while the gate is still closed. The cut is read at
  the drained gate under the stream lock, so it is not mixed. A capture under
  another authority is not recorded.
- **Gate ownership.** `Open` ends only the barrier's hold, and
  `AdmitSnapshots` only the hold of the install it was called for
  (`TestSnapshotGateOpenKeepsOtherHolds`, killed when broken).
- **Closed for good.** Not found, except where it is documented: a log that
  cannot be written, a damaged log, and a log that holds another closure's sets
  (decision 6; still closed after 3 s in a probe). All fail closed, and an
  operator must act.
- **Pins.** Recovery, abort and the driver all try them before a reopen. A node
  that is not A holds the pins of its log. Limits: N4 and N5.
- **Admission.** `Replication.Request`, inside the stream lock, is the only
  non-test caller of `Machine.Submit`. r15 must use the same gate, as the spec
  says.
- **After an abort.** `BUSY` keeps the session, and ordinary writes went on in
  every probe. A `PUBLISHED` that cannot be sent blocks them with or without a
  barrier.
- **`TestCrashDuringRecovery`: the new expectation is right.** Pins depend only
  on `CUT` and kind 26 records, never on the abort. Installing them first is
  stricter and still meets "before it grants anything". Only the order of the
  words in part 02 differs (N3).
- **Log not synchronous with B: acceptable for this slice.** An A that has not
  heard of a promotion could end a set `RELEASED`, but it must first accept a
  request. Without a producer every new request is refused before any effect,
  also over an old log, after a restart and after a reinstall. Only tests set
  `serveOptions.capture`. **bb5, or another check with B, must therefore land
  before or with fb5's producer.**
- **Key absent: nothing changes.** `TestW1KeysAbsentChangeNothing`,
  `TestSnapshotKeyAbsent` and `TestNFSKeysAbsentChangeNothing` pass with
  `-race`. The first and the last differ from the merge base only in their lists
  of key names. Building the gate, or serving, without the key is killed by the
  first two. By reading, the nil gate and nil service paths do nothing.

## Verdict

**PASS.** Before fb5 enables a producer: N1, the `AdmitSnapshots` and `Pins`
tests of N2, N4, N5, and bb5. N3 is a text fix for the merge.

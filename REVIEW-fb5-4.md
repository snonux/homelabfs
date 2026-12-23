# Review of fb5 slice 4, the survey

> **Summary.** Independent durability review, report only. Reviewed:
> `origin/fb5-slice4` at `2c4a8f88` (base main `919e4d88`). Verdict: **PASS**, no
> blocking finding. One serious fault was found next to the slice: a daemon that
> stops during a snapshot barrier can hang. It is on main since bb5 (N1).
> Sections: answers, findings, rules undone, trial merges, checks run, verdict.

## Answers

**1. Can it miss a holder, count an old one, or mix two moments? No.**

| Holder | Why it is not missed |
| --- | --- |
| Lease, capture | One holder at a time, and only inside the authority lease, which a capture needs too |
| Snapshot, backup | The gate's holds are read first, then the pins. A barrier that starts later cannot write its CUT before the pass ends, as its capture needs the lease. A CUT without installed pins makes `Pins` fail |
| Barrier records, kinds 24 to 26 | **Not kept by this branch alone** (stated, "Not done" 13). With gb5 merged they stay (probe) |
| Foreign stream | Must be in the inventory, else no lease. `VerifyArchive` refuses every stream but A's own |
| Orphan, open file, reservation | In the baseline at K. It is read and decoded before any unlink. A pending or pinned version refuses the capture. Transaction frames and unknown kinds leave the categories unsurveyed |
| Replica that is behind | Unchanged: the delivery floor from its durable checkpoint. A removed replica has no source, so nothing goes |

- A holder that has moved on costs a retry, never a frame. The survey is made again
  in each pass.
- Two moments: only frames up to the leased cut can go, and all of them were there
  before the survey. Later frames stay. An older leased checkpoint must still
  verify against today's authority, inventory and promise.

**2. A crash or a failed sync at each step.** The slice's own test does this on both
disks. My model adds random order: 24 seeds of 40 steps (deliver, trim, capture,
barrier, restart, crash, pins, one failed step). Every frame stayed in the stream or
in the verified archive, no pinned frame went, and all streams drained in the end.
It passes on the branch and on the gb5 merge.

**3 and 4. "Nothing is trimmed with today's sources": proven.**

- By test: all 127 incomplete sets of the 7 sources, in 3 states (fresh, release
  discharged, trim half done). No release frame, no unlink and no writing disk step.
  With all 7 the trim finishes.
- By reading: a missing source is left out of `Surveyed`, its floor is UNKNOWN, and
  both the pass and `retention.Trim` itself refuse that. No code outside tests builds
  a leaser, `CheckpointOptions` or `RetentionOptions`.

**5. The leaser's bound.** One holder, one producer, A's own stream, up to the leased
cut. The survey reads up to the end it saw at its start. The walk ends at the
release's own prefix. A change of authority and `Close` end it.

**6. bb5's changes.** All uses are right.

- *Ended callers in the promise store:* such a call changes nothing, so no hook runs
  and the pass may go on. A real change or a failed write runs the hook, which cancels
  the pass. The pass also asks the floor itself.
- *`barrier.ErrRefused`:* the code of fb5 does not use it; only "Not done" 12 does, "from
  reading, not from a test". I tested the first part: after a refused CUT the gate stays
  closed and the pins stay unknown, so nothing is trimmed. After a refused REQUESTED the
  gate is open and the pins are known. `closurestore.ErrRefused` is another error.

## Findings

**BLOCKING: none.**

**NON-BLOCKING**

- **N1. A daemon can hang when it stops during a barrier (bb5, on main; not this
  slice).** `Node.Close` holds `n.mu` while it closes the services
  (`internal/normalnode/node.go:317`). `snapshotServe.Close` waits for the barrier's
  driver, and the driver asks `Node.SnapshotCurrent`, which needs `n.mu`
  (`snapshot_gate.go:338`). It happened by itself once, in
  `TestSnapshotUnawareSequencerNeverReleases` on the gb5 merge (8 minutes, then the
  test timeout); 60 repeats of that test on the slice passed.
  *To see it each time:* hold a barrier, attach a service whose `Close` takes 300 ms,
  stop the daemon. It never stops. Only a daemon with `all_origin_snapshot_holder` is
  affected, and no data is lost. It needs its own task: close the services outside
  `n.mu`.
- **N2. A full stream can stay full until a new epoch.** Full at an install, and then a
  new stream in the inventory: every pass ends with "obligated stream … is not listed",
  and the loop publishes nothing (probe, 6 passes). "Not done" 10 names the condition,
  but no longer says "required before wiring". It should.
- **N3. One transaction frame stops the trim for good.** A retained frame that is not on
  the `plainFrame` list leaves HOME, TRANSACTION and RESULT unsurveyed. So nothing goes,
  and that frame never leaves either. Safe, but it belongs in "Not done". From reading.
- **N4. The rule "every retained frame" has no test.** With
  `out.known = plainFrame(...)` (only the last frame counts,
  `checkpoint_lease.go:282`) all tests pass. Of the surviving mutants this is the one that
  could release too much. Wanted: a transaction frame followed by a plain one.
- **N5. Two more rules without a test:** the baseline is decoded (`:415`), and the
  promise is given to the verifier (`:370`).
- **N6. "Every retained frame is read" is not exact.** After a half-done trim the cursor
  starts at the anchor. The frames below it were checked by the pass that released them.
- **N7. A damaged predecessor on the walk refuses the lease.** The comment at `leased`
  reads as if the current checkpoint were then used. Safe; correct the comment.
- **N8. Cost, not measured.** Each pass reads the whole stream once more under the
  authority lease. That can hold a barrier's capture up to its cut timeout.
- **N9.** `gofmt -l` lists `checkpoint_lease_test.go`.

## Rules undone

53 mutants of `checkpoint_lease.go` and `checkpoint.go`, one rule each: 41 noticed, 12 not.

| Noticed by | Rules |
| --- | --- |
| `TestLeaseNeedsEverySource` | a missing source is not empty (surveys, snapshots, holds), wrong category, a failed survey, which surveys may be supplied |
| `TestLeaseReadsTheSnapshotPins` | hold of the barrier, hold of an install, hold before pins, pins kept, unknown pins, the lease is freed after an error |
| `TestLeaseSurveysOnlyFramesItKnows` | unknown kinds, grants of a transaction, fragments, kind 24, categories left out |
| `TestLeaseTrimsUnderOneCheckpoint`, `TestLeaseARemnantIsNotFinished`, `TestLeaseAfterANewStream` | which checkpoint is leased, when a release is finished, verified again, freed at release |
| `TestLeaseVerifiesWhatItPromised` | other stream, beyond the cut, baseline read, archive read |
| `TestLeaseRefusals` | one holder, authority lease, sequencer, volume, one producer, after release, after `Close` |
| `TestLeaseNewStreamMakesACheckpoint`, `TestLeaseFailureAtEveryStep`, `TestCheckpointNeedsTheWholeInventory` | inventory, predecessor, new stream, lease ID, complete inventory |

| Not noticed | Meaning |
| --- | --- |
| only the last frame counts | N4 |
| baseline not decoded; promise not given | N5 |
| `VerifyArchive` does not register with `Close` | a `Close` might not wait for the check |
| kinds 25, 26, frontier, barrier, policy, seal off the list (6) | trims less; harmless |
| walk not bounded by the release; release of another stream counts | more reading only; harmless |

## Trial merges

- **`2c5-merge`:** clean. It landed on main during this review (`fb170c9e`); the slice
  merges cleanly into that too. The merged tests pass.
- **`gb5-retention-wiring`:** one conflict, text only, in
  `docs/spec/Checkpoints-W3-daemon-retention.md`, "Not done" 1 to 3. Keep item 1 of fb5
  and items 2 and 3 of gb5. The code merges cleanly. It moved to `305a36e9` during
  this review; I repeated the merge and the tests of `normalnode` and `daemoncli` with it.
- With gb5 a barrier record in A's stream stays (1 before, 1 after); on this branch
  alone it goes (1 before, 0 after). **So gb5 must land before any wiring.**
- gb5 makes one pass per stream. For copies and earlier own streams this leaser gives an
  error, and nothing goes. Safe, but it is reported in each pass.

## Checks run

| Check | Result |
| --- | --- |
| `go test -race` of `normalnode` | ok, 442 s |
| `go test -race` of `daemoncli`, `snapshot`, `snapshot/barrier`, `checkpoint/...`, `retention`, `recovery/promise` | ok |
| `go test -race ./internal/snapshot/book` | timeout at 10 minutes, machine overloaded; ok without `-race`, 119 s. The slice does not touch it |
| Merge with `2c5-merge`: `fsservice`, `nfsfront`, `journal/record`; `TestLease` and `TestCheckpoint` | ok |
| Merge with gb5 `305a36e9`: `normalnode` with my probes, `daemoncli` | ok |
| Merge with gb5 `37616d00`: `normalnode`, `retention`, `replication/...`, `snapshot/...`, `checkpoint/...` | ok |
| The same, `daemoncli` | failed twice: once `TestRetentionServeKeyAloneKeepsEverything` under load (alone it passes; `305a36e9` changes that test for slow machines), once N1 |
| `go vet`, also for FreeBSD; `golangci-lint` on `normalnode` | ok |
| Documentation checks: links, sizes, README | ok |

My first `-race` run of `normalnode` hit the 10 minute limit, as the mutants ran at the
same time; the result above is the repeat. Not run: `crap-check.sh` (not available
here) and anything on the lab.

## Verdict

**PASS**

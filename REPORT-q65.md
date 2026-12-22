# q65: the operation-ID set follows the trimmed journal

- Branch `q65-opid-trim`, code commit `64462b4`, on top of m65 at `8d873a8`.
  This report is a separate last commit; drop it at merge. q65 merges only
  after m65.
- `uname -n`: `vm`

## Result

With Trim on, a long run no longer gets `NO_SPACE` from the operation-ID set.
The set is now exactly what a restart builds. In the test run it held at most
32 IDs, where it used to fill its budget of 14,336. With Trim off (the
default) nothing changes: each new step is behind `Storage.Trim`, and the
change in `DropTo` runs only after a trim.

## Cause

The IDs of the writes were already dropped. What stayed were IDs that no frame
header carries: one per pin (each open/close cycle) and one per journal
segment.

The live trim also forgot two kinds of ID that a restart keeps:

1. the operation of a create, which its reservation file still carries;
2. the operation of a COMMIT when the floor lies between it and its MUTATION.

## The rule, and why forgetting is safe

Full text: `docs/spec/Durability/03-reuse-trim-performance.md`, "Operation IDs
under Trim".

- The set stops the service from issuing an ID twice. It does not stop a
  second apply: the receipt does that, and after a trim the per-kind
  precondition (design 6.1, D3).
- A caller may repeat an ID for no time at all, because no caller can:
  `fsapi.Command` has no operation ID, and `PlanControlled` refuses while Trim
  is on.
- Frames at or below the floor are never replayed, and a restart already
  forgets their IDs. I found this rule safe for a single node.
- Bound: `Apply.MaxFrames + Limits.Reservations`, below the budget.

## What changed

- `internal/fsservice/opids.go` (new): when an ID enters and leaves the set.
- `reservation.go`, `service.go`, `trim.go`, `types.go`: call it.
- `internal/apply/window.go`: `DropTo` does not report an ID that a retained
  frame carries.
- Two existing tests changed because they pinned the old behaviour:
  `TestTrimDropsOperationIDs` (the create's ID stays) and
  `TestDropToForgetsThroughTheFloor` (its fixture shares one ID between
  structural frames).
- Docs: Durability part 3, `Performance.md`, S6b plan part 3.

## Proof

Red first, default limits, before the change:

```
opid_trim_test.go:40: cycle 10228, operation 4: NO_SPACE with 14336 of 14336 operation IDs held, {... Trims:4090 Removed:4090 ...}
--- FAIL: TestTrimmedRunPastIDBudget (14.01s)
```

The final, faster form of the test is red against the old leak too (cycle
11,929, same message). After the change: `12365 cycles, 2472 segments trimmed,
at most 32 of 14336 operation IDs held`.

"Default limits" means every limit; the test uses small segments and
intervals, see finding 1.

| Test | Shows |
|---|---|
| `TestLiveIDSetEqualsRestart` | live set equals the set built by the start's own code after every command, with a trim cut short at each of its 3 stages, and after a real restart |
| `TestIDSetAfterKill` | 12 process deaths (3 commit points, 3 trim points, 2 hits each): the restart keeps nothing the live set had forgotten |
| `TestDropToKeepsSplitOperation` | floor between MUTATION and COMMIT |

Four mutants each fail these tests: no reservation guard; IDs recorded at
issue; split operation dropped; IDs not recorded at append.

m65's `TestRestartBoundedByHistory` (64,000 writes) passes with both raised
limits removed (run through `-overlay`; the harness file is not changed).

| Run | Result |
|---|---|
| `go build ./...`; `go vet` on fsservice, apply, storage | ok |
| `golangci-lint run` on fsservice, apply | 1 finding, S1040 at `reopen_budget_test.go:488`, not touched here |
| `-race`: fsservice, apply, storage, journal, checkpoint | ok |
| `-race` and plain: storagecrash (on tmpfs) | ok |
| `-race`: daemoncli, fuseadapter, nfsbudget, nfsfront, allorigin, sequencer, sim | ok |
| `-race`: normalnode | 1 failure, then ok on a second full run; see finding 2 |
| plain: all of those importers, `simtest` | ok |
| plain: the frozen 9p packages | ok |

Not run: `simtest` and the 9p packages under `-race` (Test-automation.md puts
them after the merge), storagecrash on a disk, anything on FreeBSD/ZFS.

## Findings, not fixed

1. **Trim never runs when all sizes are at their defaults.**
   `Apply.MaxFrames` (4,096) fills before the first 8 MiB segment closes, so
   there is nothing to trim: one-byte write 1,789 got `NO_SPACE` with 3,583
   frames and 0 trims. This also gates turning Trim on outside tests, for any
   configuration that keeps the default frame limit. The NFS budget sets
   131,072 frames; I did not run that case. Needs its own task.
2. **Flaky test, older than this change:**
   `TestDeliveryCatchesUpOfflineReplicaAndAdminLagReturnsToZero`
   (normalnode). It can see "converged" before the frames it just appended.
   It also failed once in a repeat run on the base `8d873a8`.
3. **Reservation files are never removed**, and `Limits.Reservations`
   (default 4,096) counts them. By reading the code, a volume so accepts about
   4,096 creates in its life, with Trim on or off. Not tested here.

## Decisions taken

- Restart's rule used as it is; no limit raised.
- Reservation IDs are kept although their frames are trimmed, since a restart
  keeps them and refuses two files with one operation.
- m65's harness is left alone; its raised limits can go once m65 is merged.

## Left open

- Independent durability review.
- Merge m65 again if it changes.
- Replicas: `105`/`8r3` must argue the rule again (D3 is single node only).

# Review of q65 (operation-ID set under Trim), round 1

Review round 1 for q65

- Reviewed: `64462b4` against its parent `8d873a8e`. m65 has its own review;
  nothing of it is judged here. `REPORT-q65.md` was read as claims only.
- Machine: cloud container, 4 cores, Linux. No lab host.

STATUS: the race run, the importing packages and the crash suite's trim group
were still running at this push. The verdict line is provisional until then.

## Answers

| Question | Answer |
|---|---|
| Can an operation ID be issued twice? | Not in practice. It takes two equal random UUIDs (N3). |
| Can a repeated operation be applied twice after a trim? | No. No client command carries an ID. I replayed a trimmed write, create and unlink with their own IDs: each got `STALE`, the object did not change, the service blocked. |
| Crash in trim or commit, restart, trim cut short? | Safe. The process dies, so its live set dies with it; the next start builds the set from the floor it chose. A failed trim keeps more IDs, never fewer. |
| Is the live set what a restart builds? | Yes, between commands and once the window has moved to the floor. Just after a commit, or after a trim that unlinked nothing, it holds extra IDs, as the spec says. |
| Floor between a MUTATION and its COMMIT? | It happens in practice. I hit 5 such floors, did a real restart at each, and the IDs and the data were right. |
| Is Trim off unchanged? | Yes, by reading: `issuedID` adds as before, `journaledID` does nothing, `reservedID` adds an ID already in the set, and `DropTo` runs only after a trim. |
| Are the two changed tests right to change? | Yes, both (below). |

**The two changed tests.** `TestTrimDropsOperationIDs` required the create's ID
to be forgotten, but a restart reads it back from the reservation file, so the
old test pinned a bug. It still requires every other early ID to go, and that
exactly one reservation ID stays. `TestDropToForgetsThroughTheFloor` counted
frames, while its fixture gives all structural frames one ID that retained
frames also carry. The new count is computed from the frames, not from `DropTo`.

## Checks run

| Check | Result |
|---|---|
| `go build ./...`; `go vet` on fsservice, apply | ok |
| `golangci-lint run` on fsservice, apply | 1 finding, S1040 at `reopen_budget_test.go:488`, not from q65 |
| `check_doc_size.py --base 8d873a8e`, `check_links.py` on the 3 docs | ok |
| `doc_index.py check` | fails only on `REPORT-q65.md` and this file, both dropped at merge |
| CRAP check | not available here (script not installed) |
| `-race` fsservice, apply | running |
| plain: storage, journal, checkpoint, nfsfront, nfsbudget, fuseadapter, daemoncli | running |
| storagecrash, trim and restart group (tmpfs) | running |

**Mutants.** Five, each caught by q65's tests: no reservation guard; every
issued ID recorded (the old leak, red with "14336 of 14336 operation IDs
held"); journaled IDs not recorded; split operation dropped; structural IDs not
recorded. So the new tests do not pass on code that does nothing.

## BLOCKING

none

## The worker's three findings

**1. Trim never runs with all defaults: real, and wider than reported.**
Must be fixed before Trim is turned on anywhere. Not a fault of q65.

One-byte writes to one file, as fast as they go, Trim on:

| Sizes | Result |
|---|---|
| all defaults | `NO_SPACE` at write 1,788, 0 trims |
| default frame limit, 64 KiB segments | `NO_SPACE` at write 1,763, 27 segments, 0 trims |
| defaults, frame limit 131,072 | `NO_SPACE` at write 14,334, 0 trims |
| the 64 MiB NFS volume budget's sizes | `NO_SPACE` at write 14,334, 14 segments, 0 trims |
| the same with a 4 MiB interval | 17,000 writes ok, 10 trims |

So the segment size is not the only cause. The floor rises only after several
checkpoints, and with the default 16 MiB interval small writes make too few of
them. In the NFS case the third record was committed and the floor was still 0
when the operation limit (7/8 of 16,384) refused the write. A slow workload also
cuts a checkpoint every 60 s, so it may escape this in the NFS case; I did not
test that.

**2. Flaky normalnode test: real, low severity, a test defect.**
`TestDeliveryCatchesUpOfflineReplicaAndAdminLagReturnsToZero` failed once in a
run of up to 1,500 repeats with `-race` (60 plain repeats passed). It read
"converged" at frame 5 although 4 more frames had been appended. q65 does not
touch that package. The test should wait for frame 9, not only for "converged".

**3. Reservation files are never removed: real, high severity, older than q65.**
With the limit set to 40 and every file deleted again, create 39 got `NO_SPACE`,
with Trim on and off. At the default of 4,096 a volume so takes about 4,095
creates, mkdirs and symlinks in its life; the NFS budget does not raise it. It
is worse than reported: a create refused because the journal is full also uses
one up (10 refused creates took 10). No data is lost and the volume still
opens. It needs its own task before any long canary run.

## NON-BLOCKING

- **N1, `docs/spec/Durability/03-reuse-trim-performance.md:114-119`.** The new
  text blames the frame limit and the first 8 MiB segment, and ends with "The
  NFS volume budget sets 131,072 frames", which reads as if that budget were
  safe. It is not (table above). Name the checkpoint interval and the operation
  limit too, and say that the NFS sizes also reach `NO_SPACE` without a trim.
  Best done before the merge, since the follow-up task will be written from it.
- **N2, `opid_trim_test.go`.** "Default limits" holds for the limits, but the
  test sets a 1 KiB interval and 4 KiB segments. The report says so; the task
  record should too, or q65 reads as if a default run now works.
- **N3, `opids.go`, `issuedID`.** With Trim on, an ID is not in the set between
  its issue and its first append. If the random source repeats a value in that
  gap, `newUUID` now returns it again; with Trim off it draws a new one (shown
  with a rigged source). Real random UUIDs make this negligible. Keeping the
  current command's IDs until it ends would close it.
- **N4, `03-reuse-trim-performance.md`, "PlanControlled refuses".** The refusal
  is in `Service.Controlled`, the only way to reach `PlanControlled`;
  `planControlled` has no check of its own. Same effect, wrong place named.
- **N5, m65's `TestRestartBoundedByHistory`** can drop its raised
  `Limits.Handles` once m65 is merged, as the worker notes.

## Not checked

FreeBSD/ZFS and real power loss; replicas (the rule is argued for one node
only); the frozen 9p packages; the full 64,000-write run without raised limits.

Verdict: PASS (provisional, see STATUS)

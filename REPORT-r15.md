# Report r15: transactions in fsservice, slice 1

> **What:** result of task r15 (W7), slice 1 of 7 (six remain). **When:** at review and merge;
> drop this commit afterwards. **Sections:** Result, Changes, Proof, Failure
> cases tested, Not tested, Decisions, Remaining slices.

## Result

r15 is **not finished**. Slice 1 is complete and can be merged alone:
cross-volume Rename and Link now run through the real phase engine
(`origintxn`), the real owner RAM view (`logicalview`) and the shared redo
planner and Unix checks, behind `fsapi.TransactionService`.

It is a library. **No daemon path builds it, there is no configuration key, and
the normal3 rejection of foreign-home grants named in the card title is still in
place.** Shared locks and handles at a foreign home are not done either.

- Branch: `claude/homelab-fs-cloud-task-30b34b`, main merged at `fc30ad6`.
- Code commits: `0c2a2e5` (slice 1), `a37a7e1` (removes an unused
  accessor); merges `d750c38` and `36c29e3`. This report is the last commit.
- `uname -n`: `vm`

## Changes

| Where | What |
|---|---|
| `internal/fsservice/transaction_service.go` (new) | The service on node A for requests A receives: sessions, Execute, GetStatus, Cancel, view barrier, fail-closed latch |
| `internal/fsservice/transaction_planner.go` (new) | `origintxn.Planner`: path walk, expectations, permissions, redo split by home, publication evidence |
| `internal/logicalview/transaction.go` (new) | One transaction reservation: excludes other writers, reader gate, one publication of all homes |
| `internal/logicalview/{types,store,observation,validation,recovery}.go` | Small hunks; each acts only while a reservation exists |
| `internal/origintxn/access.go` (new) | Read-only accessors; no phase rule changed |
| `internal/txconformance/oracle.go` | Defect fixed, see Decisions 8 |
| `docs/spec/Transactions/03-...md`, `docs/spec/Logical-views.md` | W7 addendum and the reservation |

`daemoncli`, `normalnode/node.go` and `cmd/homelabfs` are untouched.

## Proof

| Check | Result |
|---|---|
| `go build ./...`, `go vet ./...` | exit 0 |
| `go test` over all 101 packages | 87 ok, 1 failed (`viewcontrol`, below), the rest have no tests |
| `go test -race` on `logicalview`, `origintxn`, `txconformance` | ok |
| `go test -race -run Transaction ./internal/fsservice` | ok, 98 s |
| race on the other 139 `fsservice` tests, 3 shards | exit 0 each |
| `golangci-lint` on the four packages | 1 note, there before: `reopen_budget_test.go:488` |
| after the last merge (`36c29e3`): build, vet, the four packages above, `fencebroker/...`, `launchverify`, `daemoncli`, `normalnode`, `cmd/...` | ok; the full and race runs were on `d750c38` and not repeated |
| `tools/docs` checks and unit tests | OK before this report; `doc_index.py check` fails on this commit because the report has no index line, like `REPORT-8b5.md` |

**The one failure is an existing flaky test.**
`viewcontrol.TestTransportAcquisitionRetryRetainsOriginalWhileControlDrains`
failed in the full run with `nonterminal call ... INDETERMINATE`. Unmodified
main failed it 10 times with the same message in six parallel repeat runs (each
cut off at 200 s, so there is no exact rate). `viewcontrol` alone on this branch
then passed (248.6 s). It deserves its own task.

**Conformance (SN25 suite, 21 cases): 14 pass, 7 are named gaps.** The test
fails on any new gap and on any unexpected pass.

- 5 skips, no ordinary alias operations yet: `hardlink/shared-bytes-metadata`,
  `hardlink/locks`, `hardlink/open-unlink`, `cache/alias-write-coherence`,
  `cache/mmap-across-restart`.
- 2 expected failures: `duplicates/unknown-and-retired` (no retirement) and
  `closure-recovery/crash-after-decision` (no restart).

After every case the whole chain also passes `VerifyTxnGraph`.

**Red first.**

- `logicalview`: `undefined: logicalview.TransactionPublication`,
  `f.view.ReserveTransaction undefined`, before the implementation.
- `origintxn`: `p.seq.Cut undefined (type *Sequencer has no field or method Cut)`.
- oracle: `rename/replace: FAIL "object ... missing (premature reclaim or lost install)"`.
- **Planner and service: not red first.** Their code was written before their
  tests. Instead each guarantee below was broken in a scratch copy:

| Broken on purpose | Caught by |
|---|---|
| journal error not latched | run hangs until the test timeout |
| publication error ignored | `PublicationRefusedClosesTheService` |
| caches asked before readers drained | `WaitsForOpenReaders` (survived at first; test strengthened) |
| failed cache barrier ignored | `BarrierFailureAndRetry` |
| Link source rule removed | conformance, `Refusals` |
| reader gate left open | conformance |
| expectations ignored | conformance, `Refusals` |
| retry does not resend | run hangs until the test timeout |

## Failure cases tested

The sweeps use one cross-volume rename that replaces a file.

- Loss of **every** single message between A and B, one per run: no early
  answer; the same request then commits exactly once.
- Every message from A delivered twice.
- A stopped at **every** message: the view is the old cut, the new cut or shut,
  never half; the caller gets INDETERMINATE.
- Failure of **every** journal sync: no later append, message or outcome.
- B loses its RAM: stall, no effect, still PENDING.
- A cache domain fails or gives no evidence: PENDING, view shut, retry commits.
- An open reader delays the commit; a refused publication closes the service.
- Full version and request limits refuse before a decision.
- Racing requests with duplicates and a concurrent reader; wrong constructor
  bindings; messages from wrong roles.

## Not tested

- Restart, resume and takeover: not implemented. After a crash the view cannot
  be continued by this code.
- Append failure (only sync failure is injected), and torn or real-disk writes:
  the journal is in memory.
- B losing RAM at more than one point; two faults in one run.
- A cache barrier that never returns: it blocks until `Close`.
- Reordered messages, a real transport, native mounts, NFS and the lab.
- Capacity under many or very large directories; performance.

## Decisions

1. Slice 1 stays unwired. The daemon closure holds one volume and has no
   multi-volume sequencer, so a key could enable nothing. A test fails if any
   non-test code outside `fsservice` builds the service; the simulator is exempt.
2. Requests A receives only (O = A, M = B); other origins need a request wire.
3. The constructor needs `FreshHistory`, the caller's assertion of an empty
   history, because the engine cannot resume a chain.
4. The first journal, engine or publication error closes the service for good.
5. Link source: owner, or read and write access, or UID 0.
6. Outcome positions carry the closure's slot serial as their sequence.
7. `RetireSession` is REJECTED with `UNSUPPORTED_OPERATION`.
8. The oracle decided reclaim from a directory's platform link count, which
   `ObjectState` documents as outside the oracle. It now treats a directory as
   having one name. The directory must still disappear.

Known limits: a replaced object stays in the image as an orphan; after a
transaction the view refuses ordinary candidates as stale; view versions, request
records and frames are kept, so `Limits.Versions` and `Requests` (default 256)
bound a lifetime.

## Remaining slices

1. Alias operations, shared locks and handle pins at the object's home, ordinary
   mutations at a foreign home, and requests from other origins.
2. Session floors and CLOSED sessions (kinds 41, 40), kinds 46 and 47, orphan
   reclaim.
3. Verifier check for `TransactionPublished`; lift the kind 3 foreign-home
   rejection in `normal_validate.go` and `memory.parseGrant`.
4. One runtime sequencer for ordinary and phase grants, multi-volume closure in
   `normalnode`, phase authorizer rules, durable journal.
5. Restart, resume and takeover adoption.
6. Off-by-default daemon key and native socket.

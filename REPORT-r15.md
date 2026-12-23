# Report r15, slice 3a: the verifier checks a published transaction

> **What:** result of the third r15 (W7) branch, `claude/homelab-fs-r15-published`.
> **When:** at review and merge; drop this commit afterwards.

## Result

The view publishes a transaction's effect only after `logicalview.Verifier` has
accepted it. So far only a test fake accepted `TransactionPublished`. Now
`replication/verify` checks it from the transaction's own slots.

- `record.VerifyTxnCommitted` walks from the published COMPLETE back to the
  claim. It loads each exchange frame and uses the same rules as the full graph
  check. A run has at most 2048 slots.
- `verify.Config.Transactions` turns the check on. It compares the effect to be
  published with the protected redo, the home positions and the history below.
- `origintxn` hands out the memory holder's acceptance of each result, which was
  the one frame A did not keep a way to name.

Commits: `9edfa6d5` (the slice), `8f69fc62` (merge of `origin/main` at
`8203bd29`). `uname -n`: `vm`.

**Off by default.** `Config.Transactions` is nil everywhere outside tests. Then
the verifier answers as before; `TestTransactionPhaseIsOffByDefault` holds that. No key, file, listener or goroutine is
new. Nothing is wired, so the closure gate has no new caller either.

## Proof

| Check | Result |
|---|---|
| Red first, with stubs | `journal format 3: not implemented`; conformance `rename/file` FAIL, `only 0 publications were checked`; `not implemented: UNSUPPORTED, want STALE/INVALID/UNAVAILABLE` |
| `go vet ./...`, docs checks | clean |
| `golangci-lint` | one old issue, `reopen_budget_test.go:488` |
| `-race`: `origintxn`, `replication/verify`, `journal/record`, `logicalview`, `txconformance` | ok |
| `-race`: `fsservice`, transaction tests | ok, 264 s |
| `-race`: `fsservice`, all other tests | ok, 3117 s beside other suites |
| `-race`: `normalnode` | all but one test, `TestAnchorsCompactedUnderOwnLock`, see below |
| Mutants | about 77; those that survive cannot change an outcome |

**The `normalnode` failure is not from this branch.** The test waits for new
frames and runs into its deadline. It failed in 1 full run and in 2 of 3 repeats
here, and in the same way on plain `origin/main` (`8203bd29`) in a repeat of 3.
Other suites ran beside it each time; on the quiet machine it passed 3 of 3. The branch changes nothing in
`normalnode`. The test came with gb5; I did not change it.

**With the resume part.** The two branches merge without a conflict in either
order. On the combined tree the conformance run with the real verifier passes,
including a COMMIT that is resumed after a crash.

## Failure cases tested

- Changed publications: another cut, request, participant, redo, home position,
  history or acknowledgement set. Refused as STALE or INVALID.
- Forged chains: a missing, foreign or doubled phase, a declined phase, a frame of
  another request, a session that was declined.
- A frame that cannot be loaded: UNAVAILABLE, never accepted.

## Not tested, and limits

- An earlier claim of the same request, floors, a CLOSED session before the run,
  and whether the predecessor really is an ancestor are not visible from the run.
  They stay with A and `VerifyTxnGraph`.
- That the visibility generation only rises is not checked here.
- What the redo leaves unchanged in an object, such as its other names, is not in
  the evidence.
- Evidence of a cache domain needs a `Domain` check. Without one only a view
  with an empty cache inventory publishes. For NFS the domain is the front end
  in the daemon; that proof is slice 4.
- A session or affinity record of another authority was not forged in a test.

## Remaining slices

3b (lift the kind 3 foreign-home rejection; stays closed until 1), 1 (alias
operations, locks, handles, foreign homes), 2 (kinds 46 and 47, reclaim,
checkpoint), 4 (one runtime sequencer, closure gate, stream on disk, NFS
domain proof), 5 (takeover controller), 6 (key and socket).

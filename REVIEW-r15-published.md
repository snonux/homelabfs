# Review r15, slice 3a: published transactions

**BLOCKED** for the merge, on D.

> **What:** independent review of `origin/claude/homelab-fs-r15-published`
> (`c61ccf8f`) against its base `e840dd35`. **When:** before the merge of slice
> 3a. **Sections:** Blocking; Your questions; Non-blocking; Checks; What holds;
> Verdict.

## Blocking

**D. The verifier publishes one half of a cross-volume rename.**
`transactionEffect` (`internal/replication/verify/transaction.go:131`) counts the
homes that need an operation and compares the number with the operations it got.
An operation without objects and entries, for a participant that the redo leaves
alone, passes `sameRedo` and is counted. It hides a missing one.

Steps (own test, honest chain, fresh verifier):
1. Rename a file from volume 2 to volume 3. Volume 1, the anchor, is a
   participant with an empty redo.
2. In the check that the view sends, remove the operation of volume 3 and add an
   empty rename operation for volume 1.

`Check` returns nil for an effect that takes the name from volume 2 and never adds
it to volume 3. It also accepts the reverse (volume 2 missing), and a rename inside one volume
whose only real operation is replaced. The spec text of this branch promises "one
for each changed home".

Today's planner never builds such a stage. But this check is there for a planner
or view that is wrong, and it is the only one behind the option.

Fix: require each home that needs an operation by name, and refuse an operation
for a home that needs none. The mutant `len(seen) < want` survives the author's
tests, so the count has no test for too many operations either.

## Your questions

**A transaction that one origin decided differently?** Not accepted. I changed
every field of every frame of one honest rename (144 frames, 6253 changes), built
all later frames again so that every hash fits, and gave the chain to a fresh
verifier. No changed decision, choice, selection, install or outcome passed. The
full graph check refuses more only for the two affinity copies that the bind does
not name; the comment of `VerifyTxnCommitted` says so.

One neighbour of the question is open, N1: a participant that *prepared* something
else than was bound.

**Miss one half?** Yes, D.

**Refuse a correct one?** Not found. The real verifier agreed with the test's own
on all 167 publications of my restart model on the merged tree (120 seeds, 352
restarts, COMMITs resumed under a later authority included). See N2 for a limit.

**Unchanged without the option?** Yes. Nothing outside tests sets
`Config.Transactions`, and the phase then goes to the delegate or is refused as
before. The claim identity has the same bytes. `verifyTxnBinds` has the same
rules in two passes; only which error comes first can differ. The sequencer keeps
one more pair of references for each slot, for its lifetime.

## Non-blocking

- **N1. The redo is not compared with the bound intent.** I let one home prepare
  another target name than the bind says, with matching digests and a matching
  operation. The verifier accepts it for either home, so the two halves can name
  different entries. `VerifyTxnGraph` accepts it too, so the gap is older than
  this branch. A builds both records, so only a wrong A can do it.
  `CommittedTxn.Intent` is already there to compare with; else add this to the
  list of what the check cannot see.
- **N2. 2048 slots.** Declined phases count. A correct COMMIT with more slots is
  refused as INVALID, and that closes the service. A restart makes a short run
  again. By reading only.
- **N3. Rules without a test.** `ExpectedRevision` and `ExpectedLedgerRevision`
  of an operation, and the refusal of an operation for a home that is no
  participant. The code is right, but nothing would notice if it were removed.

## Checks

| Check | Result |
|---|---|
| Subsets of the operations, with and without empty ones | D, for a rename across and inside a volume |
| Mutants | 80: 71 killed by the author's tests, 9 survive |
| Forged chains on four surviving mutants | same result as without the mutant: other rules cover them |
| Trial merge with `origin/main` (`b71b815d`) and the resume fix | one conflict, `REPORT-r15.md` (both add it; drop it at the merge); no code conflict |
| Merged tree: `go vet` on Linux and FreeBSD, build | clean |
| `golangci-lint` | the one old issue, `reopen_budget_test.go:488` |
| Docs checks | sizes and links pass; the index misses only `REPORT-r15.md` |

Suites on the merged tree, without my tests:

| Suite | Result |
|---|---|
| `-race`: `origintxn`, `replication/simtest`, `replication/verify`, `journal/record`, `logicalview`, `txconformance`, `recovery/selection` | ok |
| `-race`: `fsservice`, transaction and real-verifier tests | ok |
| `normalnode`, without `-race` | ok |
| `-race`: all other `fsservice` tests | not run (stopped before a result) |
| `-race`: `normalnode` | not run |

## What holds

- The run from the claim to COMPLETE, its protection, its order and its outcome.
- The trusted cut only moves forward; an older or another start is `STALE`.
- A missing frame is `UNAVAILABLE`, never accepted.
- The barrier must have held exactly the view's cache domains.

## Verdict

**BLOCKED** on D. The fix is a few lines; I need to see only that hunk and its
test.

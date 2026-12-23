# Review r15, slice 3a: published transactions

**BLOCKED** on D (below). Early version; mutants are still running.

## BLOCKING

**D. The verifier publishes one half of a cross-volume rename.**
`transactionEffect` (`internal/replication/verify/transaction.go:131`) counts the
homes that need an operation and compares that number with the operations it got.
An operation without objects and entries, for a participant that the redo leaves
alone, passes `sameRedo` and is counted too. It hides a missing one.

Steps (own test, honest chain, fresh verifier):
1. Rename a file from volume 2 to volume 3. The anchor, volume 1, is a
   participant with an empty redo.
2. In the check that the view sends, remove the operation of volume 3 and add an
   empty rename operation for volume 1.

Result: `Check` returns nil. The same holds for volume 2's operation, and for a
rename inside one volume, where the only real operation can be replaced.
The spec text of this branch says "one for each changed home".

# Review r15, resume part, round 2

**BLOCKED** on C (below). My A and B from round 1 are fixed. Early version;
mutants and race suites are still running.

## BLOCKING

**C. A restarted memory holder hands out an empty copy that counts as proof.**
`Memory.Seal` answers `ErrLost` only if somebody called `Lose`. A holder built by
a restarted B has a new launch and an empty RAM. Its `Seal` returns no frames and
no error, although this launch never was the authority's holder.
`Equivalent` does not say which launch it came from, so `covered`
(`internal/origintxn/evidence.go:214`) takes it as the holder's copy.

Steps (own test):
1. Commit one cross-volume rename; the caller is told COMMITTED.
2. B restarts. Its new launch calls `NewMemory` for the installed authority.
3. A crashes and its journal lost its last 24 frames.
4. Seal the new B: 0 frames, no error. Give that to `RecoverTransactions` as the
   `Equivalent`. Do not list B in `Gone`.

Result: accepted. The answered COMMIT is recovered as "bound, not decided" and
becomes an ABORT. Nobody vouched for the journal.

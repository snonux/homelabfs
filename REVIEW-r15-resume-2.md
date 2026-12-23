# Review r15, resume part, round 2

**BLOCKED** for the merge, on C. My A and B from round 1 are fixed.

> **What:** independent review of `origin/r15-resume-fix` (`05234075`; code hunks
> `8628d3c3..003ee4b0`). **When:** before the merge of the resume part.
> **Sections:** Blocking; Your questions; Non-blocking; Checks; What holds;
> Verdict.

## Blocking

**C. A restarted memory holder gives an empty copy that counts as proof.**
`Memory.Seal` (`internal/origintxn/memory.go:45`) answers `ErrLost` only if
`Lose` was called on that object. The holder that a restarted B builds has a new
launch and empty RAM. Its `Seal` returns no frames and no error, although this
launch never was the authority's holder. `Equivalent` does not name the launch it
came from, so `covered` (`internal/origintxn/evidence.go:214`) accepts it.

Steps (own test, no change to the code):
1. Commit one cross-volume rename. The caller is told COMMITTED.
2. B restarts. The new launch calls `NewMemory` for the installed authority.
3. A crashes, and its journal lost its last 24 frames.
4. Call `Seal` on the new holder: 0 frames, no error. Pass this as the
   `Equivalent` for A. Do not list B in `Gone`.

`RecoverTransactions` accepts. The answered COMMIT comes back as "bound, no
decision", so the successor aborts it. The new rule exists to stop exactly this,
and here nobody vouched for anything.

A fix has two small parts:
- `Seal` answers `ErrLost` if its own launch is not a holder of the authority
  (its `Sequencer` or `OwnerPartner`), and `Equivalent` names the launch.
- `Recover` compares: a result in the journal whose choice is not in the copy
  shows an incomplete copy. An honest copy never fails this: 0 cases at 90
  crash points. In the steps above it would fire.

## Your questions

**Can it wait for ever?** Yes, in two cases.
- The holder cannot be reached and nobody can prove that it ended. That is the
  intended choice.
- A itself is the holder for the other origins. If A's service failed but its
  process lives, the caller may not list A in `Gone`, and `fsservice` offers no
  way to seal A's part. Recovery then waits until the process has ended (N3).

**Can the proof be wrong?** Yes, see C. A wrong entry in `Gone` is also possible,
but that is a statement of the caller. A launch of the same node with another
incarnation does not count, which is right (no author's test, N5).

**Is the remaining case only the caller's to vouch for?** Yes. With the holder
gone and the end of A's journal lost, no frame shows the loss, because A is the
only origin. No code can find it.

**How does the caller learn that he vouches?** Only from comments, the spec
(items 6 and 12) and one error text, "seal it, or prove that it ended". The text
does not say what a wrong answer costs, and the result does not say which
journals were taken alone (N4).

**Holes in the middle.** Two requests, 63 frames, every hole of 1 to 9 frames at
every place. Alone: refused, or the same outcome (20 single frames that change
nothing). With the copy: always the same outcome (522 of 522). A lost end alone
gave another outcome in 5 of 6 lengths; with the copy in none.

## Non-blocking

- **N1. `Retain` gets less than the recovery used.** It gets the copy, but the
  history rests on journal and copy together. If the journal holds a choice that
  B had not accepted, the baseline includes it and the kept copy does not. When
  A's disk is lost later, the recovery from the kept copies answers `STALE`
  (quarantine) at 15 of 90 crash points; the other 75 recover. It fails closed,
  but for good, and spec item 12 says a kept copy helps. Hand the union to
  `Retain`.
- **N2. Two services before the first frame.** Recover the same evidence twice
  and build both services before either writes. `Holds` says no to both. Both
  then committed different requests under the same ID. The caller breaks "no
  other writer", so this does not block. Ask the log again in `Resume`.
- **N3.** Let the service hand out A's part as a holder (today it is empty, as
  A is the only origin), or write down that A's process must have ended.
- **N4.** Return the list of journals that were taken at the caller's word, and
  name the consequence in the error text.
- **N5. Rules without a test.** Mutants that survive the author's tests and are
  not equivalent: the holder is compared by node only (an old launch counts); a
  copy for another authority counts (my model kills both); only the last
  authority must be covered; two different frames at one place; a journal frame
  of an unknown authority is skipped; a fragment of another origin; an unreadable
  log frame in `HoldsAuthority`.
- **N6.** A refused start may be repeated with the same history if nothing was
  started (seen with an unreadable log). That is safe; the comment says "never
  this call again".

## Checks

| Check | Result |
|---|---|
| A, own steps | fixed: the second start is `STALE`, with the old and a new B |
| B, own steps | fixed: `GetStatus` at every message of a resumption, 90 crash points, no panic |
| Restart model with the new rules | 280 seeds, 834 restarts (397 in the middle of a resumption), 135 lost disks, 227 with the holder gone, 3137 frames cut from journal ends while B had them; no violation |
| The model without B's copy | 607 of 607 answered `UNAVAILABLE` |
| Model on both branches merged | 120 seeds, 352 restarts, no violation |
| My tests of slice 1 and of round 1 | pass on the merged tree |
| Mutants | 32 of the fix: 20 killed by the author's tests, 12 survive; my model kills 2 of the 4 survivors I gave it; N5 lists those that matter |

The first model run stopped at N1. After that, my model's caller keeps the union.

Suites on the merged tree, without my tests:

| Suite | Result |
|---|---|
| `-race`: `origintxn`, `replication/simtest`, `replication/verify`, `journal/record`, `logicalview`, `txconformance`, `recovery/selection` | ok |
| `-race`: `fsservice`, transaction and real-verifier tests | ok |
| `normalnode`, without `-race` | ok |
| `-race`: all other `fsservice` tests | not run (stopped before a result) |
| `-race`: `normalnode` | not run |

## What holds

- One history starts one service, also after an error in between.
- Missing frames wait, conflicting ones are `STALE`; no hole changed an outcome.
- With an honest copy, a lost end never changed an outcome.
- No daemon path builds any of it.

## Verdict

**BLOCKED** on C. The fix is small; I need to see only that hunk and its test.

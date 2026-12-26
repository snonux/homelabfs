# Review of slice 5b1: the cures of P1, W1, N1, M1 and E1's text

Subject: `origin/r15-one-order-5b1` at e3fb69b1, what changed since b7149dbf. Measure:
part 10 of the transactions' spec and [REVIEW-r15-5b0.md](REVIEW-r15-5b0.md). Tests: branch
`r15-review-5b1-tests` (9df1f24d), `internal/normalnode/review_5b1_test.go`. No product
code changed. Host: `vm`.

## Verdict

**PASS with conditions.** P1, N1 and M1 are met. W1 is met as a rule of order that
nothing enforces yet. Everything is off; nothing is due before the merge.

| | What | Due |
|---|---|---|
| V1 | **The order of what is kept is a contract only.** `Volatile` returns every copy before every place, and `Retain` gets the list in one call. Nothing holds a keeper to "each durable before the next, or all as one". The keeper of 5b needs a test with a power cut between each two of its writes, and a reader in between, that finds only a beginning of the list. | Before 5b's `Retain` is set by a daemon |
| T1 | **The check of the cut has no test that needs it** (the author's surviving mutant). It is no dead code: see below. The author's own tests should kill the mutant; mine does, on my branch. | Before 5b |
| R1 | The refusal of a cut that goes on behind a place says "its successor began without them" and names no way on. The way on is the evidence of the first recovery (the disks as they were then). By reading; no history of mine reached such a refusal from healthy disks. | Before the key |
| E2 | E1's text says that a told write is lost with no error. It does not say how much: every write of every origin since the older state, not one write, and that clients keep answers that the chain no longer has. An operator reads the size of the loss from this. | Before the key, with E1 |

## The questions

- **`reaches` and `stale`: is a healthy recovery refused for good?** Not in what I
  built. The same disks again, each time with what the recovery before kept (a successor
  that crashed before it served, three times): the same history, no second place, every
  copy before every place (`TestLook5b1TheSameDisksAgainWithWhatWasKept`). A that was
  gone at the first recovery (B's copy read) and whose disk is there at the next, with A
  cut at each sync of a session and a transaction: 111 cuts, the same history each time
  (`TestLook5b1ADiskOfAThatWasGoneAtTheFirstRecovery`). A refusal needs a disk that was
  older at the first recovery than at the next; that is not a healthy pair.
- **Every kind of slot behind the place.** A cut at each sync of A, the place moved to
  each serial before the cut's end: 605 pairs, none goes on. A certificate answers 583
  times, the cut alone 22 times (`TestLook5b1EverySlotBehindAPlace`).
- **The mutant.** No hole in the code, a hole in the author's tests. In those 22 pairs a
  chosen slot lies behind the place and A has no certificate for it (the certificate was
  not synced). Without the check of the cut they go on from another history. T1.
- **`Volatile`.** Each beginning of the list, alone or beside the older list, lets a
  later recovery go on to the same history. The call copies; the recovery's own lists
  stay. What a keeper does with the order is V1.
- **`Copied`.** The three askers (`copyGone`, `cutEndMark`, `lineage.copied`) take a
  place for no copy. B's completing (`released`) passes a place over by `EndsAt` itself.
  The other readers of the list: `sources` (reads no frames of a place), `fencedBefore`
  (needs a fence, a place has none), the raising of the highest sequence (no frames). No
  spot takes a copy for a place: a copy never has `EndsAt`. By reading.
- **The three tests whose rule changed.** The certificate's test and the cut's test are
  stricter (any kind of slot; a cut behind the place). The test of what is kept for C is
  only different: the place last and the copy first, the same bounds.
- **With the default:** nothing changed. `keeps` returns nothing without the reading,
  `stale` and `reaches` need a place, and `Volatile` then sorts a list without places,
  stably. By reading.

## Not checked

The author's runs; `selection.Select`; a keeper of what is kept (none exists);
recoveries over two authorities with a place for each; the spec's summary block.

## Runs

My three new tests and the four of 5b0 as the author turned them: pass once without
`-race`; none has a goroutine. golangci-lint 2.15.0, strict, on `internal/normalnode`:
0 issues. `gofmt`, `go vet`: clean.
`python3 tools/quickset.py origin/main` on 9df1f24d: PASS. Every `TestWho` test of the
repository once without `-race`: pass. I changed one test file and no package, so no
package that uses a changed one was to be run.

# Review of r15 slice 4d-4g, part 2h

Continued from [REVIEW-r15-4d4g-2.md](REVIEW-r15-4d4g-2.md), whose summary block lists what is
open.

# Part 2h: slice 3b, what a successor shows over own writes; K2 (bb51bb23)

Subject: `r15-one-order-4d4g3b`, 2101cdd7..bb51bb23 (slice 3b cb54e2e5; K2 77507ac2; X2c's
text c39a1dae; Y1 and Y2 bb51bb23). Tests: branch `r15-review-4d4g3b-tests` (24da83a2, from
bb51bb23), file `internal/normalnode/review_4d4g3b_test.go`. No product code changed. Host:
`vm`.

## Verdict

**PASS with conditions.** In no history that I made was an answered own write lost or
shown twice, and none that was refused or never granted was shown. **K2, Y1 and Y2 are
cured; X2c is met by the text.**

| | What | Due |
|---|---|---|
| Z1 | The refusal of an own write behind an open transaction is still shown by no test, and neither is the order of `Recovered.Effects` in a test of its own package: no test in `internal/origintxn` names `OwnWrites` or `Effects`. I could not make the history (below). A test in `internal/origintxn` over evidence built by hand is the place: an own slot behind the claim of an open transaction, and own slots before, between and behind results under two authorities. | Before a daemon sets `OwnWrites`; at the latest with slice 3c |
| K3 | The sweep that the stop of a right starts drops its error (`_ = c.checkHolder(...)`, "its error is the next look's too"). At an A without the client path there is no next look, so there nobody hears it. Log it, or keep it for `RestartWait`. | Before a daemon makes a write of A's own |

P3 stays open with its due time.

## (1) The place of an own write among the transactions

Read: `place` is (number of predecessors folded so far, serial); a transaction stands at
its result's slot, an own write at its own; the sort is stable and both lists come in
order. An own slot between a claim and its result does not exist while a run holds the
Machine, and an own slot that is open holds it against a claim, so one place per effect
is enough. `Effects` is the only reader for the images; `Visible` has no other caller in
product code.

Attacked over A's real end (`TestLook3bOwnWritesBetweenTransactions`): rename, own write,
rename, own write, A's power cut at each of 110 syncs from the first own write on, alone
and with B. Each successor begins, gives the answered renames their answers again, does
the rest of the script behind the own writes, shows each answered own write and none that
was denied, withdrawn or without a grant.

## (2) `replayOwn`, a retry, and a cut in the middle

- A cut in the middle of the redo (`TestLook3bASecondTakeoverInTheMiddleOfTheStart`): two
  answered own writes around a rename, then the successor's own power goes at each of the
  30 syncs of its start, alone and with B. The next successor shows both, and the script
  goes on behind them. The images are built in RAM from the first baseline each time, so
  there is no half redo on a disk to meet; a redo done twice would not fit and would
  refuse the install, which never happened.
- A retry (`TestLook3bARetryOfAWriteThatWasNeverAnswered`): at each of 10 syncs of one own
  write, with A and B dark. Where the successor shows the write, the same request under
  the same operation gets no second grant, whether its client had an answer or not.
  Behind 4 of the 10 cuts the successor shows a write whose client had no answer: each had
  a grant and a durable COMMIT, which part 9, item 2 counts. That client's retry hears a
  repeat and not the first reply; the text says so as the default taken.
- The position: under a successor an own write's redo is projected over the rebuilt image,
  and the next recovery applies it at "the next slot" again. My third test and the
  author's two-authority test do that and the redo fits. I did not hold the successor's
  images bit by bit against A's last view.

## (3) The rule that is gone

`RecoverTransactions` has one caller, `recoverRuns`, and `origintxn.Recover` one, in
`RecoverTransactions`. Every history that 3a refused with `OwnWritesRead` now goes into
`Effects`: a COMMIT is applied, a DECLINE is nothing. The refusals before it (`granted`,
`covered`, `ErrOwnUndecided`, the contradiction) are unchanged and still come first, by
their names; my 3a tests pass with the changed helpers. With the switch off nothing is
read differently: `Effects` is then `Visible` in its old order, since results stand in
the order of their slots.

## (4) An own write behind an open transaction

Not made, in three ways:

- By nodes (`TestLook3bAnOwnWriteBehindATransactionThatIsOpen`): A's power goes at each of
  91 syncs of a rename, alone and with B; the successor begins, and an own write is asked
  for before anybody asks for the rename again; then the power goes once more. The next
  recovery went on 182 times of 182 and was never refused: the successor has ended the
  open transaction before it takes a write.
- By reading: under one authority the Machine's slot keeps an own grant and a claim apart.
- By changed evidence (`...ByChangedEvidence`): with the rename's last result taken out
  of every journal, copy and ledger, the recovery is refused, but by an older rule
  ("recovery evidence is missing: grant 96 is on the sealed disk of the sequencer and not
  in the ledger"). So a hole is not read as clean; the new rule itself is not reached.

Hence Z1. The rule is the safe side, and I found no way past it.

## (5) Y1, Y2 and the changed helpers

- Y1: met. `run_own_evidence_test.go` calls `origintxn.Recover` directly over a real own
  write's frames with one changed: a DECLINE in A's journal against B's COMMIT and a
  result of another authority are both `ErrContradiction`; own writes under two
  authorities are read in order, twice the same, and the next successor shows both. "A
  certificate of another authority" is tested as a result that names another authority's
  slot; a forged certificate of B is still mine from 2g (`...BsSealChanged`).
- Y2: met by `TestTheRecoveryReadsTwoOwnWritesAtEachPowerCut`, read, not run.
- `lookOwn` now returns the history's own writes, "began" is "none was read", and a
  refusal comes back by its own error: that is what my tests ask, except that they no
  longer show that no successor begins over an own write, which is the rule that went.
  `lookSay` prints the redo by value, so two recoveries are compared with it. Both right.

## K2 and X2c

- `TestLook4d4g3K1TheSweepNeedsTheClientPath` now logs "K2 is cured".
- `TestLook3bK2TheStopsWithoutALook`: at an A with runs and without the client path, and
  with no look by the test, the sequencer's right alone, the origin's alone, both in each
  order and at once, at each of 8 cuts of an own write. No client waits on, none is told
  a result that the view does not keep, and A names an own slot exactly when one is open.
  "At once" 200 times with `-race`, four loops side by side: PASS.
- Read: `sweep` is set where `closureRuns` is made, the only place; `watchRights` returns
  early without rights, so nothing runs with the default configuration. The sweep is the
  watcher's own goroutine and takes the stream lock behind `gate.Close()`. It uses
  `time.Now` and an hour: on a closure whose `sequence` still goes it is one ordinary
  look, and with a client whose clock is not `time.Now` (tests) `hold.since` then mixes
  two clocks. No effect found.
- X2c: the text now says whose `Limits`: the node that is B, as it started. Met.

## Not checked

- The author's runs; whole packages and the quick set (not asked for this look).
- The successor's images bit by bit against A's view; more than one volume in
  `replayOwn`; `fsapi.NoSpace` at the last sequence; `Recovered.Volatile` with own writes.

## Runs

My seven tests once without `-race`: pass (the five first in 95 s). golangci-lint 2.16.0,
strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.

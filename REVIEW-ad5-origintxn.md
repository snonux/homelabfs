# PASS with conditions: `origintxn.Recover` against the sealed disks, `ad5-origintxn` b57b5da8

> **What:** independent review of the cure for F2 of `REVIEW-ad5-t4.md`: `Recover` takes the sealed disks and A's ledger, and no
> longer skips a grant without a choice. **When:** before the merge, and before anything outside of tests calls
> `RecoverTransactions`. **Sections:** Verdict; Conditions; Findings; The author's open point; The four attacks; Not checked; What ran.

## Verdict

**PASS with conditions.** The merge is safe: only tests call `RecoverTransactions`. F2 is cured within one authority: wherever a disk still names a lost
frame or its selection, `Recover` refuses. Across two authorities one trace is read and not used, and an answered commit is lost without an error (finding 1).
Two situations now wait for ever although nothing is lost (findings 2 and 3).

A is the sequencer, B its partner, C a replica, W an origin outside of them. My disks are made by `survey.Seal` from all frames of a node, acceptances included.

## Conditions

| | Condition | Due |
|---|---|---|
| C1 | Finding 1: compare the baseline of every grant, also of one without a choice | before anything outside of tests calls `RecoverTransactions`; it is a few lines, so better with this merge |
| C2 | Finding 2: a node that was gone before the authority was installed is no lost witness | before a daemon recovers with this code |
| C3 | Finding 3: what an earlier recovery decided is not asked again, or the spec says who ends that wait | as C2 |
| C4 | Finding 4: the spec says what happens without A's ledger, and a ledger that was not handed in is noticed | the sentence with this merge, the check before the first code that builds a `Witness` from a disk |

## Findings

### 1. High for the recovery: the baseline of an open grant is not compared (tried)

`TestReviewF2ShowsTheBaselineOfAnOpenGrantIsNotCompared`:

1. Request 2 is answered COMMITTED under authority 1. A and B end, with their own frames not synced yet. The recovery is right, and A2 serves.
2. A2 issues its first grant and syncs it. Its `Baseline` is the hash of the history with request 2. Nobody chose it yet. A2 and B2 end.
3. W's disk is set back into authority 1.
4. `Recover` gets A2's ledger with that grant, and returns a history **without request 2 and without an error**: 64 of 116 lengths of W's journal.

`resolve` leaves the loop for a grant without a choice before it compares `Baseline`, and never compares it for the grants of the ledger. For a chosen grant the same
history is a contradiction. *Cure, tried and taken back:* the comparison before the `continue`, and the same one in the loop over `c.ledger`. Then 0 of 116
are silent, and the recovery tests that I ran beside it still pass.

### 2. Medium, waits for ever: a node that was gone before the authority (tried)

`TestReviewF2ShowsANodeGoneBeforeTheAuthorityStopsRecovery`: C's disk is dead. A planned change installs authority 2; C stays admitted, with an
empty copy, as `Equivalent` provides for. Later A ends with one open grant in its ledger. All other disks are there and no byte is lost. `Recover` waits: "unknown choice".
Before this change the grant was skipped, and it decided.

The rule waits because the lost disk "may have held the only statement". C's disk cannot have one about an authority that was installed after C was gone. So from the first
dead node on, each crash of A with an open slot needs a person. *Cure:* the caller already vouches for this case (a copy without frames); let it say so in a field,
and take such a node for a disk without a statement. An empty copy alone is no proof, since a node that chose nothing has one too.

### 3. Medium, waits for ever: a decided slot is open again (tried)

`TestReviewF2ShowsADecidedSlotIsOpenAgain`: B ends while a slot is open. All disks are there, the slot has no effect, the successor serves. Later W's disk dies; everything of W is in copies
that were kept. The next recovery reads authority 1 again, finds the old open grant in A's ledger, and waits for ever. Without that grant in the ledger it decides.

The hash of the history covers the cut of authority 1, and the open slot was left out of that cut on purpose ("a later recovery need not know its grant"). *Cure:* if a chosen grant of
a later authority has the baseline that `Recover` computes, the earlier one is settled, and an open slot in it needs no witness.

### 4. Low: nobody says that the ledger is missing (tried)

The spec says of the disks and the ledger: "without one of them it waits". For the ledger that is not so.

- **A's disk is gone**, and B has the copy of A's own journal. W's disk lost its end. 42 of 81 lengths end without the answered commit and without an error, from 18 lost frames on
  (`TestReviewF2ShowsALostLedgerIsNotReported`). It is the accepted case "if every such trace is gone too, nobody can notice", and I would not wait there: then each loss of A's node
  would need a person. But the spec should say it, and `Recovered` should report that it had no ledger, so that the operator hears of it.
- **The caller forgot `Ledger`**, and the sealed disk of A shows grants. That decides where the same input with the ledger waits (second half of the test of finding 2). *Cure:* each grant in the ends of A's sealed disk must be in
  `Ledger`, else wait, as `whole` does for the origins' frames.

## The author's open point: 99 of 102 lengths

**No fault of the order, and in that case no loss either.**

- *Order.* A may answer before its ledger is synced. That is Decision 2 (G-13) in `Replication-protocol/01`: an answer needs O's synced choice and the memory of M. So a short ledger is allowed at any time.
- *What is missing.* The test takes three frames from W. That is one slot, the last one: the result. The decision COMMIT is still in the journal, so `Recover` returns
  request 2 as an open commit, and the successor must publish it before it serves. The test looks at `Visible()` only, which leaves open commits out. I ran the successor for 1 to 4 lost frames, through W and through A:
  the commit is visible again, and a retry gets COMMITTED with the same object (`TestReviewF2ThreeLostFramesDoNotLoseTheCommit`). Only the cuts and certificates in the answer are new ones.
- *My own count in `REVIEW-ad5-t4.md` has the same mistake.* "6 of 6 cases" lost 2 to 4 frames and looked at `Visible()` too. The gap was real, but these six were not lost commits.
- *When is it lost?* From **18 lost frames** on, when the decision itself is gone. *Please* let the tests ask for "no commit, open or finished" and lose that many.

## The four attacks

1. **An answered commit that is lost without an error.** Within one authority none that any disk still names. `TestReviewF2EveryDepthAndEverySyncedLedger`, through W and through A, many depths, A's and B's
   frames synced up to many moments, also one volume further than the other. Of 1178 cases for each origin: 581 refused, 76 with the result, 366 as an open commit, 155 gone. For each of the 155 I looked through all bytes that are left:
   no frame has the hash of a lost frame or of its selection. A's acceptances also show a loss; the author's helper leaves them out, so real disks notice more than its count says. Across authorities: finding 1.
2. **The open point:** above.
3. **A's disk gone too:** finding 4.
4. **An ordinary recovery that waits.** Not without a dead disk: 918 recoveries, with A, B, C, W, or A and B ending at many steps, or none, 306 of them with an open slot, and the ledgers synced up to three
   different moments. All decide, and all keep each answer (`TestReviewF2AnOrdinaryRecoveryDecides`). With a dead disk: findings 2 and 3.

## Not checked

- Disks after a trim (F3 of T4 is open), kind 3 grants beside transactions, more than two authorities.
- Whether a reader can make a `Witness` from today's directories: none exists. The cures of findings 2 to 4 are proposals and were not tried.

## What ran

Linux, Go tests only, no lab. Tests: `ad5-review-origintxn-tests`, `internal/origintxn/review_f2_test.go` (seven). Those named `...Shows...` pass today and describe the gap; they say so when it is cured.
The numbers in attacks 1 and 4 are of a wider run; the pushed tests take fewer steps. Quick set of `7a2d3e64` against `04ce4681`: PASS, 306 s, so a few seconds over the five minutes. Full suite: not run, by the rule.

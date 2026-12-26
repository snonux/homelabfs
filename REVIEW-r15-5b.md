# Review of slice 5b: the successor's view over the writes of other origins

Subject: `origin/r15-one-order-5b` at ec764e9d against main (base 9df1f24d). Measure: part
10 of the transactions' spec, item 3 and step 5b. Tests: branch `r15-review-5b-tests`
(34420718), `internal/normalnode/review_5b_test.go`. No product code changed. Host: `vm`.

## Verdict

**It may be merged: yes. PASS with conditions.** No daemon sets what it adds: the reading
(`runsConfig.othersWrites`) is set by tests alone, `RoleConfig.runs` is set by tests alone,
and no keeper exists, so a recovery with the reading is refused before a successor begins.

| | What | Due |
|---|---|---|
| H1 | **V1's history on real disks is in no test of the author's** (he names it open). On my branch it holds, see below. The author's suite should have it, in a form that fits the quick set (mine takes 83 s). | Before 5c |
| P2 | **Step 5b's text still promises a keeper** ("5b must hand a way to keep to every caller that sets it", item 5a's last lines), and the lines under it say that none is built. One of the two should go, so that nobody reads the keeper as there. | Before 5c |

Known and not found again: D1, K1, S1, U1, E1 (the key); R1 to R3 (`authorityReplaceOn`);
K1, K2, S2 (5c); V1 (a daemon that sets `Retain`).

## What was attacked

- **The view at each power cut of A** (`TestLook5bTheSuccessorsViewAtEachCutOfA`). Behind
  one answered write of C, A's and B's power go at each sync of A while C writes, a
  session and a transaction run and C writes again; what was not synced is lost. 131
  cuts. Each time the successor begins by the whole path (recovery, keeping, replay,
  install), its image has every write that C's client was told is done, it shows them,
  and a new write of C is answered and shown. No recovery was refused.
- **V1 on real disks**
  (`TestLook5bAWriteOfAnotherOriginBehindATransactionThatWasOpen`). A cut in the middle of
  a transaction, once with no decision and once with a COMMIT decision in the evidence;
  a first successor whose start is cut at each of its syncs (120 each) or not at all; a
  second successor under which C writes; all power gone; the next recovery. 242
  histories: none is refused, and no write that C was told is done is missing from the
  image. The refusal "a COMMIT decision and no result" was never reached: the second
  successor ends that transaction with a result before it grants.
- **The finer rule, by reading.** A write under a later authority behind a transaction
  with no COMMIT decision stands. That is sound as long as the evidence is the disks as
  they are: a successor grants to another origin only behind its first run, and a run
  that adopted a COMMIT leaves a result. Evidence with older disks is E1.
- **The replay.** A write of another origin goes through the path of an own write: the
  grant's redo, at the next sequence of its volume, under its operation. One grant is
  outstanding per closure, so the order of the grants is the order of the effects.
- **With the default:** nothing changed. With the reading off the recovery refuses a
  chosen write of another origin as before ("ordinary operation"), `OthersWrites` is
  empty, `behindOpen` has nothing to look at, and the removed refusal of
  `RecoverTransactions` could not be reached. Two refusal texts behind a kept place are
  longer; a place exists only with the reading. By reading.

## Not checked

The author's runs; the packages that use a changed one (the owner runs them); disks that
tear or keep what was not synced, through the view; B alive at the cut; a DECLINE of C
between COMMITs; a closure of two volumes; own writes of A mixed with C's (`ownWrites`
on); the image bit by bit at each cut (the author's test does it behind the last answer).

## Runs

My two tests once without `-race`: pass (28 s and 83 s); none has a goroutine of its own.
golangci-lint 2.15.0, strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.
`python3 tools/quickset.py origin/main` on 34420718: PASS (254 s, of which my two tests
are 111 s). Every `TestWho` test of the repository once without `-race`: pass. The
packages that use a changed one were not run here: the owner runs them.

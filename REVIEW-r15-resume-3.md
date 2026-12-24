# Review r15, round 3: findings C and D

- **`r15-resume-2` (`c6813970`): PASS.** Finding C is met.
- **`r15-published-2` (`7964d546`): PASS.** Finding D is met.

Second look at the two findings and at the new hunks only. No conditions for the
merge. The list "Before anything is wired" is for the later wiring.
Tests: branch `r15-review-3-tests`, on top of a merge of both commits. The merge
has no conflict, neither has a merge with main at `b3c325c8`.

## The findings

- **C: met.** I repeated my steps: the COMMIT is answered, B restarts, A dies and
  its journal loses its end. The new B's `Seal` now answers `ErrLost`. If the
  caller hands its empty copy over all the same, `Recover` refuses it under B's
  new name. Under the old B's name it is refused as long as the journal has one
  result left (question 3 has the rest).
- **D: met.** I repeated my steps: the operation of one changed home is replaced
  by an empty one for another home. Refused as `STALE`.

## Your questions

**1. Can a sound recovery wait for ever? No case found.** Two refusals are new.

- *The holder's name.* It is a function of the authority, so an honest caller
  always knows it. If B restarted, the old launch has ended and belongs in
  `Gone`; the journal then counts alone. An excluded node's empty copy goes under
  the holder's name, at the caller's word.
- *The choice of a known result.* B accepts a choice before its result can exist,
  so an honest copy always has it. I took 30 crash points and every length of A's
  journal, 1050 recoveries: none waited, and no COMMIT that B held was lost.
- What `Retain` received is accepted again: with the journal, alone, twice, and
  next to the sealed copy. The history is the same and the copy does not grow.
- One bad copy stops the recovery even if a good copy for the same origin is in
  the list. The way on is to leave the bad one out; the error names the launch.

**2. `Retain`.** The duty holds where it is called: `RecoverTransactions` is the
only place, it comes before anything is served, and an error stops the recovery.
Only tests implement the hook today. If the caller keeps the sealed copy instead
and A's disk is lost later, the next recovery gives the same answer at 75 of 90
crash points and `STALE` at 15. It never gave another answer. So the mistake
fails closed, but for good.

**3. The author's limit is enough for code that nothing wires.** Its extent, for
one answered COMMIT with 57 frames in A's journal:

- An empty copy under the real holder's name is refused at 55 of 58 journal
  lengths. It loses the COMMIT only at the last three, with at most two frames
  left, or if the whole disk is lost.
- A second holder built in the middle of the exchange never hid an answered
  COMMIT: 556 recoveries refused; in the other 177 nothing had been answered.
- **There is a wider neighbour that the text does not name:** a copy of the real
  holder that was cut on its way. If copy and journal lose the same end, no result
  shows the hole. That loses the COMMIT at 38 of 58 lengths. It breaks the
  caller's word that the holder's whole copy was handed over, so it does not
  block, but item 2 below must close it.

**4. The permanent ledger.** Fine. Four requests, the last COMMIT open at a
crash, then three restarts: the ledger has exactly the three committed IDs each
time, all answers stay the same, and after a retirement and one more restart no
retired ID acts again. A refused or aborted request leaves the ledger at a
restart, so with the same limit an open COMMIT finds room (by reading). Half of
my restart model's seeds ran under a ledger too.

**5. Each changed home by name.** Random renames and links, across and inside
volumes, with replaced targets and without effect: 52 publications by the real
verifier. For each I offered sets of up to three operations: the honest ones,
empty ones, and one home's operation under the other's name. Only the honest set
passes.

## Before anything is wired

What a daemon must prove (new or not yet in the spec's item 13):

1. A launch builds its memory holder once per authority, before it takes part.
   Each process start has a fresh incarnation. Any loss of RAM ends in `Lose`.
2. A copy comes from the launch it names and arrived whole. Let `Seal` return a
   count and a digest over all frames, and check them in `Recover`.
3. `Retain` writes what it is handed, durably, and not only to the disk of the
   origin it stands for. Otherwise one lost disk takes both.
4. An empty copy for an excluded node: the node was excluded before that
   authority was installed.

My open points that must be cured first:

| Point | Why |
| --- | --- |
| Resume N2, two services from one evidence | Still open, seen again: both answer COMMITTED for different requests under one ID. Of all points this one can cost an answered COMMIT. Ask the log again in `Resume`, or hold a lock |
| Resume N3, A's part as a holder | Before a second origin exists, or if A's service can fail while its process lives. Else recovery waits until the process ends |
| Resume N4, journals taken at the caller's word | An operator has to see that `Gone` can turn a COMMIT into an ABORT |
| Resume N5, rules without a test | Partly done: `Gone` by launch and the copy's authority have tests now. Left: two different frames at one place, a journal frame of an unknown authority, a fragment of another origin, an unreadable log frame |
| Published N2, 2048 slots | A longer correct COMMIT closes the service. By reading only |

Resume N6 is a comment and can stay. None of these is a condition for this merge:
each needs a caller, and there is none.

## Non-blocking, new

- **N1.** `transactionEffect` takes a home as changed if its redo has objects or
  entries. A redo with only a ledger or a parent edit passes without that home's
  operation. No honest planner writes one, and it was so before this commit. Count
  `Ledgers` and `Parents` in as well: the operation is then required, `sameRedo`
  refuses it, and the publication fails closed.

## Checks

| Check | Result |
| --- | --- |
| My attacks (9 tests) | pass; two of them document the limits of question 3 |
| Restart model, 120 seeds, 352 restarts, 58 lost disks; the caller keeps exactly what `Retain` receives | no violation |
| 21 mutants of the new hunks | 19 killed, 2 of them only by my tests; the 2 survivors change nothing for a redo the planner writes (by reading) |
| `tools/quickset.py`, my tests against the merge | PASS |
| `golangci-lint`, both branches and my tests against main | 0 issues |
| The author's runs, race and full suites | not run, by the rule |

## Verdict

PASS for `r15-resume-2`, PASS for `r15-published-2`.

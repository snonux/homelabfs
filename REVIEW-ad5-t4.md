# PASS with conditions: Select against every admitted disk, `ad5-t4-selection` c0ebe362

> **What:** independent review of `selection.Select` and `internal/recovery/survey` (from 33f50a05) against the
> rules of T2. **When:** before the merge, and before a daemon reads a disk for a takeover or a full restart.
> **Sections:** Verdict; Conditions; Findings; The five attacks; What holds; Mutants; Not checked; What ran.

## Verdict

**PASS with conditions.** I found no way to get NO_EFFECT for an acknowledged write that a disk *as handed in*
still shows, or while a handed-in mark or unread part speaks against it. The merge is safe: no daemon calls
`Seal`, `Decide`, `fullrestart` or `origintxn.Recover`. What is open sits at the edge to the reader of the disk
(F1), in the transaction path (F2), and in four ordinary situations that now wait or are quarantined for good
(F3 to F6).

## Conditions

| | Condition | Due |
| --- | --- | --- |
| C1 | F1: `Seal` can tell "no such journal" from "not handed in" | before the first code that reads a disk for `Seal` (T8) |
| C2 | F2: `origintxn.Recover` gets the same check, or refuses a grant without a choice | before anything outside tests calls `RecoverTransactions` |
| C3 | F3: a released start of a journal is no doubt | before the first trim under an authority that may be recovered with this code |
| C4 | F4: a floor, a pin and a suffix start do not count as "durable up to there" | before snapshots or checkpoints and `Seal` meet on one disk; it is one line each, so better now |
| C5 | F5 and F6: decide and write into T2 whom a mark stops, and who ends the wait behind an equivalent | before the full restart or the takeover is wired |

None is due for the merge.

## Findings

Each has a test on `ad5-review-t4-tests`. The tests named `...Shows...` pass today and describe the gap.

### Safety

**F1. A journal that the reader forgot counts as empty.** `Seal` takes `Disk.Journals` as complete. If the own
journal is missing there (wrong directory, "not found" taken for "nothing"), the report says state 2, EMPTY, and
has no `End`. An acknowledged write whose choice was only in that journal and in A's memory becomes NO_EFFECT.
A's synced grant names exactly that journal and its launch, but a grant is no statement (`memoryKind`), so nothing
objects. `TestReviewShowsAJournalThatWasNotHandedInCountsAsEmpty`.
An empty journal is legitimate, since a grant can come before the first own frame, so `Select` cannot find this
by itself. *Cure:* the caller names every own journal, also an empty one, and `Seal` sets `Unread` when a grant names an
own journal of the node that is not listed. The same holds for an end that the reader cuts off as a torn tail:
it has to come in as a `Mark`, which `doc.go` should say.

**F2. `origintxn.Recover` drops an answered commit.** It skips each grant without a choice before `Select`
(`recover.go`, `resolve`), takes the highest *chosen* slot as the frontier, makes up a state-3 report per origin, and
hands in neither `Admitted` nor `Disks`. So the new check never sees the case. A client had COMMITTED; the origin then
lost its last 2, 3 or 4 frames, and A's and B's memory was gone: in 6 of 6 cases `Recover` returned a history without the
transaction, and no error. `TestReviewShowsRecoverLosesATransactionThatWasAnswered`.
*How bad:* a lost acknowledged transaction, silently. It needs a disk that lost synced frames **and** a dead memory
holder; `covered` asks for the holder's copy otherwise. A plain crash does not do it.
*Reachable today:* no. The only caller outside of tests is `fsservice.RecoverTransactions`, which only tests call.
It is older than this branch. In this harness no other disk names the lost frames (0 of 6), because it does not store
A's ledger; so the cure needs A's ledger and the other disks as input, not only a changed `if`.

### Waits or quarantine without a loss

**F3. After a trim, each restart waits for ever.** `checkStatement` answers DOUBTFUL_DISK when the own journal does
not show a frame that another disk names. That is right for a hole, but it also hits a frame below `First` that was
properly released. An old checkpoint on B is enough, though every open slot is above the trim and `Base` covers the rest.
`TestReviewShowsATrimmedJournalWaitsForEver`. *Cure:* hand in the anchor (its last released frame) and compare there;
below it a number proves nothing against the seal.

**F4. A snapshot's floor can quarantine the closure.** `CountedFields` lists `SnapshotFloor.Floor`,
`StreamStart.Start` and `RetentionPin.From`. These name the first frame that has to *stay*, which may not exist yet.
`sourceCuts` gives an empty stream anchor 1 and end 0, so its floor is 1: "a disk names it up to 1", CONTRADICTION. One
snapshot while an admitted node has not written yet is then a permanent quarantine.
`TestReviewShowsAFloorAfterTheEndQuarantines`. For a torn witness, counting too much was the safe side; here it is not.
*Cure:* for these three count the value minus one, in `survey` only. `StreamStart` and `RetentionPin` were only read.

**F5. A mark stops a cut that rests on no absence.** T2 says that a mark at O spoils closed absence *for O*. `Select`
blocks on a mark at any admitted disk, also when every grant has its exact choice, and T2 also says that a repair does not take
the mark away. So one repaired copy at B stops every later restart, until a person accepts loss where nothing was lost.
`TestReviewShowsAMarkStopsACutWithoutAnyAbsence`. This errs on the safe side; what is missing is a decision.
*Proposal:* a mark blocks only if a slot needs the absence, or if the frontier rests on that disk.

**F6. An equivalent keeps every open slot open.** One node's disk is gone and has an accepted equivalent. Another
origin lives, is sealed, and never chose its last grant. At 33f50a05 this full restart was SELECTED; now it is
BLOCKED with "unknown choice", and no evidence that a node can hand in ends it.
`TestReviewShowsARestartWithAnEquivalentNoLongerDecides`, run on both commits. The rule itself is right: the lost disk could have held
the only statement against the seal. But this is the ordinary loss of one node, and the row for it is missing in the table
"Who ends such a wait". Say there that only the old disk or accept-loss ends it.

### Smaller

**F7.** The same report twice, or one more from a node that booted again, is "two sealed disks of one node":
CONTRADICTION, thus quarantine rather than a wait. `TestReviewShowsARepeatedReportQuarantines`. An identical one should be
taken once. `fullrestart` avoids it, because it replaces a launch's contribution.

**F8.** `fullrestart.Contribute` does not compare `Disk.Node` with the launch that hands it in. A mix-up ends in a
missing or a double disk, thus in a wait (read, not run).

## The five attacks

1. **NO_EFFECT for a write that is shown.** Not found with the disks complete. Through a reader's omission: F1.
2. **Missing, stale, foreign or cut reports.** Missing, under another promise, of another node, or of an old launch that is
   not excluded: wait. A report from before a second boot is sound as long as it was sealed after the promise; that order is
   the caller's word, and nothing in the report shows it. Cut: a gap or a broken frame waits, a missing end or journal does not (F1).
3. **The callers.** `fullrestart` asks for the union of all admitted nodes of all predecessors; a node without a `Disk`
   waits. Both simulations hand in all five nodes. But they hand in no statement and no mark, and B always as a disk
   without a journal, so they show only that the check does not get in the way. The strength of the check is
   tested in `selection` and `survey` alone. `emergency/activation` has no survey behind its interface yet; without `Admitted`
   it waits.
4. **`origintxn.Recover`:** F2.
5. **Does an ordinary restart still decide?** Yes: 600 random histories without a loss, each cut at a random
   phase, copies and checkpoints included, all decided. With 3000 on a first run: the same. Exceptions: F3 to F6.

## What holds

- 600 random histories with one disk gone behind an equivalent, half of them with another disk's end lost too: no closed
  absence, and no acknowledged write lost that something still shows.
- An origin sends its fragment to M while its own sync still runs. That gives no false contradiction: M's acceptance
  names the grant and no position in O's journal, and copies are made from durable frames only (read).

## Mutants

Eight changes to the new code, against the author's own tests. Killed: 3 (hash compared by number only, sources not checked, a
refused report taken as read). Survived: 5.

- "an equivalent keeps absence": **a real gap**, the rule of F6 has no test on the branch. Two of mine catch it. Please take one over.
- "one of A and B is enough for the frontier": also survives mine. Without an equivalent the missing disk blocks anyway;
  with one for A or B only this line guards the frontier. It wants a test.
- a copy without its number, an enclosed grant that is not named, the mark in `absent`: another check covers the same case.

## Not checked

- `StreamStart` and `RetentionPin` for F4 with a real frame; two predecessors with different serial ranges and one
  `Disk.Selected`; transactions in `survey` beyond reading; sizes near the bound of 4096.
- Whether a reader can get "all journals" and "every lifetime" from today's directories: no reader exists.

## What ran

Linux, Go tests only, no lab. My tests: `ad5-review-t4-tests` (from c0ebe362), in `selection`'s users `survey`, `fullrestart` and
`origintxn`; all pass there. Quick set with them: PASS, 228 s. Full race suite: not run, by the rule. The author's
runs were not repeated, except as far as the quick set and the mutants contain them.

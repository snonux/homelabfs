# PASS with conditions: durability review of hb5, H1 to H4, Q1 and F1, and of its cures

> **What:** independent review of `hb5-h1-h4` (54901b8b, five commits on 013e9005); report only. The [second look](#second-look-the-cures-of-f1-to-f5) at the end is on `hb5-h1-h4-fix` (af605a5d) and replaces the first verdict's two conditions. **When:** before merging it, and before a daemon passes `CatchUpRetention.Records`. **Sections:** Verdict, Questions 1 to 5, Findings, Mutants, Default path, Not checked, Tests, Second look (its own verdict, F1 to F5, points 1 to 5, both files lost, findings, mutants, not checked).

## Verdict

**PASS with conditions. The branch can be merged now.** The conditions bind later steps:

1. **Before a daemon passes `Records`:** F1, the healthy sequencer that a partner
   without its book keeps closed. Until then the texts that say "do not pass it" stay.
2. **Before a recovery uses the end of a stream after a promise:** F2.

I found no way to show a replica CURRENT, to confirm a frame or to let a record go
when it must not. "Shown" means that a test ran, "by reading" that none did.

## Question 1: the note and the lost book

**Order: right (shown).** The book is synced, then the note, then `Durable` counts the
record, then the trim may take it. `TestReviewNoteAtEachFault` fails each disk step of
the note, with and without its effect, asks once or twice, trims if it may, harms the
book and cuts the power: 624 cases in three loss modes.

- A record that is nowhere was always missed (`ErrMissing`).
- A node that has its records was never closed by its own note.
- After a failed step on a sound disk, the next `Durable` gets on.
- If the note cannot be looked for at a start, the start is refused.

**Can B's refusal lock out a healthy node: yes (shown).** See F1.
**Is it reported:** at B, by name. At A only as "B returned no item" (by reading).
**Is there a way out:** the right book file, or a new authority in which that node is
the sequencer beside one that has the records. There is none while A stays sequencer.

## Question 2: when a run may stand for single frames

**Only when it is the one source of its stream, is of the volume, and has no frame
that `Derive` rejects.** Otherwise its frames are compared one by one. That is right.

- The author's test compares inside `Derive`. Mine (`TestReviewSenderAgainstTheDisk`)
  drives the real sender over real files with writes, checkpoints, 71 trims, restarts
  and peers that confirm rightly and wrongly. Every pass said what the frames read one
  by one from the disk give: 3331 times CURRENT, 1623 BEHIND, 361 CONFLICT.
- No replica was CURRENT without every owed frame.
- After a trim the run is dropped and read again. Without that, my test fails.

## Question 3: what may change between two turns

| Change | Effect |
|---|---|
| Ingest into a copy, done or not | Right: the copy is judged anew in its turn (shown) |
| Own writes, a new instance | Right: the stream is scanned and its room read in each turn (shown) |
| Trim of the own stream | Right: the cursor moves to the new base (shown) |
| Power cut or error between turns | Right: checkpoints are the same after it, the rest stays pending (shown) |
| End of the round, new install | Cannot happen: both are on the goroutine that flushes (by reading) |
| **A promise that closes the authority** | **Not seen until the pass ends (shown): F2** |

`TestReviewTurnsBesideEverything` ran 1180 turns with 102 trims and 105 power cuts. No
checkpoint said more than its copy had, named another frame, or went back.

## Question 4: the 4097th stream

**It hides nothing that is owed (shown).** Without an entry in the table its replica is
not CURRENT, the obligation stays, and no checkpoint is there for a trim to use. The
session goes on, known streams move on, and the log names the node.

The dropped stream may be that of the present journal, which then stays owed until
streams are gone. The branch documents this as limit 11.

## Question 5: is a stream starved by the push

**No (shown).** With 434 streams, of which 128 or 263 move on before every push, with
new streams and new sessions between, no stream waited for more than 3 pushes. One
round has 4. F5 is about the order only.

## Findings

### F1 (high for availability, no loss): a partner without its book closes a healthy sequencer

A holds every record. B lost its book after a trim. B refuses each FETCH, so `Join`
fails before A gets to its STOREs, and the daemon tries again for good. By reading,
`AdmitSnapshots` then never runs, so **admission of the volume stays closed**, not only
the barrier service. Before this branch A's STOREs healed such a B.

Shown by `TestReviewPartnerWithoutItsBookClosesAHealthyOne`: three joins fail, and then
A's items, sent as STOREs, are enough: the next join succeeds.

- **Wanted:** B answers "my book lacks records" as a state of its own. A then sends its
  items first and fetches again. If B still lacks some, both say so and stay closed.
- **Until then:** the text in Checkpoints-W3-daemon-retention should say that writes
  stop, and A's log should name B's lost book.

### F2 (medium): a flush goes on after a promise

`CatchUp.step` asks for permission once, before the flush. A promise during the first
write did not end it: all 41 frames of 40 streams were still written
(`TestReviewFlushGoesOnAfterAPromise`). With 4000 copies it is 4000 checkpoints.

- They are true, so nothing is wrongly confirmed. Main also asks only once. New is that
  others get their turn between, and that a pass can take long on a real disk.
- Limit 11 of Checkpoints-W3-daemon-wiring says "one checkpoint". That is not so.
- By reading, no daemon code yet takes the end of a stream after a promise as final.
- **Wanted:** ask again in the function that runs each turn. Then at most 16 are left.

### F3 (low to medium): a damaged note is never repaired

If the last entry of the note is damaged, the next start drops it as a torn one, without
a word. The record is no longer in the stream, so nothing notes it again. When the book
is lost later, the loss is silent (`TestReviewDamagedNoteIsNotRepaired`). A note file
that is gone does the same (by reading). So two faults at different times are enough;
the text names only both files lost or set back together.

- **Wanted:** at a start, note again every own record that the book holds and no stream
  has. At least correct the text.

### F4 (low): each FETCH looks through all records

Once one record was let go, B compares all of them on every FETCH, and A fetches one item
at a time: 0.2 ms per FETCH with 1000 records, 2.3 ms with 10,000. A join of 10,000 then
costs about 23 s (calculated) with admission closed. Comparing once per change is enough.

### F5 (low): a new session has no order of importance

After a new session the checkpoint of the present journal can wait behind thousands of
old ones, up to 32 s with 4096. Quiet sessions end after about 30 s (older finding), so
this can repeat. Sending the streams that moved on first would cure it.

### Older, not from this branch

B's loss of its copy of A's records is not noticed when B later pairs with a third node:
the note covers only a node's own streams (by reading).

## Mutants

34 mutants, 29 killed. **The three of the hc5 review are all killed by the author's new
tests:** no comparison with the files, a release below the anchor, a larger set record.

Three were killed only by my tests: `holds` without the hash, a run kept after a trim,
and a note that cannot be looked for read as "nothing let go". Five survived:

| Mutant | Judgement (by reading) |
|---|---|
| Notes one hash per entry, not 1024 | Same result, only slower |
| `splitRuns` does not compare the volume | A second line of defence: the daemon's sender holds one volume |
| `Run.has` compares only the position | Concerns a peer's checkpoint in a stream that this sender holds; the daemon has none |
| A departed copy is not skipped when nothing is due | Cost only: it is read for nothing |
| `due` ignores `gated` | Pending is off for such a copy, and `behind` excludes it too |

## Default path

By reading: no daemon passes `Records`, so no note is written and B refuses nothing. With
the snapshot key a start does one more `Stat`. Turns, pacing and the table run only with
`all_origin_retention`. The new file in the storage root is refused by no scan I found;
the scan for earlier data counts it, which errs on the safe side.

The branch merges with main 9bc27ec7 without a conflict. On that merge `go vet` of the
touched packages and the catch-up, stream and copy tests of `normalnode` pass.

## Not checked

- The author's tests as a run of their own, and the full suite (test rule). They ran as
  part of the quick set and of the mutants.
- A real disk, a real network, the lab, and the times and memory given for F1 of sc5.
- Two daemons end to end for F1: the join is shown, the closed admission is read.
- A flush of thousands of copies beside a real promise store.

## Tests

On `hb5-review-h1h4-tests` (54901b8b, with main's merge of sc5 for its helpers):
`letgo_review_test.go` in `internal/snapshot/book`, `turns_review_test.go` in
`internal/replication/receiver`, `push_review_test.go` in `internal/normalnode`. The
quick set with lint passes, and they pass with `-race`.

Three tests describe today's behaviour of F1, F2 and F3 and say so. The cure should turn
them around.

This file has no line in `docs/Index.md` on purpose: it is alone on its branch.

## Second look: the cures of F1 to F5

On `hb5-h1-h4-fix`, af605a5d, against main 16747a5d.

**PASS with conditions. The branch can be merged now.** One condition binds a later step:

1. **Before a lease holder trims with `Records` where a snapshot set is to be relied on:**
   S1, a set that nobody in the pair knows any more, without a word about it.

I found no way for a partly healed B to confirm a snapshot, to decide or to let a frame go,
and none by which an acknowledged write is lost.

| Finding | Met | By |
| --- | --- | --- |
| F1, B without its book closes a healthy A | **yes** | LOST; A sends its items first and fetches again. If some stay missing, both say so |
| F2, a flush after a promise | **yes** | asked before each frame; at most the one write under way still lands |
| F3, a damaged note | **yes** | noted again at the next start, and the log says so |
| F4, each FETCH compares all | **yes** | compared once, when the note is read |
| F5, order after a new session | **yes** | the peer's present journal goes first, one per push |

### 1. LOST and the healing

**Partly healed (shown).** `TestLookHealingAgainstAModel` lets any pair of three nodes join,
with trims, cut exchanges, power cuts and books that are lost or set back. In 150 seeds
2806 joins opened, 119 beside a partner that had lost records, and 944 stayed closed (the
test in the branch runs 50 seeds). B never said OK or END while it lacked a record. No service opened while a record
that either had let go was missing, and afterwards both had all that either had.

- **Healing by exact hash:** a wrong or other record never makes B whole.
- **Written first:** the record counts only after its sync
  (`TestLookHealingWriteFails`: each disk step fails, with and without effect).
- **Cut after B has its own records, but not all of A's:** B stays closed for every node,
  because each STORE names how many there are (`TestLookPartlyHealedPartnerStaysClosed`).
- **A lost something too:** two nodes that each have what the other lacks heal each other
  (shown). If both lack the same, both stay closed (the author's test, read).
- **An old A after a change of authority:** a STORE carries only exact records and
  decisions with their epoch. A decision that comes late, after a later sequencer read the
  book, does not give the set two ends: B refuses the other one
  (`TestLookLateDecisionOfAnEarlierSequencer`). Decide and FETCH ask for the authority.
- **An older node:** an older A cannot decode LOST, so it never takes it for a
  confirmation; it ends the session (by reading, and shown with the next unknown value). The
  next session ends the same way, so replication between the two stops until A is updated.
  It needs a book lost after a trim, and the text says that both must know LOST. An older B
  never sends it.

### 2. What can stay missing

Decisions, the pair last served, and records of other nodes. What rests on them:

- **The pins of a set: yes, see S1.** Not reachable from there: an acknowledged write or a
  frame that a replica still needs. Those rest on the checkpoints, not on this book.
- **The end of a set: yes, see S1.**
- **The pair last served:** a second pair of the same epoch would need a second authority
  of that epoch, which the promise floor refuses (by reading).

### 3. The flush

- **The one write under way** still lands. Limit 11 of Checkpoints-W3-daemon-wiring says so
  now, and what a recovery must not conclude from it.
- **A promise that comes and goes (shown):** no frame without a yes just before it, what is
  left stays pending, no fault is reported, and later steps confirm everything, also over
  power cuts (`TestLookPermissionComesAndGoes`, `TestLookPromiseThatGoesAgain`).
- **No deadlock (by reading):** the question waits for no write of the promise floor.
- **Starvation: none (shown).** With the present journal due in every push and all others
  moving on, no stream waited longer than one round (`TestLookNoneStarvesBehindTheOneAhead`).

### 4. The damaged note

**The proof:** the book holds the record synced, and no stream has it. The note then asks
for no more than the book has. It holds even if the premise is wrong: with the streams away
for one start, records are noted that no trim took, and later a stream gives them back
(`TestLookNoteMendedWithoutTheStreams`).

**A kill in between: safe (shown).** `TestLookMendingCutAtEachStep` fails each step of the
mending, with and without effect, in three loss modes, and then cuts the power. If the
start goes on without the note, it says so. The next start notes the record, and a
book lost after that is missed. The book does not depend on the message about the damaged
tail, which only the first start gives.

### 5. The turned tests

They still examine the same, and more:

- `TestReviewPartnerWithoutItsBookClosesAHealthyOne`: the same loss, now healed by the
  first join, and kept over a power cut.
- `TestReviewDamagedNoteIsNotRepaired`: the same two faults, plus the note that is gone.
- `TestReviewFlushGoesOnAfterAPromise`: the promise now falls into write 1, 2, 6, 18 or 40,
  and exactly that write may land.
- The names of the last two now say the opposite of what they show. That is cosmetic.
- The benchmark of F4 measures little now; `TestFetchDoesNotCompareEveryRecord` does it.
- The bound of the starvation test was not loosened.

### Book and note both lost before a start

**That case alone need not be cured first.** For acknowledged writes it does not matter. For
snapshot sets it is one of several ways to the same silence, S1, and a cure for it alone
would leave the others. S1 has to be cured before a lease holder trims where a set is to be
relied on. `all_origin_retention` as it is today may be used: no daemon passes a lease
holder, so nothing is trimmed.

### Findings

**S1 (medium; older, but the healing opens one more way): a set disappears without a word.**
A and B hold a pinned set. A goes away and B loses its book. C was never beside A in that
time, but has B's own old records. C makes B "whole", and the service opens. On both the
set is unknown and **its pins are gone**, so a trim may take frames that the set needs
(`TestLookHealedByOneWhoNeverKnewTheSet`). When A comes back as the third replica, nobody
asks its book. Only a pair with A brings the set back.

- The same happens when B had let nothing go, and when book and note are both lost (both
  shown). Before the healing the first case stayed closed, by luck and at the price of F1.
- If C knows the set but not its end, C and B can also **decide the other end**
  (`TestLookHealedPairDecidesOtherwise`). By the spec a set with both ends opens no
  service, so admission would close when A's records come back.
- The spec names the loss of both nodes' records. It does not say that one lost book beside
  an absent A is enough, nor that the pins go.
- **Wanted:** a book that was lost, or that is new on a node which has written before, is
  durably in doubt, and whoever joins with it takes the doubt over. While in doubt, `Pins`
  is an error, so no trim runs; admission may open. Every replica's book, read once, or an
  operator ends it. That covers both files lost as well.

**S2 (low, no condition):** B's log says that its book "may lack" more, but A, which goes
on, does not say that it healed anybody. One line at A would name the time from which S1 is
possible.

### Mutants of the cures

25 mutants, against the author's tests and mine.

- **23 killed.** One of them, a record that counts before it is written, only after I
  added `TestLookHealingWriteFails`. The stream ahead sent twice makes
  `TestCatchUpFullCopyStartsAgain` hang until its time is up; without the mutant it passes.
- **2 not killed, both harmless by reading:** the present journal noted too (a start has no
  records of it yet), and the stream ahead moving the turn (it shows only when a session
  breaks in the middle of a push).

### Not checked in the second look

- The full suite, the author's own runs, a real disk, a real network and the lab.
- Two real daemons of different versions: the older A is read, not run.
- S1 up to a trim: the missing pins are shown, the trim itself is read.

Tests: branch `hb5-review-h1h4-tests2` on af605a5d. Three of them describe S1 as it is
today and say so.

# PASS with conditions: durability review of hb5, H1 to H4, Q1 and F1

> **What:** independent review of `hb5-h1-h4` (54901b8b, five commits on 013e9005); report only. **When:** before merging it, and before a daemon passes `CatchUpRetention.Records`. **Sections:** Verdict, Questions 1 to 5, Findings, Mutants, Default path, Not checked, Tests.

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

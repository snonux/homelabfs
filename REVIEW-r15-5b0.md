# Review of the cures of O1, O2 and O3 of slice 5a (r15-one-order-5b0)

Subject: `origin/r15-one-order-5b0` at b7149dbf, the commits after 370b0766 (24a9288b O1
and O2; daaf1f54, dbaaff89, bdc13f4b O3; two tests). Measure: part 10 of the transactions'
spec and [REVIEW-r15-5a.md](REVIEW-r15-5a.md). Tests: branch `r15-review-5b0-tests`
(aa967276), `internal/normalnode/review_5b0_test.go`. No product code changed. Host: `vm`.

## Verdict

**PASS with conditions.** O1 and O2 are met. O3 is met for what it names, the ordinary
writes of other origins; the place binds nothing else, and what is kept is not one record.
Everything is off, and a history with such a write is still refused before anything is
kept (`ErrOthersWritesRead`), so no condition is due before the merge.

| | What | Due |
|---|---|---|
| P1 | **The place binds ordinary grants to other origins only.** A first recovery over every disk in an older state ends the authority at serial 1, with C's write and no transaction. A later one, with that place handed in and every disk as it is, reads a session and a transaction behind the place and another history, with no error. Two successors in turn then begin from other histories. `ended` asks `othersWrite`; `reaches` only refuses a cut that is shorter. A cut that goes on behind the place with a run or an own write of A should not go on either. | Before 5b |
| W1 | **A part of what was kept.** A recovery keeps a place for each other node and, apart from them, a copy of C's journal. With the places written and the copy not (a power cut between), and C's disk then without its choice, the next recovery waits for ever ("the journals reach serial 11, and an earlier recovery ended this authority at serial 12"), though nothing shows that the first one's successor ever served. Before the cure this read as no write. Whoever writes them must write the copies first and the places last, or all as one record. | Before 5b (with `Retain`) |
| M1 | **One spot where a place counts as a copy.** `sealedDisk.readAll` (`run_recovery.go`) leaves out the mark of a cut end when "a copy for the node came in", and asks `e.Copies` by authority and node alone: a record of a place for C answers yes. The text says that a place stands for no disk. Read, not shown: no cut of mine left such a mark. | Before 5b |
| N1 | A certificate behind a kept place, with C's disk handed in, is not the contradiction that the text names (`STALE`): `decisions` drops the choice first, and the result in C's journal then makes the recovery wait as "a result without the choice of its grant". It does not go on; the name sends the operator the wrong way. | Before 5b |
| E1 | **Every disk that knows of a write in an older state, nothing kept** (the author's open point): it reads like the closure at an earlier moment, and a write that a client was told is done is lost with no error. No rule over the disks alone can see it. It needs a word from outside the disks (the highest slot in the control root, say), or the owner's word that it is accepted, and a rule for operators about restored disks. | Before the key |

## The questions

1. **O1, O2.** My tests of 5a now say "cured": without C's disk the recovery waits, by a
   name that says why; with C's journal without its choices and A older it waits
   ("selected beyond frontier 1"), since C's sealed disk stays in the survey and only
   statements about C's own journal are taken out (`unheld`). That B's copy vouches for
   nothing is right: A sends a grant to another origin without waiting for B, and what B
   learns of A's order comes later and in parts. Only C's own disk names every grant
   that C received. It is at most stricter: `covered` waits where 5a went on, `certify`
   waits where 5a passed a node over, and `survey` now also holds a certified node's
   journal against its own sealed disk.
2. **O3, the place.** `keeps` writes one place for each other node, only while none came
   in; `sources` takes the lowest; `ended` makes `decisions` drop a choice behind it;
   `certify` refuses a certificate behind it; `reaches` waits for a cut before it.
   - A changing disk of A: older at the later recovery waits (`reaches`); older at the
     first and whole later is refused or waits (N1). Neither goes on.
   - A place moved by hand (`TestLook5b0AKeptPlaceThatDoesNotFitTheDisks`): behind the
     disks' last slot waits; before an uncertified choice reads no write, as the recovery
     that kept it did; two places that differ give the lower one in either order.
   - A place lost at one node changes nothing while another node's is there; with all
     lost and the copy there, the COMMIT is read (`TestLook5b0APartOfWhatWasKept`).
   - A record cut in the middle of its write: nothing in the product writes one yet
     (only a test sets `runEvidence.Keep`). W1 is what the order of the writes must be.
   - Two successors in turn over others' writes cannot be built before 5b.
   - Is one spot enough? For the choice, yes: every choice passes `decisions`, and a
     certificate has its own check. Not for the rule as the text states it: P1 and N1.
3. **The open points.** A changing disk of A cannot make two recoveries read another
   outcome for an ordinary write of another origin; with runs behind the place it can
   (P1). Both disks older with nothing kept loses a told write (E1).
4. **A wait for ever where it went on rightly before:** W1. Also by design: once a place
   is kept, the disks of that moment are needed for good until a checkpoint (5c).
5. **With the reading off.** `certify` and `keeps` return at once; no place is ever made;
   `copied` and the reading of the copies are the old ones for an `Equivalent` without
   `EndsAt`; `readLineages` does the same steps in the same order. A place that is
   handed in with the reading off (kept by a run with it on) still acts in `reaches`,
   and such a chain is refused as an ordinary operation anyway. By reading.

## Not checked

The author's runs and oracle; whole packages; `selection.Select`; a living A that seals
(the wait for A's seal); a closure of more than one volume; the spec's summary block.

## Runs

My four tests and my three of 5a once without `-race`: pass; none has a goroutine.
golangci-lint 2.15.0, strict, on `internal/normalnode`: 0 issues. `gofmt`, `go vet`: clean.
`python3 tools/quickset.py origin/main` on aa967276 against d5f805d5: PASS. Every `TestWho`
test of the repository once without `-race`: pass (seven packages have some). I changed
one test file and no package, so no package that uses a changed one was to be run.
